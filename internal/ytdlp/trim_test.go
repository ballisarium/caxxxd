package ytdlp_test

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/ballisarium/caxxxd/internal/domain"
	"github.com/ballisarium/caxxxd/internal/ytdlp"
)

const fakeTrimScript = `#!/bin/sh
input=""
output=""
previous=""
for argument in "$@"; do
  printf '%s\n' "$argument" >> "$CAXXXD_TRIM_ARGS"
  if [ "$previous" = "-i" ]; then
    input="$argument"
  fi
  output="$argument"
  previous="$argument"
done
if [ "${CAXXXD_TRIM_MODE:-success}" = "fail" ]; then
  printf 'fake ffmpeg failure\n' >&2
  exit 1
fi
printf 'trimmed' > "$output"
`

const fakeProbeScript = `#!/bin/sh
case "$*" in
  *"V -show_entries stream=index"*) printf '0\n' ;;
  *"format=start_time"*) printf 'packet,0.000000,0.500000\npacket,16.500000,0.500000\nformat,0.000000\n' ;;
  *) printf '8.899000\n' ;;
esac
`

const fakeAudioProbeScript = `#!/bin/sh
case "$*" in
  *"V -show_entries stream=index"*) ;;
  *"format=start_time"*) printf 'packet,2.000000,0.500000\npacket,18.500000,0.500000\nformat,2.000000\n' ;;
  *) printf '0.000000\n' ;;
esac
`

// The clip opens, and the copy made of it does not.
const fakeEmptyCopyProbeScript = `#!/bin/sh
case "$*" in
  *caxxxd-trim*) exit 1 ;;
  *"V -show_entries stream=index"*) printf '0\n' ;;
  *"format=start_time"*) printf 'packet,16.500000,0.500000\nformat,0.000000\n' ;;
  *) printf '8.899000\n' ;;
esac
`

// makeMedia makes a short file with the real ffmpeg.
func makeMedia(t *testing.T, name string, args ...string) string {
	t.Helper()
	for _, tool := range []string{"ffmpeg", "ffprobe"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s is not installed", tool)
		}
	}
	path := filepath.Join(t.TempDir(), name)
	args = append(append([]string{"-v", "error"}, args...), path)
	if output, err := exec.Command("ffmpeg", args...).CombinedOutput(); err != nil {
		t.Fatalf("make %s: %v\n%s", name, err, output)
	}
	return path
}

// probeNumber reads one number from a file with the real ffprobe.
func probeNumber(t *testing.T, path string, args ...string) float64 {
	t.Helper()
	args = append(append([]string{"-v", "error"}, args...), "-of", "default=noprint_wrappers=1:nokey=1", path)
	output, err := exec.Command("ffprobe", args...).Output()
	if err != nil {
		t.Fatalf("ffprobe %v: %v", args, err)
	}
	value, err := strconv.ParseFloat(strings.TrimSpace(string(output)), 64)
	if err != nil {
		t.Fatalf("ffprobe %v: %v", args, err)
	}
	return value
}

