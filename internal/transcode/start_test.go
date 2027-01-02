package transcode

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"
)

// syncClip builds a 30s clip with a keyframe only every 10s, where a white
// flash and a beep mark every whole 5s together.
func syncClip(t *testing.T, ext string) string {
	t.Helper()
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not on PATH")
	}
	path := filepath.Join(t.TempDir(), "clip"+ext)
	if b, err := exec.Command("ffmpeg", "-loglevel", "error", "-y",
		"-f", "lavfi", "-i", "color=black:s=64x64:r=24:d=30,drawbox=c=white:t=fill:enable='lt(mod(t,5),0.2)'",
		"-f", "lavfi", "-i", "aevalsrc='if(lt(mod(t,5),0.2),0.8*sin(2*PI*1000*t),0)':s=48000:d=30",
		"-c:v", "libx264", "-g", "240", "-keyint_min", "240", "-sc_threshold", "0", "-pix_fmt", "yuv420p",
		"-c:a", "ac3", path).CombinedOutput(); err != nil {
		t.Fatalf("build clip: %v: %s", err, b)
	}
	return path
}

// firstMatch runs ffmpeg with args and returns the first number re captures in
// its log.
func firstMatch(t *testing.T, re string, args ...string) float64 {
	t.Helper()
	b, err := exec.Command("ffmpeg", append([]string{"-hide_banner"}, args...)...).CombinedOutput()
	m := regexp.MustCompile(re).FindSubmatch(b)
	if err != nil || m == nil {
		t.Fatalf("ffmpeg %v: %v, no %q in: %s", args, err, re, b)
	}
	f, _ := strconv.ParseFloat(string(m[1]), 64)
	return f
}

// largestGap is the longest pause between two packets of a stream (v or a).
func largestGap(t *testing.T, path, stream string) float64 {
	t.Helper()
	out, err := exec.Command("ffprobe", "-v", "error", "-select_streams", stream,
		"-show_entries", "packet=pts_time", "-of", "csv=p=0", path).Output()
	if err != nil {
		t.Fatal(err)
	}
	var pts []float64
	for _, f := range strings.Fields(string(out)) {
		v, err := strconv.ParseFloat(strings.Trim(f, ","), 64)
		if err != nil {
			t.Fatal(err)
		}
		pts = append(pts, v)
	}
	sort.Float64s(pts)
	gap := 0.0
	for i := 1; i < len(pts); i++ {
		gap = max(gap, pts[i]-pts[i-1])
	}
	return gap
}

// TestSeekKeepsStreamsInSync runs the real ffmpeg: a stream started between
// keyframes must have no hole in either track, and show the clip's 20s mark at
// 20s minus StreamStart in both.
func TestSeekKeepsStreamsInSync(t *testing.T) {
	const ss = 17 * time.Second
	for _, ext := range []string{".mkv", ".mp4"} {
		clip := syncClip(t, ext)
		for _, c := range []struct {
			name  string
			plan  Plan
			start float64
			mark  float64 // the first mark after start
		}{
			{"remux", Plan{Remux: true}, 10, 15},
			{"audio", Plan{Audio: true}, 10, 15},
			{"video", Plan{Video: true}, 17, 20},
			{"both", Plan{Video: true, Audio: true}, 17, 20},
		} {
			t.Run(c.name+ext, func(t *testing.T) {
				t.Parallel()
				start, err := StreamStart(context.Background(), clip, ss, c.plan)
				if err != nil {
					t.Fatal(err)
				}
				if d := start.Seconds() - c.start; d < -0.05 || d > 0.05 {
					t.Errorf("StreamStart = %v, want %vs", start, c.start)
				}

				out := filepath.Join(t.TempDir(), "out.mp4")
				var stdout, stderr bytes.Buffer
				cmd := exec.Command("ffmpeg", Args(clip, ss, cast, c.plan, 0)...)
				cmd.Stdout, cmd.Stderr = &stdout, &stderr
				if err := cmd.Run(); err != nil {
					t.Fatalf("%v: %s", err, stderr.String())
				}
				if err := os.WriteFile(out, stdout.Bytes(), 0o644); err != nil {
					t.Fatal(err)
				}

				// The muxer's B-frame delay moves both tracks together by 0.083s, and
				// one 32ms audio frame may follow its priming packet.
				for _, stream := range []string{"v", "a"} {
					if gap := largestGap(t, out, stream); gap > 0.15 {
						t.Errorf("%s has a %.2fs hole", stream, gap)
					}
				}
				want := c.mark - start.Seconds()
				flash := firstMatch(t, `black_end:([0-9.]+)`, "-i", out, "-map", "0:v", "-vf", "blackdetect=d=0.5:pix_th=0.5", "-f", "null", "-")
				beep := firstMatch(t, `silence_end: ([0-9.]+)`, "-i", out, "-map", "0:a", "-af", "silencedetect=n=-30dB:d=0.5", "-f", "null", "-")
				if d := flash - want; d < -0.15 || d > 0.15 {
					t.Errorf("flash at %.2fs, want %.2fs", flash, want)
				}
				if d := flash - beep; d < -0.06 || d > 0.06 {
					t.Errorf("flash at %.2fs but beep at %.2fs", flash, beep)
				}
			})
		}
	}
}

func TestStreamStartFromZeroAsksNothing(t *testing.T) {
	if got, err := StreamStart(context.Background(), "/no/such/file", 0, Plan{}); got != 0 || err != nil {
		t.Errorf("StreamStart at 0 = %v, %v", got, err)
	}
	if _, err := StreamStart(context.Background(), "/no/such/file", time.Second, Plan{}); err == nil {
		t.Error("StreamStart on a missing file must fail")
	}
}
