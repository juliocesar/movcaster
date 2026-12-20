package transcode

import (
	"strings"
	"testing"
	"time"

	"github.com/juliocesar/movcaster/internal/engine"
	"github.com/juliocesar/movcaster/internal/probe"
)

// clayface is the file the TCL refused: H.264 High 1080p in MKV with one 5.1
// AAC-LC track.
func clayface() *probe.MediaInfo {
	return &probe.MediaInfo{
		Container: "matroska", VideoCodec: "h264", VideoProfile: "High", PixFmt: "yuv420p", Height: 1080,
		AudioCodec: "aac", AudioChannels: 6,
		Audio: []probe.AudioTrack{{AudioIndex: 0, Codec: "aac", Profile: "LC", Channels: 6}},
	}
}

// tclProfile is the TCL's probed profile: matroska, h264, aac all accepted, 5.1
// re-encodes allowed.
func tclProfile(refused ...string) engine.Profile {
	p := engine.Profile{
		Containers:             set("matroska", "mp4", "webm"),
		VideoCodecs:            set("h264", "hevc"),
		AudioCodecs:            set("aac", "ac3", "eac3"),
		TranscodeAudio:         "aac",
		TranscodeAudioChannels: 6,
	}
	if len(refused) > 0 {
		p.Refused = map[string]time.Time{}
		for _, s := range refused {
			p.Refused[s] = time.Now().Add(time.Hour)
		}
	}
	return p
}

func TestSignatures(t *testing.T) {
	mi := clayface()
	if got := SourceAudioSig(mi, 0); got != "audio:aac/LC/6ch" {
		t.Errorf("audio sig = %q", got)
	}
	if got := SourceVideoSig(mi); got != "video:h264/High/yuv420p/1080" {
		t.Errorf("video sig = %q", got)
	}
	if got := DescribeSig("audio:aac/LC/6ch"); got != "aac 5.1" {
		t.Errorf("describe audio = %q", got)
	}
	if got := DescribeSig("video:hevc/Main 10/yuv420p10le/2160"); got != "hevc Main 10 10-bit 2160p" {
		t.Errorf("describe video = %q", got)
	}
	if SourceAudioSig(&probe.MediaInfo{}, 0) != "" || SourceVideoSig(nil) != "" {
		t.Error("an unknown stream has no signature")
	}
}

func TestNeedsHonorsRefusals(t *testing.T) {
	ac3 := &probe.MediaInfo{Container: "mp4", VideoCodec: "h264", AudioCodec: "ac3", AudioChannels: 6,
		Audio: []probe.AudioTrack{{Codec: "ac3", Channels: 6}}}

	cases := []struct {
		name         string
		mi           *probe.MediaInfo
		p            engine.Profile
		wantA, wantV bool
		wantCh       int
		wantRefA     string
		wantRefV     string
	}{
		{"unrefused 5.1 aac copies", clayface(), tclProfile(), false, false, 0, "", ""},
		{"refused 5.1 aac re-encodes to stereo", clayface(), tclProfile("audio:aac/LC/6ch"), true, false, 2, "audio:aac/LC/6ch", ""},
		{"refused ac3 5.1 goes to 5.1 aac", ac3, tclProfile("audio:ac3//6ch"), true, false, 6, "audio:ac3//6ch", ""},
		{"refused ac3 5.1 and refused 5.1 aac goes to stereo", ac3, tclProfile("audio:ac3//6ch", "audio:aac/LC/6ch"), true, false, 2, "audio:ac3//6ch", ""},
		{"refused video re-encodes video", clayface(), tclProfile("video:h264/High/yuv420p/1080"), false, true, 0, "", "video:h264/High/yuv420p/1080"},
		{"a refusal of another kind of stream changes nothing", clayface(), tclProfile("video:h264/High/yuv420p10le/1080"), false, false, 0, "", ""},
	}
	for _, c := range cases {
		got := Needs(c.mi, c.p, 0)
		if got.Audio != c.wantA || got.Video != c.wantV || (c.wantA && got.AudioChannels != c.wantCh) ||
			got.RefusedAudio != c.wantRefA || got.RefusedVideo != c.wantRefV {
			t.Errorf("%s: Needs = %+v", c.name, got)
		}
	}

	// Codec reasons drop a refused multichannel re-encode to stereo too, and say so.
	eac3 := &probe.MediaInfo{Container: "mp4", VideoCodec: "h264", AudioCodec: "eac3", AudioChannels: 6}
	p := tclProfile("audio:aac/LC/6ch")
	p.AudioCodecs = set("aac")
	got := Needs(eac3, p, 0)
	if !got.Audio || got.AudioChannels != 2 || got.RefusedAudio != "audio:aac/LC/6ch" {
		t.Errorf("eac3 on a refused-5.1 device: %+v", got)
	}
	if args := strings.Join(Args("in.mkv", 0, p, got, 0), " "); !strings.Contains(args, "-ac 2") {
		t.Errorf("args %s, want -ac 2", args)
	}
}

func TestDeliveredSigs(t *testing.T) {
	mi := clayface()
	p := tclProfile()
	cases := []struct {
		name         string
		plan         Plan
		wantA, wantV string
	}{
		{"direct play delivers the source", Plan{}, "audio:aac/LC/6ch", "video:h264/High/yuv420p/1080"},
		{"remux copies the source", Plan{Remux: true}, "audio:aac/LC/6ch", "video:h264/High/yuv420p/1080"},
		{"stereo re-encode is safe", Plan{Audio: true, AudioChannels: 2}, "", "video:h264/High/yuv420p/1080"},
		{"5.1 re-encode is ours", Plan{Audio: true, AudioChannels: 6}, "audio:aac/LC/6ch", "video:h264/High/yuv420p/1080"},
		{"video re-encode is safe", Plan{Video: true}, "audio:aac/LC/6ch", ""},
	}
	for _, c := range cases {
		a, v := DeliveredSigs(mi, p, c.plan, 0)
		if a != c.wantA || v != c.wantV {
			t.Errorf("%s: got %q %q", c.name, a, v)
		}
	}
}
