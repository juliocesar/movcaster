package core

import (
	"context"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/juliocesar/movcaster/internal/config"
	"github.com/juliocesar/movcaster/internal/engine"
	"github.com/juliocesar/movcaster/internal/probe"
)

// buildDeliveryParts is buildDelivery with no fallback, split into the parts
// most tests look at.
func buildDeliveryParts(a *App, srv MediaServer, media *engine.Media, abs, tmpDir string,
	info *probe.MediaInfo, sub SubtitleOptions, audio int, force bool, ss time.Duration, prof engine.Profile,
) (string, func(time.Duration) []string, softSubFn, error) {
	d, err := a.buildDelivery(srv, media, abs, tmpDir, info, sub, audio, force, ss, prof, Fallback{})
	return d.label, d.build, d.resoft, err
}

// clayfaceInfo is the file the TCL refused: H.264 High 1080p, one 5.1 AAC track.
func clayfaceInfo() *probe.MediaInfo {
	return &probe.MediaInfo{
		Duration: 2 * time.Hour, Container: "matroska",
		VideoCodec: "h264", VideoProfile: "High", PixFmt: "yuv420p", Height: 1080,
		AudioCodec: "aac", AudioChannels: 6,
		Audio: []probe.AudioTrack{{AudioIndex: 0, Codec: "aac", Profile: "LC", Channels: 6, Language: "eng"}},
	}
}

// tclProfile is the TCL's profile from its November probe: Matroska, H.264 and
// 5.1 AAC all accepted.
func tclProfile() engine.Profile {
	return engine.Profile{
		Containers:             codecSet("matroska", "mp4"),
		VideoCodecs:            codecSet("h264", "hevc"),
		AudioCodecs:            codecSet("aac", "ac3"),
		SubFormats:             []engine.SubFormat{engine.SubFormatVTT},
		HonorsStartAt:          true,
		ReportsFailures:        true,
		TranscodeVideo:         "libx264",
		TranscodeAudio:         "aac",
		TranscodeContainer:     "mp4",
		TranscodeAudioChannels: 6,
	}
}

const (
	clayAudio = "audio:aac/LC/6ch"
	clayVideo = "video:h264/High/yuv420p/1080"
)

func TestFallbackSteps(t *testing.T) {
	both := fallbackSteps(clayAudio, clayVideo)
	want := []Fallback{{SafeAudio: true}, {SafeVideo: true}, {SafeAudio: true, SafeVideo: true}}
	if !slices.Equal(both, want) {
		t.Errorf("steps = %+v", both)
	}
	if got := fallbackSteps("", clayVideo); !slices.Equal(got, []Fallback{{SafeVideo: true}}) {
		t.Errorf("audio already safe: %+v", got)
	}
	if got := fallbackSteps("", ""); got != nil {
		t.Errorf("nothing to blame: %+v", got)
	}
	if got := (Fallback{SafeAudio: true, SafeVideo: true}).blamed(clayAudio, clayVideo); !slices.Equal(got, []string{clayAudio, clayVideo}) {
		t.Errorf("blamed = %v", got)
	}
	if got := (Fallback{SafeVideo: true}).blamed(clayAudio, clayVideo); !slices.Equal(got, []string{clayVideo}) {
		t.Errorf("blamed = %v", got)
	}
}

