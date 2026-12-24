package service

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	tag "go.senan.xyz/taglib"
)

// Quality levels, one scale for every source and format (see openapi.yaml):
//
//	0 lossy below 320 kbps          1 lossy 320 kbps
//	2 lossless, 16 bits up to 48 kHz
//	3 lossless above that, up to 96 kHz
//	4 lossless above 96 kHz
//
// Levels 1 to 4 are the levels Qobuz asks rip for; Deezer uses 0 to 2.
const (
	// DefaultWantedLevel is the level asked for the files that were already
	// in the library when quality was first recorded (what the app always asked).
	DefaultWantedLevel = 2
	maxLevel           = 4
)

// Quality statuses.
const (
	QualityOK           = "ok"
	QualityBelow        = "below"
	QualityMaxAvailable = "max_available"
	QualityUnknown      = "unknown"
)

var qualityStatuses = map[string]bool{QualityOK: true, QualityBelow: true, QualityMaxAvailable: true, QualityUnknown: true}

// FileQuality is what the header of an audio file says about its quality.
type FileQuality struct {
	Codec      string
	BitDepth   int // 0 = unknown (lossy formats)
	SampleRate int // Hz
	Channels   int
	Bitrate    int // kbit/s, 0 = unknown
	Duration   time.Duration
	Level      int
}

// levelOf places a file on the scale.
func levelOf(lossless bool, bitDepth, sampleRate, bitrate int) int {
	if !lossless {
		if bitrate >= 320 {
			return 1
		}
		return 0
	}
	switch {
	case sampleRate > 96000:
		return 4
	case bitDepth > 16 || sampleRate > 48000:
		return 3
	default:
		return 2
	}
}

// qualityStatus gives the status of a file. level < 0 means it could not be
// read. max is the best level the source offers (nil = not known).
func qualityStatus(level, wanted int, max *int) string {
	switch {
	case level < 0:
		return QualityUnknown
	case max != nil && level >= *max:
		return QualityMaxAvailable
	case max != nil:
		return QualityBelow
	case level >= wanted:
		return QualityOK
	default:
		return QualityBelow
	}
}

// ReadFileQuality reads the quality of an audio file. It opens the file read
// only and reads headers only.
func ReadFileQuality(path string) (FileQuality, error) {
	ext := strings.ToLower(filepath.Ext(path))
	if ext == ".flac" {
		return readFLAC(path)
	}
	props, err := tag.ReadProperties(path)
	if err != nil {
		return FileQuality{}, fmt.Errorf("error reading properties: %w", err)
	}
	fq := FileQuality{
		Codec: strings.TrimPrefix(ext, "."), SampleRate: int(props.SampleRate), Channels: int(props.Channels),
		Bitrate: int(props.Bitrate), Duration: props.Length,
	}
	switch ext {
	case ".wav", ".aiff", ".alac":
		// Uncompressed or lossless: the bit depth follows from the bitrate.
		fq.BitDepth = pcmBitDepth(int(props.Bitrate), int(props.SampleRate), int(props.Channels))
		fq.Level = levelOf(true, fq.BitDepth, fq.SampleRate, fq.Bitrate)
	default: // mp3, ogg, m4a...: judged by bitrate
		fq.Level = levelOf(false, 0, fq.SampleRate, fq.Bitrate)
	}
	return fq, nil
}

// pcmBitDepth guesses 16, 24 or 32 bits from the bitrate of PCM audio.
func pcmBitDepth(kbps, rate, channels int) int {
	if kbps <= 0 || rate <= 0 || channels <= 0 {
		return 16
	}
	bits := float64(kbps) * 1000 / float64(rate*channels)
	switch {
	case bits > 28:
		return 32
	case bits > 20:
		return 24
	default:
		return 16
	}
}

var errNotFLAC = errors.New("not a FLAC file")

// readFLAC reads STREAMINFO, the first metadata block of every FLAC file.
// Only the first bytes of the file are read.
func readFLAC(path string) (FileQuality, error) {
	f, err := os.Open(path)
	if err != nil {
		return FileQuality{}, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return FileQuality{}, err
	}

	var head [10]byte
	if _, err := io.ReadFull(f, head[:4]); err != nil {
		return FileQuality{}, errNotFLAC
	}
	if string(head[:3]) == "ID3" { // an ID3v2 tag may come before the stream
		if _, err := io.ReadFull(f, head[4:10]); err != nil {
			return FileQuality{}, errNotFLAC
		}
		size := int64(head[6]&0x7f)<<21 | int64(head[7]&0x7f)<<14 | int64(head[8]&0x7f)<<7 | int64(head[9]&0x7f)
		if _, err := f.Seek(10+size, io.SeekStart); err != nil {
			return FileQuality{}, errNotFLAC
		}
		if _, err := io.ReadFull(f, head[:4]); err != nil {
			return FileQuality{}, errNotFLAC
		}
	}
	if string(head[:4]) != "fLaC" {
		return FileQuality{}, errNotFLAC
	}
	// Walk the metadata blocks (at most a few) until STREAMINFO.
	for i := 0; i < 8; i++ {
		var bh [4]byte
		if _, err := io.ReadFull(f, bh[:]); err != nil {
			return FileQuality{}, errNotFLAC
		}
		last := bh[0]&0x80 != 0
		typ := bh[0] & 0x7f
		size := int64(bh[1])<<16 | int64(bh[2])<<8 | int64(bh[3])
		if typ != 0 {
			if last {
				break
			}
			if _, err := f.Seek(size, io.SeekCurrent); err != nil {
				return FileQuality{}, errNotFLAC
			}
			continue
		}
		if size < 34 {
			return FileQuality{}, errNotFLAC
		}
		var si [34]byte
		if _, err := io.ReadFull(f, si[:]); err != nil {
			return FileQuality{}, errNotFLAC
		}
		// Bytes 10..17: 20 bits rate, 3 bits channels-1, 5 bits bits-1, 36 bits samples.
		v := binary.BigEndian.Uint64(si[10:18])
		rate := int(v >> 44)
		bits := int(v>>36&0x1f) + 1
		channels := int(v>>41&0x7) + 1
		samples := int64(v & (1<<36 - 1))
		if rate == 0 {
			return FileQuality{}, errors.New("FLAC with no sample rate")
		}
		fq := FileQuality{Codec: "flac", BitDepth: bits, SampleRate: rate, Channels: channels}
		if samples > 0 {
			fq.Duration = time.Duration(samples) * time.Second / time.Duration(rate)
			if secs := fq.Duration.Seconds(); secs > 0 {
				fq.Bitrate = int(float64(info.Size()) * 8 / secs / 1000)
			}
		}
		fq.Level = levelOf(true, bits, rate, fq.Bitrate)
		return fq, nil
	}
	return FileQuality{}, errors.New("FLAC with no STREAMINFO")
}

// fileQualityOrError reads a file and tells why it could not be read.
func fileQualityOrError(path string) (FileQuality, string) {
	if _, err := os.Stat(path); err != nil {
		if os.IsNotExist(err) {
			return FileQuality{}, "file_missing"
		}
		return FileQuality{}, "unreadable_file: " + shorten(err.Error())
	}
	fq, err := ReadFileQuality(path)
	if err != nil {
		return FileQuality{}, "unreadable_file: " + shorten(err.Error())
	}
	return fq, ""
}

func shorten(s string) string {
	if len(s) > 200 {
		return s[:200]
	}
	return s
}
