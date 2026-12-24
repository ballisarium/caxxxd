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
		pick("Video"), pick("Best available"), pick("MKV"),
		pick("Save only a part"), text("10"), text("20"), pick("Add to queue"),
	}
	replies := append([]answer{pick("Media URL"), text("https://media.example.test/first")}, clip...)
	replies = append(append(replies, pick("Media URL"), text("https://media.example.test/second")), clip...)
	replies = append(replies, pick("Queue"), pick("Start queue"), pick("‹ Back"), pick("Quit"), pick("Quit and lose them"))
	s := newSession(t, script(replies...), func(o *app.Options) { o.Trimmer = &interruptedTrimmer{} })
	s.prompter.autoSource = false
	s.run()

	s.requireScripted()
	s.requireDrawn("Clipping cancelled")
	if s.downloader.runs != 1 {
		t.Fatalf("yt-dlp ran %d times, want the stopped item only", s.downloader.runs)
	}
	if menu := s.prompter.menuFor("Download queue"); !slices.Contains(menu, "1 · Example Video") || !slices.Contains(menu, "2 · Example Video") {
		t.Fatalf("the stopped item and the rest do not both wait: %v", menu)
	}
}

func TestASkippedItemIsNotOfferedAgain(t *testing.T) {
	// A full disk stops the queue: the next item would fail the same way.
	downloader := newFakeDownloader(logEvent("ERROR: unable to write data: [Errno 28] No space left on device"), doneEvent(errors.New("download failed")))
	s := newSession(t, script(
		pick("Media URL"), text("https://media.example.test/first"), pick("Audio"), pick("Opus"), pick("Add to queue"),
		pick("Media URL"), text("https://media.example.test/second"), pick("Audio"), pick("Opus"), pick("Add to queue"),
		pick("Queue"), pick("Start queue"), pick("Skip item and view queue"), pick("‹ Back"),
		pick("Media URL"), answer{kind: answerText, err: app.ErrBack}, pick("Quit"), pick("Quit and lose them"),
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

func TestAQueueGoesOnPastAFailureAndTriesItAgainAtTheEnd(t *testing.T) {
	firstURL, secondURL := "https://media.example.test/first", "https://media.example.test/second"
	root := t.TempDir()
	first, second := filepath.Join(root, "first.mkv"), filepath.Join(root, "second.mp4")
	downloader := newFakeDownloader()
	downloader.setScripts(
		[]ytdlp.RunEvent{logEvent("ERROR: HTTP Error 503: Service Unavailable"), doneEvent(errors.New("download failed"))},
		[]ytdlp.RunEvent{completedEvent(second), doneEvent(nil)},
		[]ytdlp.RunEvent{completedEvent(first), doneEvent(nil)},
	)
	var runs [][]string
	downloader.onStart = func(args []string) { runs = append(runs, append([]string(nil), args...)) }
	s := newSession(t, script(
		pick("Media URL"), text(firstURL), pick("Video"), pick("Best available"), pick("MKV"), pick("Add to queue"),
		pick("Media URL"), text(secondURL), pick("Video"), pick("Best available"), pick("MP4"), pick("Add to queue"),
		pick("Queue"), pick("Start queue"), pick("1 · "), pick("‹ Back"), pick("Try the unfinished ones again"), pick("Quit"),
	), func(o *app.Options) { o.Downloader = downloader })
	s.prompter.autoSource = false
	s.run()

	s.requireScripted()
	s.requireDrawn("1 of 2 in the queue", "2 of 2 in the queue", "Queue finished", "Not saved", "Network or site error", "2 downloads")
	if len(runs) != 3 || runs[0][len(runs[0])-1] != firstURL || runs[1][len(runs[1])-1] != secondURL || runs[2][len(runs[2])-1] != firstURL {
		t.Fatal("the queue did not go on to the second item and back to the first")
	}
	if argumentAfter(runs[1], "--remux-video") != "mp4" || argumentAfter(runs[2], "--remux-video") != "mkv" {
		t.Fatal("queue lost reviewed format choices")
	}
	entries := historyOf(t, s)
	if len(entries) != 2 || entries[0].Path != first || entries[1].Path != second {
		t.Fatal("verified queue outputs were not recorded once in completion order")
	}
}

func TestQuittingAsksBeforeTheQueueIsLost(t *testing.T) {
	s := newSession(t, script(
		pick("Media URL"), text("https://media.example.test/first"), pick("Audio"), pick("Opus"), pick("Add to queue"),
		pick("Quit"), pick("Back to the queue"), pick("Start queue"), pick("Quit"),
	))
	s.prompter.autoSource = false
	s.run()

	s.requireScripted()
	s.requireDrawn("Download complete")
}
