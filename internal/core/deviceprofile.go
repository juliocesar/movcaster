package core

import (
	"github.com/juliocesar/movcaster/internal/config"
	"github.com/juliocesar/movcaster/internal/engine"
)

// DeviceProfile returns the device's effective profile: the engine default
// merged with any config override for its "engine:host" key, plus the streams
// it has refused lately. This is what makes a new TV genuinely cheap — ship a
// conservative engine default, then let --probe-device widen it per device and
// casts narrow it where the device has since changed its mind.
func (a *App) DeviceProfile(dev engine.Device) engine.Profile {
	cfg := a.store.Load()
	return a.profileFor(cfg, profileKey(dev), dev.Profile())
}

// profileFor applies the config's override and active refusals for key to an
// engine's profile.
func (a *App) profileFor(cfg config.Config, key string, prof engine.Profile) engine.Profile {
	if o, ok := cfg.DeviceProfiles[key]; ok {
		prof = applyOverride(prof, o)
	}
	prof.Refused = activeRefusals(cfg, key, a.now())
	return prof
}

func profileKey(dev engine.Device) string { return dev.Engine() + ":" + dev.Host() }

// applyOverride replaces each axis the override sets; empty lists keep the
// engine default for that axis.
func applyOverride(p engine.Profile, o config.ProfileOverride) engine.Profile {
	if len(o.Containers) > 0 {
		p.Containers = listToSet(o.Containers)
	}
	if len(o.VideoCodecs) > 0 {
		p.VideoCodecs = listToSet(o.VideoCodecs)
	}
	if len(o.AudioCodecs) > 0 {
		p.AudioCodecs = listToSet(o.AudioCodecs)
	}
	if o.MaxVideoHeight > 0 {
		p.MaxVideoHeight = o.MaxVideoHeight
	}
	if o.MaxAudioChannels > 0 {
		p.MaxAudioChannels = o.MaxAudioChannels
	}
	if o.TranscodeAudioChannels > 0 {
		p.TranscodeAudioChannels = o.TranscodeAudioChannels
	}
	if p.Name != "" {
		p.Name += ", device override"
	}
	return p
}

func listToSet(names []string) map[string]bool {
	m := make(map[string]bool, len(names))
	for _, n := range names {
		m[n] = true
	}
	return m
}

// updateConfig applies edit to the stored config and saves it best-effort. It
// always edits the loaded config rather than writing a fresh one, so saving the
// last device keeps the probed device_profiles (and vice versa).
func (a *App) updateConfig(edit func(*config.Config)) {
	c := a.store.Load()
	edit(&c)
	_ = a.store.Save(c)
}
