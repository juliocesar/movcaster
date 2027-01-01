// Package config persists a tiny bit of state between runs, chiefly the last
// device used, so casting without -t keeps working across the TV's port changes.
package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"
)

// Config is the persisted state.
type Config struct {
	LastDeviceHost string `json:"last_device_host"` // bare IP, port-independent
	// LastDeviceEngine is the engine that owned the last device. Empty (an old
	// config, or pre-engine state) means "try every engine against that host",
	// which is exactly what the single-engine behavior was.
	LastDeviceEngine string `json:"last_device_engine,omitempty"`
	// LastDeviceEngineChosen means the user asked for that engine (-t dlna:host,
	// --engine). Only then does it win over an engine ranked ahead of it: one that
	// was merely the only one to answer must not stick.
	LastDeviceEngineChosen bool `json:"last_device_engine_chosen,omitempty"`
	// DeviceProfiles overrides an engine's default capability profile per
	// device, keyed by "engine:host" (e.g. "googlecast:192.168.1.20"). Filled by
	// hand or pasted from `movcaster --probe-device` output.
	DeviceProfiles map[string]ProfileOverride `json:"device_profiles,omitempty"`
	// LearnedRefusals are the streams a device failed to decode during a cast,
	// keyed like DeviceProfiles. Each lasts until its Until, after which the
	// original stream is tried again. Kept apart from DeviceProfiles because
	// they are learned while playing and expire, while a probe is measured.
	LearnedRefusals map[string][]Refusal `json:"learned_refusals,omitempty"`
}

// Refusal is one stream signature (see the transcode package) a device failed
// to decode, learned when a safer stream then played.
type Refusal struct {
	Sig     string    `json:"sig"`
	Learned time.Time `json:"learned"`
	Until   time.Time `json:"until"`
}

// ProfileOverride widens (or narrows) an engine's default profile for one
// device. A nil/empty list keeps the engine default for that axis.
type ProfileOverride struct {
	Containers       []string `json:"containers,omitempty"`
	VideoCodecs      []string `json:"video_codecs,omitempty"`
	AudioCodecs      []string `json:"audio_codecs,omitempty"`
	MaxVideoHeight   int      `json:"max_video_height,omitempty"`
	MaxAudioChannels int      `json:"max_audio_channels,omitempty"`
	// TranscodeAudioChannels lets a re-encoded audio track keep up to this many
	// channels (5.1 = 6) instead of the stereo default.
	TranscodeAudioChannels int `json:"transcode_audio_channels,omitempty"`
}

func path() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "movcaster", "config.json"), nil
}

// Load reads the config, returning a zero Config if none exists.
func Load() Config {
	var c Config
	p, err := path()
	if err != nil {
		return c
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return c
	}
	_ = json.Unmarshal(b, &c)
	return c
}

// Save writes the config best-effort (errors are ignored by callers).
func Save(c Config) error {
	p, err := path()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(p, b, 0o644)
}
