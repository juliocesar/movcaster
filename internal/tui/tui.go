// Package tui is a thin bubbletea view over a Controller (a core.Cast). All
// control actions route through the Controller; the model only renders state and
// translates keystrokes into Controller calls. State is the engine-neutral
// PlayerState: the TUI never string-matches a protocol vocabulary.
package tui

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/progress"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/juliocesar/movcaster/internal/engine"
)

const seekStep = 10 * time.Second

// endGuard is how close to the duration the last observed position must be for a
// STOPPED state to count as a natural end-of-media (rather than an early or
// mid-transition stop). The poll runs every second and the TV reports the stop a
// tick or two late, so we allow a small margin.
const endGuard = 12 * time.Second

// Outcome reports why the TUI loop ended, so the caller can decide whether to
// advance to the next episode.
type Outcome int

const (
	OutcomeQuit  Outcome = iota // user quit (q/ctrl+c)
	OutcomeEnded                // media played to its end
	OutcomeNext                 // user asked for the next episode (n)
	OutcomePrev                 // user asked for the previous episode (p)
)

// Controller is the playback behavior the TUI drives. *core.Cast implements it
// for both direct-play (native seek) and transcode (seek-restart).
type Controller interface {
	Play(context.Context) error
	Pause(context.Context) error
	Stop(context.Context) error
	Seek(context.Context, time.Duration) error
	Position(context.Context) (pos, dur time.Duration, err error)
	PlayerState(context.Context) (engine.PlayerState, error)
	HasVolume() bool
	Volume(context.Context) (int, error)
	SetVolume(context.Context, int) error
	Mute(context.Context, bool) error
}

// SubtitleController is the optional capability of live subtitle switching,
// implemented by *core.Cast. The picker simply never opens for controllers that
// lack it. It is kept separate from Controller so simpler controllers (tests)
// need not implement it.
type SubtitleController interface {
	SubtitleChoices() []string
	ActiveSubtitle() int
	SetSubtitle(ctx context.Context, idx int) error
	SubInfo() string
}

// AudioController is the optional capability of live audio track switching,
// implemented by *core.Cast. Like SubtitleController it stays off Controller; the
// audio picker opens only for controllers that implement it, with 2+ tracks.
type AudioController interface {
	AudioChoices() []string
	ActiveAudio() int
	SetAudio(ctx context.Context, idx int) error
	AudioInfo() string
}

// NoticeController is the optional capability of telling the viewer something
// about the delivery, implemented by *core.Cast: a decode failure and the retry
// it triggered (warn), or a learned device limit changing what is sent. The
// notice is polled with the position; "" shows nothing.
type NoticeController interface {
	Notice() (text string, warn bool)
}

// SubtitleSyncController is the optional capability of shifting soft subtitles
// earlier or later, implemented by *core.Cast. With the subtitle picker open,
// left/right move the delay; it applies only while CanShiftSubtitles (soft subs).
type SubtitleSyncController interface {
	CanShiftSubtitles() bool
	SubtitleDelay() time.Duration
	SetSubtitleDelay(ctx context.Context, d time.Duration) error
}

// subDelayStep is how far one left/right press in the subtitle picker moves the
// cues.
const subDelayStep = 250 * time.Millisecond

// pickerKind is what the shared track picker is choosing.
type pickerKind int

const (
	pickSubs pickerKind = iota
	pickAudio
)

const seekDebounce = time.Second

type tickMsg time.Time
type posMsg struct {
	pos, dur   time.Duration
	state      engine.PlayerState
	notice     string
	noticeWarn bool
}
type volMsg int
type errMsg struct{ err error }

// Connecting-phase messages (see Start). statusMsg appends a progress line to
// the connecting screen; readyMsg delivers the live controller and flips to the
// normal view; startErrMsg aborts the TUI with the startup error. spinMsg
// drives the connecting spinner (a faster tick than the 1s polling tick; its
// loop dies once connecting is over).
type statusMsg string
type readyMsg struct {
	ctrl Controller
	opts Options
}
type startErrMsg struct{ err error }
type spinMsg time.Time

// seekFireMsg fires seekDebounce after a seek keypress; gen lets a newer press
// supersede an older pending one.
type seekFireMsg struct{ gen int }
type seekDoneMsg struct{ err error }

