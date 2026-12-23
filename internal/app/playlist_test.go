package app_test

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ballisarium/caxxxd/internal/app"
	"github.com/ballisarium/caxxxd/internal/config"
	"github.com/ballisarium/caxxxd/internal/domain"
	"github.com/ballisarium/caxxxd/internal/ytdlp"
)

// playlistRunner answers with a list of three songs.
type playlistRunner struct{}

func (playlistRunner) Output(_ context.Context, _ string, args ...string) ([]byte, error) {
	if slices.Contains(args, "--flat-playlist") {
		return []byte(`{"_type":"playlist","id":"2001","title":"Example EP","uploader":"Example Artist","extractor":"soundcloud:set",
			"entries":[{"_type":"url","ie_key":"Soundcloud","id":"1"},{"_type":"url","ie_key":"Soundcloud","id":"2"},{"_type":"url","ie_key":"Soundcloud","id":"3"}]}`), nil
	}
	return []byte(`{"_type":"playlist","entries":[{"id":"1","title":"One","extractor_key":"Soundcloud","duration":200,
		"formats":[{"format_id":"http_mp3_0_0","ext":"mp3","vcodec":"none","acodec":"mp3"}]}]}`), nil
}

func itemEvent(index int, title string, preview bool) ytdlp.RunEvent {
	return ytdlp.RunEvent{Parsed: ytdlp.Event{
		Kind: ytdlp.EventItem,
		Item: ytdlp.Item{Index: index, Total: 3, Title: title, Preview: preview},
	}}
}

// playlistSession chooses the sound of the list and starts the download.
func playlistSession(t *testing.T, downloader *fakeDownloader, extra ...answer) *session {
	t.Helper()
	replies := []answer{text(link), pick("Audio"), pick("Best source audio"), pick("Download")}
	return newSession(t, script(append(replies, extra...)...), func(o *app.Options) {
		o.Client.Runner = playlistRunner{}
		o.Downloader = downloader
	})
}

func historyOf(t *testing.T, s *session) []config.HistoryEntry {
	t.Helper()
	entries, err := (config.HistoryStore{Path: filepath.Join(filepath.Dir(s.store.Path), "history.json")}).Load()
	if err != nil {
		t.Fatal(err)
	}
	return entries
}

func TestAPlaylistIsDownloadedWhole(t *testing.T) {
	folder := filepath.Join(t.TempDir(), "Example EP")
	downloader := newFakeDownloader(
		itemEvent(1, "One", false), progressEvent(1_000_000, 2_000_000, 500_000, 2), completedEvent(filepath.Join(folder, "One [1] [audio].mp3")),
		itemEvent(2, "Two", true), progressEvent(1_000_000, 2_000_000, 500_000, 2), completedEvent(filepath.Join(folder, "Two [2] [audio].mp3")),
		itemEvent(3, "Three", false), completedEvent(filepath.Join(folder, "Three [3] [audio].mp3")),
		doneEvent(nil),
	)
	opened := ""
	s := playlistSession(t, downloader, pick("Open folder"), pick("Quit"))
	s = newSession(t, s.prompter, func(o *app.Options) {
		o.Client.Runner = playlistRunner{}
		o.Downloader = downloader
		o.OpenFile = func(path string) error { opened = path; return nil }
	}).run()

	s.requireScripted()
	s.requireNotAsked("Time range")
	s.requireDrawn("Example EP", "Example Artist", "Soundcloud", "3 items", "2 of 3", "Two", "Download complete", "3 files", "1 is a short preview")
	s.requireNotDrawn("Unknown duration")
	if menu := s.prompter.menuFor("Audio format"); slices.ContainsFunc(menu, func(label string) bool { return strings.HasPrefix(label, "Manual") }) {
		t.Fatalf("a stream of one item was offered for the whole list: %v", menu)
	}
	if menu := s.prompter.menuFor("Start?"); slices.Contains(menu, "Change time range") {
		t.Fatalf("a time range was offered for the whole list: %v", menu)
	}
	if output := s.argumentAfter("-o"); !strings.Contains(output, "/") {
		t.Fatalf("the files of a list are not kept together: %q", output)
	}
	if opened != folder {
		t.Fatalf("opened %q, want the folder %q", opened, folder)
	}
	entries := historyOf(t, s)
	if len(entries) != 1 || entries[0].Path != folder || entries[0].Items != 3 || entries[0].Mode != domain.MediaModeAudio {
		t.Fatalf("history = %+v, want the folder once", entries)
	}
}

func TestAMissingItemDoesNotHideTheSavedOnes(t *testing.T) {
	folder := filepath.Join(t.TempDir(), "Example EP")
	first, third := completedEvent(filepath.Join(folder, "One.mp3")), completedEvent(filepath.Join(folder, "Three.mp3"))
	downloader := newFakeDownloader()
	downloader.setScripts(
		[]ytdlp.RunEvent{itemEvent(1, "One", false), first, logEvent("ERROR: [soundcloud] 2: not available"), doneEvent(errors.New("exit status 1"))},
		[]ytdlp.RunEvent{itemEvent(1, "One", false), first, itemEvent(3, "Three", false), third, doneEvent(errors.New("exit status 1"))},
	)
	s := playlistSession(t, downloader, pick("Show details"), pick("Try again"), pick("Keep what was saved"), pick("Quit")).run()

	s.requireScripted()
	s.requireDrawn("Some items were not saved", "1 of 3", "2: not available", "2 of 3", "Saved in part", "2 files")
	s.requireNotDrawn("Download complete")
	if entries := historyOf(t, s); len(entries) != 1 || entries[0].Items != 2 {
		t.Fatalf("history = %+v, want the two files that are there", entries)
	}
}

