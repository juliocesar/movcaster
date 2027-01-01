package subs

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/juliocesar/movcaster/internal/engine"
)

// codecAndMuxer maps a soft-subtitle format to ffmpeg's codec and muxer names.
// The conversion (cue timestamp separators and the WEBVTT header included) is
// ffmpeg's job — never hand-rolled here.
func codecAndMuxer(format engine.SubFormat) (codec, muxer string) {
	if format == engine.SubFormatVTT {
		return "webvtt", "webvtt"
	}
	return "subrip", "srt"
}

// timingArgs is the input half of every soft-subtitle re-timing: it moves each
// cue by delay-ss (rebase onto a stream that starts at ss, plus the user's sync
// delay; positive delay = later) and, when that shift is negative, drops the cues
// that would now start before 0.
//
// Never input-seek (-ss before -i) a subtitle extraction to rebase it. ffmpeg
// (verified on 7.1.1) seeks the demuxer to a video keyframe, keeps the cue
// before ss, then shifts the output so its first cue lands at 0: cues at
// 1s/10s/20s with -ss 5 come out at 0/9/19 instead of 5/15, so soft subs drift a
// few seconds after every seek-restart. -itsoffset shifts exactly, and the output
// -ss 0 is what discards the now-negative cues (without it ffmpeg shifts
// everything forward to keep them).
func timingArgs(input string, ss, delay time.Duration) []string {
	shift := delay - ss
	if shift == 0 {
		return []string{"-i", input}
	}
	args := []string{"-itsoffset", fmt.Sprintf("%.3f", shift.Seconds()), "-i", input}
	if shift < 0 {
		args = append(args, "-ss", "0.000")
	}
	return args
}

// ExtractText extracts an embedded text subtitle track (by subtitle-stream index,
// i.e. the s:N selector) to a file in destDir, returning its path. The output
// format is the device profile's choice (webOS renders SRT but not WebVTT over
// DLNA; a Cast receiver takes WebVTT and rejects SRT). Non-matching text sources
// (ass/mov_text/...) are converted, dropping styling the TV wouldn't render anyway.
//
// ss must be the offset the *stream the TV plays* starts at: 0 for direct-play
// (which keeps the file's own absolute timeline), or the transcode's -ss for a
// transcoded stream, whose timestamps ffmpeg rebases to 0. delay is the user's
// sync adjustment (positive shows each cue later). See timingArgs.
func ExtractText(ctx context.Context, input string, subIndex int, ss, delay time.Duration, destDir string, format engine.SubFormat) (string, error) {
	codec, muxer := codecAndMuxer(format)
	out := filepath.Join(destDir, fmt.Sprintf("subs.%d.%d.%d%s", subIndex, ss.Milliseconds(), delay.Milliseconds(), format.Ext()))
	args := append([]string{"-y"}, timingArgs(input, ss, delay)...)
	args = append(args,
		"-map", fmt.Sprintf("0:s:%d", subIndex),
		"-c:s", codec,
		"-f", muxer, out,
	)
	cmd := exec.CommandContext(ctx, "ffmpeg", args...)
	if b, err := cmd.CombinedOutput(); err != nil {
		return "", fmt.Errorf("extract subtitle track %d: %w: %s", subIndex, err, lastLine(b))
	}
	if noCues(out, format) {
		// Shifting past the last cue legitimately yields a cue-less file; only the
		// unshifted (or later-shifted) case means the track itself was unusable.
		if delay-ss < 0 {
			return "", errNoCuesAfterOffset
		}
		return "", fmt.Errorf("extracted subtitle track %d is empty", subIndex)
	}
	return out, nil
}

// errNoCuesAfterOffset marks "the extraction succeeded but there are no cues left
// after ss" — e.g. resuming into the closing credits. Callers drop soft subs for
// that segment rather than failing the cast.
var errNoCuesAfterOffset = fmt.Errorf("no subtitle cues after the start offset")

// ShiftText rewrites an external subtitle file so its cue times are relative to
// ss, moved by the sync delay, and in the profile's format, returning the new
// path (the original is left untouched). Same reason as ExtractText's ss: a
// transcoded stream starts at 0, so an absolutely-timed sidecar would run ss too
// late. With no shift and a sidecar already in the right format it returns the
// input unchanged.
func ShiftText(ctx context.Context, path string, ss, delay time.Duration, destDir string, format engine.SubFormat) (string, error) {
	if ss == 0 && delay == 0 && filepath.Ext(path) == format.Ext() {
		return path, nil
	}
	codec, muxer := codecAndMuxer(format)
	out := filepath.Join(destDir, fmt.Sprintf("sidecar.%d.%d%s", ss.Milliseconds(), delay.Milliseconds(), format.Ext()))
	args := append([]string{"-y"}, timingArgs(path, ss, delay)...)
	args = append(args, "-c:s", codec, "-f", muxer, out)
	cmd := exec.CommandContext(ctx, "ffmpeg", args...)
	if b, err := cmd.CombinedOutput(); err != nil {
		return "", fmt.Errorf("shift subtitle %s: %w: %s", filepath.Base(path), err, lastLine(b))
	}
	if noCues(out, format) {
		if delay-ss < 0 {
			return "", errNoCuesAfterOffset
		}
		return "", fmt.Errorf("subtitle %s converted empty", filepath.Base(path))
	}
	return out, nil
}

// noCues reports whether an emitted subtitle file carries no cues. An empty SRT
// is zero bytes, but ffmpeg's WebVTT muxer always writes the mandatory "WEBVTT"
// header, so a cue-less VTT is non-empty and must be sniffed for a cue arrow.
func noCues(path string, format engine.SubFormat) bool {
	fi, err := os.Stat(path)
	if err != nil || fi.Size() == 0 {
		return true
	}
	if format != engine.SubFormatVTT {
		return false
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return true
	}
	return !containsCueArrow(b)
}

func containsCueArrow(b []byte) bool {
	for i := 0; i+3 <= len(b); i++ {
		if b[i] == '-' && b[i+1] == '-' && b[i+2] == '>' {
			return true
		}
	}
	return false
}

// NoCuesAfterOffset reports whether err means "nothing left to show from here",
// which callers treat as "cast without soft subs" rather than as a failure.
func NoCuesAfterOffset(err error) bool { return err == errNoCuesAfterOffset }

func lastLine(b []byte) string {
	s := string(b)
	for len(s) > 0 && (s[len(s)-1] == '\n' || s[len(s)-1] == '\r') {
		s = s[:len(s)-1]
	}
	if i := lastIndexByte(s, '\n'); i >= 0 {
		return s[i+1:]
	}
	return s
}

func lastIndexByte(s string, b byte) int {
	for i := len(s) - 1; i >= 0; i-- {
		if s[i] == b {
			return i
		}
	}
	return -1
}
