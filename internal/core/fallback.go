package core

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/juliocesar/movcaster/internal/config"
	"github.com/juliocesar/movcaster/internal/engine"
	"github.com/juliocesar/movcaster/internal/transcode"
)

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

// trialTiming paces watchTrial. A receiver that cannot decode a stream reports
// PLAYING and errors about a second later (the TCL with 5.1 AAC), so a delivery
// that has played pass without failing is taken as accepted. A delivery that
// never gets that far within window (endless buffering, a paused cast) stops
// being watched: that is not a decode refusal. causeWait is how long a failure
// without a cause (FailureUnknown) is given for its cause to arrive, since Cast
// sends the error code and the failed status as two messages.
type trialTiming struct {
	pass, window, poll, causeWait time.Duration
}

var defaultTrialTiming = trialTiming{
	pass:      8 * time.Second,
	window:    60 * time.Second,
	poll:      500 * time.Millisecond,
	causeWait: 2 * time.Second,
}

// errUnplayable is what a seek on a cast the device gave up on returns.
var errUnplayable = errors.New("the TV couldn't play this file")

// ladder is the retries for one failed delivery: the signatures of what the
// device failed on, the steps to try, and how far along they are.
type ladder struct {
	audioSig, videoSig string
	steps              []Fallback
	next               int
	from               time.Duration // where the failed delivery started
}

// watchTrial watches delivery gen, which started playing at from, until it has
// played long enough to count as accepted, the trial window runs out, a newer
// delivery replaces it, or the device fails on it. It waits out the start
// handshake first. Only engines whose Status reports failures get a watcher:
// on the others (DLNA) it could see nothing and would only add control traffic.
func (c *Cast) watchTrial(gen int, from time.Duration) {
	ctx := c.live
	c.mu.Lock()
	reports := c.profile.ReportsFailures
	c.mu.Unlock()
	if ctx == nil || !reports {
		return
	}
	tt := c.trialTiming
	if tt == (trialTiming{}) {
		tt = defaultTrialTiming
	}
	deadline := time.Now().Add(tt.window)
	var playingSince, failedAt time.Time
	for time.Now().Before(deadline) {
		if !sleepCtx(ctx, tt.poll) || !c.isGen(gen) {
			return
		}
		if c.starting.Load() {
			continue
		}
		st, err := c.status(ctx)
		if err != nil {
			continue
		}
		switch st.Player {
		case engine.StatePlaying:
			if playingSince.IsZero() {
				playingSince = time.Now()
			}
			if time.Since(playingSince) >= tt.pass {
				c.trialPassed(gen)
				return
			}
		case engine.StateFailed:
			if st.Failure == engine.FailureUnknown {
				if failedAt.IsZero() {
					failedAt = time.Now()
				}
				if time.Since(failedAt) < tt.causeWait {
					c.invalidateStatus() // the cause may land any moment: read it fresh
					continue
				}
			}
			c.trialFailed(ctx, gen, from, st.Failure)
			return
		default:
			playingSince = time.Time{}
		}
	}
}

func (c *Cast) isGen(gen int) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.gen == gen
}

// trialPassed settles a delivery the device accepted. When it was a retry, the
// streams the retry replaced are what the device refused: they are stored for
// refusalTTL and join the live profile, so later rebuilds (switches) keep
// sending the safe form without the retry.
func (c *Cast) trialPassed(gen int) {
	c.seekMu.Lock()
	defer c.seekMu.Unlock()
	c.mu.Lock()
	l := c.ladder
	if c.gen != gen || l == nil {
		c.mu.Unlock()
		return
	}
	step := l.steps[l.next-1]
	c.ladder = nil
	c.mu.Unlock()

	sigs := step.blamed(l.audioSig, l.videoSig)
	var until time.Time
	c.app.updateConfig(func(cfg *config.Config) {
		until = learnRefusals(cfg, c.deviceKey, sigs, c.app.now())
	})

	c.mu.Lock()
	refused := make(map[string]time.Time, len(c.profile.Refused)+len(sigs))
	for k, v := range c.profile.Refused {
		refused[k] = v
	}
	for _, s := range sigs {
		refused[s] = until
	}
	c.profile.Refused = refused
	c.notice = fmt.Sprintf("Playing with %s: the TV refused %s. Remembered until %s.",
		step.describe(), describeSigs(sigs), until.Format("Jan 2"))
	c.noticeWarn = true
	c.mu.Unlock()
}

