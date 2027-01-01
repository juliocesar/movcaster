// movcaster streams local video to a TV (DLNA/webOS, Google Cast) with soft
// and burned-in subtitle support. CLI/TUI only.
//
// This file is a thin client over internal/core: it parses flags, maps them to a
// core.CastRequest, renders core events, and drives the TUI. All orchestration
// lives in core.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/juliocesar/movcaster/internal/core"
	_ "github.com/juliocesar/movcaster/internal/engine/all"
	"github.com/juliocesar/movcaster/internal/nextep"
	"github.com/juliocesar/movcaster/internal/playlist"
	"github.com/juliocesar/movcaster/internal/resume"
	"github.com/juliocesar/movcaster/internal/tui"
)

// version is set at build time via -ldflags "-X main.version=...". It stays
// "dev" for plain `go build`/`go install` of an untagged checkout.
var version = "dev"

func main() {
	var (
		list       = flag.Bool("l", false, "list TVs on the LAN and exit")
		showVer    = flag.Bool("version", false, "print version and exit")
		target     = flag.String("t", "", "target device: IP, IP:port, engine:host, or device description URL")
		engineName = flag.String("engine", "", "restrict discovery/target resolution to one engine (dlna, googlecast)")
		sub        = flag.String("sub", "", "subtitle file to use as soft subs (.srt/.vtt)")
		noSubs     = flag.Bool("no-subs", false, "do not send any subtitles")
		burn       = flag.Bool("burn", false, "burn the selected subtitle track into the video")
		soft       = flag.Bool("soft", false, "force soft subs (errors if the track is bitmap)")
		subTrack   = flag.Int("sub-track", -1, "embedded subtitle track index to use (0-based)")
		audioTrack = flag.Int("audio-track", -1, "audio track index to use (0-based, see --info); default: English if present")
		muxSoft    = flag.Bool("mux-soft", false, "remux a bitmap track as soft instead of burning (experimental; toggle on TV)")
		tcode      = flag.Bool("transcode", false, "force a codec-compatibility transcode")
		info       = flag.Bool("info", false, "probe the file, print streams and the subtitle decision, then exit")
		probeDev   = flag.Bool("probe-device", false, "cast small test clips at the device and report what it actually plays")
		noNext     = flag.Bool("no-next", false, "do not auto-play the next episode in the directory when one ends")
		plist      = flag.String("playlist", "", "cast a playlist file (one video path per line; # comments allowed)")
		resumeLast = flag.Bool("resume", false, "continue the last played video (no file argument)")
		resumeName = flag.String("resume-last", "", "continue the most recent played video whose name matches PATTERN (fuzzy, no file argument)")
	)
	flag.Usage = usage
	flag.Parse()

	if *showVer {
		fmt.Println("movcaster", version)
		return
	}

	// Ensure ~/.movcaster + playback_index exist on every run, and enable resume.
	opts := core.Options{OnEvent: report}
	rs, err := resume.New()
	if err != nil {
		fmt.Fprintln(os.Stderr, "movcaster: resume disabled:", err)
	} else {
		opts.Resume = rs
	}
	app := core.New(opts)

	if *list {
		fail(runList(app, *engineName))
		return
	}

	if *probeDev {
		if len(flag.Args()) != 0 {
			fmt.Fprintln(os.Stderr, "movcaster: --probe-device takes no file argument")
			os.Exit(2)
		}
		fail(runProbeDevice(app, *target, *engineName))
		return
	}

	// Subtitle/codec options apply to every file we cast (the sidecar is the one
	// exception: it's file-specific, so it's only attached to the first file and
	// cleared when advancing).
	base := core.CastRequest{
		Target:         *target,
		Engine:         *engineName,
		AudioTrack:     *audioTrack,
		ForceTranscode: *tcode,
		Subtitle: core.SubtitleOptions{
			Sidecar:    *sub,
			NoSubs:     *noSubs,
			Burn:       *burn,
			Soft:       *soft,
			MuxSoft:    *muxSoft,
			TrackIndex: *subTrack,
		},
	}

	if *plist != "" {
		if len(flag.Args()) != 0 {
			fmt.Fprintln(os.Stderr, "movcaster: --playlist takes the file list from the playlist; don't also pass a file argument")
			os.Exit(2)
		}
		if *resumeLast || *resumeName != "" {
			fmt.Fprintln(os.Stderr, "movcaster: --resume/--resume-last and --playlist are mutually exclusive")
			os.Exit(2)
		}
		fail(runPlaylist(app, base, *plist))
		return
	}

	if *resumeLast && *resumeName != "" {
		fmt.Fprintln(os.Stderr, "movcaster: --resume and --resume-last are mutually exclusive")
		os.Exit(2)
	}

	if *resumeLast {
		if len(flag.Args()) != 0 {
			fmt.Fprintln(os.Stderr, "movcaster: --resume continues the last played video; don't also pass a file argument")
			os.Exit(2)
		}
		if rs == nil {
			fail(fmt.Errorf("resume is disabled, cannot continue the last video"))
		}
		path, err := resumeFile(rs)
		fail(err)
		req := base
		req.File = path
		fmt.Println("Resuming:", filepath.Base(path))
		fail(runCast(app, newEpisodes(req), !*noNext))
		return
	}

	if *resumeName != "" {
		if len(flag.Args()) != 0 {
			fmt.Fprintln(os.Stderr, "movcaster: --resume-last matches a played video by name; don't also pass a file argument")
			os.Exit(2)
		}
		if rs == nil {
			fail(fmt.Errorf("resume is disabled, cannot continue a video"))
		}
		path, err := resumeMatchFile(rs, *resumeName)
		fail(err)
		req := base
		req.File = path
		fmt.Println("Resuming:", filepath.Base(path))
		fail(runCast(app, newEpisodes(req), !*noNext))
		return
	}

	args := flag.Args()
	if len(args) != 1 {
		usage()
		os.Exit(2)
	}
	req := base
	req.File = args[0]
	if *info {
		fail(runInfo(app, req))
		return
	}
	// Default mode: advance to the next episode in the same directory.
	fail(runCast(app, newEpisodes(req), !*noNext))
}

