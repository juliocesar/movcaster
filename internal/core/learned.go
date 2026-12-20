package core

import (
	"slices"
	"time"

	"github.com/juliocesar/movcaster/internal/config"
)

// refusalTTL is how long a learned refusal holds. After it the original stream
// is tried again: a TV's capabilities change with firmware updates and with
// what its audio output is connected to, so a refusal is a recent fact, not a
// spec. A retry that fails again costs a few seconds and re-learns it.
const refusalTTL = 14 * 24 * time.Hour

// activeRefusals is the device's unexpired refusals, signature to expiry, or
// nil when there are none. This is the shape engine.Profile.Refused takes.
func activeRefusals(cfg config.Config, key string, now time.Time) map[string]time.Time {
	var out map[string]time.Time
	for _, r := range cfg.LearnedRefusals[key] {
		if !now.Before(r.Until) {
			continue
		}
		if out == nil {
			out = map[string]time.Time{}
		}
		out[r.Sig] = r.Until
	}
	return out
}

// learnRefusals records sigs as refused by the device from now for refusalTTL,
// renewing any already there, and prunes the device's expired entries. It
// returns the new expiry.
func learnRefusals(cfg *config.Config, key string, sigs []string, now time.Time) time.Time {
	until := now.Add(refusalTTL)
	var kept []config.Refusal
	for _, r := range cfg.LearnedRefusals[key] {
		if now.Before(r.Until) && !slices.Contains(sigs, r.Sig) {
			kept = append(kept, r)
		}
	}
	for _, s := range sigs {
		if s != "" {
			kept = append(kept, config.Refusal{Sig: s, Learned: now, Until: until})
		}
	}
	if cfg.LearnedRefusals == nil {
		cfg.LearnedRefusals = map[string][]config.Refusal{}
	}
	if len(kept) == 0 {
		delete(cfg.LearnedRefusals, key)
	} else {
		cfg.LearnedRefusals[key] = kept
	}
	return until
}

// clearRefusals forgets everything the device was learned to refuse.
func clearRefusals(cfg *config.Config, key string) {
	delete(cfg.LearnedRefusals, key)
}
