package probe

import "testing"

// The fields stream signatures are built from (codec profile, pixel format,
// channels) are read from ffprobe's JSON. Canned from the Clayface release that
// the TCL refused (5.1 AAC LC, H.264 High 8-bit).
func TestParseReadsSignatureFields(t *testing.T) {
	out := []byte(`{
	  "streams": [
	    {"index": 0, "codec_name": "h264", "codec_type": "video", "profile": "High",
	     "pix_fmt": "yuv420p", "height": 1080, "disposition": {"default": 1}},
	    {"index": 1, "codec_name": "aac", "codec_type": "audio", "profile": "LC",
	     "channels": 6, "tags": {"language": "eng", "title": "English"}, "disposition": {"default": 1}}
	  ],
	  "format": {"duration": "6507.520000", "format_name": "matroska,webm"}
	}`)
	mi, err := parse(out, "/x/Clayface.mkv")
	if err != nil {
		t.Fatal(err)
	}
	if mi.VideoCodec != "h264" || mi.VideoProfile != "High" || mi.PixFmt != "yuv420p" || mi.Height != 1080 {
		t.Errorf("video = %q %q %q %d", mi.VideoCodec, mi.VideoProfile, mi.PixFmt, mi.Height)
	}
	if len(mi.Audio) != 1 {
		t.Fatalf("audio tracks = %d", len(mi.Audio))
	}
	if a := mi.Audio[0]; a.Codec != "aac" || a.Profile != "LC" || a.Channels != 6 {
		t.Errorf("audio = %+v", a)
	}
	if mi.Container != "matroska" {
		t.Errorf("container = %q", mi.Container)
	}
}
