package app_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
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
	replies := append([]answer{pick("Link"), text("https://media.example.test/first")}, clip...)
	replies = append(append(replies, pick("Link"), text("https://media.example.test/second")), clip...)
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
		pick("Link"), text("https://media.example.test/first"), pick("Audio"), pick("Opus"), pick("Add to queue"),
		pick("Link"), text("https://media.example.test/second"), pick("Audio"), pick("Opus"), pick("Add to queue"),
		pick("Queue"), pick("Start queue"), pick("Skip item and view queue"), pick("‹ Back"),
		pick("Link"), answer{kind: answerText, err: app.ErrBack}, pick("Quit"), pick("Quit and lose them"),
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
		pick("Link"), text(firstURL), pick("Video"), pick("Best available"), pick("MKV"), pick("Add to queue"),
		pick("Link"), text(secondURL), pick("Video"), pick("Best available"), pick("MP4"), pick("Add to queue"),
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
		pick("Link"), text("https://media.example.test/first"), pick("Audio"), pick("Opus"), pick("Add to queue"),
		pick("Quit"), pick("Back to the queue"), pick("Start queue"), pick("Quit"),
	))
	s.prompter.autoSource = false
	s.run()

	s.requireScripted()
	s.requireDrawn("Download complete")
}

// queueOf puts links in the queue as audio and starts it.
func queueOf(links ...string) []answer {
	var replies []answer
	for _, link := range links {
		replies = append(replies, pick("Link"), text(link), pick("Audio"), pick("Opus"), pick("Add to queue"))
	}
	return append(replies, pick("Queue"), pick("Start queue"))
}

func failed(line string) []ytdlp.RunEvent {
	return []ytdlp.RunEvent{logEvent("ERROR: " + line), doneEvent(errors.New("download failed"))}
}

func TestLeavingAFinishedQueueKeepsWhatCanStillBeSaved(t *testing.T) {
	const next = "https://media.example.test/next"
	file := filepath.Join(t.TempDir(), "song.opus")
	downloader := newFakeDownloader()
	downloader.setScripts(failed("HTTP Error 503: Service Unavailable"), failed("Video unavailable"), []ytdlp.RunEvent{completedEvent(file), doneEvent(nil)})
	replies := queueOf("https://media.example.test/busy", "https://media.example.test/gone", "https://media.example.test/fine")
	prompter := &pastingPrompter{
		scriptPrompter: script(append(replies, pick("‹ Back"), answer{kind: answerText, err: app.ErrBack}, pick("Queue"), pick("‹ Back"), pick("Quit"), pick("Quit and lose them"))...),
		after:          "Start queue", pastes: []string{"no link at all", next},
	}
	s := newSession(t, prompter.scriptPrompter, func(o *app.Options) { o.Downloader, o.Prompter = downloader, prompter })
	s.prompter.autoSource = false
	s.run()

	s.requireScripted()
	s.requireDrawn("That is not a link caxxxd can open", "1 unfinished download is in the queue again")
	menus := s.prompter.menusFor("Download queue")
	if last := menus[len(menus)-1]; len(last) != 3 || !slices.Contains(last, "1 · Example Video") {
		t.Fatalf("the queue holds %v, want the download that can work later and not the one that is gone", last)
	}
}

