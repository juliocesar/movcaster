package core

import (
	"strings"
	"testing"
	"time"

	"github.com/juliocesar/movcaster/internal/config"
)

var t0 = time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)

const tvKey = "googlecast:10.0.0.20"

func TestLearnedRefusalsExpire(t *testing.T) {
	var cfg config.Config
	until := learnRefusals(&cfg, tvKey, []string{"audio:aac/LC/6ch"}, t0)
	if !until.Equal(t0.Add(14 * 24 * time.Hour)) {
		t.Fatalf("until = %v, want 14 days on", until)
	}

	if got := activeRefusals(cfg, tvKey, t0.Add(13*24*time.Hour)); len(got) != 1 || !got["audio:aac/LC/6ch"].Equal(until) {
		t.Fatalf("day 13: %v, want the refusal", got)
	}
	if got := activeRefusals(cfg, tvKey, until); got != nil {
		t.Fatalf("at expiry: %v, want none (the original gets retried)", got)
	}
	if got := activeRefusals(cfg, "googlecast:10.0.0.9", t0); got != nil {
		t.Fatalf("another device: %v", got)
	}

	// Learning something else after expiry prunes the stale entry.
	later := until.Add(time.Hour)
	learnRefusals(&cfg, tvKey, []string{"video:hevc/Main 10/yuv420p10le/2160"}, later)
	if rs := cfg.LearnedRefusals[tvKey]; len(rs) != 1 || rs[0].Sig != "video:hevc/Main 10/yuv420p10le/2160" {
		t.Fatalf("after prune: %+v", rs)
	}
}

func TestLearnRefusalsRenews(t *testing.T) {
	var cfg config.Config
	learnRefusals(&cfg, tvKey, []string{"audio:aac/LC/6ch"}, t0)
	until := learnRefusals(&cfg, tvKey, []string{"audio:aac/LC/6ch"}, t0.Add(10*24*time.Hour))
	rs := cfg.LearnedRefusals[tvKey]
	if len(rs) != 1 || !rs[0].Until.Equal(until) || !rs[0].Learned.Equal(t0.Add(10*24*time.Hour)) {
		t.Fatalf("renewal: %+v", rs)
	}
}

// DeviceProfile carries the active refusals into Profile.Refused, and a probe
// clears them.
func TestDeviceProfileCarriesRefusals(t *testing.T) {
	dev := device("TV", "10.0.0.20:8009")
	dev.eng = "googlecast"
	cfg := config.Config{}
	learnRefusals(&cfg, tvKey, []string{"audio:aac/LC/6ch"}, t0)
	a := New(Options{Store: &fakeStore{cfg: cfg}, Now: func() time.Time { return t0.Add(time.Hour) }})
	if p := a.DeviceProfile(dev); len(p.Refused) != 1 {
		t.Fatalf("Refused = %v", p.Refused)
	}
	a = New(Options{Store: &fakeStore{cfg: cfg}, Now: func() time.Time { return t0.Add(15 * 24 * time.Hour) }})
	if p := a.DeviceProfile(dev); p.Refused != nil {
		t.Fatalf("expired Refused = %v", p.Refused)
	}

	clearRefusals(&cfg, tvKey)
	if len(cfg.LearnedRefusals) != 0 {
		t.Fatalf("clear left %v", cfg.LearnedRefusals)
	}
}

// --info lists what the device was learned to refuse, and names the refusal as
// the reason a stream is converted.
func TestInfoDescribesRefusals(t *testing.T) {
	prof := tclProfile()
	prof.Refused = map[string]time.Time{clayAudio: t0.Add(refusalTTL)}
	p := &Preparation{Info: clayfaceInfo(), Profile: prof, Codec: codecPlan(clayfaceInfo(), prof, false, 0, Fallback{})}
	if got := p.DescribeLearned(); got != "  -> learned: this TV refused aac 5.1 (retesting after Jan 3)\n" {
		t.Errorf("DescribeLearned = %q", got)
	}
	if got := p.DescribeCodec(); !strings.Contains(got, "audio aac (-> stereo, learned refusal)") {
		t.Errorf("DescribeCodec = %q", got)
	}
	if (&Preparation{Profile: tclProfile()}).DescribeLearned() != "" {
		t.Error("no refusals, no lines")
	}
}
