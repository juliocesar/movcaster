package core

import (
	"context"
	"fmt"
	"net"
	"net/url"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/juliocesar/movcaster/internal/config"
	"github.com/juliocesar/movcaster/internal/engine"
)

// App is the orchestration entry point. It holds cross-cast dependencies and is
// cheap to construct; no I/O happens until a method is called.
type App struct {
	finder    DeviceFinder
	newServer func(deviceHost string) (MediaServer, error)
	store     Store
	resume    resumeStore
	onEvent   func(Event)
	clock     func() time.Time
	// enginesAhead lists the engines preferred over a named one (engine.Ahead);
	// a field so tests need no global registry.
	enginesAhead func(name string) []string
}

// Options configures an App. All fields are optional; zero values wire the
// production implementations. Tests override finder/newServer/store with fakes,
// and onEvent to capture progress.
type Options struct {
	Finder    DeviceFinder
	NewServer func(deviceHost string) (MediaServer, error)
	Store     Store
	// Resume persists playback positions. The CLI supplies *resume.Store; when
	// left nil, the resume feature is disabled (e.g. in tests).
	Resume  resumeStore
	OnEvent func(Event)
	// Now is the clock learned refusals are dated and expired by. Defaults to
	// time.Now; tests pin it.
	Now func() time.Time
}

// EventLevel distinguishes user-facing progress from warnings.
type EventLevel int

const (
	// Info is normal progress (printed to stdout by the CLI).
	Info EventLevel = iota
	// Warn is a non-fatal warning (printed to stderr by the CLI).
	Warn
)

// Event is a structured progress/log message. Core emits these instead of
// printing; the front-end renders them. Message carries no "movcaster:" prefix.
type Event struct {
	Level   EventLevel
	Message string
}

// New builds an App, defaulting any unset dependency to its production impl.
func New(opts Options) *App {
	a := &App{
		finder:    opts.Finder,
		newServer: opts.NewServer,
		store:     opts.Store,
		resume:    opts.Resume,
		onEvent:   opts.OnEvent,
		clock:     opts.Now,

		enginesAhead: engine.Ahead,
	}
	if a.clock == nil {
		a.clock = time.Now
	}
	if a.finder == nil {
		a.finder = realFinder{}
	}
	if a.newServer == nil {
		a.newServer = func(host string) (MediaServer, error) { return realServer(host) }
	}
	if a.store == nil {
		a.store = configStore{}
	}
	return a
}

func (a *App) now() time.Time { return a.clock() }

// SetEventSink swaps the destination for progress Events. The CLI uses this to
// route cast-phase events into the TUI (which owns the terminal) instead of
// stdout, restoring its stdout reporter after the TUI returns. Single-goroutine
// use per cast (Start emits only from the goroutine that called it), so no lock;
// not safe for concurrent casts.
func (a *App) SetEventSink(fn func(Event)) { a.onEvent = fn }

func (a *App) emit(level EventLevel, format string, args ...any) {
	if a.onEvent == nil {
		return
	}
	a.onEvent(Event{Level: level, Message: fmt.Sprintf(format, args...)})
}

// Doctor verifies the external dependencies (ffmpeg + ffprobe) are not only on
// PATH but actually runnable. A present-but-broken binary (e.g. a missing shared
// library after a Homebrew upgrade aborts the process before it runs) would pass
// a bare LookPath, then crash at probe/transcode time and silently degrade the
// cast (no subtitle auto-detection, no codec check). Launching `-version` turns
// that into a clear, actionable failure up front.
func (a *App) Doctor(ctx context.Context) error {
	for _, bin := range []string{"ffmpeg", "ffprobe"} {
		path, err := exec.LookPath(bin)
		if err != nil {
			return fmt.Errorf("%s not found on PATH; install ffmpeg (e.g. `brew install ffmpeg`)", bin)
		}
		vctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		out, err := exec.CommandContext(vctx, path, "-version").CombinedOutput()
		cancel()
		if err != nil {
			msg := fmt.Sprintf("%s is installed (%s) but failed to run: %v", bin, path, err)
			if hint := brokenBinaryHint(string(out)); hint != "" {
				msg += "\n  " + hint
			}
			return fmt.Errorf("%s", msg)
		}
	}
	return nil
}

// brokenBinaryHint inspects a failed dependency launch and, when it recognizes
// the cause, returns an actionable suggestion (empty otherwise). The frequent
// macOS case is a Homebrew shared library left dangling by an upgrade: the
// dynamic loader aborts the process before it runs, which a relink repairs.
func brokenBinaryHint(output string) string {
	if !strings.Contains(output, "Library not loaded") && !strings.Contains(output, "dyld") {
		return ""
	}
	if f := brewFormulaFromError(output); f != "" {
		return fmt.Sprintf("a shared library is missing (often after `brew upgrade`); try: brew unlink %s && brew link %s   (or `brew reinstall ffmpeg`)", f, f)
	}
	return "a shared library is missing (often after `brew upgrade`); try: brew reinstall ffmpeg"
}

