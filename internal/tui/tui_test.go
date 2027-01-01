package tui

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/bubbles/progress"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/juliocesar/movcaster/internal/engine"
	"github.com/muesli/termenv"
)

// fakeCtrl records Seek calls and satisfies Controller.
type fakeCtrl struct {
	seeks []time.Duration
}

func (f *fakeCtrl) Play(context.Context) error  { return nil }
func (f *fakeCtrl) Pause(context.Context) error { return nil }
func (f *fakeCtrl) Stop(context.Context) error  { return nil }
func (f *fakeCtrl) Seek(_ context.Context, d time.Duration) error {
	f.seeks = append(f.seeks, d)
	return nil
}
func (f *fakeCtrl) Position(context.Context) (time.Duration, time.Duration, error) {
	return 0, 0, nil
}
func (f *fakeCtrl) PlayerState(context.Context) (engine.PlayerState, error) {
	return engine.StatePlaying, nil
}
func (f *fakeCtrl) HasVolume() bool                      { return true }
func (f *fakeCtrl) Volume(context.Context) (int, error)  { return 0, nil }
func (f *fakeCtrl) SetVolume(context.Context, int) error { return nil }
func (f *fakeCtrl) Mute(context.Context, bool) error     { return nil }

// fakeSubCtrl adds live subtitle switching to fakeCtrl (satisfies SubtitleController).
type fakeSubCtrl struct {
	fakeCtrl
	choices  []string
	active   int
	setCalls []int
	subInfo  string
}

func (f *fakeSubCtrl) SubtitleChoices() []string { return f.choices }
func (f *fakeSubCtrl) ActiveSubtitle() int       { return f.active }
func (f *fakeSubCtrl) SetSubtitle(_ context.Context, idx int) error {
	f.setCalls = append(f.setCalls, idx)
	return nil
}
func (f *fakeSubCtrl) SubInfo() string { return f.subInfo }

func keyRune(r rune) tea.KeyMsg { return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}} }

func TestSubMenuOpensOnActive(t *testing.T) {
	f := &fakeSubCtrl{choices: []string{"A", "B", "Off"}, active: 1}
	m := model{ctrl: f, prog: newTestProgress()}
	mi, _ := m.Update(keyRune('s'))
	m = mi.(model)
	if !m.menuOpen {
		t.Fatal("s did not open the menu")
	}
	if m.menuCursor != 1 {
		t.Fatalf("cursor = %d, want active index 1", m.menuCursor)
	}
	if len(m.menuChoices) != 3 {
		t.Fatalf("choices = %v", m.menuChoices)
	}
}

func TestSubMenuPlainControllerDoesNotOpen(t *testing.T) {
	// fakeCtrl is not a SubtitleController, so s must be a no-op.
	m := model{ctrl: &fakeCtrl{}, prog: newTestProgress()}
	mi, _ := m.Update(keyRune('s'))
	m = mi.(model)
	if m.menuOpen {
		t.Fatal("menu opened for a controller without subtitle support")
	}
}

func TestSubMenuNavigationBounds(t *testing.T) {
	f := &fakeSubCtrl{choices: []string{"A", "B", "Off"}, active: 0}
	m := model{ctrl: f, prog: newTestProgress(), menuOpen: true, menuChoices: f.choices, menuCursor: 0}

	// Up at the top stays put.
	mi, _ := m.Update(tea.KeyMsg{Type: tea.KeyUp})
	m = mi.(model)
	if m.menuCursor != 0 {
		t.Fatalf("cursor went above 0: %d", m.menuCursor)
	}
	// Down moves; down at the bottom clamps.
	for i := 0; i < 5; i++ {
		mi, _ = m.Update(tea.KeyMsg{Type: tea.KeyDown})
		m = mi.(model)
	}
	if m.menuCursor != 2 {
		t.Fatalf("cursor = %d, want clamped to 2", m.menuCursor)
	}
}

func TestSubMenuEnterSwitches(t *testing.T) {
	f := &fakeSubCtrl{choices: []string{"A", "B", "Off"}, active: 0}
	m := model{ctrl: f, prog: newTestProgress(), menuOpen: true, menuChoices: f.choices, menuCursor: 2}

	mi, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = mi.(model)
	if m.menuOpen {
		t.Fatal("menu should close on enter")
	}
	if !m.switching {
		t.Fatal("switching flag not set")
	}
	if cmd == nil {
		t.Fatal("enter returned no switch command")
	}
	done := cmd()
	if _, ok := done.(switchDoneMsg); !ok {
		t.Fatalf("expected switchDoneMsg, got %T", done)
	}
	if len(f.setCalls) != 1 || f.setCalls[0] != 2 {
		t.Fatalf("SetSubtitle calls = %v, want [2]", f.setCalls)
	}
}