// The shapes yt-dlp leaves a section in. It ends where it should each time, and
// what comes ahead of its start depends on the file.
func TestTrimmerKeepsEverythingThatWasAskedFor(t *testing.T) {
	near := func(got, want float64) bool { return math.Abs(got-want) < 0.15 }
	const picture = "testsrc=size=64x64:rate=25:duration="

	t.Run("sound ahead of the first picture", func(t *testing.T) {
		// Asked for the last three seconds. The keyframe before them is one
		// second early, and the sound begins eight seconds before that. H.264
		// stores its pictures in another order than they are shown in.
		path := makeMedia(t, "clip.mkv",
			"-itsoffset", "8", "-f", "lavfi", "-i", picture+"4", "-f", "lavfi", "-i", "sine=duration=12",
			"-c:v", "libx264", "-g", "25", "-c:a", "aac")
		if err := (ytdlp.Trimmer{}).Trim(context.Background(), path, domain.TimeRange{Start: 30, End: 33}); err != nil {
			t.Fatalf("Trim: %v", err)
		}
		length := probeNumber(t, path, "-show_entries", "format=duration")
		sound := probeNumber(t, path, "-select_streams", "a:0", "-read_intervals", "%+#1", "-show_entries", "packet=pts_time")
		if !near(length, 4) || !near(sound, 0) {
			t.Fatalf("the clip is %.2f s long with sound from %.2f, want all 4 s from the keyframe on", length, sound)
		}
		output, err := exec.Command("ffprobe", "-v", "error", "-select_streams", "v:0", "-show_entries", "frame=pts_time", "-of", "default=noprint_wrappers=1:nokey=1", path).Output()
		if err != nil {
			t.Fatalf("list the pictures: %v", err)
		}
		pictures, last := strings.Fields(string(output)), -1.0
		for _, line := range pictures {
			at, err := strconv.ParseFloat(line, 64)
			if err != nil || at <= last {
				t.Fatalf("a picture at %q follows the one at %.3f", line, last)
			}
			last = at
		}
		if len(pictures) != 100 {
			t.Fatalf("the clip has %d pictures, want all 100", len(pictures))
		}
	})

	t.Run("a video that opens with sound alone", func(t *testing.T) {
		// Asked for the last five seconds, and the first picture comes a second
		// into them.
		path := makeMedia(t, "clip.mkv",
			"-itsoffset", "2", "-f", "lavfi", "-i", picture+"4", "-f", "lavfi", "-i", "sine=duration=6",
			"-c:v", "mpeg4", "-g", "999", "-c:a", "aac")
		if err := (ytdlp.Trimmer{}).Trim(context.Background(), path, domain.TimeRange{Start: 30, End: 35}); err != nil {
			t.Fatalf("Trim: %v", err)
		}
		length := probeNumber(t, path, "-show_entries", "format=duration")
		first := probeNumber(t, path, "-select_streams", "v:0", "-read_intervals", "%+#1", "-show_entries", "packet=pts_time")
		if !near(length, 5.1) || !near(first, 1.1) {
			t.Fatalf("the clip is %.2f s long with a picture from %.2f, want 5 s and the second of sound", length, first)
		}
	})

	t.Run("a video that is turned when it is played", func(t *testing.T) {
		// Phones save video this way, and ffprobe describes it at more length.
		upright := makeMedia(t, "upright.mkv",
			"-itsoffset", "2", "-f", "lavfi", "-i", picture+"4", "-f", "lavfi", "-i", "sine=duration=6",
			"-c:v", "mpeg4", "-g", "25", "-c:a", "aac")
		path := makeMedia(t, "clip.mkv", "-display_rotation", "90", "-i", upright, "-c", "copy")
		if err := (ytdlp.Trimmer{}).Trim(context.Background(), path, domain.TimeRange{Start: 30, End: 33}); err != nil {
			t.Fatalf("Trim: %v", err)
		}
		if pictures := probeNumber(t, path, "-count_packets", "-select_streams", "v:0", "-show_entries", "stream=nb_read_packets"); pictures != 100 {
			t.Fatalf("the clip has %.0f pictures, want all 100", pictures)
		}
	})

	t.Run("an exact MP4", func(t *testing.T) {
		// An MP4 can hide the pictures between the keyframe and the start.
		full := makeMedia(t, "full.mp4", "-f", "lavfi", "-i", picture+"5", "-c:v", "mpeg4", "-g", "999")
		path := makeMedia(t, "clip.mp4", "-ss", "1.5", "-t", "2", "-i", full, "-c", "copy")
		if err := (ytdlp.Trimmer{}).Trim(context.Background(), path, domain.TimeRange{Start: 30, End: 32}); err != nil {
			t.Fatalf("Trim: %v", err)
		}
		if length := probeNumber(t, path, "-show_entries", "format=duration"); !near(length, 2) {
			t.Fatalf("the clip is %.2f s long, want the 2 s asked for", length)
		}
	})

	t.Run("sound alone", func(t *testing.T) {
		// Asked for the last two seconds, which are the ones that are not silent.
		// The first timestamp is not zero, which containers count in different ways.
		path := makeMedia(t, "clip.mka", "-f", "lavfi", "-i", "aevalsrc='if(gte(t,3),0.5*sin(3000*t),0)':duration=5",
			"-c:a", "pcm_s16le", "-output_ts_offset", "5")
		if err := (ytdlp.Trimmer{}).Trim(context.Background(), path, domain.TimeRange{Start: 30, End: 32}); err != nil {
			t.Fatalf("Trim: %v", err)
		}
		samples, err := exec.Command("ffmpeg", "-v", "error", "-i", path, "-f", "s16le", "-ac", "1", "-ar", "8000", "-").Output()
		if err != nil {
			t.Fatalf("decode the clip: %v", err)
		}
		loud := 0
		for index := 0; index+1 < len(samples); index += 2 {
			if value := int16(binary.LittleEndian.Uint16(samples[index:])); value > 500 || value < -500 {
				loud++
			}
		}
		if length := float64(len(samples)) / 2 / 8000; !near(length, 2) || float64(loud) < 0.8*2*8000 {
			t.Fatalf("the clip is %.2f s long with %.2f s of sound, want 2 of 2", length, float64(loud)/8000)
		}
	})
}

