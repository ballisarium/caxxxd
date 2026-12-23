package app_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"testing"

	"github.com/ballisarium/caxxxd/internal/app"
	"github.com/ballisarium/caxxxd/internal/config"
	"github.com/ballisarium/caxxxd/internal/domain"
	"github.com/ballisarium/caxxxd/internal/ytdlp"
)

// interruptedTrimmer is stopped with Ctrl+C the first time it runs.
type interruptedTrimmer struct{ calls int }

func (f *interruptedTrimmer) Trim(ctx context.Context, _ string, _ domain.TimeRange) error {
	f.calls++
	if f.calls > 1 {
		return nil
	}
	if err := syscall.Kill(os.Getpid(), syscall.SIGINT); err != nil {
		return err
	}
	<-ctx.Done()
	return ctx.Err()
}

func TestStoppingAClipHoldsTheQueue(t *testing.T) {
	clip := []answer{
		pick("Choose a range"), text("10"), text("20"), pick("Use this clip"),
		pick("Video"), pick("Best available"), pick("MKV"), pick("Add to queue"),
	}
	replies := append([]answer{pick("Media URL"), text("https://media.example.test/first")}, clip...)
	replies = append(append(replies, pick("Media URL"), text("https://media.example.test/second")), clip...)
	replies = append(replies, pick("Queue"), pick("Start queue"), pick("Download"), pick("Quit"))
	s := newSession(t, script(replies...), func(o *app.Options) { o.Trimmer = &interruptedTrimmer{} })
	s.prompter.autoSource, s.prompter.autoWholeVideo = false, false
	s.run()

	s.requireScripted()
	s.requireDrawn("Clipping cancelled", "Download complete")
	if s.downloader.runs != 2 {
		t.Fatalf("yt-dlp ran %d times, want the stopped item and its repeat only", s.downloader.runs)
	}
	if menu := s.prompter.menuFor("What now?"); !slices.Contains(menu, "Continue queue") {
		t.Fatalf("the rest of the queue was not offered: %v", menu)
	}
}

func TestASkippedItemIsNotOfferedAgain(t *testing.T) {
	downloader := newFakeDownloader(doneEvent(errors.New("download failed")))
	s := newSession(t, script(
		pick("Media URL"), text("https://media.example.test/first"), pick("Audio"), pick("Opus"), pick("Add to queue"),
		pick("Media URL"), text("https://media.example.test/second"), pick("Audio"), pick("Opus"), pick("Add to queue"),
		pick("Queue"), pick("Start queue"), pick("Skip item and view queue"), pick("‹ Back"),
		pick("Media URL"), answer{kind: answerText, err: app.ErrBack}, pick("Quit"),
	), func(o *app.Options) { o.Downloader = downloader })
	s.prompter.autoSource = false
	s.run()

	s.requireScripted()
	if last := s.prompter.prefills[len(s.prompter.prefills)-1]; last != "" {
		t.Fatal("the skipped link was offered as the next one")
	}
	if menu := s.prompter.menuFor("Download queue"); !slices.Contains(menu, "Start queue") {
		t.Fatalf("the rest of the queue was lost: %v", menu)
	}
}

func TestQueueRetriesInOrderAndRecordsOnlyVerifiedOutputs(t *testing.T) {
	firstURL, secondURL := "https://media.example.test/first", "https://media.example.test/second"
	root := t.TempDir()
	first, second := filepath.Join(root, "first.mkv"), filepath.Join(root, "second.mp4")
	downloader := newFakeDownloader()
	downloader.setScripts(
		[]ytdlp.RunEvent{logEvent("ERROR: HTTP Error 503: Service Unavailable"), doneEvent(errors.New("download failed"))},
		[]ytdlp.RunEvent{completedEvent(first), doneEvent(nil)},
		[]ytdlp.RunEvent{completedEvent(second), doneEvent(nil)},
	)
	var runs [][]string
	downloader.onStart = func(args []string) { runs = append(runs, append([]string(nil), args...)) }
	s := newSession(t, script(
		pick("Media URL"), text(firstURL), pick("Video"), pick("Best available"), pick("MKV"), pick("Add to queue"),
		pick("Media URL"), text(secondURL), pick("Video"), pick("Best available"), pick("MP4"), pick("Add to queue"),
		pick("Queue"), pick("Start queue"), pick("Try again"), pick("Quit"),
	), func(o *app.Options) { o.Downloader = downloader })
	s.prompter.autoSource = false
	s.run()
	s.requireScripted()
	if len(runs) != 3 || runs[0][len(runs[0])-1] != firstURL || runs[1][len(runs[1])-1] != firstURL || runs[2][len(runs[2])-1] != secondURL {
		t.Fatal("queue did not retry its current item before advancing")
	}
	if argumentAfter(runs[1], "--remux-video") != "mkv" || argumentAfter(runs[2], "--remux-video") != "mp4" {
		t.Fatal("queue lost reviewed format choices")
	}
	entries, err := (config.HistoryStore{Path: filepath.Join(filepath.Dir(s.store.Path), "history.json")}).Load()
	if err != nil || len(entries) != 2 || entries[0].Path != second || entries[1].Path != first {
		t.Fatal("verified queue outputs were not recorded once in completion order")
	}
}
