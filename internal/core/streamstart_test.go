package core

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/juliocesar/movcaster/internal/engine"
	"github.com/juliocesar/movcaster/internal/probe"
)

// A cast that copies the video starts at the keyframe before the requested
// offset, so its soft cues and its reported position must be timed from that
// keyframe, on the first delivery and on every seek after it.
func TestCopiedVideoIsTimedFromItsKeyframe(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not on PATH")
	}
	dir := t.TempDir()
	clip := filepath.Join(dir, "clip.mkv") // keyframes at 0, 10 and 20s
	if b, err := exec.Command("ffmpeg", "-loglevel", "error", "-y",
		"-f", "lavfi", "-i", "color=black:s=64x64:r=25:d=30", "-f", "lavfi", "-i", "sine=d=30",
		"-c:v", "libx264", "-bf", "0", "-g", "250", "-keyint_min", "250", "-sc_threshold", "0",
		"-c:a", "ac3", clip).CombinedOutput(); err != nil {
		t.Fatalf("build clip: %v: %s", err, b)
	}
	sidecar := filepath.Join(dir, "clip.srt")
	if err := os.WriteFile(sidecar, []byte("1\n00:00:27,000 --> 00:00:28,000\nhi\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	prof := engine.Profile{
		VideoCodecs: map[string]bool{"h264": true}, AudioCodecs: map[string]bool{"aac": true},
		SubFormats: []engine.SubFormat{engine.SubFormatSRT},
	}
	info := &probe.MediaInfo{Container: "matroska", VideoCodec: "h264", AudioCodec: "ac3", AudioChannels: 1}
	near := func(got, want time.Duration) bool { return (got - want).Abs() < 50*time.Millisecond }
	cueAt := func(s *fakeServer, want time.Duration) {
		t.Helper()
		b, err := os.ReadFile(s.subPath)
		if err != nil {
			t.Fatal(err)
		}
		var n, h, m, sec, ms int
		if _, err := fmt.Sscanf(string(b), "%d\n%d:%d:%d,%d", &n, &h, &m, &sec, &ms); err != nil {
			t.Fatalf("served cues %q: %v", b, err)
		}
		got := time.Duration(h*3600+m*60+sec)*time.Second + time.Duration(ms)*time.Millisecond
		if !near(got, want) {
			t.Errorf("served cue at %v, want %v", got, want)
		}
	}

	app, srv := New(Options{}), &fakeServer{}
	c := &Cast{app: app, sess: &fakeSession{}, srv: srv, abs: clip, tmpDir: dir, info: info, profile: prof}
	sub := SubtitleOptions{Sidecar: sidecar, TrackIndex: -1}
	if _, err := c.restartAt(context.Background(), 17*time.Second, sub, 0, Fallback{}, nil); err != nil {
		t.Fatal(err)
	}
	if !near(c.ssOffset, 10*time.Second) {
		t.Errorf("delivery at 17s: ssOffset = %v, want the 10s keyframe", c.ssOffset)
	}
	cueAt(srv, 17*time.Second)

	if err := c.Seek(context.Background(), 24*time.Second); err != nil {
		t.Fatal(err)
	}
	if !near(c.ssOffset, 20*time.Second) {
		t.Errorf("seek to 24s: ssOffset = %v, want the 20s keyframe", c.ssOffset)
	}
	cueAt(srv, 7*time.Second)

	// Re-encoded video is cut exactly where asked.
	if _, err := c.restartAt(context.Background(), 17*time.Second, sub, 0, Fallback{SafeVideo: true}, nil); err != nil {
		t.Fatal(err)
	}
	if c.ssOffset != 17*time.Second {
		t.Errorf("re-encoded video at 17s: ssOffset = %v, want 17s", c.ssOffset)
	}
	cueAt(srv, 10*time.Second)
}