// report renders a core.Event to the terminal: Info to stdout, Warn to stderr
// with the standard "movcaster:" prefix.
func report(e core.Event) {
	switch e.Level {
	case core.Warn:
		fmt.Fprintln(os.Stderr, "movcaster:", e.Message)
	default:
		fmt.Println(e.Message)
	}
}

func usage() {
	fmt.Fprint(os.Stderr, `movcaster - stream local video to a TV (DLNA/webOS, Google Cast)

Usage:
  movcaster -l                       list TVs
  movcaster <file>                   cast (auto subs, auto codec fallback)
  movcaster --resume                 continue the last played video
  movcaster --resume-last PATTERN    continue the last played video matching PATTERN
  movcaster <file> -t TARGET         target a device (IP, IP:port, engine:host, or device URL)
  movcaster <file> --engine NAME     restrict to one engine (dlna, googlecast)
  movcaster <file> --info            show streams + chosen subtitle strategy
  movcaster --probe-device [-t T]    measure what the device actually plays
  movcaster <file> --sub foo.srt     force an explicit soft subtitle
  movcaster <file> --sub-track N     pick embedded subtitle track N (see --info)
  movcaster <file> --audio-track N   pick audio track N (see --info)
  movcaster <file> --burn            burn the selected subtitle into the video
  movcaster <file> --soft            force soft subs (errors on bitmap tracks)
  movcaster <file> --mux-soft        remux a bitmap track as soft (experimental)
  movcaster <file> --no-subs         cast without subtitles
  movcaster <file> --transcode       force a codec-compatibility transcode
  movcaster <file> --no-next         do not auto-play the next episode
  movcaster --playlist list.txt      cast each file listed, in order

Playlists: a plain text file with one video path per line (blank lines and #
comments ignored). Absolute paths are used as-is; relative paths resolve against
the current directory. The list plays in order; n skips to the next entry and
p goes back to the previous one.

Subtitles: a sidecar .srt/.vtt is auto-detected and sent as soft subs; embedded
text tracks are extracted to soft; bitmap tracks (PGS/VobSub/dvd_subtitle) are
burned in on the fly. The chosen device is remembered for next time.

Audio: with several audio tracks the English one plays by default (else the
file's default track). Such files stream a copy-only remux carrying just the
chosen track (the TV would otherwise pick one itself), so seeks rebuffer for a
moment instead of jumping instantly.

Resume: playback positions are remembered per file; re-casting a file picks up
where you stopped. --resume (no file argument) continues the most recently played
video, then auto-advances like a normal cast unless --no-next is given.
--resume-last PATTERN continues the most recent played video whose name fuzzily
matches PATTERN (e.g. --resume-last hannibal), not just the very last one.

Next episode: when a file ends, the next episode in the same directory (same
show, next season/episode) is detected and cast automatically. Press n to skip
to it manually (p goes back to the previous one), or pass --no-next to disable
the automatic advance.

Controls (TUI): space play/pause, left/right seek (hold to speed up), up/down
volume, m mute, s subtitles, a audio track, n next / p previous episode, q quit.
Subtitles out of sync: press s, then left (earlier) or right (later), 0.25s each.
`)
}

