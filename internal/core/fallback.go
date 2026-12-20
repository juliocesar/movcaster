package core

import "github.com/juliocesar/movcaster/internal/transcode"

// Fallback forces the safest form of a stream for one retry after the device
// failed to decode a delivery: SafeAudio re-encodes the audio to stereo in the
// profile's transcode codec (AAC), SafeVideo re-encodes the video to the
// profile's transcode codec (H.264 4:2:0). The zero value changes nothing.
type Fallback struct {
	SafeAudio bool
	SafeVideo bool
}

// apply forces the plan's streams to their safe forms per f.
func (f Fallback) apply(plan transcode.Plan) transcode.Plan {
	if f.SafeAudio {
		plan.Audio, plan.AudioChannels = true, 2
	}
	if f.SafeVideo {
		plan.Video = true
	}
	return plan
}

// fallbackSteps is the retry ladder for a delivery the device failed to decode,
// given the signatures of what it received (delivery.audioSig/videoSig; "" for
// a stream already in its safe form). Audio comes first: it is the usual
// culprit and the cheapest to re-encode. Then video, then both (the device may
// refuse each on its own). A step that would change nothing is left out, so a
// delivery with nothing to blame has no steps.
func fallbackSteps(audioSig, videoSig string) []Fallback {
	var steps []Fallback
	if audioSig != "" {
		steps = append(steps, Fallback{SafeAudio: true})
	}
	if videoSig != "" {
		steps = append(steps, Fallback{SafeVideo: true})
	}
	if audioSig != "" && videoSig != "" {
		steps = append(steps, Fallback{SafeAudio: true, SafeVideo: true})
	}
	return steps
}

// blamed is the signatures a step that played shows the device refused: the
// failed delivery's streams the step replaced.
func (f Fallback) blamed(audioSig, videoSig string) []string {
	var sigs []string
	if f.SafeAudio && audioSig != "" {
		sigs = append(sigs, audioSig)
	}
	if f.SafeVideo && videoSig != "" {
		sigs = append(sigs, videoSig)
	}
	return sigs
}
