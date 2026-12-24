package service

import (
	"testing"
	"time"
)

// A lossy download capped by the plan (Deezer MP3 320) must stay "below" so a
// later upgrade finds it, even though it is what the plan allowed.
func TestQualityParamsLossyCappedIsBelow(t *testing.T) {
	fq := FileQuality{Codec: "mp3", Bitrate: 320, Level: 1}
	p := qualityParams(1, fq, "", 1, "deezer", "123", nil, time.Now())
	if p.WantedLevel != DefaultWantedLevel || p.Status != QualityBelow {
		t.Fatalf("wanted %d status %s, want %d below", p.WantedLevel, p.Status, DefaultWantedLevel)
	}
	hi := FileQuality{Codec: "flac", BitDepth: 24, SampleRate: 96000, Level: 3}
	if p := qualityParams(2, hi, "", 3, "qobuz", "9", nil, time.Now()); p.WantedLevel != 3 || p.Status != QualityOK {
		t.Fatalf("wanted %d status %s, want 3 ok", p.WantedLevel, p.Status)
	}
}