func fail(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, "movcaster:", err)
		os.Exit(1)
	}
}

func runList(app *core.App, only string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	devices, err := app.ListDevices(ctx, only)
	if err != nil {
		return err
	}
	if len(devices) == 0 {
		fmt.Println("No TVs found.")
		return nil
	}
	fmt.Printf("Found %d device(s):\n", len(devices))
	for i, d := range devices {
		extra := ""
		// Volume control is an optional per-device capability some engines can
		// tell without opening a session.
		if hv, ok := d.Device.(interface{ HasVolumeControl() bool }); ok && !hv.HasVolumeControl() {
			extra = "  (no volume control)"
		}
		if len(d.Also) > 0 {
			extra += "  (also: " + strings.Join(d.Also, ", ") + ")"
		}
		fmt.Printf("  %d. %s  [%s]  (%s)%s\n", i+1, d.Name(), d.Addr(), d.Engine(), extra)
	}
	return nil
}

// runInfo probes the file and prints its streams and the subtitle decision.
// With -t it resolves the device first and plans against its real profile;
// without it, the plan uses the default profile and says which one.
func runInfo(app *core.App, req core.CastRequest) error {
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	if err := app.Doctor(ctx); err != nil {
		return err
	}
	var prep *core.Preparation
	var err error
	if req.Target != "" {
		dev, derr := app.ResolveDevice(ctx, req.Target, req.Engine)
		if derr != nil {
			return derr
		}
		prep, err = app.PrepareWithProfile(ctx, req, app.DeviceProfile(dev), dev.Engine())
	} else {
		prep, err = app.Prepare(ctx, req)
	}
	if err != nil {
		return err
	}
	if prep.ProbeErr != nil {
		return prep.ProbeErr
	}
	fmt.Print(prep.DescribeStreams())
	if prep.DecideErr != nil {
		return prep.DecideErr
	}
	fmt.Print(prep.DescribeProfile())
	fmt.Print(prep.DescribeLearned())
	fmt.Print(prep.DescribeStrategy())
	fmt.Print(prep.DescribeAudio())
	fmt.Print(prep.DescribeCodec())
	return nil
}

// runProbeDevice casts generated test clips at the device and prints the
// empirically derived profile override, ready to paste into the config.
func runProbeDevice(app *core.App, target, engine string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	rep, err := app.ProbeDevice(ctx, target, engine)
	if err != nil {
		return err
	}
	fmt.Println()
	fmt.Println(rep.MarshalReport())
	fmt.Println()
	if rep.Saved {
		fmt.Println("Saved as this TV's profile (device_profiles[\"" + rep.Key + "\"] in the config); casts to it use it from now on.")
	}
	fmt.Println("Caveat: a 4-second test clip proving a codec decodes does not prove a two-hour")
	fmt.Println("4K file streams, and passthrough audio can differ between a test tone and a")
	fmt.Println("real track. Verify with one real file.")
	return nil
}

// The TUI finds the live Cast's optional capabilities by type assertion, so a
// method signature drifting would silently hide a picker; pin them here.
var (
	_ tui.SubtitleController     = (*core.Cast)(nil)
	_ tui.AudioController        = (*core.Cast)(nil)
	_ tui.SubtitleSyncController = (*core.Cast)(nil)
)

