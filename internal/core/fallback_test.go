package core

import (
	"slices"
	"strings"
	"testing"
	"time"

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
