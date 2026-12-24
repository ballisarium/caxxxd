package app_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/ballisarium/caxxxd/internal/app"
	"github.com/ballisarium/caxxxd/internal/ytdlp"
)

type fakeRemuxer struct{ files []string }

func (f *fakeRemuxer) Remux(_ context.Context, files []string, destination, _ string) error {
	f.files = files
	return os.WriteFile(destination, []byte("recording"), 0o600)
}

func TestAStoppedLiveRecordingIsAFile(t *testing.T) {
	const name = "Example 2026-12-24 10 00 [abc] [720p MKV]"
	remuxer := &fakeRemuxer{}
	downloader := newFakeDownloader()
	session := newSession(t, script(text(link), pick("Video"), pick("Best available"), pick("MKV"), pick("Download"), pick("Quit")), func(options *app.Options) {
		options.Client = ytdlp.Client{Binary: "yt-dlp", Runner: stubRunner{payload: []byte(`{
			"id":"abc","title":"Example","is_live":true,"live_status":"is_live","formats":[
			{"format_id":"1","height":360,"vcodec":"avc1","acodec":"mp4a.40.2"},
			{"format_id":"2","height":720,"vcodec":"avc1","acodec":"mp4a.40.2"}]}`)}}
		options.Downloader, options.Remuxer = downloader, remuxer
	})
	part := filepath.Join(session.outputDir, name+".mp4.part")
	downloader.setScript(ytdlp.RunEvent{Parsed: ytdlp.Event{Kind: ytdlp.EventName, FilePath: filepath.Join(session.outputDir, name+".mp4")}}, doneEvent(context.Canceled))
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

// liveSession records a stream whose connection is lost once, and is asked for again.
func liveSession(t *testing.T, runs ...func(folder string) []ytdlp.RunEvent) *session {
	t.Helper()
	downloader := newFakeDownloader()
	s := newSession(t, script(text(link), pick("Video"), pick("Best available"), pick("MKV"), pick("Download"), pick("Quit")), func(o *app.Options) {
		o.Client.Runner = stubRunner{payload: []byte(`{"id":"abc","title":"Example","is_live":true,"live_status":"is_live","formats":[
			{"format_id":"1","height":360,"vcodec":"avc1","acodec":"mp4a.40.2"},{"format_id":"2","height":720,"vcodec":"avc1","acodec":"mp4a.40.2"}]}`)}
		o.Downloader, o.Remuxer, o.Reconnect = downloader, &fakeRemuxer{}, []time.Duration{0, 0}
	})
	var scripts [][]ytdlp.RunEvent
	for _, run := range runs {
		scripts = append(scripts, run(s.outputDir))
	}
	downloader.setScripts(scripts...)
	return s
}

func recorded(name string, lost bool) func(string) []ytdlp.RunEvent {
	return func(folder string) []ytdlp.RunEvent {
		return []ytdlp.RunEvent{{Log: "what ffmpeg says", Lost: lost}, completedEvent(filepath.Join(folder, name)), doneEvent(nil)}
	}
}

func TestARecordingGoesOnAfterItsConnectionWasLost(t *testing.T) {
	s := liveSession(t, recorded("Example 10 00.mkv", true), recorded("Example 10 05.mkv", false)).run()

	s.requireScripted()
	s.requireDrawn("Download complete", "Example 10 00.mkv", "Example 10 05.mkv", "the recording is in 2 files")
	s.requireNotDrawn("did not come back")
	if s.downloader.runs != 2 {
		t.Fatalf("yt-dlp ran %d times, want the lost stream asked for once more", s.downloader.runs)
	}
}

func TestARefusalOnTheWayDoesNotEndARecording(t *testing.T) {
	s := liveSession(t, recorded("Example 10 00.mkv", true),
		func(string) []ytdlp.RunEvent {
			return []ytdlp.RunEvent{logEvent("ERROR: unable to download video data: HTTP Error 403: Forbidden"), doneEvent(errors.New("exit status 1"))}
		},
		recorded("Example 10 05.mkv", false)).run()

	s.requireScripted()
	s.requireDrawn("Example 10 05.mkv", "the recording is in 2 files")
	if s.downloader.runs != 3 {
		t.Fatalf("yt-dlp ran %d times, want one after the refusal", s.downloader.runs)
	}
}

func TestAnEndedRecordingIsKeptWhenItsFinishIsStopped(t *testing.T) {
	const name = "Example 2026-12-24 10 00 [abc] [720p MKV]"
	for _, left := range [][]string{{name + ".mp4"}, {name + ".mp4", name + ".temp.mp4", name + ".mkv"}, {name + ".mkv"}} {
		s := liveSession(t, func(folder string) []ytdlp.RunEvent {
			return []ytdlp.RunEvent{{Parsed: ytdlp.Event{Kind: ytdlp.EventName, FilePath: filepath.Join(folder, name+".mp4")}}, doneEvent(context.Canceled)}
		})
		s.downloader.meanwhile = func() { folderOf(t, s.outputDir, left...) }
		s.run()

		s.requireScripted()
		s.requireDrawn("Download complete")
		s.requireNotDrawn("ends where you stopped it")
		if kept, err := os.ReadDir(s.outputDir); err != nil || directoryNames(kept) != name+".mkv" {
			t.Fatalf("%q became %q (%v)", left, directoryNames(kept), err)
		}
	}
}

func TestAStreamThatEndedIsNotAskedForAgain(t *testing.T) {
	s := liveSession(t, recorded("Example 10 00.mkv", false)).run()

	s.requireScripted()
	if s.downloader.runs != 1 {
		t.Fatalf("yt-dlp ran %d times after the end of the stream", s.downloader.runs)
	}
}