func TestSubDoneRefreshesLabel(t *testing.T) {
	f := &fakeSubCtrl{subInfo: "soft: movie.srt"}
	m := model{ctrl: f, prog: newTestProgress(), switching: true, subInfo: "old"}
	mi, _ := m.Update(switchDoneMsg{})
	m = mi.(model)
	if m.switching {
		t.Fatal("switching not cleared")
	}
	if m.subInfo != "soft: movie.srt" {
		t.Fatalf("subInfo = %q, want refreshed", m.subInfo)
	}
}

func TestSubMenuEscCloses(t *testing.T) {
	f := &fakeSubCtrl{choices: []string{"A", "Off"}}
	m := model{ctrl: f, prog: newTestProgress(), menuOpen: true, menuChoices: f.choices}
	mi, _ := m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	m = mi.(model)
	if m.menuOpen {
		t.Fatal("esc did not close the menu")
	}
	if len(f.setCalls) != 0 {
		t.Fatalf("esc issued a switch: %v", f.setCalls)
	}
}

func TestSwitchingGatesPolling(t *testing.T) {
	m := model{ctrl: &fakeSubCtrl{}, prog: newTestProgress(), switching: true}
	// A tick while switching re-arms the timer but must not also fire a poll.
	_, cmd := m.Update(tickMsg(time.Now()))
	if cmd == nil {
		t.Fatal("tick should re-arm even while switching")
	}
}

func TestSeekDebounce(t *testing.T) {
	f := &fakeCtrl{}
	m := model{ctrl: f, pos: 10 * time.Second, dur: 100 * time.Second, prog: newTestProgress()}

	// Two quick right presses: target advances 10s each, no seek issued yet.
	right := tea.KeyMsg{Type: tea.KeyRight}
	mi, _ := m.Update(right)
	m = mi.(model)
	mi, _ = m.Update(right)
	m = mi.(model)

	if got := f.seeks; len(got) != 0 {
		t.Fatalf("seek issued during debounce window: %v", got)
	}
	if m.pos != 30*time.Second {
		t.Fatalf("pending target = %v, want 30s", m.pos)
	}
	if !m.seeking || m.seekGen != 2 {
		t.Fatalf("seeking=%v gen=%d, want true/2", m.seeking, m.seekGen)
	}

	// A stale timer (gen 1) must not fire a seek.
	mi, cmd := m.Update(seekFireMsg{gen: 1})
	m = mi.(model)
	if cmd != nil {
		t.Fatal("stale seekFireMsg returned a command")
	}

	// A position poll during seeking must not overwrite the target.
	mi, _ = m.Update(posMsg{pos: 5 * time.Second, dur: 100 * time.Second, state: engine.StatePlaying})
	m = mi.(model)
	if m.pos != 30*time.Second {
		t.Fatalf("poll overwrote pending target: %v", m.pos)
	}

	// The current timer (gen 2) fires the real seek.
	mi, cmd = m.Update(seekFireMsg{gen: 2})
	m = mi.(model)
	if cmd == nil {
		t.Fatal("current seekFireMsg returned no command")
	}
	done := cmd() // executes the seek
	if len(f.seeks) != 1 || f.seeks[0] != 30*time.Second {
		t.Fatalf("seek calls = %v, want [30s]", f.seeks)
	}

	// seekDoneMsg clears the seeking flag.
	mi, _ = m.Update(done)
	m = mi.(model)
	if m.seeking {
		t.Fatal("seeking flag not cleared after seekDoneMsg")
	}
}

func newTestProgress() progress.Model {
	return progress.New(progress.WithWidth(20))
}

func TestEndOfMediaAdvances(t *testing.T) {
	m := model{ctrl: &fakeCtrl{}, prog: newTestProgress()}

	// Play through to near the end.
	mi, _ := m.Update(posMsg{pos: 90 * time.Second, dur: 100 * time.Second, state: engine.StatePlaying})
	m = mi.(model)
	if !m.everPlayed || m.maxProgress != 90*time.Second {
		t.Fatalf("everPlayed=%v maxProgress=%v", m.everPlayed, m.maxProgress)
	}

	// The TV stops near the end (and may reset its reported position to 0).
	mi, cmd := m.Update(posMsg{pos: 0, dur: 100 * time.Second, state: engine.StateStopped})
	m = mi.(model)
	if cmd == nil {
		t.Fatal("end-of-media did not return a quit command")
	}
	if m.outcome != OutcomeEnded || !m.quitting {
		t.Fatalf("outcome=%v quitting=%v, want Ended/true", m.outcome, m.quitting)
	}
}

// An engine that reports StateFinished (Cast's idleReason FINISHED) ends the
// cast without the played-to-the-end inference: no everPlayed, no endGuard.
func TestFinishedStateEndsDirectly(t *testing.T) {
	m := model{ctrl: &fakeCtrl{}, prog: newTestProgress()}
	mi, cmd := m.Update(posMsg{pos: 0, dur: 100 * time.Second, state: engine.StateFinished})
	m = mi.(model)
	if cmd == nil || m.outcome != OutcomeEnded || !m.quitting {
		t.Fatalf("StateFinished did not end: outcome=%v quitting=%v", m.outcome, m.quitting)
	}
}