// delayFireMsg fires seekDebounce after a subtitle sync keypress; gen lets a
// newer press supersede an older pending one, so a burst costs one restart.
type delayFireMsg struct{ gen int }

// switchDoneMsg reports the result of a live subtitle or audio switch (or a
// subtitle sync change, which restarts the same way).
type switchDoneMsg struct{ err error }

type model struct {
	ctrl      Controller
	title     string
	device    string
	subInfo   string
	audioInfo string // live audio track label; "" for single-track files

	notice     string // the controller's notice (NoticeController), "" for none
	noticeWarn bool

	pos, dur   time.Duration
	state      engine.PlayerState
	volume     int
	hasVol     bool
	muted      bool
	volFetched bool // volume read succeeded once (deferred until the TV is ready)

	prog     progress.Model
	width    int
	lastErr  error
	quitting bool
	outcome  Outcome

	// End-of-media detection. everPlayed gates against the STOPPED state the TV
	// reports before playback begins; maxProgress is the furthest position seen
	// (the TV may reset its reported position to 0 on a natural stop).
	everPlayed  bool
	maxProgress time.Duration

	// Debounced seeking: arrow presses move pendingSeek and (re)arm a timer; the
	// actual seek is issued only after seekDebounce of no further presses. While
	// seeking, position polls don't overwrite the displayed (target) position.
	seeking     bool
	pendingSeek time.Duration
	seekGen     int
	scrub       scrub // hold-to-accelerate state for the seek keys (see scrub.go)

	hasPrev bool // the caller has a previous item, so p is live

	// Live track picker (subtitles or audio, per menuKind). menuOpen shows the
	// overlay; switching gates polling during the restart (like seeking) so
	// transient transport states aren't sampled mid-switch.
	menuOpen    bool
	menuKind    pickerKind
	menuChoices []string
	menuCursor  int
	menuScroll  int // index of the first visible picker row (releases with 40+ tracks overflow)
	switching   bool
	switchKind  pickerKind // what the in-flight switch changes, for the status line
	syncing     bool       // the in-flight restart applies a subtitle sync delay

	// Subtitle sync (SubtitleSyncController): subDelay is the shown delay, moved
	// at once by each press; delayGen debounces the restart that applies it, and
	// delayPending marks presses not yet sent (a finishing restart must not
	// overwrite them).
	subDelay     time.Duration
	delayGen     int
	delayPending bool

	// Connecting phase (Start): ctrl is nil until readyMsg adopts it, so every
	// command that touches the controller is gated on !connecting. statusLines
	// are the emit(...) progress lines; startErr is a failed startup, surfaced
	// to the caller after the loop ends.
	connecting  bool
	statusLines []string
	startErr    error
	spinFrame   int

	height int // terminal rows, for sizing the scrolling picker
}

// Options configure the view.
type Options struct {
	Title     string
	Device    string
	SubInfo   string // e.g. "soft: file.srt" or "burn-in" (shown in header)
	AudioInfo string // live audio track label, "" for single-track files (shown in header)
	HasVolume bool
	HasPrev   bool // a previous episode/playlist entry exists (enables p)
}

// Run launches the TUI loop. It blocks until the media ends or the user quits,
// then returns why it ended so the caller can decide whether to advance.
func Run(ctrl Controller, opts Options) (Outcome, error) {
	m := model{
		ctrl:      ctrl,
		title:     opts.Title,
		device:    opts.Device,
		subInfo:   opts.SubInfo,
		audioInfo: opts.AudioInfo,
		hasVol:    opts.HasVolume,
		hasPrev:   opts.HasPrev,
		width:     60,
		height:    24,
		prog:      progress.New(progress.WithDefaultGradient(), progress.WithWidth(50)),
	}
	p := tea.NewProgram(m)
	final, err := p.Run()
	if fm, ok := final.(model); ok {
		return fm.outcome, err
	}
	return OutcomeQuit, err
}

// startResult carries what startFn produced out of its goroutine, so a
// controller that finishes starting after the user has already quit is still
// delivered to the caller for teardown instead of leaking.
type startResult struct {
	ctrl Controller
	opts Options
	err  error
}

