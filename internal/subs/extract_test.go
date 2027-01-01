package subs

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/juliocesar/movcaster/internal/engine"
)

func TestTimingArgs(t *testing.T) {
	cases := []struct {
		ss, delay time.Duration
		want      []string
	}{
		{0, 0, []string{"-i", "in"}},
		{0, 250 * time.Millisecond, []string{"-itsoffset", "0.250", "-i", "in"}},
		{0, -250 * time.Millisecond, []string{"-itsoffset", "-0.250", "-i", "in", "-ss", "0.000"}},
		{5 * time.Second, 0, []string{"-itsoffset", "-5.000", "-i", "in", "-ss", "0.000"}},
		{5 * time.Second, 250 * time.Millisecond, []string{"-itsoffset", "-4.750", "-i", "in", "-ss", "0.000"}},
		{time.Second, time.Second, []string{"-i", "in"}},
	}
	for _, c := range cases {
		if got := timingArgs("in", c.ss, c.delay); !reflect.DeepEqual(got, c.want) {
			t.Errorf("timingArgs(ss=%v, delay=%v) = %v, want %v", c.ss, c.delay, got, c.want)
		}
	}
}

const testSRT = `1
00:00:01,000 --> 00:00:02,000
one

2
00:00:10,000 --> 00:00:11,000
ten

3
00:00:20,000 --> 00:00:21,000
twenty
`

var cueStart = regexp.MustCompile(`(?m)^(\d\d:)?(\d\d):(\d\d)[.,](\d\d\d) -->`)

// cueStarts reads the start time of every cue in an SRT or VTT file.
func cueStarts(t *testing.T, path string) []time.Duration {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var out []time.Duration
	for _, m := range cueStart.FindAllStringSubmatch(string(b), -1) {
		var h, mn, s, ms int
		if m[1] != "" {
			h = atoi(strings.TrimSuffix(m[1], ":"))
		}
		mn, s, ms = atoi(m[2]), atoi(m[3]), atoi(m[4])
		out = append(out, time.Duration(h)*time.Hour+time.Duration(mn)*time.Minute+
			time.Duration(s)*time.Second+time.Duration(ms)*time.Millisecond)
	}
	return out
}

func atoi(s string) int {
	n := 0
	for _, r := range s {
		n = n*10 + int(r-'0')
	}
	return n
}

func secs(fs ...float64) []time.Duration {
	out := make([]time.Duration, len(fs))
	for i, f := range fs {
		out[i] = time.Duration(f * float64(time.Second))
	}
	return out
}

// TestRetimingAgainstFFmpeg runs the real ffmpeg: cues at 1s/10s/20s, in a
// sidecar and embedded in an MKV whose keyframes sit every 10s (the layout that
// exposed the input -ss trap), must land exactly at cue-ss+delay.
func TestRetimingAgainstFFmpeg(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not on PATH")
	}
	dir := t.TempDir()
	srt := filepath.Join(dir, "in.srt")
	if err := os.WriteFile(srt, []byte(testSRT), 0o644); err != nil {
		t.Fatal(err)
	}
	mkv := filepath.Join(dir, "in.mkv")
	if b, err := exec.Command("ffmpeg", "-loglevel", "error", "-y",
		"-f", "lavfi", "-i", "color=c=black:s=64x64:d=30", "-i", srt,
		"-map", "0", "-map", "1", "-c:v", "libx264", "-g", "250", "-c:s", "srt", mkv,
	).CombinedOutput(); err != nil {
		t.Fatalf("build fixture: %v: %s", err, b)
	}

	cases := []struct {
		name      string
		ss, delay time.Duration
		want      []time.Duration
	}{
		{"plain", 0, 0, secs(1, 10, 20)},
		{"later", 0, 250 * time.Millisecond, secs(1.25, 10.25, 20.25)},
		{"earlier", 0, -250 * time.Millisecond, secs(0.75, 9.75, 19.75)},
		{"seek 5", 5 * time.Second, 0, secs(5, 15)},
		{"seek 15", 15 * time.Second, 0, secs(5)},
		{"seek 15 later", 15 * time.Second, 250 * time.Millisecond, secs(5.25)},
		{"seek 5 earlier", 5 * time.Second, -250 * time.Millisecond, secs(4.75, 14.75)},
	}
	ctx := context.Background()
	for _, format := range []engine.SubFormat{engine.SubFormatSRT, engine.SubFormatVTT} {
		for _, c := range cases {
			out, err := ExtractText(ctx, mkv, 0, c.ss, c.delay, t.TempDir(), format)
			if err != nil {
				t.Fatalf("extract %s %s: %v", format.Ext(), c.name, err)
			}
			if got := cueStarts(t, out); !reflect.DeepEqual(got, c.want) {
				t.Errorf("extract %s %s: cues %v, want %v", format.Ext(), c.name, got, c.want)
			}
			out, err = ShiftText(ctx, srt, c.ss, c.delay, t.TempDir(), format)
			if err != nil {
				t.Fatalf("shift %s %s: %v", format.Ext(), c.name, err)
			}
			if got := cueStarts(t, out); !reflect.DeepEqual(got, c.want) {
				t.Errorf("shift %s %s: cues %v, want %v", format.Ext(), c.name, got, c.want)
			}
		}
	}

	// Past the last cue is "nothing left from here", not a failure.
	if _, err := ExtractText(ctx, mkv, 0, 25*time.Second, 0, dir, engine.SubFormatVTT); !NoCuesAfterOffset(err) {
		t.Errorf("extract past the end: err = %v, want NoCuesAfterOffset", err)
	}
	if _, err := ShiftText(ctx, srt, 25*time.Second, 0, dir, engine.SubFormatSRT); !NoCuesAfterOffset(err) {
		t.Errorf("shift past the end: err = %v, want NoCuesAfterOffset", err)
	}
}
