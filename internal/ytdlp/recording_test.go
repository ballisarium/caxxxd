package ytdlp_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ballisarium/caxxxd/internal/domain"
	"github.com/ballisarium/caxxxd/internal/ytdlp"
)

func TestARecordingThatWasCutOffBecomesAFile(t *testing.T) {
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg is not installed")
	}
	request := ytdlp.DownloadRequest{OutputDir: t.TempDir(), ID: "abc", Mode: domain.MediaModeAudio}
	began := time.Now()
	part := filepath.Join(request.OutputDir, "Talk [abc] [audio].f1.mp4.part")
	if output, err := exec.Command(ffmpeg, "-v", "error", "-f", "lavfi", "-i", "testsrc=s=64x64:d=2", "-f", "lavfi", "-i", "sine=d=2",
		"-c:v", "mpeg2video", "-c:a", "aac", "-f", "mpegts", part).CombinedOutput(); err != nil {
		t.Fatalf("make a recording: %v: %s", err, output)
	}
	// Somebody else's download is not touched.
	if err := os.WriteFile(filepath.Join(request.OutputDir, "Other [xyz].mp4.part"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	files := ytdlp.UnfinishedFiles(request, began)
	if !slices.Equal(files, []string{part}) {
		t.Fatalf("found %v, want %s", files, part)
	}
	names := ytdlp.RecordedNames(request, part)
	if want := filepath.Join(request.OutputDir, "Talk [abc] [audio].m4a"); names[0] != want {
		t.Fatalf("named the recording %s, want %s", names[0], want)
	}
	if err := (ytdlp.Trimmer{Binary: ffmpeg}).Remux(context.Background(), files, names[0]); err != nil {
		t.Fatal(err)
	}
	streams, err := exec.Command("ffprobe", "-v", "error", "-show_entries", "stream=codec_type", "-of", "csv=p=0", names[0]).Output()
	if err != nil || strings.TrimSpace(string(streams)) != "audio" {
		t.Fatalf("the recording holds %q, want sound alone: %v", streams, err)
	}
}