// Start launches the TUI immediately, showing a connecting screen (title +
// progress lines) while startFn brings the cast up in a goroutine. startFn
// reports progress via emit — each string becomes a line on the screen; a
// "! "-prefixed line renders as a warning — and returns the live Controller
// plus view Options once playback has begun, at which point the view flips to
// the normal progress UI. Its ctx is cancelled if the user quits while still
// connecting. The adopted Controller is returned so the caller can close it;
// a non-nil Controller must be closed even when the outcome is a quit or an
// error from the run itself.
func Start(title string, startFn func(ctx context.Context, emit func(string)) (Controller, Options, error)) (Outcome, Controller, error) {
	m := model{
		connecting: true,
		title:      title,
		width:      60,
		height:     24, // replaced by the first WindowSizeMsg; a sane picker size until then
		prog:       progress.New(progress.WithDefaultGradient(), progress.WithWidth(50)),
	}
	p := tea.NewProgram(m)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	resCh := make(chan startResult, 1)
	go func() {
		ctrl, opts, err := startFn(ctx, func(s string) { p.Send(statusMsg(s)) })
		resCh <- startResult{ctrl: ctrl, opts: opts, err: err}
		if err != nil {
			p.Send(startErrMsg{err})
			return
		}
		p.Send(readyMsg{ctrl: ctrl, opts: opts})
	}()

	final, err := p.Run()
	fm, _ := final.(model)
	if fm.ctrl != nil {
		return fm.outcome, fm.ctrl, err
	}
	// The model never adopted a controller: startFn failed, or the user quit
	// while connecting. Cancel the start and reap its result — if it produced a
	// controller anyway (it won the race with the quit), hand it back so the
	// caller closes it rather than leaking the server/ffmpeg/tmp dir.
	cancel()
	res := <-resCh
	if err == nil {
		// A quit-while-connecting cancels startFn, so an error from an
		// abandoned start (res.err) is self-inflicted noise; only a startup
		// failure the model saw (startErr) is the user's problem.
		err = fm.startErr
	}
	return fm.outcome, res.ctrl, err
}

func (m model) Init() tea.Cmd {
	// While connecting there is no controller to poll; the spinner tick is the
	// only driver. Volume is fetched lazily once the TV is actually playing (see
	// posMsg): a RenderingControl read issued while the TV is still buffering/
	// transitioning comes back 606 "Action not authorized", which would flash a
	// spurious error.
	if m.connecting {
		return spinCmd()
	}
	return tea.Batch(tickCmd(), m.pollCmd())
}

func tickCmd() tea.Cmd {
	return tea.Tick(time.Second, func(t time.Time) tea.Msg { return tickMsg(t) })
}

func spinCmd() tea.Cmd {
	return tea.Tick(200*time.Millisecond, func(t time.Time) tea.Msg { return spinMsg(t) })
}

func withCtx(d time.Duration) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), d)
}

func (m model) pollCmd() tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := withCtx(2 * time.Second)
		defer cancel()
		pos, dur, err := m.ctrl.Position(ctx)
		if err != nil {
			return errMsg{err}
		}
		state, _ := m.ctrl.PlayerState(ctx)
		msg := posMsg{pos: pos, dur: dur, state: state}
		if nc, ok := m.ctrl.(NoticeController); ok {
			msg.notice, msg.noticeWarn = nc.Notice()
		}
		return msg
	}
}

func (m model) fetchVolCmd() tea.Cmd {
	if !m.hasVol {
		return nil
	}
	return func() tea.Msg {
		ctx, cancel := withCtx(2 * time.Second)
		defer cancel()
		v, err := m.ctrl.Volume(ctx)
		if err != nil {
			// Swallow: a mid-transition read is expected to fail with 606; posMsg
			// retries on the next poll until it succeeds, so don't alarm the user.
			return nil
		}
		return volMsg(v)
	}
}

func actionCmd(fn func(context.Context) error) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := withCtx(4 * time.Second)
		defer cancel()
		if err := fn(ctx); err != nil {
			return errMsg{err}
		}
		return nil
	}
}

