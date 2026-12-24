package ytdlp_test

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/binary"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"unicode/utf8"

	"github.com/ballisarium/caxxxd/internal/domain"
	"github.com/ballisarium/caxxxd/internal/ytdlp"
)

// flacRecording is sound at 48 kHz that is written without any compression, which
// takes no more than the layout of a FLAC.
type flacRecording struct {
	channels, depth int
	blocks          []int // samples in each frame
	variable        bool
}

// file writes the recording from one of its frames on. Cut out by a stream copy it
// keeps the head and the numbers of the whole, and alone it has its own.
func (r flacRecording) file(from int, alone bool) []byte {
	depthCode := map[int]byte{16: 4, 24: 6}[r.depth]
	var sound bytes.Buffer
	sum := md5.New()
	sample, samples, first, smallest, largest := 0, 0, 0, 0, 0
	for index, block := range r.blocks {
		if index == from {
			first = sample
		}
		described := !alone || index >= from
		frame := []byte{0xFF, 0xF8, 7<<4 | 10, byte(r.channels-1)<<4 | depthCode<<1}
		number := index
		if alone {
			number -= from
		}
		if r.variable {
			frame[1]++
			number = sample
			if alone {
				number -= first
			}
		}
		if described {
			frame = utf8.AppendRune(frame, rune(number))
		}
		frame = binary.BigEndian.AppendUint16(frame, uint16(block-1))
		frame = append(frame, byte(flacChecksum(frame, 8, 0x07)))
		value := func(at, channel int) uint32 { return uint32(at*2654435761+channel*40503) >> 7 }
		for channel := range r.channels {
			frame = append(frame, 0x02)
			for at := sample; at < sample+block; at++ {
				frame = append(frame, binary.BigEndian.AppendUint32(nil, value(at, channel))[4-r.depth/8:]...)
			}
		}
		frame = binary.BigEndian.AppendUint16(frame, uint16(flacChecksum(frame, 16, 0x8005)))
		if index >= from {
			sound.Write(frame)
		}
		if described {
			for at := sample; at < sample+block; at++ {
				for channel := range r.channels {
					sum.Write(binary.LittleEndian.AppendUint32(nil, value(at, channel))[:r.depth/8])
				}
			}
			samples += block
			largest = max(largest, len(frame))
			if smallest == 0 || len(frame) < smallest {
				smallest = len(frame)
			}
		}
		sample += block
	}

	description := binary.BigEndian.AppendUint16(nil, 4096)
	description = binary.BigEndian.AppendUint16(description, 4096)
	description = append(description, byte(smallest>>16), byte(smallest>>8), byte(smallest))
	description = append(description, byte(largest>>16), byte(largest>>8), byte(largest))
	description = binary.BigEndian.AppendUint64(description,
		48000<<44|uint64(r.channels-1)<<41|uint64(r.depth-1)<<36|uint64(samples))
	description = sum.Sum(description)

	seekTable, places := byte(3), bytes.Repeat([]byte{7}, 18)
	if alone {
		seekTable, places = 1, make([]byte, 18)
	}
	picture := []byte("\x00\x00\x00\x03\x00\x00\x00\x09image/png\x00\x00\x00\x00\x00\x00\x00\x01\x00\x00\x00\x01\x00\x00\x00\x18\x00\x00\x00\x00\x00\x00\x00\x04abcd")
	file := []byte("fLaC")
	for _, block := range []struct {
		kind byte
		data []byte
	}{
		{0, description},
		{seekTable, places},
		{4, []byte("\x00\x00\x00\x00\x01\x00\x00\x00\x07\x00\x00\x00TITLE=a")},
		{0x80 | 6, picture},
	} {
		file = append(file, block.kind, 0, 0, byte(len(block.data)))
		file = append(file, block.data...)
	}
	return append(file, sound.Bytes()...)
}

func flacChecksum(data []byte, width int, polynomial uint32) (sum uint32) {
	for _, value := range data {
		sum ^= uint32(value) << (width - 8)
		for range 8 {
			sum <<= 1
			if sum>>width&1 == 1 {
				sum ^= 1<<width | polynomial
			}
		}
	}
	return sum
}

func flacBlocks(count int, sizes ...int) (blocks []int) {
	for index := range count {
		blocks = append(blocks, sizes[index%len(sizes)])
	}
	return blocks
}

func writeFLACClip(t *testing.T, content []byte) string {
	t.Helper()
	for _, tool := range []string{"ffmpeg", "ffprobe"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s is not installed", tool)
		}
	}
	path := filepath.Join(t.TempDir(), "clip.flac")
	if err := os.WriteFile(path, content, 0o600); err != nil {
		t.Fatalf("write the clip: %v", err)
	}
	return path
}

func TestTrimmerMakesARecordingOfItsOwnOutOfAFLACClip(t *testing.T) {
	tests := []struct {
		name      string
		recording flacRecording
		from      int
		want      int // the first frame that stays
		seconds   int64
	}{
		{"16 bits in stereo", flacRecording{channels: 2, depth: 16, blocks: flacBlocks(60, 4096)}, 12, 12, 4},
		{"sound ahead of the start", flacRecording{channels: 1, depth: 16, blocks: flacBlocks(60, 4096)}, 12, 35, 2},
		{"24 bits in eight channels", flacRecording{channels: 8, depth: 24, blocks: flacBlocks(24, 4096)}, 12, 12, 1},
		// No frame begins at 55296 to 57343, which AppendRune does not write.
		{"frames of any length", flacRecording{channels: 2, depth: 24, blocks: flacBlocks(60, 4096, 1000, 3104), variable: true}, 24, 24, 2},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			path := writeFLACClip(t, test.recording.file(test.from, false))
			section := domain.TimeRange{Start: 30, End: 30 + test.seconds}
			if err := (ytdlp.Trimmer{}).Trim(context.Background(), path, section); err != nil {
				t.Fatalf("Trim: %v", err)
			}
			got, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("read the clip: %v", err)
			}
			if want := test.recording.file(test.want, true); !bytes.Equal(got, want) {
				t.Fatalf("the clip of %d bytes differs from the %d of the same sound recorded alone", len(got), len(want))
			}
		})
	}
}

func TestTrimmerKeepsADamagedFLACClip(t *testing.T) {
	content := flacRecording{channels: 2, depth: 16, blocks: flacBlocks(30, 4096)}.file(12, false)
	// The mark of a frame in the middle. What comes before it is a good file.
	frame := bytes.Index(content[len(content)/2:], []byte{0xFF, 0xF8, 7<<4 | 10})
	content[len(content)/2+frame] = 0
	path := writeFLACClip(t, content)
	if err := (ytdlp.Trimmer{}).Trim(context.Background(), path, domain.TimeRange{Start: 30, End: 31}); err == nil {
		t.Fatal("Trim succeeded, want a failure")
	}
	if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, content) {
		t.Fatalf("the clip was changed: %v", err)
	}
	if entries, err := os.ReadDir(filepath.Dir(path)); err != nil || len(entries) != 1 {
		t.Fatalf("the folder has %d files, want the clip alone: %v", len(entries), err)
	}
}