// Each ladder step sends the safe form of its stream, and the delivery names
// what the device receives so a failure can be blamed on it.
func TestBuildDeliveryFallback(t *testing.T) {
	a := New(Options{})
	cases := []struct {
		name         string
		fb           Fallback
		want, reject []string
		audio, video string
	}{
		{"direct play", Fallback{}, nil, nil, clayAudio, clayVideo},
		{"safe audio", Fallback{SafeAudio: true}, []string{"-c:v copy", "-c:a aac", "-ac 2"}, []string{"libx264"}, "", clayVideo},
		{"safe video", Fallback{SafeVideo: true}, []string{"-c:v libx264", "-c:a copy"}, nil, clayAudio, ""},
		{"both", Fallback{SafeAudio: true, SafeVideo: true}, []string{"-c:v libx264", "-ac 2"}, nil, "", ""},
	}
	for _, c := range cases {
		s := &fakeServer{}
		media := &engine.Media{}
		d, err := a.buildDelivery(s, media, "/x/clayface.mkv", t.TempDir(), clayfaceInfo(),
			SubtitleOptions{TrackIndex: -1}, 0, false, 0, tclProfile(), c.fb)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if d.audioSig != c.audio || d.videoSig != c.video {
			t.Errorf("%s: sigs = %q %q", c.name, d.audioSig, d.videoSig)
		}
		if c.want == nil {
			if d.build != nil {
				t.Errorf("%s: want direct play", c.name)
			}
			continue
		}
		if d.build == nil {
			t.Fatalf("%s: want a transcode", c.name)
		}
		args := strings.Join(d.build(0), " ")
		for _, w := range c.want {
			if !strings.Contains(args, w) {
				t.Errorf("%s: args lack %q: %s", c.name, w, args)
			}
		}
		for _, r := range c.reject {
			if strings.Contains(args, r) {
				t.Errorf("%s: args have %q: %s", c.name, r, args)
			}
		}
	}
}

// A burn-in delivery is already the safe form: nothing to blame, no ladder.
func TestBuildDeliveryBurnHasNoSigs(t *testing.T) {
	info := clayfaceInfo()
	info.Subtitles = []probe.SubTrack{{SubIndex: 0, Codec: "hdmv_pgs_subtitle", Kind: probe.SubBitmap, Language: "eng"}}
	d, err := New(Options{}).buildDelivery(&fakeServer{}, &engine.Media{}, "/x/clayface.mkv", t.TempDir(), info,
		SubtitleOptions{TrackIndex: 0}, 0, false, 0, tclProfile(), Fallback{})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(d.label, "burn-in") || d.audioSig != "" || d.videoSig != "" {
		t.Errorf("burn delivery = %q sigs %q %q", d.label, d.audioSig, d.videoSig)
	}
}

// A learned refusal shapes the delivery and is named for the notice.
func TestBuildDeliveryNamesRefusal(t *testing.T) {
	p := tclProfile()
	p.Refused = map[string]time.Time{clayAudio: time.Now().Add(time.Hour)}
	d, err := New(Options{}).buildDelivery(&fakeServer{}, &engine.Media{}, "/x/clayface.mkv", t.TempDir(), clayfaceInfo(),
		SubtitleOptions{TrackIndex: -1}, 0, false, 0, p, Fallback{})
	if err != nil {
		t.Fatal(err)
	}
	if d.build == nil || !strings.Contains(strings.Join(d.build(0), " "), "-ac 2") {
		t.Fatal("refused 5.1 AAC should go out as stereo")
	}
	if d.refusedAudio != clayAudio || d.audioSig != "" {
		t.Errorf("refusedAudio = %q audioSig = %q", d.refusedAudio, d.audioSig)
	}
}

// scriptedSession is a device whose reaction to each Load is scripted: the
// state Status reports after the n-th Load (0-based) is react(n).
type scriptedSession struct {
	fakeSession
	mu    sync.Mutex
	loads []engine.Media
	react func(n int) engine.State
}

func (s *scriptedSession) Load(_ context.Context, m engine.Media) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.loads = append(s.loads, m)
	return nil
}
func (s *scriptedSession) Play(context.Context) error { return nil }
func (s *scriptedSession) Status(context.Context) (engine.State, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.loads) == 0 {
		return engine.State{Player: engine.StateIdle}, nil
	}
	return s.react(len(s.loads) - 1), nil
}
func (s *scriptedSession) loadCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.loads)
}

func failed(kind engine.FailureKind) engine.State {
	return engine.State{Player: engine.StateFailed, Failure: kind}
}

var playing = engine.State{Player: engine.StatePlaying}

// fastTrials is trial timing for tests.
var fastTrials = trialTiming{pass: 40 * time.Millisecond, window: 5 * time.Second,
	poll: 2 * time.Millisecond, causeWait: 20 * time.Millisecond}