// heard is how long a file plays, and how much of that is not silent.
func heard(t *testing.T, path string) (length, loud float64) {
	t.Helper()
	const rate = 8000
	samples, err := exec.Command("ffmpeg", "-v", "error", "-i", path, "-map", "0:a", "-f", "s16le", "-ac", "1", "-ar", strconv.Itoa(rate), "-").Output()
	if err != nil {
		t.Fatalf("decode the clip: %v", err)
	}
	for index := 0; index+1 < len(samples); index += 2 {
		if value := int16(binary.LittleEndian.Uint16(samples[index:])); value > 500 || value < -500 {
			loud++
		}
	}
	return float64(len(samples)) / 2 / rate, loud / rate
}

// The last two seconds are asked for. They are the ones that are not silent.
const silenceThenSound = "aevalsrc='if(gte(t,3),0.5*sin(3000*t),0)':duration=5:sample_rate=16000"

func TestTrimmerKeepsTheCoverOfASoundFile(t *testing.T) {
	picture := makeMedia(t, "cover.png", "-f", "lavfi", "-i", "color=red:size=16x16", "-frames:v", "1")
	content, err := os.ReadFile(picture)
	if err != nil {
		t.Fatalf("read the cover: %v", err)
	}
	block := []byte("\x00\x00\x00\x03\x00\x00\x00\x09image/png\x00\x00\x00\x00\x00\x00\x00\x10\x00\x00\x00\x10\x00\x00\x00\x18\x00\x00\x00\x00")
	block = append(binary.BigEndian.AppendUint32(block, uint32(len(content))), content...)
	tag := "METADATA_BLOCK_PICTURE=" + base64.StdEncoding.EncodeToString(block)
	stream := []string{"-i", picture, "-map", "0:a", "-map", "1:v", "-c:v", "copy", "-disposition:v", "attached_pic"}

	tests := []struct {
		extension string
		args      []string
	}{
		{".opus", []string{"-metadata", tag, "-c:a", "libopus"}},
		{".ogg", []string{"-metadata", tag, "-ac", "2", "-c:a", "vorbis", "-strict", "experimental"}},
		{".mp3", append(stream, "-c:a", "libmp3lame")},
		{".m4a", append(stream, "-c:a", "aac")},
	}
	for _, test := range tests {
		t.Run(test.extension, func(t *testing.T) {
			path := makeMedia(t, "clip"+test.extension, append([]string{"-f", "lavfi", "-i", silenceThenSound}, test.args...)...)
			_, sound := heard(t, path)
			if err := (ytdlp.Trimmer{}).Trim(context.Background(), path, domain.TimeRange{Start: 30, End: 32}); err != nil {
				t.Fatalf("Trim: %v", err)
			}
			if covers := probeNumber(t, path, "-select_streams", "v:0", "-show_entries", "stream_disposition=attached_pic"); covers != 1 {
				t.Fatal("the cover is gone")
			}
			length, loud := heard(t, path)
			if says := probeNumber(t, path, "-show_entries", "format=duration"); length > 2.3 || says > 2.3 || loud < sound-0.01 {
				t.Fatalf("the clip says %.2f s and plays %.2f, with %.2f of the %.2f s of sound", says, length, loud, sound)
			}
		})
	}
}