func (m model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		if msg.Height > 0 {
			m.height = msg.Height
		}
		w := msg.Width - 10
		if w > 0 {
			m.prog.Width = w
		}
		// A resize can leave the cursor outside the (now differently sized) window.
		if m.menuOpen {
			m.menuScroll = scrollFor(m.menuCursor, m.menuScroll, m.menuVisibleRows(), len(m.menuChoices))
		}
		return m, nil

	case tickMsg:
		// Don't poll mid-seek or mid-switch: concurrent SOAP to the TV's control
		// endpoint while a restart is in flight is what makes the TV choke and time
		// out (a subtitle switch runs the same Stop->settle->SetURI->Play sequence).
		if m.seeking || m.switching {
			return m, tickCmd()
		}
		return m, tea.Batch(tickCmd(), m.pollCmd())

	case spinMsg:
		if !m.connecting {
			return m, nil // spinner loop ends once the live view takes over
		}
		m.spinFrame++
		return m, spinCmd()

	case statusMsg:
		m.statusLines = append(m.statusLines, string(msg))
		return m, nil

	case readyMsg:
		m.ctrl = msg.ctrl
		m.title = msg.opts.Title
		m.device = msg.opts.Device
		m.subInfo = msg.opts.SubInfo
		m.audioInfo = msg.opts.AudioInfo
		m.hasVol = msg.opts.HasVolume
		m.hasPrev = msg.opts.HasPrev
		m.connecting = false
		if m.quitting {
			// The user quit as the cast came up; adopt the controller only so
			// Start returns it for teardown — don't begin polling.
			return m, tea.Quit
		}
		// Begin the normal live loop. Volume stays deferred (see posMsg).
		return m, tea.Batch(tickCmd(), m.pollCmd())

	case startErrMsg:
		m.startErr = msg.err
		m.quitting = true
		return m, tea.Quit

	case posMsg:
		m.dur, m.state = msg.dur, msg.state
		m.notice, m.noticeWarn = msg.notice, msg.noticeWarn
		if !m.seeking { // don't fight the user's pending target
			m.pos = msg.pos
		}
		if msg.state == engine.StatePlaying {
			m.everPlayed = true
		}
		if msg.pos > m.maxProgress {
			m.maxProgress = msg.pos
		}
		// Explicit end: an engine that can tell (Cast's idleReason FINISHED)
		// reports StateFinished, which needs no inference at all.
		if msg.state == engine.StateFinished && !m.seeking {
			m.outcome = OutcomeEnded
			m.quitting = true
			return m, tea.Quit
		}
		// Inferred end (DLNA has no finished signal): the TV stops after we've
		// seen it play, with the furthest observed position within endGuard of
		// the duration. The seeking gate on tickMsg means a mid-seek-restart
		// STOPPED is never sampled here.
		if m.everPlayed && !m.seeking && isStopped(msg.state) &&
			m.dur > 0 && m.maxProgress >= m.dur-endGuard {
			m.outcome = OutcomeEnded
			m.quitting = true
			return m, tea.Quit
		}
		// Fetch volume once the TV has settled out of the (buffering) transitioning
		// state; retried each poll until it succeeds. RenderingControl reads issued
		// while transitioning fail with 606, so we defer rather than fetch at Init.
		if m.hasVol && !m.volFetched && msg.state != engine.StateUnknown && msg.state != engine.StateBuffering {
			return m, m.fetchVolCmd()
		}
		return m, nil

	case seekFireMsg:
		if msg.gen != m.seekGen { // a newer keypress superseded this one
			return m, nil
		}
		target := m.pendingSeek
		return m, func() tea.Msg {
			// Generous overall budget: a transcode seek-restart does several SOAP
			// calls with retries. Per-call timeouts live in the controller.
			ctx, cancel := withCtx(60 * time.Second)
			defer cancel()
			return seekDoneMsg{err: m.ctrl.Seek(ctx, target)}
		}

	case seekDoneMsg:
		m.seeking = false
		if msg.err != nil {
			m.lastErr = msg.err
		}
		return m, nil

	case delayFireMsg:
		if msg.gen != m.delayGen { // a newer keypress superseded this one
			return m, nil
		}
		sc, ok := m.ctrl.(SubtitleSyncController)
		if !ok {
			return m, nil
		}
		d := m.subDelay
		m.switching, m.syncing, m.delayPending = true, true, false
		return m, func() tea.Msg {
			ctx, cancel := withCtx(60 * time.Second)
			defer cancel()
			return switchDoneMsg{err: sc.SetSubtitleDelay(ctx, d)}
		}

	case switchDoneMsg:
		m.switching, m.syncing = false, false
		// The live delay is the truth: it reverts a failed change and picks up the
		// reset a track switch makes. Presses made meanwhile still win.
		if sc, ok := m.ctrl.(SubtitleSyncController); ok && !m.delayPending {
			m.subDelay = sc.SubtitleDelay()
		}
		if msg.err != nil {
			m.lastErr = msg.err
			return m, nil
		}
		// Header labels reflect the new delivery (either switch can change both:
		// a subtitle switch may flip direct play to a burn-in, and so on).
		if sc, ok := m.ctrl.(SubtitleController); ok {
			m.subInfo = sc.SubInfo()
		}
		if ac, ok := m.ctrl.(AudioController); ok {
			m.audioInfo = ac.AudioInfo()
		}
		return m, nil

	case volMsg:
		m.volume = int(msg)
		m.volFetched = true
		return m, nil

	case errMsg:
		m.lastErr = msg.err
		return m, nil

	case tea.KeyMsg:
		return m.handleKey(msg)
	}
	return m, nil
}

