package ytdlp_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ballisarium/caxxxd/internal/domain"
	"github.com/ballisarium/caxxxd/internal/ytdlp"
)

func TestARecordingThatWasCutOffBecomesAFile(t *testing.T) {
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg is not installed")
	}
	request := ytdlp.DownloadRequest{OutputDir: t.TempDir(), ID: "abc", Mode: domain.MediaModeAudio}
	part := filepath.Join(request.OutputDir, "Talk [abc] [audio].f1.mp4.part")
	if output, err := exec.Command(ffmpeg, "-v", "error", "-f", "lavfi", "-i", "testsrc=s=64x64:d=2", "-f", "lavfi", "-i", "sine=d=2",
		"-c:v", "mpeg2video", "-c:a", "aac", "-f", "mpegts", part).CombinedOutput(); err != nil {
		t.Fatalf("make a recording: %v: %s", err, output)
	}
	// Another item is not touched, nor the same stream that another window records.
	for _, other := range []string{"Other [xyz] [audio].mp4.part", "Talk [abc] [video].f1.mp4.part"} {
		if err := os.WriteFile(filepath.Join(request.OutputDir, other), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	files := ytdlp.UnfinishedFiles(filepath.Join(request.OutputDir, "Talk [abc] [audio].mp4"))
	if !slices.Equal(files, []string{part}) {
		t.Fatalf("found %v, want %s", files, part)
	}
	names := ytdlp.RecordedNames(request, part)
	if want := filepath.Join(request.OutputDir, "Talk [abc] [audio].m4a"); names[0] != want {
		t.Fatalf("named the recording %s, want %s", names[0], want)
	}
	if err := (ytdlp.Trimmer{Binary: ffmpeg}).Remux(context.Background(), files, names[0], "Example"); err != nil {
		t.Fatal(err)
	}
	holds := func(path, want string) {
		t.Helper()
		found, err := exec.Command("ffprobe", "-v", "error", "-show_entries", "stream=codec_name:format_tags=title", "-of", "csv=p=0", path).Output()
		if got := strings.Join(strings.Fields(string(found)), " "); err != nil || got != want {
			t.Fatalf("the recording holds %q, want %q: %v", got, want, err)
		}
	}
	holds(names[0], "aac Example")

	request.AudioFormat = domain.AudioFormatMP3
	mp3 := ytdlp.RecordedNames(request, part)[0]
	if err := (ytdlp.Trimmer{Binary: ffmpeg}).Remux(context.Background(), files, mp3, "Example"); err != nil {
		t.Fatal(err)
	}
	holds(mp3, "mp3 Example")
}