func TestTrimmerFindsTheSoundAheadOfZeroInAnOgg(t *testing.T) {
	whole := makeMedia(t, "whole.ogg", "-f", "lavfi", "-i", silenceThenSound, "-ac", "2", "-c:a", "vorbis", "-strict", "experimental")
	// ffmpeg cuts at the start of a page, and gives what is early a time before zero.
	path := makeMedia(t, "clip.ogg", "-ss", "3", "-i", whole, "-c", "copy")
	length, sound := heard(t, path)
	if length < sound+0.5 {
		t.Fatalf("%.2f s of sound in %.2f, so nothing comes ahead of it", sound, length)
	}
	if err := (ytdlp.Trimmer{}).Trim(context.Background(), path, domain.TimeRange{Start: 3, End: 5}); err != nil {
		t.Fatalf("Trim: %v", err)
	}
	if length, loud := heard(t, path); length > 2.3 || loud < sound-0.01 {
		t.Fatalf("the clip plays %.2f s with %.2f of the %.2f s of sound", length, loud, sound)
	}
}

func TestTrimmerTakesTheLongestName(t *testing.T) {
	t.Setenv("CAXXXD_TRIM_ARGS", filepath.Join(t.TempDir(), "ffmpeg-args"))
	input := filepath.Join(t.TempDir(), strings.Repeat("x", 251)+".mkv")
	if err := os.WriteFile(input, []byte("original"), 0o600); err != nil {
		t.Fatalf("seed input: %v", err)
	}
	trimmer := ytdlp.Trimmer{Binary: fakeBinary(t, fakeTrimScript), Probe: fakeBinary(t, fakeProbeScript)}
	if err := trimmer.Trim(context.Background(), input, domain.TimeRange{Start: 5, End: 12}); err != nil {
		t.Fatalf("Trim: %v", err)
	}
}

func TestTrimmerNormalizesTheFileWithStreamCopyAndReplacesIt(t *testing.T) {
	binary := fakeBinary(t, fakeTrimScript)
	probe := fakeBinary(t, fakeProbeScript)
	input := filepath.Join(t.TempDir(), "clip.mkv")
	if err := os.WriteFile(input, []byte("original"), 0o600); err != nil {
		t.Fatalf("seed input: %v", err)
	}
	argsPath := filepath.Join(t.TempDir(), "ffmpeg-args")
	t.Setenv("CAXXXD_TRIM_ARGS", argsPath)

	err := (ytdlp.Trimmer{Binary: binary, Probe: probe}).Trim(context.Background(), input, domain.TimeRange{Start: 5, End: 12})
	if err != nil {
		t.Fatalf("Trim: %v", err)
	}

	content, err := os.ReadFile(input)
	if err != nil {
		t.Fatalf("read replaced input: %v", err)
	}
	if string(content) != "trimmed" {
		t.Fatalf("input content = %q, want trimmed output", content)
	}

	args := readLines(t, argsPath)
	assertContainsSequence(t, args, "-i", input, "-map", "0", "-c", "copy", "-bsf:a", "noise=drop='lt((pts+duration)*tb,8.899)'")
	output := args[len(args)-1]
	if output == input {
		t.Fatal("ffmpeg output must be a temporary path, not the input")
	}
	if filepath.Dir(output) != filepath.Dir(input) || filepath.Ext(output) != filepath.Ext(input) {
		t.Fatalf("temporary output = %q, want same directory and extension as %q", output, input)
	}

	entries, err := os.ReadDir(filepath.Dir(input))
	if err != nil {
		t.Fatalf("read output directory: %v", err)
	}
	for _, entry := range entries {
		if strings.Contains(entry.Name(), "caxxxd-trim") {
			t.Fatalf("temporary trim file was left behind: %q", entry.Name())
		}
	}
}