// armSeek records a new target and (re)starts the debounce timer.
func (m *model) armSeek(target time.Duration) tea.Cmd {
	m.pos = target
	m.pendingSeek = target
	m.seeking = true
	m.seekGen++
	gen := m.seekGen
	return tea.Tick(seekDebounce, func(time.Time) tea.Msg { return seekFireMsg{gen} })
}

func (m model) handleKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	// While connecting there is no controller yet: only quitting works (Start's
	// caller cancels the in-flight startup); every other key is swallowed.
	if m.connecting {
		switch msg.String() {
		case "q", "ctrl+c":
			m.quitting = true
			m.outcome = OutcomeQuit
			return m, tea.Quit
		}
		return m, nil
	}

	// While a picker is open it owns the keyboard.
	if m.menuOpen {
		return m.handleMenuKey(msg)
	}

	switch msg.String() {
	case "q", "ctrl+c":
		m.quitting = true
		m.outcome = OutcomeQuit
		stop := actionCmd(m.ctrl.Stop)
		return m, tea.Sequence(stop, tea.Quit)

	case "s":
		// Open the subtitle picker if this controller supports switching.
		if sc, ok := m.ctrl.(SubtitleController); ok {
			if choices := sc.SubtitleChoices(); len(choices) > 0 {
				m.openMenu(pickSubs, choices, sc.ActiveSubtitle())
			}
		}
		return m, nil

	case "a":
		// Open the audio picker when there is more than one track to choose from.
		if ac, ok := m.ctrl.(AudioController); ok {
			if choices := ac.AudioChoices(); len(choices) > 1 {
				m.openMenu(pickAudio, choices, ac.ActiveAudio())
			}
		}
		return m, nil

	case "n":
		m.quitting = true
		m.outcome = OutcomeNext
		stop := actionCmd(m.ctrl.Stop)
		return m, tea.Sequence(stop, tea.Quit)

	case "p":
		if !m.hasPrev {
			return m, nil // nothing before this one: don't stop playback for nothing
		}
		m.quitting = true
		m.outcome = OutcomePrev
		stop := actionCmd(m.ctrl.Stop)
		return m, tea.Sequence(stop, tea.Quit)

	case " ":
		if m.state == engine.StatePlaying {
			return m, actionCmd(m.ctrl.Pause)
		}
		return m, actionCmd(m.ctrl.Play)

	case "right", "l":
		target := m.pos + m.scrub.step(1, time.Now())
		if m.dur > 0 && target > m.dur {
			target = m.dur
		}
		return m, m.armSeek(target)

	case "left", "h":
		target := m.pos - m.scrub.step(-1, time.Now())
		if target < 0 {
			target = 0
		}
		return m, m.armSeek(target)

	case "up", "k":
		if !m.hasVol {
			return m, nil
		}
		m.volume = clamp(m.volume+1, 0, 100)
		v := m.volume
		return m, actionCmd(func(c context.Context) error { return m.ctrl.SetVolume(c, v) })

	case "down", "j":
		if !m.hasVol {
			return m, nil
		}
		m.volume = clamp(m.volume-1, 0, 100)
		v := m.volume
		return m, actionCmd(func(c context.Context) error { return m.ctrl.SetVolume(c, v) })

	case "m":
		if !m.hasVol {
			return m, nil
		}
		m.muted = !m.muted
		on := m.muted
		return m, actionCmd(func(c context.Context) error { return m.ctrl.Mute(c, on) })
	}
	return m, nil
}

