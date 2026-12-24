package service

import (
	"os"
	"path/filepath"
	"testing"

	tag "go.senan.xyz/taglib"
)

// minimalFLAC returns a FLAC stream with only a STREAMINFO block: 44.1 kHz,
// 2 channels, 16 bits, one second. It has no audio frames; TagLib reads and
// writes its tags and properties all the same.
func minimalFLAC() []byte {
	b := []byte("fLaC")
	b = append(b, 0x80, 0, 0, 34)         // last metadata block, STREAMINFO, 34 bytes
	b = append(b, 0x10, 0x00, 0x10, 0x00) // min and max block size 4096
	b = append(b, 0, 0, 0, 0, 0, 0)       // min and max frame size unknown
	// 20 bits sample rate (44100), 3 bits channels-1, 5 bits bits-1, 36 bits samples
	const rate, samples = 44100, 44100
	v := uint64(rate)<<44 | uint64(1)<<41 | uint64(15)<<36 | uint64(samples)
	for i := 7; i >= 0; i-- {
		b = append(b, byte(v>>(8*uint(i))))
	}
	return append(b, make([]byte, 16)...) // MD5 unset
}

// writeFLAC creates a tagged FLAC file for tests, nothing downloaded.
func writeFLAC(t testing.TB, path string, tags map[string][]string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, minimalFLAC(), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := tag.WriteTags(path, tags, 0); err != nil {
		t.Fatalf("taglib cannot write tags: %v", err)
	}
}

func TestMinimalFLACIsReadable(t *testing.T) {
	p := filepath.Join(t.TempDir(), "a.flac")
	writeFLAC(t, p, map[string][]string{tag.ISRC: {"ISRC1"}, tag.Title: {"Song"}})
	tags, err := tag.ReadTags(p)
	if err != nil || tags[tag.ISRC][0] != "ISRC1" {
		t.Fatalf("tags=%v err=%v", tags, err)
	}
	props, err := tag.ReadProperties(p)
	if err != nil || props.SampleRate != 44100 || props.Channels != 2 {
		t.Fatalf("props=%+v err=%v", props, err)
	}
}