func TestAStoppedQueueRemembersWhatHasFailed(t *testing.T) {
	const full = "unable to write data: [Errno 28] No space left on device"
	file := filepath.Join(t.TempDir(), "song.opus")
	saved := []ytdlp.RunEvent{completedEvent(file), doneEvent(nil)}
	for name, test := range map[string]struct {
		scripts [][]ytdlp.RunEvent
		ways    []answer
		want    []string
	}{
		"skipped":            {[][]ytdlp.RunEvent{failed("Video unavailable"), failed(full), saved}, []answer{pick("Skip item"), pick("Start queue"), pick("Quit")}, []string{"Queue finished", "2 not saved"}},
		"skipped at the end": {[][]ytdlp.RunEvent{failed("Video unavailable"), saved, failed(full)}, []answer{pick("Skip item"), pick("Quit")}, []string{"Queue finished"}},
		"the rest taken out": {[][]ytdlp.RunEvent{failed("Video unavailable"), failed(full)}, []answer{pick("Skip item"), pick("1 · "), pick("Remove from queue"), pick("Quit")}, []string{"Queue finished"}},
	} {
		t.Run(name, func(t *testing.T) {
			downloader := newFakeDownloader()
			downloader.setScripts(test.scripts...)
			replies := queueOf("https://media.example.test/gone", "https://media.example.test/2", "https://media.example.test/3")
			s := newSession(t, script(append(replies, test.ways...)...), func(o *app.Options) { o.Downloader = downloader })
			s.prompter.autoSource = false
			s.run()

			s.requireScripted()
			s.requireDrawn(test.want...)
			last := s.prompter.menus[len(s.prompter.menus)-1]
			if last.labels[0] != "Try the unfinished ones again" || !slices.Contains(last.details, "media is unavailable") || !slices.Contains(last.details, "not enough disk space") {
				t.Fatalf("the end of the queue shows %v, want the two that failed before it was stopped", last)
			}
		})
	}
}

func TestAListStoppedInAQueueStaysInIt(t *testing.T) {
	downloader := newFakeDownloader()
	s := newSession(t, script(
		pick("Link"), text(link), pick("Audio"), pick("MP3"), pick("Add to queue"),
		pick("Queue"), pick("Start queue"), pick("Continue"), pick("Download another"), pick("Queue"), pick("Start queue"), pick("Quit"),
	), func(o *app.Options) { o.Client.Runner, o.Downloader = playlistRunner{}, downloader })
	s.prompter.autoSource = false
	saved := func(position int) []ytdlp.RunEvent {
		return []ytdlp.RunEvent{itemEvent(position, "Song", false), completedEvent(filepath.Join(s.outputDir, "Example EP [2001]", fmt.Sprintf("Song [%d] [MP3].mp3", position)))}
	}
	downloader.setScripts(append(saved(1), doneEvent(context.Canceled)), append(saved(2), doneEvent(context.Canceled)), append(saved(3), doneEvent(nil)))
	s.run()

	s.requireScripted()
	s.requireDrawn("Stopped", "1 unfinished download is in the queue again.", "Download complete")
}

func TestALinkThatFailedWaitsOnlyOnceInTheQueue(t *testing.T) {
	const again = "https://media.example.test/again"
	downloader := newFakeDownloader()
	downloader.setScripts(failed("HTTP Error 503: Service Unavailable"), failed("unable to write data: [Errno 28] No space left on device"), failed("Video unavailable"))
	replies := append(queueOf(again, "https://media.example.test/2", "https://media.example.test/3"), pick("Skip item and view queue"), pick("‹ Back"),
		pick("Link"), text(again), pick("Audio"), pick("Opus"), pick("Add to queue"), pick("Queue"), pick("Start queue"), pick("Quit"))
	s := newSession(t, script(replies...), func(o *app.Options) { o.Downloader = downloader })
	s.prompter.autoSource = false
	s.run()

	s.requireScripted()
	last := s.prompter.menus[len(s.prompter.menus)-1]
	if lines := slices.DeleteFunc(last.labels, func(label string) bool { return !strings.Contains(label, " · ") }); len(lines) != 3 {
		t.Fatalf("the end of the queue shows %v, want each of the three links once", lines)
	}
}

func TestAQueueOffersTheSessionOfTheBrowserAtItsEnd(t *testing.T) {
	file := filepath.Join(t.TempDir(), "song.opus")
	downloader := newFakeDownloader()
	downloader.setScripts(failed("Private video. Sign in if you've been granted access"), []ytdlp.RunEvent{completedEvent(file), doneEvent(nil)})
	replies := queueOf("https://media.example.test/mine", "https://media.example.test/2")
	s := newSession(t, script(append(replies, pick("Browser cookies"), pick("Helium"), pick("Quit"))...), func(o *app.Options) { o.Downloader = downloader })
	s.prompter.autoSource = false
	s.run()

	s.requireScripted()
	if downloader.runs != 3 || !slices.Contains(downloader.args, "--cookies-from-browser") {
		t.Fatalf("yt-dlp ran %d times, the last one with %v", downloader.runs, downloader.args)
	}
}