// trialCast is a live Clayface cast on the TCL: direct play, first delivery
// loaded, its trial being watched.
func trialCast(t *testing.T, sess engine.Session, store *lockedStore) (*Cast, *fakeServer) {
	t.Helper()
	srv := &fakeServer{}
	a := New(Options{Store: store, Now: func() time.Time { return t0 }})
	prof := tclProfile()
	media := engine.Media{}
	d, err := a.buildDelivery(srv, &media, "/x/clayface.mkv", t.TempDir(), clayfaceInfo(),
		SubtitleOptions{TrackIndex: -1}, 0, false, 0, prof, Fallback{})
	if err != nil {
		t.Fatal(err)
	}
	live, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	c := &Cast{
		sess: sess, srv: srv, app: a, abs: "/x/clayface.mkv", info: clayfaceInfo(), profile: prof,
		media: media, buildArgs: d.build, cur: d, live: live, liveCancel: cancel,
		deviceKey: tvKey, trialTiming: fastTrials, subOpts: SubtitleOptions{TrackIndex: -1}, knownDuration: 2 * time.Hour,
	}
	if err := sess.Load(context.Background(), media); err != nil {
		t.Fatal(err)
	}
	go c.watchTrial(0, 0)
	return c, srv
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

// lockedStore is a Store safe for the trial watcher's goroutine.
type lockedStore struct {
	mu    sync.Mutex
	cfg   config.Config
	saves int
}

func (s *lockedStore) Load() config.Config {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cfg
}
func (s *lockedStore) Save(c config.Config) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cfg, s.saves = c, s.saves+1
	return nil
}
func (s *lockedStore) saveCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.saves
}

func savedRefusals(store *lockedStore) []config.Refusal {
	return store.Load().LearnedRefusals[tvKey]
}

// The Clayface case: the TV fails to decode the direct-played 5.1 AAC, the
// stereo retry plays, and the refusal is stored for 14 days.
func TestDecodeFailureFallsBackToStereo(t *testing.T) {
	sess := &scriptedSession{react: func(n int) engine.State {
		if n == 0 {
			return failed(engine.FailureDecode)
		}
		return playing
	}}
	store := &lockedStore{}
	c, srv := trialCast(t, sess, store)

	waitFor(t, "the refusal to be learned", func() bool { return len(savedRefusals(store)) > 0 })
	if n := sess.loadCount(); n != 2 {
		t.Fatalf("loads = %d, want the original and one retry", n)
	}
	args := strings.Join(srv.transcodeArgs[len(srv.transcodeArgs)-1], " ")
	if !strings.Contains(args, "-ac 2") || !strings.Contains(args, "-c:v copy") {
		t.Errorf("retry args = %s, want stereo audio and copied video", args)
	}
	rs := savedRefusals(store)
	if len(rs) != 1 || rs[0].Sig != clayAudio || !rs[0].Until.Equal(t0.Add(refusalTTL)) {
		t.Fatalf("refusals = %+v", rs)
	}
	c.mu.Lock()
	_, ok := c.profile.Refused[clayAudio]
	c.mu.Unlock()
	if !ok {
		t.Error("the live profile should carry the refusal for later rebuilds")
	}
	text, warn := c.Notice()
	if !warn || !strings.Contains(text, "Playing with stereo audio") || !strings.Contains(text, "aac 5.1") || !strings.Contains(text, "Jan 3") {
		t.Errorf("notice = %q (warn %v)", text, warn)
	}
	if c.failed.Load() {
		t.Error("a cast that recovered is not failed")
	}
}

// Audio was not it: the video retry plays, and only the video is blamed.
func TestDecodeFailureFallsBackToVideo(t *testing.T) {
	sess := &scriptedSession{react: func(n int) engine.State {
		if n < 2 {
			return failed(engine.FailureDecode)
		}
		return playing
	}}
	store := &lockedStore{}
	trialCast(t, sess, store)
	waitFor(t, "the refusal to be learned", func() bool { return len(savedRefusals(store)) > 0 })
	if rs := savedRefusals(store); len(rs) != 1 || rs[0].Sig != clayVideo {
		t.Fatalf("refusals = %+v, want only the video", rs)
	}
}

