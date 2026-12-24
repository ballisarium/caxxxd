package ytdlp

import (
	"bufio"
	"context"
	"crypto/md5"
	"encoding/binary"
	"errors"
	"fmt"
	"hash"
	"io"
	"math/bits"
	"os"
)

const (
	flacMark = "fLaC"

	flacDescription = 0
	flacPadding     = 1
	flacSeekTable   = 3
	flacCueSheet    = 5

	// flacHead is the mark, and the block that describes the sound.
	flacHead = 4 + 4 + 34

	longestFLACHeader = 16
	// largestFLACFrame is more than a frame can take: 65535 samples of 32 bits in
	// eight channels are 2.1 MB. No more of a clip than that is in memory.
	largestFLACFrame = 4 << 20
)

// flacSound is what the head of a FLAC says about it.
type flacSound struct {
	rate, channels, depth int
	largestBlock          int // samples in a frame
	samples               uint64
}

// isFLAC looks at the file and not at its name.
func isFLAC(path string) bool {
	file, err := os.Open(path)
	if err != nil {
		return false
	}
	defer file.Close()
	mark := make([]byte, len(flacMark))
	_, err = io.ReadFull(file, mark)
	return err == nil && string(mark) == flacMark
}

// correctFLAC writes the last length seconds of a clip into out as a recording of its
// own, and reports whether that changed anything.
//
// A stream copy leaves the clip with the head of the whole item, so players show
// that length, and with frames that are numbered from where they were cut out.
// Another copy would not help. The sound inside the frames is not touched.
func (t Trimmer) correctFLAC(ctx context.Context, path string, out *os.File, length float64) (bool, error) {
	in, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer in.Close()

	sound, changed, err := renumberFLAC(ctx, in, out, length)
	if err != nil || !changed {
		return false, err
	}
	sum, err := t.decodeFLAC(ctx, out.Name(), sound)
	if err != nil {
		return false, err
	}
	_, err = out.WriteAt(sum, flacHead-md5.Size)
	return true, err
}

func renumberFLAC(ctx context.Context, in io.ReadSeeker, out *os.File, length float64) (sound flacSound, changed bool, err error) {
	reader := bufio.NewReaderSize(in, largestFLACFrame)
	head, err := copyFLACHead(reader, bufio.NewWriter(io.Discard))
	if err != nil {
		return sound, false, err
	}
	sound = readFLACSound(head[8:])
	var first, whole uint64
	err = eachFLACFrame(ctx, reader, func(frame []byte, header flacHeader) {
		if whole == 0 {
			first = header.number
		}
		whole += header.samples
	})
	if err != nil {
		return sound, false, err
	}

	// The end is known to a frame, and so is the start that is counted back from it.
	early := max(trimSlack, float64(sound.largestBlock)/float64(sound.rate))
	start := float64(whole) - (length+early)*float64(sound.rate)

	if _, err := in.Seek(0, io.SeekStart); err != nil {
		return sound, false, err
	}
	reader.Reset(in)
	writer := bufio.NewWriter(out) // It keeps an error until Flush.
	if _, err := copyFLACHead(reader, writer); err != nil {
		return sound, false, err
	}
	var (
		frames, read, samples uint64
		smallest, largest     int
		fresh                 []byte
	)
	err = eachFLACFrame(ctx, reader, func(frame []byte, header flacHeader) {
		read += header.samples
		if float64(read) < start {
			return
		}
		number := frames
		if header.countsSamples {
			number = samples
		}
		fresh = append(fresh[:0], frame[:4]...)
		fresh = appendFLACNumber(fresh, number)
		fresh = append(fresh, frame[4+header.numberLength:header.length-1]...)
		fresh = append(fresh, crc8(fresh))
		body := frame[header.length : len(frame)-2]
		sum := crc16(crc16(0, fresh), body)
		writer.Write(fresh)
		writer.Write(body)
		writer.Write([]byte{byte(sum >> 8), byte(sum)})

		size := len(fresh) + len(body) + 2
		if frames == 0 || size < smallest {
			smallest = size
		}
		largest = max(largest, size)
		frames++
		samples += header.samples
	})
	if err != nil {
		return sound, false, err
	}
	if first == 0 && samples == whole && samples == sound.samples {
		return sound, false, nil
	}
	if err := writer.Flush(); err != nil {
		return sound, false, err
	}

	// An MD5 of zeros says that it is not known.
	sound.samples = samples
	description := head[8:]
	putUint24(description[4:], smallest)
	putUint24(description[7:], largest)
	description[13] = description[13]&0xF0 | byte(samples>>32)
	binary.BigEndian.PutUint32(description[14:], uint32(samples))
	clear(description[18:])
	_, err = out.WriteAt(head, 0)
	return sound, true, err
}

