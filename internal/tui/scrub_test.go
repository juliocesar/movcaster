package tui

import (
	"testing"
	"time"
)

func TestSeekStepFor(t *testing.T) {
	cases := []struct {
		held time.Duration
		want time.Duration
	}{
		{0, seekStep},
		{scrubGrace, seekStep},
		{scrubGrace + 500*time.Millisecond, 20 * time.Second},
		{scrubGrace + time.Second, 30 * time.Second},
		{scrubGrace + 3*time.Second, 70 * time.Second},
		{time.Minute, seekStepMax},
	}
	for _, tc := range cases {
		if got := seekStepFor(tc.held); got != tc.want {
			t.Errorf("seekStepFor(%v) = %v, want %v", tc.held, got, tc.want)
		}
	}
}

func TestScrubStreak(t *testing.T) {
	var s scrub
	t0 := time.Unix(1000, 0)
	repeat := 90 * time.Millisecond // a typical OS key-repeat interval

	// Holding right: plain steps through the grace period, then growing.
	if got := s.step(1, t0); got != seekStep {
		t.Fatalf("first press = %v, want %v", got, seekStep)
	}
	now := t0
	var last time.Duration
	for now.Sub(t0) < 3*time.Second {
		now = now.Add(repeat)
		got := s.step(1, now)
		if got < last {
			t.Fatalf("step shrank while held: %v after %v", got, last)
		}
		last = got
	}
	if last <= seekStep {
		t.Fatalf("held 3s, step still %v: no acceleration", last)
	}

	// Reversing starts a fresh streak at the plain step.
	if got := s.step(-1, now.Add(repeat)); got != seekStep {
		t.Fatalf("reverse press = %v, want %v", got, seekStep)
	}

	// Releasing (a gap longer than scrubGap) also resets.
	now = now.Add(repeat)
	for i := 0; i < 40; i++ {
		now = now.Add(repeat)
		s.step(-1, now)
	}
	if got := s.step(-1, now.Add(scrubGap+time.Millisecond)); got != seekStep {
		t.Fatalf("press after release = %v, want %v", got, seekStep)
	}
}
