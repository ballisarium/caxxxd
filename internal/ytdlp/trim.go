package ytdlp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/ballisarium/caxxxd/internal/domain"
	"github.com/ballisarium/caxxxd/internal/process"
)

const trimWaitGrace = 5 * time.Second

// trimSlack is how many seconds ahead of its start a clip may carry. Packets do
// not end on the second, and a file is not written again for a few of them.
const trimSlack = 0.1

// mp3Skip is how many samples more an MP3 gets ahead of its start. ffmpeg writes
// into the head of a copy that a player has to leave out that many.
const mp3Skip = 4096

// Trimmer finishes a section that yt-dlp has already downloaded.
//
// yt-dlp ends a section where it was asked to, but a stream copied from the
// middle of a file begins at a point the site has an index for, and that can be
// seconds early. How early differs between streams, so what is left to do is
// drop the part that comes before the clip. This pass only reads the short
// local result; -c copy keeps the audio and video codecs untouched.
type Trimmer struct {
	Binary string
	Probe  string
}

// Trim replaces the downloaded section with a copy that begins where the clip
// does, or leaves it alone when it already does. Keeping the temporary file in
// the input directory makes the final rename atomic on the same filesystem.
func (t Trimmer) Trim(ctx context.Context, path string, section domain.TimeRange) error {
	if err := section.Validate(); err != nil {
		return fmt.Errorf("invalid section: %w", err)
	}
	if path == "" {
		return errors.New("ffmpeg could not finalize clipped file: output path is empty")
	}

	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("ffmpeg could not finalize clipped file: %w", err)
	}
	if info.IsDir() {
		return errors.New("ffmpeg could not finalize clipped file: output path is a directory")
	}

	if err := t.trim(ctx, path, info.Mode().Perm(), float64(section.End-section.Start)); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return err
	}
	return nil
}

func (t Trimmer) trim(ctx context.Context, path string, mode os.FileMode, length float64) error {
	if isFLAC(path) {
		return replaceFile(ctx, path, mode, func(out *os.File) (bool, error) {
			changed, err := t.correctFLAC(ctx, path, out, length)
			if err != nil {
				return false, fmt.Errorf("the clip is saved, but its length could not be corrected: %w", err)
			}
			return changed, nil
		})
	}

	video, err := t.hasVideo(ctx, path)
	if err != nil {
		return fmt.Errorf("ffprobe could not inspect clipped streams: %w", err)
	}
	was, err := t.span(ctx, path)
	if err != nil {
		return fmt.Errorf("ffprobe could not inspect clipped file: %w", err)
	}
	start, err := t.clipStart(ctx, path, video, was, length)
	if err != nil {
		return fmt.Errorf("ffprobe could not inspect clipped file: %w", err)
	}
	if start-(was.first-was.zero) < trimSlack {
		return nil
	}
	if strings.EqualFold(filepath.Ext(path), ".mp3") && was.rate > 0 {
		start -= mp3Skip / was.rate
	}

	return replaceFile(ctx, path, mode, func(out *os.File) (bool, error) {
		picture := soundCover(path, video)
		err := t.copyFrom(ctx, path, out.Name(), video, was, start, picture)
		if err != nil && ctx.Err() == nil && len(picture.output) > 0 {
			// The sound matters more than its cover.
			err = t.copyFrom(ctx, path, out.Name(), video, was, start, cover{})
		}
		return err == nil, err
	})
}

