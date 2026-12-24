package app

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/ballisarium/caxxxd/internal/domain"
	"github.com/ballisarium/caxxxd/internal/ytdlp"
)

func TestWhatAResultIsMadeOfIsMarkedInTime(t *testing.T) {
	// Without the mark a half of a file, left by a caxxxd that was killed, passes for a
	// whole one.
	app := &App{mode: domain.MediaModeAudio, audioFormat: domain.AudioFormatMP3}
	source := filepath.Join(t.TempDir(), "Song [1] [MP3].m4a")
	if err := os.WriteFile(source, []byte("sound"), 0o600); err != nil {
		t.Fatal(err)
	}
	app.fileBegun(ytdlp.Event{FilePath: source})
	if ytdlp.IsSource(source) {
		t.Fatal("the source is marked before anything is made out of it")
	}
	if app.conversionBegun(); !ytdlp.IsSource(source) {
		t.Fatal("the source is not marked")
	}
}

func TestAFileIsCountedOnceInEveryFormOfItsName(t *testing.T) {
	folder := t.TempDir()
	composed, apart := filepath.Join(folder, "\u0419\u043e\u0433\u0443\u0440\u0442 [1].mp3"), filepath.Join(folder, "\u0418\u0306\u043e\u0433\u0443\u0440\u0442 [1].mp3")
	if err := os.WriteFile(composed, []byte("song"), 0o600); err != nil {
		t.Fatal(err)
	}
	counted := pathSet{}
	if !counted.add(composed) || counted.add(apart) {
		t.Fatal("one file on the disk counts as two")
	}
	if !counted.add(filepath.Join(folder, "Another [1].mp3")) {
		t.Fatal("another file does not count")
	}
}