// Nothing plays: every step is tried once, nothing is learned, and the cast
// says it failed.
func TestDecodeFailureGivesUp(t *testing.T) {
	sess := &scriptedSession{react: func(int) engine.State { return failed(engine.FailureDecode) }}
	store := &lockedStore{}
	c, _ := trialCast(t, sess, store)
	waitFor(t, "the cast to give up", c.failed.Load)
	if n := sess.loadCount(); n != 4 {
		t.Fatalf("loads = %d, want the original and three retries", n)
	}
	if store.saveCount() != 0 {
		t.Fatalf("nothing should be learned: %+v", store.Load())
	}
	if text, warn := c.Notice(); !warn || !strings.Contains(text, "even converted") {
		t.Errorf("notice = %q", text)
	}
	if err := c.Seek(context.Background(), time.Minute); err != errUnplayable {
		t.Errorf("seek on a failed cast = %v", err)
	}
}

// A failure that is not about decoding (network, ...) is reported, not retried.
func TestOtherFailureIsNotRetried(t *testing.T) {
	sess := &scriptedSession{react: func(int) engine.State { return failed(engine.FailureOther) }}
	c, _ := trialCast(t, sess, &lockedStore{})
	waitFor(t, "the cast to give up", c.failed.Load)
	if n := sess.loadCount(); n != 1 {
		t.Fatalf("loads = %d, want no retry", n)
	}
	if text, _ := c.Notice(); !strings.Contains(text, "playback error") {
		t.Errorf("notice = %q", text)
	}
}

// A failure whose cause arrives late is retried once the cause is known.
func TestUnknownFailureWaitsForItsCause(t *testing.T) {
	start := time.Now()
	sess := &scriptedSession{react: func(n int) engine.State {
		if n == 0 {
			if time.Since(start) < 10*time.Millisecond {
				return failed(engine.FailureUnknown)
			}
			return failed(engine.FailureDecode)
		}
		return playing
	}}
	store := &lockedStore{}
	trialCast(t, sess, store)
	waitFor(t, "the refusal to be learned", func() bool { return len(savedRefusals(store)) > 0 })
}

// A delivery that plays is left alone: no retry, nothing learned.
func TestPlayingDeliveryPassesQuietly(t *testing.T) {
	sess := &scriptedSession{react: func(int) engine.State { return playing }}
	store := &lockedStore{}
	c, _ := trialCast(t, sess, store)
	time.Sleep(150 * time.Millisecond)
	if sess.loadCount() != 1 || store.saveCount() != 0 || c.failed.Load() {
		t.Fatalf("loads %d saved %d failed %v", sess.loadCount(), store.saveCount(), c.failed.Load())
	}
	if text, _ := c.Notice(); text != "" {
		t.Errorf("notice = %q", text)
	}
}

func TestRefusalNotice(t *testing.T) {
	prof := tclProfile()
	prof.Refused = map[string]time.Time{clayAudio: t0.Add(refusalTTL)}
	got := refusalNotice(delivery{refusedAudio: clayAudio}, prof)
	if got != "Audio converted: this TV refused aac 5.1 (retesting after Jan 3)" {
		t.Errorf("notice = %q", got)
	}
	if refusalNotice(delivery{}, prof) != "" {
		t.Error("no refusal, no notice")
	}
}

// An engine whose Status cannot report failures (DLNA) gets no watcher at all:
// no extra status polling for a signal that never comes.
func TestNoTrialWithoutFailureReports(t *testing.T) {
	sess := &scriptedSession{react: func(int) engine.State { return failed(engine.FailureDecode) }}
	c, _ := trialCast(t, sess, &lockedStore{})
	c.mu.Lock()
	c.profile.ReportsFailures = false
	c.gen++ // retire the watcher trialCast started, then start one under the new profile
	gen := c.gen
	c.mu.Unlock()
	done := make(chan struct{})
	go func() { c.watchTrial(gen, 0); close(done) }()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("watchTrial should return at once")
	}
}
