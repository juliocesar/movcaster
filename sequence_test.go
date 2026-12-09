package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/juliocesar/movcaster/internal/core"
	"github.com/juliocesar/movcaster/internal/tui"
)

func TestPlaylistSeqSteps(t *testing.T) {
	base := core.CastRequest{}
	base.Subtitle.Sidecar = "x.srt"
	// "a" twice: positions, not paths, decide where n/p go.
	seq := newPlaylistSeq(base, []string{"a", "b", "a", "c"})

	if _, ok := seq.Peek(-1); ok {
		t.Fatal("first entry has a previous")
	}
	if seq.Move(-1) {
		t.Fatal("moved before the first entry")
	}
	for _, want := range []string{"b", "a", "c"} {
		if !seq.Move(1) || seq.Current().File != want {
			t.Fatalf("next = %q, want %q", seq.Current().File, want)
		}
	}
	if seq.Move(1) {
		t.Fatal("moved past the last entry")
	}
	if !seq.Move(-1) || seq.Current().File != "a" {
		t.Fatalf("prev = %q, want the second a", seq.Current().File)
	}
	if !seq.Move(-1) || seq.Current().File != "b" {
		t.Fatalf("prev = %q, want b", seq.Current().File)
	}
	if seq.Current().Subtitle.Sidecar != "" {
		t.Fatal("sidecar carried across entries")
	}
}

func TestEpisodesSteps(t *testing.T) {
	dir := t.TempDir()
	for _, n := range []string{"Show S01E01.mkv", "Show S01E02.mkv", "Show S01E03.mkv"} {
		if err := os.WriteFile(filepath.Join(dir, n), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	req := core.CastRequest{File: filepath.Join(dir, "Show S01E02.mkv")}
	req.Subtitle.Sidecar = "Show S01E02.srt"
	seq := newEpisodes(req)

	if !seq.Move(-1) || filepath.Base(seq.Current().File) != "Show S01E01.mkv" {
		t.Fatalf("prev = %q", seq.Current().File)
	}
	if seq.Current().Subtitle.Sidecar != "" {
		t.Fatal("sidecar carried to another episode")
	}
	if seq.Move(-1) {
		t.Fatal("moved before the first episode")
	}
	seq.Move(1)
	seq.Move(1)
	if filepath.Base(seq.Current().File) != "Show S01E03.mkv" {
		t.Fatalf("next = %q", seq.Current().File)
	}
}

func TestStepFor(t *testing.T) {
	cases := []struct {
		outcome  tui.Outcome
		autoNext bool
		want     int
	}{
		{tui.OutcomeQuit, true, 0},
		{tui.OutcomeEnded, true, 1},
		{tui.OutcomeEnded, false, 0},
		{tui.OutcomeNext, false, 1},
		{tui.OutcomePrev, false, -1},
	}
	for _, tc := range cases {
		if got := stepFor(tc.outcome, tc.autoNext); got != tc.want {
			t.Errorf("stepFor(%v, %v) = %d, want %d", tc.outcome, tc.autoNext, got, tc.want)
		}
	}
}