func TestStoppedBeforePlayingDoesNotEnd(t *testing.T) {
	m := model{ctrl: &fakeCtrl{}, prog: newTestProgress()}
	// A STOPPED state before anything ever played (startup) must not advance.
	mi, cmd := m.Update(posMsg{pos: 0, dur: 100 * time.Second, state: engine.StateStopped})
	m = mi.(model)
	if cmd != nil || m.outcome != OutcomeQuit || m.quitting {
		t.Fatalf("startup STOPPED ended prematurely: outcome=%v quitting=%v", m.outcome, m.quitting)
	}
}

func TestEarlyStopDoesNotEnd(t *testing.T) {
	m := model{ctrl: &fakeCtrl{}, prog: newTestProgress()}
	// Played only a little, then stopped far from the end: not a natural end.
	mi, _ := m.Update(posMsg{pos: 10 * time.Second, dur: 100 * time.Second, state: engine.StatePlaying})
	m = mi.(model)
	mi, cmd := m.Update(posMsg{pos: 10 * time.Second, dur: 100 * time.Second, state: engine.StateStopped})
	m = mi.(model)
	if cmd != nil || m.outcome != OutcomeQuit {
		t.Fatalf("early stop wrongly treated as end: outcome=%v", m.outcome)
	}
}

func TestNextKey(t *testing.T) {
	m := model{ctrl: &fakeCtrl{}, prog: newTestProgress()}
	mi, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'n'}})
	m = mi.(model)
	if cmd == nil {
		t.Fatal("n key returned no command")
	}
	if m.outcome != OutcomeNext || !m.quitting {
		t.Fatalf("outcome=%v quitting=%v, want Next/true", m.outcome, m.quitting)
	}
}

func TestPrevKey(t *testing.T) {
	m := model{ctrl: &fakeCtrl{}, prog: newTestProgress(), hasPrev: true}
	mi, cmd := m.Update(keyRune('p'))
	m = mi.(model)
	if cmd == nil {
		t.Fatal("p key returned no command")
	}
	if m.outcome != OutcomePrev || !m.quitting {
		t.Fatalf("outcome=%v quitting=%v, want Prev/true", m.outcome, m.quitting)
	}
}

func TestPrevKeyWithoutPrevious(t *testing.T) {
	// Nothing before this item: p must not stop playback, nor toggle pause.
	m := model{ctrl: &fakeCtrl{}, prog: newTestProgress(), state: engine.StatePlaying}
	mi, cmd := m.Update(keyRune('p'))
	m = mi.(model)
	if cmd != nil || m.quitting {
		t.Fatalf("p with no previous: cmd=%v quitting=%v, want nil/false", cmd != nil, m.quitting)
	}
	if strings.Contains(m.View(), "p previous") {
		t.Fatal("hint offers p with no previous item")
	}
}

func TestHeldSeekAccelerates(t *testing.T) {
	// Presses spaced like a held key's auto-repeat, past the grace period,
	// move further than the plain step.
	m := model{ctrl: &fakeCtrl{}, pos: 0, dur: 2 * time.Hour, prog: newTestProgress()}
	start := time.Now().Add(-2 * scrubGrace)
	m.scrub = scrub{dir: 1, start: start, last: time.Now()}
	mi, _ := m.Update(tea.KeyMsg{Type: tea.KeyRight})
	m = mi.(model)
	if m.pos <= seekStep {
		t.Fatalf("held seek moved %v, want more than %v", m.pos, seekStep)
	}
}

func TestViewRendersState(t *testing.T) {
	m := model{
		title:   "Movie.mkv",
		device:  "TV",
		subInfo: "burn-in: track 0",
		state:   engine.StatePlaying,
		pos:     90 * time.Second,
		dur:     2700 * time.Second,
		volume:  42,
		hasVol:  true,
		width:   80,
		prog:    newTestProgress(),
	}
	out := m.View()
	for _, want := range []string{"Movie.mkv", "TV", "PLAYING", "01:30", "45:00", "42%", "burn-in"} {
		if !strings.Contains(out, want) {
			t.Errorf("View() missing %q\n%s", want, out)
		}
	}
}

func TestConnectingViewShowsStatusLines(t *testing.T) {
	m := model{
		connecting:  true,
		title:       "Movie.mkv",
		statusLines: []string{"Casting to TV [10.0.0.2:1653]", "! could not probe"},
		prog:        newTestProgress(),
	}
	out := m.View()
	for _, want := range []string{"Movie.mkv", "Casting to TV", "! could not probe", "q quit"} {
		if !strings.Contains(out, want) {
			t.Errorf("connecting View() missing %q\n%s", want, out)
		}
	}
	if strings.Contains(out, "play/pause") {
		t.Errorf("connecting View() shows live-phase hints\n%s", out)
	}
}

func TestStatusMsgAppends(t *testing.T) {
	m := model{connecting: true, prog: newTestProgress()}
	mi, _ := m.Update(statusMsg("Casting to TV"))
	m = mi.(model)
	mi, _ = m.Update(statusMsg("Subtitles: soft"))
	m = mi.(model)
	if len(m.statusLines) != 2 || m.statusLines[1] != "Subtitles: soft" {
		t.Fatalf("statusLines = %v", m.statusLines)
	}
}

