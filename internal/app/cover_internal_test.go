package app

import (
	"errors"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ballisarium/caxxxd/internal/domain"
	"github.com/ballisarium/caxxxd/internal/ytdlp"
)

func write(t *testing.T, content string, parts ...string) string {
	t.Helper()
	path := filepath.Join(parts...)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func names(t *testing.T, folder string) []string {
	t.Helper()
	entries, err := os.ReadDir(folder)
	if err != nil {
		t.Fatal(err)
	}
	var found []string
	for _, entry := range entries {
		found = append(found, entry.Name())
	}
	return found
}

func TestAnAlbumKeepsOneCover(t *testing.T) {
	folder := t.TempDir()
	a := &App{}
	for _, name := range []string{"Ebb.jpg", "Slack.jpg", "Flood.jpg"} {
		a.covers = append(a.covers, write(t, "the album", folder, name))
	}
	if err := a.settleCovers(); err != nil {
		t.Fatal(err)
	}
	if got := names(t, folder); !slices.Equal(got, []string{"cover.jpg"}) {
		t.Fatalf("the folder holds %v", got)
	}

	// The next track of the same album does not bring a second copy, and a cover
	// the owner has put there is not touched.
	a.covers = []string{write(t, "the album", folder, "Rise.jpg")}
	if err := a.settleCovers(); err != nil {
		t.Fatal(err)
	}
	own := t.TempDir()
	write(t, "my own scan", own, "cover.jpg")
	a.covers = []string{write(t, "the album", own, "Ebb.jpg"), write(t, "the album", own, "Slack.jpg")}
	if err := a.settleCovers(); err != nil {
		t.Fatal(err)
	}
	if got := names(t, folder); !slices.Equal(got, []string{"cover.jpg"}) {
		t.Fatalf("the folder holds %v", got)
	}
	if got := names(t, own); len(got) != 3 {
		t.Fatalf("a different cover.jpg was there, and now the folder holds %v", got)
	}
}

func TestACoverNeverReplacesAnotherFile(t *testing.T) {
	folder, private := t.TempDir(), t.TempDir()
	write(t, "edited by hand", folder, "Song [1] [cover].jpg")
	a := &App{outputDir: folder, mode: domain.MediaModeCover, info: ytdlp.MediaInfo{Title: "Song"}}
	a.covers = []string{write(t, "from the site", private, "Song [1] [cover].jpg")}
	if err := a.finishCovers(private); err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(folder, "Song [1] [cover] 2.jpg"); a.completedPath != want {
		t.Fatalf("saved as %q, want %q", a.completedPath, want)
	}
	if kept, _ := os.ReadFile(filepath.Join(folder, "Song [1] [cover].jpg")); string(kept) != "edited by hand" {
		t.Fatalf("the file that was there now says %q", kept)
	}
}

func TestASavedCoverSaysHowLargeItIs(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cover.png")
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(png.Encode(file, image.NewGray(image.Rect(0, 0, 1600, 1500))), file.Close()); err != nil {
		t.Fatal(err)
	}
	a := &App{mode: domain.MediaModeCover, completedPath: path}
	fields := a.fileFields()
	if last := fields[len(fields)-1]; last.Label != "Picture" || !strings.HasPrefix(last.Value, "1600×1500 · ") {
		t.Fatalf("the result says %+v", last)
	}
	a.mode = domain.MediaModeAudio
	if len(a.fileFields()) != 2 {
		t.Fatal("a song was measured like a picture")
	}
}

func TestAPictureIsToldFromAPage(t *testing.T) {
	folder := t.TempDir()
	if path := write(t, "\x00\x00\x00\x20ftypavif\x00\x00\x00\x00", folder, "cover.avif"); !isPicture(path) {
		t.Fatal("an AVIF was not taken for a picture")
	}
	if path := write(t, "<!doctype html><title>Sign in</title>", folder, "cover.jpg"); isPicture(path) {
		t.Fatal("a page was taken for a picture")
	}
}