// openMenu shows the picker for kind, centred on the active choice: with a
// 40-track release it would otherwise be scrolled off-screen.
func (m *model) openMenu(kind pickerKind, choices []string, active int) {
	m.menuKind = kind
	m.menuChoices = choices
	m.menuCursor = clamp(active, 0, len(choices)-1)
	vis := m.menuVisibleRows()
	m.menuScroll = scrollFor(m.menuCursor, m.menuCursor-vis/2, vis, len(choices))
	m.menuOpen = true
	if sc, ok := m.syncCtrl(); ok {
		m.subDelay = sc.SubtitleDelay()
	}
}

// syncCtrl returns the subtitle sync capability when it applies right now: the
// subtitle picker is open and the live delivery is soft.
func (m model) syncCtrl() (SubtitleSyncController, bool) {
	if m.menuKind != pickSubs {
		return nil, false
	}
	sc, ok := m.ctrl.(SubtitleSyncController)
	if !ok || !sc.CanShiftSubtitles() {
		return nil, false
	}
	return sc, true
}

// nudgeDelay moves the shown subtitle delay by one step in dir (-1 earlier, +1
// later) and (re)arms the debounce that applies it.
func (m *model) nudgeDelay(dir int) tea.Cmd {
	if _, ok := m.syncCtrl(); !ok {
		return nil
	}
	m.subDelay += time.Duration(dir) * subDelayStep
	m.delayPending = true
	m.delayGen++
	gen := m.delayGen
	return tea.Tick(seekDebounce, func(time.Time) tea.Msg { return delayFireMsg{gen} })
}

// menuKey is the key that opened (and so also closes) the current picker.
func (m model) menuKey() string {
	if m.menuKind == pickAudio {
		return "a"
	}
	return "s"
}

// applyChoice returns the switch call for the highlighted picker row, or nil if
// the controller lacks the capability.
func (m model) applyChoice(idx int) func(context.Context) error {
	switch m.menuKind {
	case pickAudio:
		if ac, ok := m.ctrl.(AudioController); ok {
			return func(ctx context.Context) error { return ac.SetAudio(ctx, idx) }
		}
	default:
		if sc, ok := m.ctrl.(SubtitleController); ok {
			return func(ctx context.Context) error { return sc.SetSubtitle(ctx, idx) }
		}
	}
	return nil
}

// handleMenuKey handles keystrokes while a picker is open. Up/Down (k/j) move the
// cursor one row, PgUp/PgDn (ctrl+u/ctrl+d) a screenful, Home/End (g/G) jump to
// the ends, Left/Right (h/l) in the subtitle picker shift soft subtitles 0.25s
// earlier/later, Enter applies the highlighted choice (kicking off the switch), Esc or
// the picker's own key (s/a) close without changing anything, and q/ctrl+c still
// quit. The visible window follows the cursor — a release can carry 40+ subtitle
// tracks, which does not fit on screen.
func (m model) handleMenuKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	last := len(m.menuChoices) - 1
	page := m.menuVisibleRows()

	switch msg.String() {
	case "up", "k":
		m.menuCursor--

	case "down", "j":
		m.menuCursor++

	case "pgup", "ctrl+u":
		m.menuCursor -= page

	case "pgdown", "ctrl+d":
		m.menuCursor += page

	case "home", "g":
		m.menuCursor = 0

	case "end", "G":
		m.menuCursor = last

	case "left", "h":
		cmd := m.nudgeDelay(-1)
		return m, cmd

	case "right", "l":
		cmd := m.nudgeDelay(1)
		return m, cmd

	case "esc", m.menuKey():
		m.menuOpen = false
		return m, nil

	case "enter":
		m.menuOpen = false
		if m.menuKind == pickSubs {
			// Enter on the track being synced confirms its delay: re-picking it
			// would reset that. Another track starts from its own timing, so drop
			// a delay still waiting to be applied.
			if sc, ok := m.ctrl.(SubtitleController); ok && m.subDelay != 0 && m.menuCursor == sc.ActiveSubtitle() {
				return m, nil
			}
			m.delayGen++
			m.delayPending = false
		}
		apply := m.applyChoice(m.menuCursor)
		if apply == nil {
			return m, nil
		}
		m.switching = true
		m.switchKind = m.menuKind
		return m, func() tea.Msg {
			// Generous budget: the switch does several retried SOAP calls.
			ctx, cancel := withCtx(60 * time.Second)
			defer cancel()
			return switchDoneMsg{err: apply(ctx)}
		}

	case "q", "ctrl+c":
		m.quitting = true
		m.outcome = OutcomeQuit
		return m, tea.Sequence(actionCmd(m.ctrl.Stop), tea.Quit)

	default:
		return m, nil // swallow other keys while the menu is open
	}

	// A movement key landed here: clamp the cursor, then scroll to follow it.
	m.menuCursor = clamp(m.menuCursor, 0, last)
	m.menuScroll = scrollFor(m.menuCursor, m.menuScroll, page, len(m.menuChoices))
	return m, nil
}