func TestReadyMsgAdoptsController(t *testing.T) {
	f := &fakeCtrl{}
	m := model{connecting: true, prog: newTestProgress()}
	mi, cmd := m.Update(readyMsg{ctrl: f, opts: Options{
		Title: "Movie.mkv", Device: "TV", SubInfo: "burn-in", HasVolume: true,
	}})
	m = mi.(model)
	if m.connecting {
		t.Fatal("still connecting after readyMsg")
	}
	if m.ctrl != Controller(f) {
		t.Fatal("controller not adopted")
	}
	if m.title != "Movie.mkv" || m.device != "TV" || m.subInfo != "burn-in" || !m.hasVol {
		t.Fatalf("options not applied: %+v", m)
	}
	if cmd == nil {
		t.Fatal("readyMsg did not start the live poll loop")
	}
}

func TestReadyMsgAfterQuitAdoptsWithoutPolling(t *testing.T) {
	// The user quit while connecting, then the start finished anyway: the
	// controller must still be adopted (so Start returns it for teardown) but
	// the model stays quitting and must not begin the live loop.
	f := &fakeCtrl{}
	m := model{connecting: true, quitting: true, prog: newTestProgress()}
	mi, cmd := m.Update(readyMsg{ctrl: f})
	m = mi.(model)
	if m.ctrl == nil || !m.quitting {
		t.Fatalf("ctrl=%v quitting=%v, want adopted/true", m.ctrl, m.quitting)
	}
	if cmd == nil {
		t.Fatal("expected a quit command")
	}
}

func TestStartErrMsgQuitsWithError(t *testing.T) {
	m := model{connecting: true, prog: newTestProgress()}
	mi, cmd := m.Update(startErrMsg{err: context.DeadlineExceeded})
	m = mi.(model)
	if m.startErr == nil || !m.quitting || m.outcome != OutcomeQuit {
		t.Fatalf("startErr=%v quitting=%v outcome=%v", m.startErr, m.quitting, m.outcome)
	}
	if cmd == nil {
		t.Fatal("startErrMsg did not quit")
	}
}

func TestQuitWhileConnecting(t *testing.T) {
	m := model{connecting: true, prog: newTestProgress()} // ctrl deliberately nil
	mi, cmd := m.Update(keyRune('q'))
	m = mi.(model)
	if !m.quitting || m.outcome != OutcomeQuit {
		t.Fatalf("quitting=%v outcome=%v, want true/Quit", m.quitting, m.outcome)
	}
	if cmd == nil {
		t.Fatal("q while connecting returned no quit command")
	}
}

func TestKeysSwallowedWhileConnecting(t *testing.T) {
	// No controller yet: every non-quit key must be a no-op (a live-phase
	// handler would nil-deref the controller).
	m := model{connecting: true, prog: newTestProgress()}
	for _, msg := range []tea.KeyMsg{
		{Type: tea.KeySpace}, {Type: tea.KeyRight}, {Type: tea.KeyUp},
		keyRune('m'), keyRune('s'), keyRune('n'),
	} {
		mi, cmd := m.Update(msg)
		m = mi.(model)
		if cmd != nil || m.quitting {
			t.Fatalf("key %v acted while connecting", msg)
		}
	}
}

func TestSpinnerStopsAfterConnecting(t *testing.T) {
	// While connecting a spin tick re-arms; once live it must die (the 1s tick
	// loop started by readyMsg drives polling instead).
	m := model{connecting: true, prog: newTestProgress()}
	mi, cmd := m.Update(spinMsg(time.Now()))
	m = mi.(model)
	if cmd == nil || m.spinFrame != 1 {
		t.Fatalf("spin tick did not re-arm while connecting (frame=%d)", m.spinFrame)
	}
	m.connecting = false
	_, cmd = m.Update(spinMsg(time.Now()))
	if cmd != nil {
		t.Fatal("spin tick re-armed after connecting ended")
	}
}

func TestFmtDur(t *testing.T) {
	cases := map[time.Duration]string{
		0:                  "00:00",
		90 * time.Second:   "01:30",
		3661 * time.Second: "1:01:01",
		-5 * time.Second:   "00:00",
	}
	for in, want := range cases {
		if got := fmtDur(in); got != want {
			t.Errorf("fmtDur(%v) = %q, want %q", in, got, want)
		}
	}
}

func TestScrollFor(t *testing.T) {
	cases := []struct {
		name                           string
		cursor, scroll, visible, total int
		want                           int
	}{
		{"everything fits", 5, 0, 10, 8, 0},
		{"cursor above window scrolls up", 2, 5, 5, 40, 2},
		{"cursor below window scrolls down", 9, 0, 5, 40, 5},
		{"cursor inside window holds still", 3, 2, 5, 40, 2},
		{"clamped at the end", 39, 38, 5, 40, 35},
		{"never negative", 0, -3, 5, 40, 0},
	}
	for _, c := range cases {
		if got := scrollFor(c.cursor, c.scroll, c.visible, c.total); got != c.want {
			t.Errorf("%s: scrollFor(%d,%d,%d,%d) = %d, want %d",
				c.name, c.cursor, c.scroll, c.visible, c.total, got, c.want)
		}
	}
}