// replaceFile puts a new file in the place of an old one in a single step, once it is
// complete. Without a change or after an error the old one stays.
func replaceFile(ctx context.Context, path string, mode os.FileMode, write func(out *os.File) (changed bool, err error)) error {
	temporary, err := temporaryTrimFile(path)
	if err != nil {
		return fmt.Errorf("ffmpeg could not create a temporary clip: %w", err)
	}
	defer os.Remove(temporary.Name())
	defer temporary.Close()

	if changed, err := write(temporary); err != nil || !changed {
		return err
	}
	if err := temporary.Close(); err != nil {
		return fmt.Errorf("ffmpeg could not finalize clipped file: %w", err)
	}
	if err := os.Chmod(temporary.Name(), mode); err != nil {
		return fmt.Errorf("ffmpeg could not preserve clip permissions: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := os.Rename(temporary.Name(), path); err != nil {
		return fmt.Errorf("ffmpeg could not replace clipped file: %w", err)
	}
	return nil
}

// copyFrom copies a file from start on, and makes sure that all of it arrived.
func (t Trimmer) copyFrom(ctx context.Context, path, copied string, video bool, was span, start float64, picture cover) error {
	// The cover of a sound file counts as a video stream, which containers such as
	// Ogg do not accept. It comes along in its own way.
	stream, streams := "a:0", "0:a:0"
	if video {
		stream, streams = "V:0", "0"
	}

	// Only sound is ever dropped. A picture already begins at a keyframe, and
	// -ss can miss that one where pictures are stored in another order than they
	// are shown in, and then drops everything up to the next.
	//
	// ffmpeg gives up on learning about a stream that is not there in the first
	// seconds of a file, and then mixes up the order of its pictures. Sound can
	// come in much earlier than that, so it is told to look further.
	args := []string{
		"-y",
		"-hide_banner",
		"-loglevel", "error",
		"-analyzeduration", "1000M",
		"-probesize", "100M",
		"-i", path,
	}
	args = append(args, picture.input...)
	args = append(args, "-map", streams)
	args = append(args, picture.output...)
	args = append(args,
		"-c", "copy",
		"-bsf:a", fmt.Sprintf("noise=drop='lt((pts+duration)*tb,%.3f)'", start)+picture.filter,
		"-avoid_negative_ts", "make_zero",
		copied,
	)
	output, err := runFFmpeg(ctx, t.Binary, strings.NewReader(picture.tags), nil, args)
	if err != nil {
		if detail := sanitize(string(output)); detail != "" {
			return fmt.Errorf("ffmpeg could not finalize clipped file: %s: %w", detail, err)
		}
		return fmt.Errorf("ffmpeg could not finalize clipped file: %w", err)
	}

	// ffmpeg reports success for a file it had nothing to put into.
	if _, err := t.firstPacket(ctx, copied, stream); err != nil {
		return fmt.Errorf("ffmpeg could not finalize clipped file: the copy cannot be read: %w", err)
	}
	is, err := t.span(ctx, copied)
	if err != nil {
		return fmt.Errorf("ffmpeg could not finalize clipped file: the copy cannot be read: %w", err)
	}
	if is.end-is.first < was.end-was.zero-start-trimSlack {
		return errors.New("ffmpeg could not finalize clipped file: the copy is shorter than the clip")
	}
	return nil
}

// cover is how a copy of a sound file is told to keep the picture.
type cover struct {
	tags   string // for the standard input of ffmpeg
	input  []string
	output []string
	filter string
}

func soundCover(path string, video bool) cover {
	if video {
		return cover{}
	}
	switch strings.ToLower(filepath.Ext(path)) {
	case ".opus", ".ogg", ".oga":
		picture := oggPicture(path)
		if picture == "" {
			return cover{}
		}
		return cover{
			tags:   ";FFMETADATA1\n" + pictureTag + "=" + tagEscapes.Replace(picture) + "\n",
			input:  []string{"-f", "ffmetadata", "-i", "pipe:0"},
			output: []string{"-map_metadata:s:a:0", "0:s:a:0", "-map_metadata:g", "1:g"},
		}
	case ".mp3", ".m4a":
		// A picture is there from zero on, so the sound has to be moved there first.
		return cover{output: []string{"-map", "0:v?"}, filter: ",setts=ts=TS-STARTPTS"}
	}
	return cover{}
}

// tagEscapes marks what has a meaning of its own in a file of tags.
var tagEscapes = strings.NewReplacer(`\`, `\\`, "=", `\=`, ";", `\;`, "#", `\#`, "\n", "\\\n")

const (
	opusTags   = "OpusTags"
	vorbisTags = "\x03vorbis"
	pictureTag = "METADATA_BLOCK_PICTURE"
	// mostTags is far more than a file with a cover has.
	mostTags = 64 << 20
)

// oggPicture is the cover of an Ogg file as it is written in there, or nothing.
//
// ffmpeg takes the tag for a stream of video when it reads one, and has no way to
// write that stream back.
func oggPicture(path string) string {
	file, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer file.Close()

	// The tags are the second packet. A page lists the sizes of what is in it, and
	// a size of 255 says that the packet goes on.
	reader := bufio.NewReader(io.LimitReader(file, mostTags))
	var tags []byte
	for packet := 0; packet < 2; {
		page := make([]byte, 27)
		if _, err := io.ReadFull(reader, page); err != nil || string(page[:4]) != "OggS" {
			return ""
		}
		sizes := make([]byte, page[26])
		if _, err := io.ReadFull(reader, sizes); err != nil {
			return ""
		}
		for _, size := range sizes {
			part := make([]byte, size)
			if _, err := io.ReadFull(reader, part); err != nil {
				return ""
			}
			if packet == 1 {
				tags = append(tags, part...)
			}
			if size < 255 {
				packet++
			}
		}
	}

	return pictureOf(bytes.TrimPrefix(bytes.TrimPrefix(tags, []byte(opusTags)), []byte(vorbisTags)))
}

// pictureOf goes through a list of tags. Each has its length in front of it.
func pictureOf(tags []byte) string {
	next := func() string {
		if len(tags) < 4 || uint64(binary.LittleEndian.Uint32(tags)) > uint64(len(tags)-4) {
			tags = nil
			return ""
		}
		end := 4 + int(binary.LittleEndian.Uint32(tags))
		text := string(tags[4:end])
		tags = tags[end:]
		return text
	}
	next() // The name of the encoder. The number of tags comes after it.
	if len(tags) < 4 {
		return ""
	}
	for tags = tags[4:]; len(tags) > 0; {
		if name, value, _ := strings.Cut(next(), "="); strings.EqualFold(name, pictureTag) {
			return value
		}
	}
	return ""
}

// clipStart is where the clip begins on the clock ffmpeg gives the file, in
// seconds.
//
// The end is the point known to be right, so the start asked for is counted back
// from it. A decoder can need a packet or two before the sound is right, so the
// clip begins a moment ahead: the first word matters more than a tenth of a
// second of what came before it.
//
// A picture begins at the keyframe before that. The pictures in between have to
// stay, since the rest cannot be decoded without them, but sound from before the
// keyframe has nothing to go with. An MP4 cut straight from the site hides those
// pictures by giving them negative timestamps, and is exact as it is. Where the
// picture comes in later than the start, the video itself opens with sound.
func (t Trimmer) clipStart(ctx context.Context, path string, video bool, whole span, length float64) (float64, error) {
	asked := whole.end - length
	if video {
		picture, err := t.firstPacket(ctx, path, "V:0")
		if err != nil {
			return 0, err
		}
		if picture < asked+trimSlack {
			return picture - whole.zero, nil
		}
	}
	return asked - whole.zero - trimSlack, nil
}

// firstPacket is the timestamp a stream begins with.
func (t Trimmer) firstPacket(ctx context.Context, path, stream string) (float64, error) {
	output, err := runFFProbe(ctx, t.probeBinary(), []string{
		"-v", "error",
		"-select_streams", stream,
		"-read_intervals", "%+#1",
		"-show_entries", "packet=pts_time",
		"-of", "default=noprint_wrappers=1:nokey=1",
		path,
	})
	if err != nil {
		return 0, err
	}
	start, err := strconv.ParseFloat(strings.TrimSpace(string(output)), 64)
	if err != nil {
		return 0, fmt.Errorf("invalid media start time: %w", err)
	}
	return start, nil
}

// span is where a file lies on its own clock, in seconds.
type span struct {
	// zero is the start the file reports, which ffmpeg counts from.
	zero float64
	// first is where it does begin. An Ogg that was cut out of a longer one has up
	// to a page of sound ahead of zero, and a player plays that too.
	first float64
	end   float64
	rate  float64 // samples of sound in a second
}

// span reads the packets. The duration a file reports includes the time before its
// first timestamp in some containers and not in others.
func (t Trimmer) span(ctx context.Context, path string) (span, error) {
	output, err := runFFProbe(ctx, t.probeBinary(), []string{
		"-v", "error",
		"-show_entries", "format=start_time:packet=pts_time,duration_time,flags:stream=sample_rate",
		"-of", "csv",
		path,
	})
	if err != nil {
		return span{}, err
	}

	var zero, rate float64
	first, end := math.Inf(1), math.Inf(-1)
	for _, line := range strings.Fields(string(output)) {
		fields := strings.Split(line, ",")
		if len(fields) < 2 {
			continue
		}
		at, err := strconv.ParseFloat(fields[1], 64)
		if err != nil {
			// A WAV file reports no start time. It starts at zero.
			continue
		}
		switch {
		case fields[0] == "format":
			zero = at
		case fields[0] == "stream":
			rate = at
		case fields[0] == "packet" && len(fields) > 2:
			// The last packet may not say how long it is.
			lasting, _ := strconv.ParseFloat(fields[2], 64)
			end = max(end, at+lasting)
			// An MP4 marks what it has and does not play.
			if len(fields) < 4 || !strings.Contains(fields[3], "D") {
				first = min(first, at)
			}
		}
	}
	if math.IsInf(end, -1) {
		return span{}, errors.New("the clip has nothing in it")
	}
	return span{zero: zero, first: min(zero, first), end: end, rate: rate}, nil
}

// hasVideo reports whether the file has a picture that moves. A thumbnail is
// exposed as a video stream too, and "V" leaves it out.
func (t Trimmer) hasVideo(ctx context.Context, path string) (bool, error) {
	output, err := runFFProbe(ctx, t.probeBinary(), []string{
		"-v", "error",
		"-select_streams", "V",
		"-show_entries", "stream=index",
		"-of", "csv=p=0",
		path,
	})
	if err != nil {
		return false, err
	}
	return len(bytes.TrimSpace(output)) > 0, nil
}

func (t Trimmer) probeBinary() string {
	if t.Probe != "" {
		return t.Probe
	}
	if filepath.Base(t.Binary) == "ffmpeg" && filepath.Dir(t.Binary) != "." {
		return filepath.Join(filepath.Dir(t.Binary), "ffprobe")
	}
	return "ffprobe"
}

func temporaryTrimFile(path string) (*os.File, error) {
	directory := filepath.Dir(path)
	extension := filepath.Ext(path)
	if extension == "" {
		extension = ".mkv"
	}
	// The name of the clip has no room left for a longer one at times.
	return os.CreateTemp(directory, ".caxxxd-trim-*"+extension)
}

// runFFmpeg returns what ffmpeg has to say. Its result goes there too unless out
// takes it.
func runFFmpeg(ctx context.Context, binary string, in io.Reader, out io.Writer, args []string) ([]byte, error) {
	if binary == "" {
		binary = "ffmpeg"
	}

	var output bytes.Buffer
	cmd := exec.CommandContext(ctx, binary, args...)
	cmd.Stdin = in
	cmd.Stdout = &output
	if out != nil {
		cmd.Stdout = out
	}
	cmd.Stderr = &output
	process.ConfigureGroup(cmd)
	cmd.WaitDelay = trimWaitGrace
	finished := make(chan struct{})
	cmd.Cancel = func() error {
		err := process.TerminateGroup(cmd)
		go func() {
			timer := time.NewTimer(time.Second)
			defer timer.Stop()
			select {
			case <-finished:
			case <-timer.C:
				_ = process.KillGroup(cmd)
			}
		}()
		return err
	}

	err := cmd.Run()
	close(finished)
	return output.Bytes(), err
}

func runFFProbe(ctx context.Context, binary string, args []string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, binary, args...)
	process.ConfigureGroup(cmd)
	return cmd.Output()
}