// menuVisibleRows is how many picker rows fit on screen, leaving room for the
// header/progress/status chrome above and the hint + scroll-indicator lines below.
func (m model) menuVisibleRows() int {
	const chrome = 11
	n := m.height - chrome
	if n < 3 {
		n = 3 // always show a usable sliver, even in a tiny terminal
	}
	return n
}

// scrollFor returns the first-visible index that keeps cursor on screen: it only
// moves when the cursor would fall outside the window, so the list stays put
// while paging through the middle of it.
func scrollFor(cursor, scroll, visible, total int) int {
	if visible >= total {
		return 0
	}
	if cursor < scroll {
		scroll = cursor
	}
	if cursor >= scroll+visible {
		scroll = cursor - visible + 1
	}
	return clamp(scroll, 0, total-visible)
}

var (
	titleStyle = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("213"))
	dimStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("241"))
	stateStyle = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("82"))
	errStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("196"))
	warnStyle  = lipgloss.NewStyle().Foreground(lipgloss.Color("214"))
)

func (m model) View() string {
	if m.quitting {
		if m.connecting {
			// Never went live (quit or startup error while connecting): leave the
			// screen clean; main reports a startup error on stderr itself.
			return ""
		}
		return "Stopped.\n"
	}
	if m.connecting {
		return m.viewConnecting()
	}
	var pct float64
	if m.dur > 0 {
		pct = float64(m.pos) / float64(m.dur)
		if pct > 1 {
			pct = 1
		}
	}

	header := titleStyle.Render(m.title)
	sub := dimStyle.Render(fmt.Sprintf("→ %s", m.device))
	if m.subInfo != "" {
		sub += dimStyle.Render("   subs: " + m.subInfo)
	}
	if m.audioInfo != "" {
		sub += dimStyle.Render("   audio: " + m.audioInfo)
	}

	bar := m.prog.ViewAs(pct)
	times := fmt.Sprintf("%s / %s", fmtDur(m.pos), fmtDur(m.dur))
	if m.seeking {
		times += "  → seeking…"
	}
	if m.switching {
		if m.syncing {
			times += "  → syncing subtitles…"
		} else if m.switchKind == pickAudio {
			times += "  → switching audio…"
		} else {
			times += "  → switching subtitles…"
		}
	}

	vol := ""
	if m.hasVol {
		if m.muted {
			vol = "  vol: muted"
		} else {
			vol = fmt.Sprintf("  vol: %d%%", m.volume)
		}
	}

	status := fmt.Sprintf("%s   %s%s", stateStyle.Render(prettyState(m.state)), times, vol)
	audioHint := ""
	if m.audioInfo != "" {
		audioHint = "   a audio"
	}
	prevHint := ""
	if m.hasPrev {
		prevHint = "   p previous"
	}
	hints := dimStyle.Render("space play/pause   ←/→ seek (hold to speed up)   ↑/↓ volume   m mute   s subtitles" +
		audioHint + prevHint + "   n next   q quit")

	out := fmt.Sprintf("\n %s\n %s\n\n %s\n %s\n", header, sub, bar, status)
	if m.notice != "" {
		style := dimStyle
		if m.noticeWarn {
			style = warnStyle
		}
		out += " " + style.Render(m.notice) + "\n"
	}
	if m.menuOpen {
		out += "\n" + m.renderMenu()
	}
	out += "\n " + hints + "\n"
	if m.lastErr != nil {
		out += " " + errStyle.Render("! "+m.lastErr.Error()) + "\n"
	}
	return out
}

// spinFrames animate the connecting screen's in-progress line (braille spinner).
var spinFrames = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