// A 40-track release must not blow past the terminal: only a window is drawn, and
// the active track is on screen when the picker opens.
func TestSubMenuScrollsLongList(t *testing.T) {
	choices := make([]string, 44)
	for i := range choices {
		choices[i] = fmt.Sprintf("Track s:%d", i)
	}
	choices[43] = "Off"
	f := &fakeSubCtrl{choices: choices, active: 30}

	m := model{ctrl: f, state: engine.StatePlaying, width: 100, height: 24,
		prog: progress.New(progress.WithWidth(50))}
	mi, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'s'}})
	m = mi.(model)
	if !m.menuOpen {
		t.Fatal("picker did not open")
	}

	view := m.View()
	rows := 0
	for _, line := range strings.Split(view, "\n") {
		if strings.Contains(line, "Track s:") {
			rows++
		}
	}
	if rows >= len(choices) {
		t.Errorf("drew %d rows of %d — the list is not windowed", rows, len(choices))
	}
	if rows > m.menuVisibleRows() {
		t.Errorf("drew %d rows, window is %d", rows, m.menuVisibleRows())
	}
	// The active track must be visible on open, not scrolled off.
	if !strings.Contains(view, "Track s:30") {
		t.Errorf("active track 30 not visible on open:\n%s", view)
	}
	if !strings.Contains(view, "● active") {
		t.Error("active marker missing")
	}
	// Header shows position, footer shows what is off-screen.
	if !strings.Contains(view, "31/44") {
		t.Errorf("missing position counter:\n%s", view)
	}
	if !strings.Contains(view, "more") {
		t.Errorf("missing off-screen indicator:\n%s", view)
	}
}

// End jumps to the last entry (Off) and the window follows it.
func TestSubMenuJumpToEnd(t *testing.T) {
	choices := make([]string, 44)
	for i := range choices {
		choices[i] = fmt.Sprintf("Track s:%d", i)
	}
	choices[43] = "Off"
	f := &fakeSubCtrl{choices: choices, active: 0}
	m := model{ctrl: f, state: engine.StatePlaying, width: 100, height: 24,
		prog: progress.New(progress.WithWidth(50))}
	mi, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'s'}})
	m = mi.(model)
	mi, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'G'}})
	m = mi.(model)

	if m.menuCursor != 43 {
		t.Fatalf("cursor = %d, want 43", m.menuCursor)
	}
	if !strings.Contains(m.View(), "> Off") {
		t.Errorf("Off not visible after jumping to the end:\n%s", m.View())
	}
}

// Paging moves by a screenful without running off either end.
func TestSubMenuPagingStaysInBounds(t *testing.T) {
	choices := make([]string, 44)
	for i := range choices {
		choices[i] = fmt.Sprintf("Track s:%d", i)
	}
	f := &fakeSubCtrl{choices: choices, active: 0}
	m := model{ctrl: f, state: engine.StatePlaying, width: 100, height: 24,
		prog: progress.New(progress.WithWidth(50))}
	mi, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'s'}})
	m = mi.(model)

	for i := 0; i < 20; i++ {
		mi, _ = m.Update(tea.KeyMsg{Type: tea.KeyPgDown})
		m = mi.(model)
	}
	if m.menuCursor != 43 {
		t.Errorf("paging down past the end: cursor = %d, want 43", m.menuCursor)
	}
	for i := 0; i < 20; i++ {
		mi, _ = m.Update(tea.KeyMsg{Type: tea.KeyPgUp})
		m = mi.(model)
	}
	if m.menuCursor != 0 {
		t.Errorf("paging up past the start: cursor = %d, want 0", m.menuCursor)
	}
}

// fakeAudioCtrl adds live audio switching (satisfies AudioController).
type fakeAudioCtrl struct {
	fakeCtrl
	tracks    []string
	active    int
	setCalls  []int
	audioInfo string
}

func (f *fakeAudioCtrl) AudioChoices() []string { return f.tracks }
func (f *fakeAudioCtrl) ActiveAudio() int       { return f.active }
func (f *fakeAudioCtrl) SetAudio(_ context.Context, idx int) error {
	f.setCalls = append(f.setCalls, idx)
	return nil
}
func (f *fakeAudioCtrl) AudioInfo() string { return f.audioInfo }