// brewFormulaFromError pulls the Homebrew formula name out of a missing-library
// path such as /opt/homebrew/opt/sdl2/lib/libSDL2-2.0.0.dylib -> "sdl2". Works
// for both Apple-Silicon (/opt/homebrew/opt) and Intel (/usr/local/opt) prefixes
// by taking the segment after the last "/opt/" in the loader's message.
func brewFormulaFromError(output string) string {
	const marker = "/opt/"
	i := strings.LastIndex(output, marker)
	if i < 0 {
		return ""
	}
	rest := output[i+len(marker):]
	if j := strings.IndexAny(rest, "/ \t\n\r'\""); j >= 0 {
		rest = rest[:j]
	}
	if rest == "homebrew" { // matched ".../opt/homebrew/..." with no formula after
		return ""
	}
	return rest
}

// ListDevices discovers renderers on the LAN across every registered engine
// (or just one, when only is non-empty).
func (a *App) ListDevices(ctx context.Context, only string) ([]ListedDevice, error) {
	devices, err := a.finder.Discover(ctx, only)
	if err != nil {
		return nil, err
	}
	kept, also := engine.PreferredPerHost(devices)
	out := make([]ListedDevice, len(kept))
	for i, d := range kept {
		out[i] = ListedDevice{Device: d, Also: also[d.Host()]}
	}
	return out, nil
}

// ListedDevice is one TV in a listing: the device under its preferred engine,
// plus the other engines that also answered for the same host.
type ListedDevice struct {
	engine.Device
	Also []string
}

// ResolveDevice resolves an explicit target to a device (used by --info -t and
// --probe-device, which need a real device's profile without starting a cast).
func (a *App) ResolveDevice(ctx context.Context, target, only string) (engine.Device, error) {
	return a.selectDevice(ctx, target, only)
}

// Discovery timeouts. The first pass is short (TVs that are awake answer the
// initial SSDP burst fast); if nothing turns up we search harder for a while,
// since renderers routinely miss the first M-SEARCH.
const (
	quickDiscover = 5 * time.Second
	deepDiscover  = 10 * time.Second
	// upgradeProbe bounds the direct check for a better engine: a LAN handshake.
	upgradeProbe = 2 * time.Second
)

// selectDevice resolves the target to a device. Empty target picks the saved or
// sole device, and when none answer the quick pass it falls back to a longer
// search (with user feedback) before giving up. A target matches by host IP
// (robust to a TV's dynamic control port), falling back to the engines' own
// Resolve paths (unicast probe, direct connection, description URL). Unless the
// user named an engine, the result is upgraded to the best one the TV speaks.
func (a *App) selectDevice(ctx context.Context, target, only string) (engine.Device, error) {
	d, err := a.findDevice(ctx, target, only)
	if err != nil || engineChosen(target, only) || strings.Contains(target, "://") {
		return d, err
	}
	if target == "" && chosenBefore(a.store.Load(), d) {
		return d, nil
	}
	return a.preferEngine(ctx, d), nil
}

// engineChosen reports whether the user named the engine to cast through.
func engineChosen(target, only string) bool {
	prefix, _ := engine.SplitTarget(target)
	return only != "" || prefix != ""
}

// chosenBefore reports whether d is the saved device on an engine the user
// named in an earlier cast.
func chosenBefore(cfg config.Config, d engine.Device) bool {
	return cfg.LastDeviceEngineChosen &&
		d.Host() == cfg.LastDeviceHost && d.Engine() == cfg.LastDeviceEngine
}

// preferEngine asks the TV directly whether it speaks an engine ranked ahead of
// the one it was found on. Discovery can miss one: a dropped mDNS answer leaves
// a Google TV looking like its generic DLNA renderer, which plays far less.
func (a *App) preferEngine(ctx context.Context, d engine.Device) engine.Device {
	for _, name := range a.enginesAhead(d.Engine()) {
		rctx, cancel := context.WithTimeout(ctx, upgradeProbe)
		better, err := a.finder.Resolve(rctx, d.Host(), name)
		cancel()
		if err == nil {
			return better
		}
	}
	return d
}

// findDevice is selectDevice before the engine upgrade.
func (a *App) findDevice(ctx context.Context, target, only string) (engine.Device, error) {
	if target != "" {
		return a.selectTarget(ctx, target, only)
	}

	// Quick pass: prefer the saved or sole device if anything answers promptly.
	qctx, cancel := context.WithTimeout(ctx, quickDiscover)
	devices, derr := a.finder.Discover(qctx, only)
	cancel()
	if derr == nil {
		d, n := a.pickDevice(devices)
		if d != nil {
			return d, nil
		}
		if n > 1 {
			return nil, fmt.Errorf("%d TVs found; pick one with -t (run -l to list)", n)
		}
	}

	// Nothing yet: search harder before giving up, telling the user why we wait.
	a.emit(Info, "Looking for a TV...")
	return a.waitForDevice(ctx, deepDiscover, only)
}

