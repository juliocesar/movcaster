package transcode

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/juliocesar/movcaster/internal/engine"
	"github.com/juliocesar/movcaster/internal/probe"
)

// A stream signature names one stream precisely enough that a device refusing
// it says something about other files carrying the same kind of stream, and no
// more: "audio:aac/LC/6ch", "video:h264/High/yuv420p/1080". Core learns the
// signatures a device failed to decode and stores them in Profile.Refused;
// Needs re-encodes a stream whose signature is there. The format is internal to
// this package: everything else treats a signature as an opaque string.
const (
	audioSigPrefix = "audio:"
	videoSigPrefix = "video:"
)

// AudioSig is the signature of an audio stream, or "" when the codec is unknown.
func AudioSig(codec, profile string, channels int) string {
	if codec == "" {
		return ""
	}
	return fmt.Sprintf("%s%s/%s/%dch", audioSigPrefix, codec, profile, channels)
}

// VideoSig is the signature of a video stream, or "" when the codec is unknown.
func VideoSig(codec, profile, pixFmt string, height int) string {
	if codec == "" {
		return ""
	}
	return fmt.Sprintf("%s%s/%s/%s/%d", videoSigPrefix, codec, profile, pixFmt, height)
}

// SourceAudioSig is the signature of the file's a:audioTrack as stored.
func SourceAudioSig(mi *probe.MediaInfo, audioTrack int) string {
	if mi == nil {
		return ""
	}
	codec, channels := chosenAudio(mi, audioTrack)
	profile := ""
	if audioTrack >= 0 && audioTrack < len(mi.Audio) {
		profile = mi.Audio[audioTrack].Profile
	}
	return AudioSig(codec, profile, channels)
}

// SourceVideoSig is the signature of the file's video stream as stored.
func SourceVideoSig(mi *probe.MediaInfo) string {
	if mi == nil {
		return ""
	}
	return VideoSig(mi.VideoCodec, mi.VideoProfile, mi.PixFmt, mi.Height)
}

// DeliveredSigs are the signatures of what the device actually receives under
// plan: a copied stream is the source's; a re-encoded stream is ours. A video
// re-encode and a stereo audio re-encode are the safest forms there are, so they
// have no signature ("" = nothing to blame). A multichannel audio re-encode does:
// a device may refuse 5.1 AAC whatever produced it.
func DeliveredSigs(mi *probe.MediaInfo, p engine.Profile, plan Plan, audioTrack int) (audio, video string) {
	if !plan.Video {
		video = SourceVideoSig(mi)
	}
	switch {
	case !plan.Audio:
		audio = SourceAudioSig(mi, audioTrack)
	case plan.AudioChannels > 2:
		audio = reencodedAudioSig(p, plan.AudioChannels)
	}
	return audio, video
}

// reencodedAudioSig is the signature of the profile's audio re-encode at ch
// channels. ffmpeg's native AAC encoder writes AAC-LC, which ffprobe reports as
// "LC", so a re-encode and a source track of the same kind share a signature.
func reencodedAudioSig(p engine.Profile, ch int) string {
	codec := encoderCodec(audioCodec(p))
	profile := ""
	if codec == "aac" {
		profile = "LC"
	}
	return AudioSig(codec, profile, ch)
}

// encoderCodec maps an ffmpeg encoder name to the codec name ffprobe reports.
func encoderCodec(encoder string) string {
	switch encoder {
	case "libfdk_aac":
		return "aac"
	case "libopus":
		return "opus"
	case "libmp3lame":
		return "mp3"
	case "libvorbis":
		return "vorbis"
	case "libx264":
		return "h264"
	case "libx265":
		return "hevc"
	}
	return encoder
}

// refused reports whether the profile lists sig as refused by the device.
func refused(p engine.Profile, sig string) bool {
	if sig == "" || p.Refused == nil {
		return false
	}
	_, ok := p.Refused[sig]
	return ok
}

// DescribeSig renders a signature for people: "aac 5.1", "h264 High 1080p".
// Anything it cannot parse comes back as is.
func DescribeSig(sig string) string {
	switch {
	case strings.HasPrefix(sig, audioSigPrefix):
		parts := strings.Split(strings.TrimPrefix(sig, audioSigPrefix), "/")
		if len(parts) != 3 {
			return sig
		}
		ch, _ := strconv.Atoi(strings.TrimSuffix(parts[2], "ch"))
		return parts[0] + " " + channelName(ch)
	case strings.HasPrefix(sig, videoSigPrefix):
		parts := strings.Split(strings.TrimPrefix(sig, videoSigPrefix), "/")
		if len(parts) != 4 {
			return sig
		}
		words := []string{parts[0]}
		if parts[1] != "" {
			words = append(words, parts[1])
		}
		if strings.Contains(parts[2], "10") {
			words = append(words, "10-bit")
		}
		if parts[3] != "" && parts[3] != "0" {
			words = append(words, parts[3]+"p")
		}
		return strings.Join(words, " ")
	}
	return sig
}

// channelName is the usual name of a channel count ("5.1" for 6).
func channelName(ch int) string {
	switch ch {
	case 1:
		return "mono"
	case 2:
		return "stereo"
	case 6:
		return "5.1"
	case 8:
		return "7.1"
	case 0:
		return "audio"
	}
	return fmt.Sprintf("%d-channel", ch)
}