func TestAudioMenuOpensAppliesAndRelabels(t *testing.T) {
	f := &fakeAudioCtrl{tracks: []string{"a:0 — Spanish", "a:1 — English"}, active: 1}
	m := model{ctrl: f, prog: newTestProgress(), height: 24}
	mi, _ := m.Update(keyRune('a'))
	m = mi.(model)
	if !m.menuOpen || m.menuKind != pickAudio || m.menuCursor != 1 {
		t.Fatalf("a: open=%v kind=%v cursor=%d", m.menuOpen, m.menuKind, m.menuCursor)
	}
	if v := m.View(); !strings.Contains(v, "Audio  (") || !strings.Contains(v, "a:1 — English   ● active") {
		t.Fatalf("audio picker view:\n%s", v)
	}

	mi, _ = m.Update(tea.KeyMsg{Type: tea.KeyUp})
	m = mi.(model)
	mi, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = mi.(model)
	if m.menuOpen || !m.switching || m.switchKind != pickAudio || cmd == nil {
		t.Fatalf("enter: open=%v switching=%v kind=%v", m.menuOpen, m.switching, m.switchKind)
	}
	if !strings.Contains(m.View(), "switching audio") {
		t.Error("status line should say audio is switching")
	}
	if _, ok := cmd().(switchDoneMsg); !ok || len(f.setCalls) != 1 || f.setCalls[0] != 0 {
		t.Fatalf("SetAudio calls = %v", f.setCalls)
	}

	f.audioInfo = "a:0 — Spanish"
	mi, _ = m.Update(switchDoneMsg{})
	m = mi.(model)
	if m.switching || m.audioInfo != "a:0 — Spanish" {
		t.Fatalf("after switch: switching=%v audioInfo=%q", m.switching, m.audioInfo)
	}
}

func TestAudioMenuClosesOnItsOwnKey(t *testing.T) {
	f := &fakeAudioCtrl{tracks: []string{"x", "y"}}
	m := model{ctrl: f, prog: newTestProgress()}
	mi, _ := m.Update(keyRune('a'))
	mi, _ = mi.(model).Update(keyRune('s')) // the subtitle key does not close the audio picker
	if !mi.(model).menuOpen {
		t.Fatal("s closed the audio picker")
	}
	mi, _ = mi.(model).Update(keyRune('a'))
	if mi.(model).menuOpen {
		t.Fatal("a did not close the audio picker")
	}
}

func TestAudioMenuNeedsTwoTracks(t *testing.T) {
	for _, ctrl := range []Controller{&fakeCtrl{}, &fakeAudioCtrl{tracks: []string{"only"}}} {
		m := model{ctrl: ctrl, prog: newTestProgress()}
		mi, _ := m.Update(keyRune('a'))
		if mi.(model).menuOpen {
			t.Errorf("%T: a opened the picker with nothing to choose", ctrl)
		}
	}
}

func TestHeaderShowsAudioOnlyWhenSet(t *testing.T) {
	m := model{ctrl: &fakeCtrl{}, prog: newTestProgress(), title: "t", audioInfo: "a:1 — English"}
	if v := m.View(); !strings.Contains(v, "audio: a:1 — English") || !strings.Contains(v, "a audio") {
		t.Fatalf("view:\n%s", v)
	}
	m.audioInfo = ""
	if v := m.View(); strings.Contains(v, "audio:") || strings.Contains(v, "a audio") {
		t.Fatalf("single-track view should not mention audio:\n%s", v)
	}
}

// noticeCtrl is a controller with something to say about its delivery.
type noticeCtrl struct {
	fakeCtrl
	text string
	warn bool
}

func (n *noticeCtrl) Notice() (string, bool) { return n.text, n.warn }

// The controller's notice is polled with the position and shown under the
// status row; a retry in progress is a warning, a learned limit is not.
func TestNoticeIsPolledAndShown(t *testing.T) {
	// Without a terminal lipgloss renders no color, and both styles would look
	// alike: force one so the style check means something.
	lipgloss.SetColorProfile(termenv.ANSI256)
	t.Cleanup(func() { lipgloss.SetColorProfile(termenv.Ascii) })
	if warnStyle.Render("x") == dimStyle.Render("x") {
		t.Fatal("warn and dim styles render alike")
	}
	c := &noticeCtrl{text: "The TV couldn't decode this file. Retrying with stereo audio…", warn: true}
	m := model{ctrl: c, prog: newTestProgress()}
	msg := m.pollCmd()().(posMsg)
	if msg.notice != c.text || !msg.noticeWarn {
		t.Fatalf("polled notice = %q warn %v", msg.notice, msg.noticeWarn)
	}
	mi, _ := m.Update(msg)
	m = mi.(model)
	if view := m.View(); !strings.Contains(view, "Retrying with stereo audio") {
		t.Fatalf("view lacks the notice:\n%s", view)
	}
	if got := m.View(); !strings.Contains(got, warnStyle.Render(c.text)) {
		t.Error("a retry notice should render as a warning")
	}

	c.text, c.warn = "Audio converted: this TV refused aac 5.1 (retesting after Jan 3)", false
	mi, _ = m.Update(m.pollCmd()())
	m = mi.(model)
	if got := m.View(); !strings.Contains(got, dimStyle.Render(c.text)) {
		t.Errorf("a learned-limit notice should render dim:\n%s", got)
	}

	// A plain controller has no notice line.
	m = model{ctrl: &fakeCtrl{}, prog: newTestProgress()}
	if msg := m.pollCmd()().(posMsg); msg.notice != "" {
		t.Errorf("plain controller notice = %q", msg.notice)
	}
}