// viewConnecting renders the startup screen: the title, one row per progress
// line startFn emitted (a "! " prefix marks a warning), and an animated
// connecting indicator. Shown until readyMsg flips to the live view.
func (m model) viewConnecting() string {
	var b strings.Builder
	b.WriteString("\n " + titleStyle.Render(m.title) + "\n\n")
	for _, line := range m.statusLines {
		if strings.HasPrefix(line, "! ") {
			b.WriteString(" " + errStyle.Render(line) + "\n")
			continue
		}
		b.WriteString(" " + stateStyle.Render("✓") + " " + line + "\n")
	}
	spin := spinFrames[m.spinFrame%len(spinFrames)]
	b.WriteString(" " + stateStyle.Render(spin) + " " + dimStyle.Render("Connecting…") + "\n")
	b.WriteString("\n " + dimStyle.Render("q quit") + "\n")
	return b.String()
}

// activeChoice is the picker row currently in effect for the open picker, or -1.
func (m model) activeChoice() int {
	switch m.menuKind {
	case pickAudio:
		if ac, ok := m.ctrl.(AudioController); ok {
			return ac.ActiveAudio()
		}
	default:
		if sc, ok := m.ctrl.(SubtitleController); ok {
			return sc.ActiveSubtitle()
		}
	}
	return -1
}

// renderMenu renders the picker overlay: one row per choice, the cursor marked
// with ">", and the currently active track tagged. Only the visible window is
// drawn (see menuVisibleRows) — a release can carry 40+ tracks — with a counter
// in the header and a footer showing how many rows are off-screen.
func (m model) renderMenu() string {
	active := m.activeChoice()
	total := len(m.menuChoices)
	visible := m.menuVisibleRows()
	// Clamp defensively: View must not depend on Update having already fixed the
	// offset (e.g. the very first frame, before any resize or keystroke).
	start := scrollFor(m.menuCursor, m.menuScroll, visible, total)
	end := start + visible
	if end > total {
		end = total
	}

	var b strings.Builder
	name := "Subtitles"
	if m.menuKind == pickAudio {
		name = "Audio"
	}
	head := name + "  (↑/↓ select · enter apply · esc cancel)"
	if total > visible {
		head = fmt.Sprintf("%s  (↑/↓ select · pgup/pgdn page · g/G ends · enter apply · esc cancel)   %d/%d",
			name, m.menuCursor+1, total)
	}
	if _, ok := m.syncCtrl(); ok {
		head += fmt.Sprintf("   ←/→ sync %+.2fs", m.subDelay.Seconds())
	}
	b.WriteString(" " + dimStyle.Render(head) + "\n")

	for i := start; i < end; i++ {
		row := "    " + m.menuChoices[i]
		if i == m.menuCursor {
			row = "  > " + m.menuChoices[i]
		}
		if i == active {
			row += "   ● active"
		}
		if i == m.menuCursor {
			b.WriteString(stateStyle.Render(row))
		} else {
			b.WriteString(dimStyle.Render(row))
		}
		b.WriteString("\n")
	}

	if total > visible {
		var parts []string
		if start > 0 {
			parts = append(parts, fmt.Sprintf("↑ %d more", start))
		}
		if end < total {
			parts = append(parts, fmt.Sprintf("↓ %d more", total-end))
		}
		b.WriteString("    " + dimStyle.Render(strings.Join(parts, "   ")) + "\n")
	}
	return b.String()
}

// isStopped reports whether a state means playback has stopped (engines map a
// drained NO_MEDIA_PRESENT to StateIdle, so both count for end-of-media inference).
func isStopped(state engine.PlayerState) bool {
	return state == engine.StateStopped || state == engine.StateIdle
}

func prettyState(s engine.PlayerState) string {
	switch s {
	case engine.StatePlaying:
		return "▶ PLAYING"
	case engine.StatePaused:
		return "⏸ PAUSED"
	case engine.StateStopped, engine.StateFinished:
		return "⏹ STOPPED"
	case engine.StateBuffering:
		return "… BUFFERING"
	case engine.StateIdle:
		return "⏹ IDLE"
	case engine.StateFailed:
		return "✕ FAILED"
	default:
		return "…"
	}
}

func clamp(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func fmtDur(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	total := int(d / time.Second)
	h := total / 3600
	mn := (total % 3600) / 60
	s := total % 60
	if h > 0 {
		return fmt.Sprintf("%d:%02d:%02d", h, mn, s)
	}
	return fmt.Sprintf("%02d:%02d", mn, s)
}
