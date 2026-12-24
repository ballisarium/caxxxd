package app_test

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/ballisarium/caxxxd/internal/app"
	"github.com/ballisarium/caxxxd/internal/ytdlp"
)

type fakeRemuxer struct{ files []string }

func (f *fakeRemuxer) Remux(_ context.Context, files []string, destination string) error {
	f.files = files
	return os.WriteFile(destination, []byte("recording"), 0o600)
}

func TestAStoppedLiveRecordingIsAFile(t *testing.T) {
	const name = "Example 2026-12-24 10 00 [abc] [720p MKV]"
	remuxer := &fakeRemuxer{}
	downloader := newFakeDownloader(doneEvent(context.Canceled))
	session := newSession(t, script(text(link), pick("Video"), pick("Best available"), pick("MKV"), pick("Download"), pick("Quit")), func(options *app.Options) {
		options.Client = ytdlp.Client{Binary: "yt-dlp", Runner: stubRunner{payload: []byte(`{
			"id":"abc","title":"Example","is_live":true,"live_status":"is_live","formats":[
			{"format_id":"1","height":360,"vcodec":"avc1","acodec":"mp4a.40.2"},
			{"format_id":"2","height":720,"vcodec":"avc1","acodec":"mp4a.40.2"}]}`)}}
		options.Downloader, options.Remuxer = downloader, remuxer
	})
	part := filepath.Join(session.outputDir, name+".mp4.part")
	downloader.onStart = func([]string) {
		if err := os.WriteFile(part, []byte("what came"), 0o600); err != nil {
			t.Error(err)
		}
	}
	session.run()

	session.requireScripted()
	session.requireDrawn("This is live right now", "Ctrl+C stops the recording and saves it", "Download complete", "ends where you stopped it")
	if !slices.Equal(remuxer.files, []string{part}) {
		t.Fatalf("made the recording of %v, want %s", remuxer.files, part)
	}
	if kept, err := os.ReadDir(session.outputDir); err != nil || len(kept) != 1 || kept[0].Name() != name+".mkv" {
		t.Fatalf("left %v in the folder: %v", kept, err)
	}
}