// trialFailed answers a failure of delivery gen: a decode failure moves to the
// next ladder step, anything else (or an exhausted ladder) gives up.
func (c *Cast) trialFailed(ctx context.Context, gen int, from time.Duration, kind engine.FailureKind) {
	c.seekMu.Lock()
	defer c.seekMu.Unlock()
	c.mu.Lock()
	if c.gen != gen {
		c.mu.Unlock()
		return
	}
	if kind != engine.FailureDecode {
		c.ladder = nil
		c.mu.Unlock()
		c.giveUp("The TV reported a playback error.")
		return
	}
	if c.ladder == nil {
		c.ladder = &ladder{audioSig: c.cur.audioSig, videoSig: c.cur.videoSig,
			steps: fallbackSteps(c.cur.audioSig, c.cur.videoSig), from: from}
	}
	l := c.ladder
	if l.next >= len(l.steps) {
		retried := l.next > 0
		c.ladder = nil
		c.mu.Unlock()
		if retried {
			c.giveUp("The TV couldn't decode this file, even converted.")
		} else {
			c.giveUp("The TV couldn't decode this file.")
		}
		return
	}
	step := l.steps[l.next]
	l.next++
	sub, audio := c.subOpts, c.audio
	c.notice = fmt.Sprintf("The TV couldn't decode this file. Retrying with %s…", step.describe())
	c.noticeWarn = true
	c.mu.Unlock()

	c.recovering.Store(true)
	newGen, err := c.restartAt(ctx, l.from, sub, audio, step, nil)
	c.recovering.Store(false)
	c.invalidateStatus()
	if err != nil {
		c.mu.Lock()
		c.ladder = nil
		c.mu.Unlock()
		c.giveUp("Retrying failed: " + err.Error())
		return
	}
	go c.watchTrial(newGen, l.from)
}

// giveUp marks the cast as one the device cannot play and says so.
func (c *Cast) giveUp(notice string) {
	c.failed.Store(true)
	c.mu.Lock()
	c.notice, c.noticeWarn = notice, true
	c.mu.Unlock()
}

// Notice is what the UI should say about the live delivery: a learned refusal
// that changed what is sent (warn false), or a decode failure, a retry and its
// outcome (warn true). "" when there is nothing to say.
func (c *Cast) Notice() (text string, warn bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.notice, c.noticeWarn
}

// refusalNotice says how learned refusals changed delivery d, or "" when none
// did: "Audio converted: this TV refused aac 5.1 (retesting after Jan 3)".
func refusalNotice(d delivery, prof engine.Profile) string {
	var what, sigs []string
	if d.refusedAudio != "" {
		what, sigs = append(what, "Audio"), append(sigs, d.refusedAudio)
	}
	if d.refusedVideo != "" {
		what, sigs = append(what, "video"), append(sigs, d.refusedVideo)
	}
	if len(sigs) == 0 {
		return ""
	}
	var until time.Time
	for _, s := range sigs {
		if u := prof.Refused[s]; until.IsZero() || u.Before(until) {
			until = u
		}
	}
	subject := strings.Join(what, " and ")
	subject = strings.ToUpper(subject[:1]) + subject[1:]
	return fmt.Sprintf("%s converted: this TV refused %s (retesting after %s)",
		subject, describeSigs(sigs), until.Format("Jan 2"))
}

// describe names what a step sends, for notices.
func (f Fallback) describe() string {
	switch {
	case f.SafeAudio && f.SafeVideo:
		return "stereo audio and re-encoded video"
	case f.SafeAudio:
		return "stereo audio"
	case f.SafeVideo:
		return "re-encoded video"
	}
	return "the original streams"
}

func describeSigs(sigs []string) string {
	names := make([]string, len(sigs))
	for i, s := range sigs {
		names[i] = transcode.DescribeSig(s)
	}
	return strings.Join(names, " and ")
}
