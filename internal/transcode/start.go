package transcode

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// seekArgs is the input seek for a stream starting at ss. Copied video can only
// start on a keyframe, up to a GOP (10s and more) before ss, while ffmpeg's
// accurate seek trims re-encoded audio to ss exactly. That leaves a hole at the
// start of the audio, and a TV that plays across it runs the audio ahead by the
// hole's length. So with copied video both streams start at the keyframe
// (StreamStart says where that is). Re-encoded video is cut at ss exactly.
func seekArgs(ss time.Duration, copyVideo bool) []string {
	if ss <= 0 {
		return nil
	}
	args := []string{"-ss", fmt.Sprintf("%.3f", ss.Seconds())}
	if copyVideo {
		args = append([]string{"-noaccurate_seek"}, args...)
	}
	return args
}

// StreamStart is the position in input where the stream Args builds for ss and
// plan really starts: ss itself when the video is re-encoded, else the keyframe
// the seek lands on. Whatever is timed against the stream (soft subtitles, the
// reported position) must use it instead of ss. It asks ffmpeg, with the same
// seek Args uses, because where a seek lands depends on ffmpeg's own rules and
// not just on the nearest keyframe.
func StreamStart(ctx context.Context, input string, ss time.Duration, plan Plan) (time.Duration, error) {
	if ss <= 0 {
		return 0, nil
	}
	if plan.Video {
		return ss, nil
	}
	args := append([]string{"-hide_banner", "-loglevel", "error", "-nostdin"}, seekArgs(ss, true)...)
	// -copyts keeps the source's timestamps; -start_at_zero counts them from the
	// start of the file, as -ss does.
	args = append(args, "-copyts", "-start_at_zero", "-i", input,
		"-map", "0:v:0", "-c", "copy", "-frames:v", "1", "-f", "framecrc", "pipe:1")
	cmd := exec.CommandContext(ctx, "ffmpeg", args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return 0, fmt.Errorf("find stream start: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	return parseFirstPTS(string(out))
}

// parseFirstPTS reads the first packet's presentation time from ffmpeg's
// framecrc output: a "#tb 0: num/den" time base, then "stream, dts, pts, ..."
// rows.
func parseFirstPTS(out string) (time.Duration, error) {
	var num, den int64
	for _, line := range strings.Split(out, "\n") {
		if tb, ok := strings.CutPrefix(line, "#tb 0:"); ok {
			if _, err := fmt.Sscanf(strings.TrimSpace(tb), "%d/%d", &num, &den); err != nil {
				return 0, fmt.Errorf("find stream start: time base %q: %w", tb, err)
			}
			continue
		}
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Split(line, ",")
		if len(fields) < 3 || den == 0 {
			break
		}
		pts, err := strconv.ParseInt(strings.TrimSpace(fields[2]), 10, 64)
		if err != nil {
			return 0, fmt.Errorf("find stream start: %w", err)
		}
		sec := float64(pts) * float64(num) / float64(den)
		return max(0, time.Duration(sec*float64(time.Second))), nil
	}
	return 0, fmt.Errorf("find stream start: no video packet")
}