// A failed cast is not an ended one: no auto-advance to the next episode.
func TestFailedStateDoesNotEnd(t *testing.T) {
	m := model{ctrl: &fakeCtrl{}, prog: newTestProgress(), everPlayed: true, maxProgress: 99 * time.Second}
	mi, cmd := m.Update(posMsg{pos: 99 * time.Second, dur: 100 * time.Second, state: engine.StateFailed})
	m = mi.(model)
	if cmd != nil || m.quitting {
		t.Fatalf("StateFailed ended the cast: outcome=%v", m.outcome)
	}
	if !strings.Contains(m.View(), "FAILED") {
		t.Error("the state line should say FAILED")
	}
}

// fakeSyncCtrl adds subtitle sync to fakeSubCtrl (satisfies SubtitleSyncController).
type fakeSyncCtrl struct {
	fakeSubCtrl
	soft     bool
	delay    time.Duration
	setDelay []time.Duration
}

func (f *fakeSyncCtrl) CanShiftSubtitles() bool      { return f.soft }
func (f *fakeSyncCtrl) SubtitleDelay() time.Duration { return f.delay }
func (f *fakeSyncCtrl) SetSubtitleDelay(_ context.Context, d time.Duration) error {
	f.setDelay = append(f.setDelay, d)
	f.delay = d
	return nil
}

// Each press moves the shown delay 0.25s at once; only the last press of a burst
// fires, applying the summed delay in one restart.
func TestSubSyncKeysDebounce(t *testing.T) {
	f := &fakeSyncCtrl{fakeSubCtrl: fakeSubCtrl{choices: []string{"A", "Off"}}, soft: true, delay: 500 * time.Millisecond}
	m := model{ctrl: f, prog: newTestProgress(), height: 24}
	mi, _ := m.Update(keyRune('s'))
	m = mi.(model)
	if m.subDelay != 500*time.Millisecond {
		t.Fatalf("opening the picker: subDelay = %v, want the live 500ms", m.subDelay)
	}

	var cmds []tea.Cmd
	for _, k := range []tea.KeyMsg{{Type: tea.KeyRight}, {Type: tea.KeyRight}, {Type: tea.KeyLeft}, keyRune('l')} {
		var cmd tea.Cmd
		mi, cmd = m.Update(k)
		m = mi.(model)
		if cmd == nil {
			t.Fatal("a sync press must arm the debounce")
		}
		cmds = append(cmds, cmd)
	}
	if m.subDelay != time.Second {
		t.Fatalf("subDelay = %v, want 1s", m.subDelay)
	}
	if !strings.Contains(m.View(), "sync +1.00s") {
		t.Errorf("picker header should show the delay:\n%s", m.View())
	}
	if !m.menuOpen {
		t.Fatal("sync keys must keep the picker open")
	}

	// Stale timers are ignored; the latest one starts the restart.
	for _, gen := range []int{1, 2, 3} {
		mi, cmd := m.Update(delayFireMsg{gen})
		m = mi.(model)
		if cmd != nil || m.switching {
			t.Fatalf("stale gen %d fired", gen)
		}
	}
	mi, cmd := m.Update(delayFireMsg{m.delayGen})
	m = mi.(model)
	if !m.switching || cmd == nil || !strings.Contains(m.View(), "syncing subtitles") {
		t.Fatalf("latest gen: switching=%v cmd=%v", m.switching, cmd != nil)
	}
	done := cmd()
	if len(f.setDelay) != 1 || f.setDelay[0] != time.Second {
		t.Fatalf("SetSubtitleDelay calls = %v, want [1s]", f.setDelay)
	}
	mi, _ = m.Update(done)
	m = mi.(model)
	if m.switching || m.syncing || m.subDelay != time.Second {
		t.Fatalf("after done: switching=%v syncing=%v subDelay=%v", m.switching, m.syncing, m.subDelay)
	}
}

// Without soft subtitles (burn-in, off) the arrows do nothing and no hint shows.
func TestSubSyncKeysNeedSoftSubs(t *testing.T) {
	f := &fakeSyncCtrl{fakeSubCtrl: fakeSubCtrl{choices: []string{"A", "Off"}}}
	m := model{ctrl: f, prog: newTestProgress(), height: 24}
	mi, _ := m.Update(keyRune('s'))
	m = mi.(model)
	mi, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRight})
	m = mi.(model)
	if cmd != nil || m.subDelay != 0 {
		t.Fatalf("not shiftable: cmd=%v subDelay=%v", cmd != nil, m.subDelay)
	}
	if strings.Contains(m.View(), "sync") {
		t.Errorf("no sync hint without soft subs:\n%s", m.View())
	}
}