func readFLACSound(description []byte) flacSound {
	packed := binary.BigEndian.Uint64(description[10:])
	return flacSound{
		largestBlock: int(binary.BigEndian.Uint16(description[2:])),
		rate:         int(packed >> 44),
		channels:     int(packed>>41&0x07) + 1,
		depth:        int(packed>>36&0x1F) + 1,
		samples:      packed & (1<<36 - 1),
	}
}

// copyFLACHead copies what comes ahead of the sound, and returns its description. A
// table of places in the whole item is of no use to a clip, and its room is left empty.
func copyFLACHead(reader *bufio.Reader, writer *bufio.Writer) ([]byte, error) {
	head := make([]byte, flacHead)
	if _, err := io.ReadFull(reader, head); err != nil {
		return nil, err
	}
	if string(head[:4]) != flacMark || head[4]&0x7F != flacDescription || uint24(head[5:]) != flacHead-8 || readFLACSound(head[8:]).rate == 0 {
		return nil, errors.New("the sound is not described")
	}
	writer.Write(head)
	for last := head[4]&0x80 != 0; !last; {
		block := make([]byte, 4)
		if _, err := io.ReadFull(reader, block); err != nil {
			return nil, err
		}
		last = block[0]&0x80 != 0
		kind, size := block[0]&0x7F, uint24(block[1:])
		if kind == flacSeekTable || kind == flacCueSheet {
			block[0] = block[0]&0x80 | flacPadding
			writer.Write(block)
			writer.Write(make([]byte, size))
			if _, err := reader.Discard(size); err != nil {
				return nil, err
			}
			continue
		}
		writer.Write(block)
		if _, err := io.CopyN(writer, reader, int64(size)); err != nil {
			return nil, err
		}
	}
	return head, nil
}

// decodeFLAC plays a clip through ffmpeg, which compares the checksums, and returns
// the MD5 of its sound. The head is right only when all it announces is there.
func (t Trimmer) decodeFLAC(ctx context.Context, path string, sound flacSound) ([]byte, error) {
	samples, known := map[int]string{8: "s8", 16: "s16le", 24: "s24le", 32: "s32le"}[sound.depth]
	width := sound.depth / 8
	if !known {
		samples, width = "s32le", 4
	}
	played := &playedSound{Hash: md5.New()}
	output, err := runFFmpeg(ctx, t.Binary, nil, played, []string{
		"-hide_banner",
		"-loglevel", "error",
		"-xerror",
		"-err_detect", "crccheck+explode",
		"-i", path,
		"-map", "0:a:0",
		"-c:a", "pcm_" + samples,
		"-f", samples,
		"pipe:1",
	})
	if err != nil {
		if detail := sanitize(string(output)); detail != "" {
			return nil, fmt.Errorf("the copy does not play: %s: %w", detail, err)
		}
		return nil, fmt.Errorf("the copy does not play: %w", err)
	}
	if played.size != sound.samples*uint64(sound.channels*width) {
		return nil, errors.New("the copy does not hold all of the sound")
	}
	if !known {
		// The sum is made of samples in their own depth, which ffmpeg does not give.
		return make([]byte, md5.Size), nil
	}
	return played.Sum(nil), nil
}

type playedSound struct {
	hash.Hash
	size uint64
}

func (s *playedSound) Write(data []byte) (int, error) {
	s.size += uint64(len(data))
	return s.Hash.Write(data)
}

// flacHeader is what a frame says about itself.
type flacHeader struct {
	// stream holds what does not change from one frame to the next.
	stream        [3]byte
	countsSamples bool // The number is that of a sample and not that of a frame.
	number        uint64
	numberLength  int
	samples       uint64
	length        int
}

// eachFLACFrame goes through the frames of a file up to its end.
func eachFLACFrame(ctx context.Context, reader *bufio.Reader, do func(frame []byte, header flacHeader)) error {
	for last := false; !last; {
		if err := ctx.Err(); err != nil {
			return err
		}
		frame, header, isLast, err := peekFLACFrame(reader)
		if err != nil {
			return err
		}
		do(frame, header)
		last = isLast
		if _, err := reader.Discard(len(frame)); err != nil {
			return err
		}
	}
	return nil
}