// pickDevice returns the device to use from a discovery result, and how many
// distinct TVs it holds. A TV answering on several engines counts once, under
// its preferred engine (engine.PreferredPerHost). The saved device wins: on the
// engine the user chose for it (so a TV deliberately cast to through a secondary
// engine, e.g. -t dlna:host, keeps it), else under its preferred engine.
// Otherwise the sole TV, or nil when the choice is ambiguous or empty.
func (a *App) pickDevice(devices []engine.Device) (engine.Device, int) {
	cfg := a.store.Load()
	kept, _ := engine.PreferredPerHost(devices)
	if saved := cfg.LastDeviceHost; saved != "" {
		for _, d := range devices {
			if chosenBefore(cfg, d) {
				return d, len(kept)
			}
		}
		for _, d := range kept {
			if d.Host() == saved {
				return d, len(kept)
			}
		}
	}
	if len(kept) == 1 {
		return kept[0], 1
	}
	return nil, len(kept)
}

// waitForDevice repeatedly discovers until a usable renderer appears or budget
// elapses. Each pass blocks on its own search; we retry until the deadline.
func (a *App) waitForDevice(ctx context.Context, budget time.Duration, only string) (engine.Device, error) {
	dctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	cfg := a.store.Load()
	for {
		devices, err := a.finder.Discover(dctx, only)
		if err == nil {
			d, n := a.pickDevice(devices)
			if d != nil {
				return d, nil
			}
			if n > 1 {
				return nil, fmt.Errorf("%d TVs found; pick one with -t (run -l to list)", n)
			}
		}
		// A saved TV that's slow to answer broadcasts (common right after wake)
		// often still answers a direct probe, which also survives dropped multicast.
		if cfg.LastDeviceHost != "" {
			resolveOnly := only
			if resolveOnly == "" {
				resolveOnly = cfg.LastDeviceEngine
			}
			if d, err := a.finder.Resolve(dctx, cfg.LastDeviceHost, resolveOnly); err == nil {
				return d, nil
			}
		}
		if !sleepCtx(dctx, 500*time.Millisecond) {
			return nil, fmt.Errorf("no renderers found after %s; pass -t with a device IP/URL", budget)
		}
	}
}

// selectTarget resolves an explicit target: match a discovered device by host
// IP first (cheap and port-agnostic), else hand the target to the engines' own
// Resolve paths.
func (a *App) selectTarget(ctx context.Context, target, only string) (engine.Device, error) {
	prefix, bare := engine.SplitTarget(target)
	if prefix != "" {
		only = prefix
	}
	wantHost := hostOf(bare)

	qctx, cancel := context.WithTimeout(ctx, quickDiscover)
	devices, _ := a.finder.Discover(qctx, only)
	cancel()
	kept, _ := engine.PreferredPerHost(devices)
	for _, d := range kept {
		if wantHost != "" && d.Host() == wantHost {
			return d, nil
		}
	}

	rctx, rcancel := context.WithTimeout(ctx, deepDiscover)
	defer rcancel()
	d, err := a.finder.Resolve(rctx, target, only)
	if err != nil {
		return nil, fmt.Errorf("target %q not found among %d discovered renderer(s): %w", target, len(devices), err)
	}
	return d, nil
}

func ensureScheme(s string) string {
	if !strings.Contains(s, "://") {
		return "http://" + s
	}
	return s
}

// hostOf extracts the bare host/IP from an IP, IP:port, or URL.
func hostOf(s string) string {
	u, err := url.Parse(ensureScheme(s))
	if err == nil && u.Hostname() != "" {
		return u.Hostname()
	}
	if h, _, err := net.SplitHostPort(s); err == nil {
		return h
	}
	return s
}

func mimeForExt(path string) string {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".mp4", ".m4v":
		return "video/mp4"
	case ".mkv":
		return "video/x-matroska"
	case ".avi":
		return "video/x-msvideo"
	case ".mov":
		return "video/quicktime"
	case ".webm":
		return "video/webm"
	case ".ts":
		return "video/mp2t"
	case ".wmv":
		return "video/x-ms-wmv"
	default:
		return "video/mp4"
	}
}

// resumeOffset decides where to resume a file: the saved position, unless it is
// negligible (<5s) or within 30s of the known end (treat as finished -> start over).
func resumeOffset(saved, knownDur time.Duration) time.Duration {
	if saved <= 5*time.Second {
		return 0
	}
	if knownDur > 0 && saved >= knownDur-30*time.Second {
		return 0
	}
	return saved
}

// clock renders a duration as M:SS or H:MM:SS for user-facing messages.
func clock(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	t := int(d / time.Second)
	h, m, s := t/3600, (t%3600)/60, t%60
	if h > 0 {
		return fmt.Sprintf("%d:%02d:%02d", h, m, s)
	}
	return fmt.Sprintf("%d:%02d", m, s)
}

// sleepCtx sleeps d, returning false if ctx is cancelled first.
func sleepCtx(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}