// The audio picker ignores the sync keys.
func TestSubSyncKeysIgnoredInAudioPicker(t *testing.T) {
	f := &fakeSyncCtrl{soft: true}
	m := model{ctrl: f, prog: newTestProgress(), height: 24, menuOpen: true, menuKind: pickAudio, menuChoices: []string{"a", "b"}}
	mi, cmd := m.Update(tea.KeyMsg{Type: tea.KeyLeft})
	m = mi.(model)
	if cmd != nil || m.subDelay != 0 {
		t.Fatalf("audio picker: cmd=%v subDelay=%v", cmd != nil, m.subDelay)
	}
}

// A failed change reverts the shown delay to the live one.
func TestSubSyncFailureReverts(t *testing.T) {
	f := &fakeSyncCtrl{soft: true, delay: 250 * time.Millisecond}
	m := model{ctrl: f, prog: newTestProgress(), switching: true, syncing: true, subDelay: time.Second}
	mi, _ := m.Update(switchDoneMsg{err: errors.New("tv said no")})
	m = mi.(model)
	if m.subDelay != 250*time.Millisecond || m.lastErr == nil {
		t.Fatalf("subDelay=%v lastErr=%v, want reverted to 250ms with the error shown", m.subDelay, m.lastErr)
	}
}

// Presses made while a sync restart is in flight survive its completion.
func TestSubSyncPressDuringRestartSurvives(t *testing.T) {
	f := &fakeSyncCtrl{fakeSubCtrl: fakeSubCtrl{choices: []string{"A", "Off"}}, soft: true}
	m := model{ctrl: f, prog: newTestProgress(), height: 24}
	mi, _ := m.Update(keyRune('s'))
	m = mi.(model)
	mi, _ = m.Update(tea.KeyMsg{Type: tea.KeyRight})
	m = mi.(model)
	mi, cmd := m.Update(delayFireMsg{m.delayGen})
	m = mi.(model)
	done := cmd() // applies +0.25s

	mi, _ = m.Update(tea.KeyMsg{Type: tea.KeyRight}) // pressed while that restart ran
	m = mi.(model)
	mi, _ = m.Update(done)
	m = mi.(model)
	if m.subDelay != 500*time.Millisecond {
		t.Fatalf("subDelay = %v, want the pending 500ms kept", m.subDelay)
	}
	mi, cmd = m.Update(delayFireMsg{m.delayGen})
	m = mi.(model)
	cmd()
	if want := []time.Duration{250 * time.Millisecond, 500 * time.Millisecond}; !reflect.DeepEqual(f.setDelay, want) {
		t.Fatalf("SetSubtitleDelay calls = %v, want %v", f.setDelay, want)
	}
}

// Enter on the track being synced confirms the delay: it closes the picker
// without re-picking the track (which would reset it), and a pending press fires.
func TestSubSyncEnterKeepsDelay(t *testing.T) {
	f := &fakeSyncCtrl{fakeSubCtrl: fakeSubCtrl{choices: []string{"A", "B", "Off"}}, soft: true}
	m := model{ctrl: f, prog: newTestProgress(), height: 24}
	for _, k := range []tea.KeyMsg{keyRune('s'), {Type: tea.KeyRight}} {
		mi, _ := m.Update(k)
		m = mi.(model)
	}
	mi, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = mi.(model)
	if cmd != nil || m.menuOpen || m.switching {
		t.Fatalf("enter on the synced track: cmd=%v open=%v switching=%v", cmd != nil, m.menuOpen, m.switching)
	}
	mi, cmd = m.Update(delayFireMsg{m.delayGen})
	m = mi.(model)
	if cmd == nil {
		t.Fatal("the pending delay must still be applied")
	}
	cmd()
	if want := []time.Duration{250 * time.Millisecond}; !reflect.DeepEqual(f.setDelay, want) {
		t.Fatalf("SetSubtitleDelay calls = %v, want %v", f.setDelay, want)
	}
}

// Picking another track drops a delay not yet applied: it was meant for the old one.
func TestSubSyncOtherTrackDropsPendingDelay(t *testing.T) {
	f := &fakeSyncCtrl{fakeSubCtrl: fakeSubCtrl{choices: []string{"A", "B", "Off"}}, soft: true}
	m := model{ctrl: f, prog: newTestProgress(), height: 24}
	for _, k := range []tea.KeyMsg{keyRune('s'), {Type: tea.KeyRight}} {
		mi, _ := m.Update(k)
		m = mi.(model)
	}
	armed := m.delayGen
	mi, _ := m.Update(tea.KeyMsg{Type: tea.KeyDown})
	m = mi.(model)
	mi, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = mi.(model)
	if cmd == nil || !m.switching {
		t.Fatal("enter on another track must switch to it")
	}
	done := cmd()
	mi, late := m.Update(delayFireMsg{armed})
	m = mi.(model)
	if late != nil {
		t.Fatal("the old track's delay fired on the new one")
	}
	mi, _ = m.Update(done)
	m = mi.(model)
	if m.subDelay != 0 || len(f.setDelay) != 0 {
		t.Fatalf("after the switch: subDelay=%v setDelay=%v", m.subDelay, f.setDelay)
	}
}
