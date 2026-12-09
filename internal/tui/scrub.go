package tui

import (
	"math"
	"time"
)

// Scrub momentum. A terminal sends no key-up events, only auto-repeated
// presses, so a "hold" is inferred: same-direction presses no more than
// scrubGap apart (wide enough to span the OS's initial repeat delay) form one
// streak. Each press of a streak moves by seekStepFor(how long it has run).
const (
	scrubGap = 500 * time.Millisecond

	// scrubGrace is how long a streak stays at the plain seekStep, so quick
	// deliberate taps still move exactly 10s each.
	scrubGrace = time.Second

	// scrubRate is how many seekSteps per press are added for every second
	// held past scrubGrace, up to seekStepMax.
	scrubRate = 2.0

	seekStepMax = 2 * time.Minute
)

// scrub tracks the current seek-key streak.
type scrub struct {
	dir   int       // +1 forward, -1 back, 0 none yet
	start time.Time // first press of the streak
	last  time.Time // latest press
}

// step records a press in direction dir at now and returns how far it moves.
// A direction change or a pause longer than scrubGap starts a new streak.
func (s *scrub) step(dir int, now time.Time) time.Duration {
	if dir != s.dir || now.Sub(s.last) > scrubGap {
		s.dir, s.start = dir, now
	}
	s.last = now
	return seekStepFor(now.Sub(s.start))
}

// seekStepFor is the per-press step after a key has been held for held: the
// plain seekStep through scrubGrace, then growing linearly, whole seconds,
// capped at seekStepMax.
func seekStepFor(held time.Duration) time.Duration {
	over := (held - scrubGrace).Seconds()
	if over <= 0 {
		return seekStep
	}
	secs := math.Round(seekStep.Seconds() * (1 + scrubRate*over))
	return min(time.Duration(secs)*time.Second, seekStepMax)
}