func TestTheReasonAnItemIsMissingOutlivesTheOutputAfterIt(t *testing.T) {
	folder := filepath.Join(t.TempDir(), "Example EP")
	events := []ytdlp.RunEvent{logEvent("ERROR: [soundcloud] 1: not available"), itemEvent(2, "Two", false)}
	for range 40 {
		events = append(events, logEvent("[download] something about the next item"))
	}
	events = append(events, completedEvent(filepath.Join(folder, "Two.mp3")))

	failed := playlistSession(t, newFakeDownloader(append(events, doneEvent(errors.New("exit status 1")))...), pick("Show details")).run()
	failed.requireDrawn("1 of 3 items saved, and the details say why", "1: not available")

	// yt-dlp can also leave an item out without a word.
	silent := playlistSession(t, newFakeDownloader(events[1], events[len(events)-1], doneEvent(nil))).run()
	silent.requireDrawn("Some items were not saved", "1 of 3 items saved, and yt-dlp reported no error")
	silent.requireNotDrawn("details say why")
}

func TestOneItemOfAListIsDownloadedAlone(t *testing.T) {
	// The link stays that of the list, which may have grown since the lookup.
	s := newSession(t, script(text(link), pick("Audio"), pick("Best source audio"), pick("Download"), pick("Quit")), func(o *app.Options) {
		o.Client.Runner = stubRunner{payload: []byte(`{"_type":"playlist","id":"p","title":"EP","extractor":"soundcloud:set","entries":[
			{"id":"7","title":"Seven","extractor_key":"Soundcloud","duration":200,
			"formats":[{"format_id":"http_mp3_0_0","ext":"mp3","vcodec":"none","acodec":"mp3"}]}]}`)}
		o.Downloader = newFakeDownloader(completedEvent(filepath.Join(t.TempDir(), "Seven.mp3")), doneEvent(nil))
	}).run()
	s.requireScripted()
	if got := s.argumentAfter("--match-filters"); got != "id = '7'" {
		t.Fatalf("--match-filters = %q, want the item that was reviewed", got)
	}
}

func TestAPlaylistThatSavedNothingFailed(t *testing.T) {
	downloader := newFakeDownloader(logEvent("ERROR: unable to download: connection reset"), doneEvent(errors.New("exit status 1")))
	s := playlistSession(t, downloader, pick("Quit")).run()

	s.requireScripted()
	s.requireDrawn("Network or site error")
	s.requireNotDrawn("Some items were not saved")
}

func TestStoppingAPlaylistSaysWhatIsThere(t *testing.T) {
	downloader := newFakeDownloader(
		itemEvent(1, "One", false), completedEvent(filepath.Join(t.TempDir(), "Example EP", "One.mp3")),
		itemEvent(2, "Two", false), doneEvent(context.Canceled),
	)
	s := playlistSession(t, downloader).run()

	s.requireScripted()
	s.requireDrawn("Download cancelled", "1 of 3 items")
	s.requireAsked("Start?")
}

func TestAPlaylistRefusesWhatBelongsToOneItem(t *testing.T) {
	s := newSession(t, script(text(link), pick("Subtitles"), pick("‹ Back"), text(link)), func(o *app.Options) {
		o.Client.Runner = playlistRunner{}
	}).run()
	s.requireScripted()
	s.requireDrawn("Subtitles come one item at a time")
	s.requireNotAsked("Time range")

	clipped := newSession(t, script(text(link)), func(o *app.Options) {
		o.Client.Runner = playlistRunner{}
		o.Section = &domain.TimeRange{Start: 1, End: 2}
	}).run()
	if clipped.err == nil || !strings.Contains(clipped.err.Error(), "playlist") {
		t.Fatalf("Run() = %v, want --section refused for a playlist", clipped.err)
	}
}

func TestAQueuedPlaylistIsFollowedByTheNextItem(t *testing.T) {
	root := t.TempDir()
	downloader := newFakeDownloader()
	downloader.setScripts(
		[]ytdlp.RunEvent{
			itemEvent(1, "One", false), completedEvent(filepath.Join(root, "Example EP", "One.mp3")),
			itemEvent(2, "Two", false), completedEvent(filepath.Join(root, "Example EP", "Two.mp3")),
			itemEvent(3, "Three", false), completedEvent(filepath.Join(root, "Example EP", "Three.mp3")),
			doneEvent(nil),
		},
	)
	add := []answer{pick("Media URL"), text(link), pick("Audio"), pick("Opus"), pick("Add to queue")}
	s := newSession(t, script(append(append(add, add...), pick("Queue"), pick("Start queue"), pick("Quit"))...), func(o *app.Options) {
		o.Client.Runner = playlistRunner{}
		o.Downloader = downloader
	})
	s.prompter.autoSource = false
	s.run()

	s.requireScripted()
	s.requireDrawn("Completed: Example EP · 3 files")
	if downloader.runs != 2 {
		t.Fatalf("yt-dlp ran %d times, want both lists", downloader.runs)
	}
	if details := s.prompter.detailsFor("Download queue"); !strings.Contains(details[1], "3 items") {
		t.Fatalf("the queue does not say how many items a list has: %v", details)
	}
}

func TestAPreviewIsAnnouncedBeforeTheDownload(t *testing.T) {
	s := newSession(t, script(text(link), pick("Audio")), func(o *app.Options) {
		o.Client.Runner = stubRunner{payload: []byte(`{"id":"1","title":"One","extractor_key":"Soundcloud","duration":30,
			"formats":[{"format_id":"http_mp3_0_0_preview","ext":"mp3","vcodec":"none","acodec":"mp3"}]}`)}
	}).run()
	s.requireScripted()
	s.requireDrawn("Only a preview is available")
}