// peekFLACFrame finds the next frame and leaves it in the reader.
//
// Nothing says how long a frame is. It ends where its checksum comes out right and
// another one of the same stream begins, or the file ends. Some files have a tag for
// MP3 players there, which is left out. Anything else means that sound is damaged.
func peekFLACFrame(reader *bufio.Reader) (frame []byte, header flacHeader, last bool, err error) {
	window, err := reader.Peek(longestFLACHeader)
	if err != nil && err != io.EOF {
		return nil, header, false, err
	}
	header, ok := parseFLACHeader(window)
	if !ok {
		return nil, header, false, errors.New("there is no sound where it should be")
	}

	at, sum := header.length, crc16(0, window[:header.length])
	for size := 1 << 14; size <= largestFLACFrame; size *= 2 {
		window, err := reader.Peek(size)
		if err != nil && err != io.EOF {
			return nil, header, false, err
		}
		ended := err == io.EOF
		end := len(window)
		if !ended {
			end -= longestFLACHeader
		}
		for ; at < end; at++ {
			if sum == 0 && at >= header.length+2 {
				if next, ok := parseFLACHeader(window[at:]); ok && next.stream == header.stream {
					return window[:at], header, false, nil
				}
				if ended && isTrailingTag(window[at:]) {
					return window[:at], header, true, nil
				}
			}
			sum = sum<<8 ^ crc16Table[byte(sum>>8)^window[at]]
		}
		if ended {
			if sum != 0 || at < header.length+2 {
				break
			}
			return window[:at], header, true, nil
		}
	}
	return nil, header, false, errors.New("a part of the sound is damaged")
}

// isTrailingTag knows ID3v1, which is always the last 128 bytes, and APE.
func isTrailingTag(data []byte) bool {
	return len(data) == 128 && string(data[:3]) == "TAG" || len(data) > 8 && string(data[:8]) == "APETAGEX"
}

func parseFLACHeader(data []byte) (header flacHeader, ok bool) {
	if len(data) < 6 || data[0] != 0xFF || data[1]&0xFE != 0xF8 || data[3]&0x01 != 0 {
		return header, false
	}
	block, rate, channels := data[2]>>4, data[2]&0x0F, data[3]>>4
	if block == 0 || rate == 0x0F || channels > 10 {
		return header, false
	}
	header.stream = [3]byte{data[1], rate, data[3] & 0x0E}
	header.countsSamples = data[1]&1 == 1

	// The number is written the way UTF-8 writes a character.
	header.numberLength = 1
	header.number = uint64(data[4])
	if ones := bits.LeadingZeros8(^data[4]); ones > 0 {
		if ones == 1 || ones == 8 || len(data) < 4+ones {
			return header, false
		}
		header.numberLength = ones
		header.number = uint64(data[4] & (0x7F >> ones))
		for _, next := range data[5 : 4+ones] {
			if next&0xC0 != 0x80 {
				return header, false
			}
			header.number = header.number<<6 | uint64(next&0x3F)
		}
	}

	at := 4 + header.numberLength
	header.length = at + 1
	switch block {
	case 6:
		header.length++
	case 7:
		header.length += 2
	}
	switch rate {
	case 12:
		header.length++
	case 13, 14:
		header.length += 2
	}
	if len(data) < header.length || crc8(data[:header.length-1]) != data[header.length-1] {
		return header, false
	}
	switch {
	case block == 1:
		header.samples = 192
	case block <= 5:
		header.samples = 576 << (block - 2)
	case block == 6:
		header.samples = uint64(data[at]) + 1
	case block == 7:
		header.samples = uint64(binary.BigEndian.Uint16(data[at:])) + 1
	default:
		header.samples = 256 << (block - 8)
	}
	return header, true
}

func appendFLACNumber(data []byte, number uint64) []byte {
	if number < 0x80 {
		return append(data, byte(number))
	}
	// Each byte that follows takes six bits, and one from the first byte.
	length := 2
	for number >= 1<<(5*length+1) {
		length++
	}
	data = append(data, byte(uint16(0xFF00)>>length)|byte(number>>(6*(length-1))))
	for left := length - 2; left >= 0; left-- {
		data = append(data, 0x80|byte(number>>(6*left))&0x3F)
	}
	return data
}

func uint24(data []byte) int {
	return int(data[0])<<16 | int(data[1])<<8 | int(data[2])
}

func putUint24(data []byte, value int) {
	data[0], data[1], data[2] = byte(value>>16), byte(value>>8), byte(value)
}

var crc8Table, crc16Table = crcTables()

func crcTables() (short [256]byte, long [256]uint16) {
	for i := range 256 {
		a, b := byte(i), uint16(i)<<8
		for range 8 {
			a, b = a<<1^a>>7*0x07, b<<1^b>>15*0x8005
		}
		short[i], long[i] = a, b
	}
	return short, long
}

func crc8(data []byte) (sum byte) {
	for _, value := range data {
		sum = crc8Table[sum^value]
	}
	return sum
}

func crc16(sum uint16, data []byte) uint16 {
	for _, value := range data {
		sum = sum<<8 ^ crc16Table[byte(sum>>8)^value]
	}
	return sum
}