func TestTrimmerKeepsTheOriginalWithoutAGoodCopy(t *testing.T) {
	tests := []struct {
		name  string
		mode  string
		probe string
	}{
		{"ffmpeg fails", "fail", fakeProbeScript},
		{"ffmpeg succeeds with nothing in the file", "success", fakeEmptyCopyProbeScript},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			binary := fakeBinary(t, fakeTrimScript)
			probe := fakeBinary(t, test.probe)
			input := filepath.Join(t.TempDir(), "clip.mkv")
			if err := os.WriteFile(input, []byte("original"), 0o600); err != nil {
				t.Fatalf("seed input: %v", err)
			}
			argsPath := filepath.Join(t.TempDir(), "ffmpeg-args")
			t.Setenv("CAXXXD_TRIM_ARGS", argsPath)
			t.Setenv("CAXXXD_TRIM_MODE", test.mode)

			err := (ytdlp.Trimmer{Binary: binary, Probe: probe}).Trim(context.Background(), input, domain.TimeRange{Start: 5, End: 12})
			if err == nil {
				t.Fatal("Trim succeeded, want a failure")
			}

			content, readErr := os.ReadFile(input)
			if readErr != nil {
				t.Fatalf("read original input: %v", readErr)
			}
			if string(content) != "original" {
				t.Fatalf("input content = %q, want original file preserved", content)
			}
		})
	}
}

func TestTrimmerDropsAttachedPictureFromAudioOutput(t *testing.T) {
	binary := fakeBinary(t, fakeTrimScript)
	probe := fakeBinary(t, fakeAudioProbeScript)
	input := filepath.Join(t.TempDir(), "clip.opus")
	if err := os.WriteFile(input, []byte("original"), 0o600); err != nil {
		t.Fatalf("seed input: %v", err)
	}
	argsPath := filepath.Join(t.TempDir(), "ffmpeg-args")
	t.Setenv("CAXXXD_TRIM_ARGS", argsPath)

	err := (ytdlp.Trimmer{Binary: binary, Probe: probe}).Trim(context.Background(), input, domain.TimeRange{Start: 5, End: 12})
	if err != nil {
		t.Fatalf("Trim: %v", err)
	}

	args := readLines(t, argsPath)
	assertContainsSequence(t, args, "-i", input, "-map", "0:a:0", "-c", "copy", "-bsf:a", "noise=drop='lt((pts+duration)*tb,9.900)'")
}

func TestTrimmerRejectsAnInvalidSectionBeforeStartingFfmpeg(t *testing.T) {
	input := filepath.Join(t.TempDir(), "clip.mkv")
	if err := os.WriteFile(input, []byte("original"), 0o600); err != nil {
		t.Fatalf("seed input: %v", err)
	}

	err := (ytdlp.Trimmer{Binary: "/does/not/exist"}).Trim(context.Background(), input, domain.TimeRange{Start: 12, End: 5})
	if err == nil {
		t.Fatal("Trim succeeded for an invalid section")
	}
	if !strings.Contains(err.Error(), "section start must be before section end") {
		t.Fatalf("Trim error = %v, want invalid time range", err)
	}
}

func readLines(t *testing.T, path string) []string {
	t.Helper()
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return strings.Split(strings.TrimSpace(string(content)), "\n")
}
