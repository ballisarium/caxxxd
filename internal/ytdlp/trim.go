package ytdlp

import (
	"bytes"
	"context"
	"errors"
	"fmt"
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

	video, err := t.hasVideo(ctx, path)
	if err != nil {
		return fmt.Errorf("ffprobe could not inspect clipped streams: %w", err)
	}
	// An attached thumbnail is left out of a file of sound: it counts as a video
	// stream, which containers such as Ogg Opus do not accept.
	stream, streams := "a:0", "0:a:0"
	if video {
		stream, streams = "V:0", "0"
	}
	start, err := t.clipStart(ctx, path, video, float64(section.End-section.Start))
	if err != nil {
		return fmt.Errorf("ffprobe could not inspect clipped file: %w", err)
	}
	if start < trimSlack {
		return nil
	}

	temporary, err := temporaryTrimFile(path)
	if err != nil {
		return fmt.Errorf("ffmpeg could not create a temporary clip: %w", err)
	}
	temporaryPath := temporary.Name()
	if err := temporary.Close(); err != nil {
		_ = os.Remove(temporaryPath)
		return fmt.Errorf("ffmpeg could not create a temporary clip: %w", err)
	}
	defer os.Remove(temporaryPath)

	// Only sound is ever dropped. A picture already begins at a keyframe, and
	// -ss can miss that one where pictures are stored in another order than they
	// are shown in, and then drops everything up to the next.
	//
	// ffmpeg gives up on learning about a stream that is not there in the first
	// seconds of a file, and then mixes up the order of its pictures. Sound can
	// come in much earlier than that, so it is told to look further.
	output, err := runFFmpeg(ctx, t.Binary, []string{
		"-y",
		"-hide_banner",
		"-loglevel", "error",
		"-analyzeduration", "1000M",
		"-probesize", "100M",
		"-i", path,
		"-map", streams,
		"-c", "copy",
		"-bsf:a", fmt.Sprintf("noise=drop='lt((pts+duration)*tb,%.3f)'", start),
		"-avoid_negative_ts", "make_zero",
		temporaryPath,
	})
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if detail := sanitize(string(output)); detail != "" {
			return fmt.Errorf("ffmpeg could not finalize clipped file: %s: %w", detail, err)
		}
		return fmt.Errorf("ffmpeg could not finalize clipped file: %w", err)
	}
	// ffmpeg reports success for a file it had nothing to put into.
	if _, err := t.firstPacket(ctx, temporaryPath, stream); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("ffmpeg could not finalize clipped file: the copy cannot be read: %w", err)
	}

	if err := os.Chmod(temporaryPath, info.Mode().Perm()); err != nil {
		return fmt.Errorf("ffmpeg could not preserve clip permissions: %w", err)
	}
	if err := os.Rename(temporaryPath, path); err != nil {
		return fmt.Errorf("ffmpeg could not replace clipped file: %w", err)
	}
	return nil
}

// clipStart is where the clip begins, in seconds from the start of the file.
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
func (t Trimmer) clipStart(ctx context.Context, path string, video bool, length float64) (float64, error) {
	zero, end, err := t.span(ctx, path)
	if err != nil {
		return 0, err
	}
	asked := end - length
	if video {
		picture, err := t.firstPacket(ctx, path, "V:0")
		if err != nil {
			return 0, err
		}
		if picture < asked+trimSlack {
			return picture - zero, nil
		}
	}
	return asked - zero - trimSlack, nil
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

// span is the timestamp ffmpeg counts a file from, and the one it ends at. The
// end is taken from the packets: the duration a file reports includes the time
// before its first timestamp in some containers and not in others.
func (t Trimmer) span(ctx context.Context, path string) (zero, end float64, err error) {
	output, err := runFFProbe(ctx, t.probeBinary(), []string{
		"-v", "error",
		"-show_entries", "format=start_time:packet=pts_time,duration_time",
		"-of", "csv",
		path,
	})
	if err != nil {
		return 0, 0, err
	}

	end = math.Inf(-1)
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
		case fields[0] == "packet" && len(fields) > 2:
			// The last packet may not say how long it is.
			lasting, _ := strconv.ParseFloat(fields[2], 64)
			end = max(end, at+lasting)
		}
	}
	if math.IsInf(end, -1) {
		return 0, 0, errors.New("the clip has nothing in it")
	}
	return zero, end, nil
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
	pattern := "." + filepath.Base(path) + ".caxxxd-trim-*" + extension
	return os.CreateTemp(directory, pattern)
}

func runFFmpeg(ctx context.Context, binary string, args []string) ([]byte, error) {
	if binary == "" {
		binary = "ffmpeg"
	}

	var output bytes.Buffer
	cmd := exec.CommandContext(ctx, binary, args...)
	cmd.Stdout = &output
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