// runCast casts seq's current item and, when it ends (or the user presses "n"
// or "p"), steps through seq until it is exhausted or the user quits. autoNext
// gates only the automatic on-end advance; an explicit "n" always advances if
// there is a next item, and "p" is offered only when there is a previous one.
//
// The TUI comes up first: tui.Start owns the terminal immediately and shows a
// connecting screen while app.Start runs in its goroutine, so there is no
// window where the terminal is cooked (keys echoing) during discovery/probe/
// SetURI. Core's events are routed into that screen for the duration.
func runCast(app *core.App, seq sequence, autoNext bool) error {
	for {
		req := seq.Current()
		_, hasPrev := seq.Peek(-1)
		outcome, ctrl, runErr := tui.Start(filepath.Base(req.File),
			func(ctx context.Context, emit func(string)) (tui.Controller, tui.Options, error) {
				// Route cast-phase events into the TUI (which owns the terminal);
				// "! " marks Warn events so the connecting screen styles them apart.
				app.SetEventSink(func(e core.Event) {
					if e.Level == core.Warn {
						emit("! " + e.Message)
						return
					}
					emit(e.Message)
				})
				cast, _, err := app.Start(ctx, req)
				if err != nil {
					return nil, tui.Options{}, err
				}
				return cast, tui.Options{
					Title:     cast.Title(),
					Device:    cast.Device(),
					SubInfo:   cast.SubInfo(),
					AudioInfo: cast.AudioInfo(),
					HasVolume: cast.HasVolume(),
					HasPrev:   hasPrev,
				}, nil
			})
		app.SetEventSink(report) // back to stdout for anything outside the TUI
		if cast, ok := ctrl.(*core.Cast); ok {
			cast.Close(context.Background())
		}
		if runErr != nil {
			return runErr
		}

		dir := stepFor(outcome, autoNext)
		if dir == 0 || !seq.Move(dir) {
			return nil // quit, or the sequence is exhausted
		}
		label := "Up next:"
		if dir < 0 {
			label = "Going back to:"
		}
		fmt.Println(label, filepath.Base(seq.Current().File))
	}
}

// stepFor maps how the TUI ended to a step through the sequence: +1 next, -1
// previous, 0 stop.
func stepFor(outcome tui.Outcome, autoNext bool) int {
	switch {
	case outcome == tui.OutcomeNext, outcome == tui.OutcomeEnded && autoNext:
		return 1
	case outcome == tui.OutcomePrev:
		return -1
	}
	return 0
}

// runPlaylist casts the entries of a playlist file in order. Missing or
// non-video entries are skipped with a warning rather than aborting the list.
// On-end advance is always enabled here (the playlist defines the sequence);
// --no-next only applies to directory episode detection.
func runPlaylist(app *core.App, base core.CastRequest, path string) error {
	entries, err := playlist.Load(path)
	if err != nil {
		return err
	}
	files := existingFiles(entries)
	if len(files) == 0 {
		return fmt.Errorf("playlist %q has no playable files", path)
	}
	return runCast(app, newPlaylistSeq(base, files), true)
}

// resumeFile returns the most recently played video, or the next episode after
// it when it has since been deleted (see availableOrNext).
func resumeFile(rs *resume.Store) (string, error) {
	recent := rs.Recent()
	if len(recent) == 0 {
		return "", fmt.Errorf("no recently played video to resume")
	}
	return availableOrNext(recent[0])
}

// resumeMatchFile returns the best fuzzy match for pattern among the played
// videos, newest-first on ties (see resume.Rank), or the next episode after it
// when it has since been deleted (see availableOrNext). Errors when nothing
// matches closely enough.
func resumeMatchFile(rs *resume.Store, pattern string) (string, error) {
	matches := resume.Rank(pattern, rs.Recent())
	if len(matches) == 0 {
		return "", fmt.Errorf("no played video matches %q", pattern)
	}
	return availableOrNext(matches[0])
}

// availableOrNext returns p when it still exists, else the next available
// episode after it in the same directory (see nextep.Find), so deleting watched
// episodes doesn't dead-end a resume. Older resume entries are deliberately not
// considered, since they'd replay something already watched. Errors when
// neither p nor a later episode exists.
func availableOrNext(p string) (string, error) {
	if fi, err := os.Stat(p); err == nil && !fi.IsDir() {
		return p, nil
	}
	if next, ok, _ := nextep.Find(p); ok {
		return next, nil
	}
	return "", fmt.Errorf("%s no longer exists and no later episode is available", filepath.Base(p))
}

// existingFiles drops entries that don't exist or aren't regular files, warning
// about each so a typo in the playlist doesn't silently disappear.
func existingFiles(entries []string) []string {
	out := entries[:0]
	for _, e := range entries {
		fi, err := os.Stat(e)
		if err != nil || fi.IsDir() {
			fmt.Fprintln(os.Stderr, "movcaster: skipping playlist entry:", e)
			continue
		}
		out = append(out, e)
	}
	return out
}
