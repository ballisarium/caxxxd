package app_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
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
			"entries":[{"_type":"url","ie_key":"Soundcloud","id":"1","title":"One"},{"_type":"url","ie_key":"Soundcloud","id":"2","title":"Two"},
			{"_type":"url","ie_key":"Soundcloud","id":"3","title":"Three"}]}`), nil
	}
	return []byte(`{"_type":"playlist","entries":[{"id":"1","title":"One","extractor_key":"Soundcloud","duration":200,
		"formats":[{"format_id":"http_mp3_0_0","ext":"mp3","vcodec":"none","acodec":"mp3"}]}]}`), nil
}

func itemEvent(index int, title string, preview bool) ytdlp.RunEvent {
	return ytdlp.RunEvent{Parsed: ytdlp.Event{
		Kind: ytdlp.EventItem,
		Item: ytdlp.Item{
			Index: index, Position: index, Total: 3, ID: strconv.Itoa(index), Site: "Soundcloud", Title: title, Preview: preview,
		},
	}}
}

// playlistSession chooses the sound of the list and starts the download.
func playlistSession(t *testing.T, downloader *fakeDownloader, extra ...answer) *session {
	t.Helper()
	replies := []answer{text(link), pick("Audio"), pick("Original audio"), pick("Download")}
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
	s.requireDrawn("Example EP", "Example Artist", "SoundCloud", "3 items", "2 of 3", "Two", "Download complete", "3 files", "1 is a short preview")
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

// archived returns the items a run was told to leave out.
func archived(t *testing.T, args []string) []string {
	t.Helper()
	path := argumentAfter(args, "--download-archive")
	if path == "" {
		return nil
	}
	lines, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return strings.Fields(strings.ReplaceAll(string(lines), "soundcloud ", ""))
}

func TestAMissingItemIsAskedForAgainWithoutTheSavedOnes(t *testing.T) {
	folder := filepath.Join(t.TempDir(), "Example EP")
	downloader := newFakeDownloader()
	var left [][]string
	downloader.onStart = func(args []string) { left = append(left, archived(t, args)) }
	downloader.setScripts(
		[]ytdlp.RunEvent{
			itemEvent(1, "One", false), completedEvent(filepath.Join(folder, "One.mp3")),
			logEvent("ERROR: [soundcloud] 2: Unable to download webpage: HTTP Error 503: Service Unavailable"), doneEvent(errors.New("exit status 1")),
		},
		[]ytdlp.RunEvent{
			logEvent("ERROR: [soundcloud] 2: This track is no longer available"),
			itemEvent(3, "Three", false), completedEvent(filepath.Join(folder, "Three.mp3")), doneEvent(errors.New("exit status 1")),
		},
	)
	s := playlistSession(t, downloader,
		pick("Try the missing ones again"), pick("Show what is missing"), pick("‹ Back"), pick("Quit")).run()

	s.requireScripted()
	s.requireDrawn("Some items were not saved", "1 of 3 items", "2 files")
	s.requireNotDrawn("Download complete")
	if want := [][]string{nil, {"1"}}; !reflect.DeepEqual(left, want) {
		t.Fatalf("left out %v, want %v", left, want)
	}
	if rows, details := s.prompter.menuFor("What is missing"), s.prompter.detailsFor("What is missing"); !slices.Equal(rows, []string{"‹ Back", "2 · Two"}) ||
		details[1] != "media is unavailable" {
		t.Fatalf("missing: %q %q", rows, details)
	}
	// An item that is gone for good is not worth another try.
	menus := s.prompter.menusFor("What now?")
	if menu := menus[len(menus)-1]; menu[0] != "Open folder" {
		t.Fatalf("the first choice is %q", menu[0])
	}
	if entries := historyOf(t, s); len(entries) != 1 || entries[0].Items != 2 {
		t.Fatalf("history = %+v, want the two files that are there", entries)
	}
}

func TestAListOffersTheSessionOfTheBrowserForWhatIsPrivate(t *testing.T) {
	folder := filepath.Join(t.TempDir(), "Example EP")
	downloader := newFakeDownloader()
	var left []string
	downloader.onStart = func(args []string) { left = archived(t, args) }
	downloader.setScripts(
		[]ytdlp.RunEvent{
			itemEvent(1, "One", false), completedEvent(filepath.Join(folder, "One.mp3")),
			logEvent("ERROR: [soundcloud] 2: Private video. Sign in if you've been granted access"),
			itemEvent(3, "Three", false), completedEvent(filepath.Join(folder, "Three.mp3")), doneEvent(errors.New("exit status 1")),
		},
		[]ytdlp.RunEvent{itemEvent(2, "Two", false), completedEvent(filepath.Join(folder, "Two.mp3")), doneEvent(nil)},
	)
	s := playlistSession(t, downloader, pick("Browser cookies"), pick("Helium"), pick("Quit")).run()

	s.requireScripted()
	s.requireDrawn("1 of 3 items", "Download complete")
	if !slices.Equal(left, []string{"1", "3"}) || !slices.Contains(downloader.args, "--cookies-from-browser") {
		t.Fatalf("the second run left out %v and was given %v", left, downloader.args)
	}
}

func TestTheReasonAnItemIsMissingOutlivesTheOutputAfterIt(t *testing.T) {
	folder := filepath.Join(t.TempDir(), "Example EP")
	events := []ytdlp.RunEvent{logEvent("ERROR: [soundcloud] 1: not available"), itemEvent(2, "Two", false)}
	for range 40 {
		events = append(events, logEvent("[download] something about the next item"))
	}
	events = append(events, completedEvent(filepath.Join(folder, "Two.mp3")), doneEvent(errors.New("exit status 1")))

	s := playlistSession(t, newFakeDownloader(events...), pick("Show what is missing")).run()
	s.requireDrawn("Some items were not saved", "2 of 3 items")
	// yt-dlp can also leave an item out without a word.
	if details := s.prompter.detailsFor("What is missing"); !slices.Equal(details, []string{"", "not available", "yt-dlp gave no reason"}) {
		t.Fatalf("reasons: %q", details)
	}
}

func TestSongsThatAreThereAlreadyAreLeftAlone(t *testing.T) {
	// yt-dlp would write the tags of a finished file again, over the owner's own.
	downloader := newFakeDownloader()
	var left []string
	downloader.onStart = func(args []string) { left = archived(t, args) }
	s := playlistSession(t, downloader, pick("Quit"))
	folder := filepath.Join(s.outputDir, "Example EP [2001]")
	if err := os.MkdirAll(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"Old title [1] [audio].opus", "Two [2] [audio].mp3", "Three [3] [MP3].mp3"} {
		if err := os.WriteFile(filepath.Join(folder, name), []byte("song"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	downloader.setScript(itemEvent(3, "Three", false), completedEvent(filepath.Join(folder, "Three [3] [audio].mp3")), doneEvent(nil))
	s.run()

	s.requireScripted()
	s.requireDrawn("Download complete", "Already there", "2 files", "1 file")
	if !slices.Equal(left, []string{"1", "2"}) {
		t.Fatalf("left out %v, want the two that are there", left)
	}

	whole := newSession(t, script(text(link), pick("Audio"), pick("Original audio"), pick("Download"), pick("Quit")), func(o *app.Options) {
		o.Client.Runner = playlistRunner{}
		o.Downloader = downloader
	})
	whole.outputDir = s.outputDir
	if err := whole.store.Save(config.Config{OutputDir: s.outputDir, AudioFormat: domain.AudioFormatSource}); err != nil {
		t.Fatal(err)
	}
	whole.run()
	whole.requireScripted()
	whole.requireDrawn("You already have all of it", "3 files")
	if downloader.runs != 1 {
		t.Fatal("yt-dlp was started for a list that is there as a whole")
	}
}

// innerLists is a page that lists two albums, the second by its address alone.
var innerLists = stubRunner{payload: []byte(`{"_type":"playlist","id":"artist","title":"Artist","extractor":"youtube:tab","extractor_key":"YoutubeTab","entries":[
	{"_type":"url","id":"A1","title":"First","url":"https://a.test/sets/first"},{"_type":"url","url":"https://a.test/album/second"}]}`)}

func TestSongsInTheListsOfAListAreLeftAlone(t *testing.T) {
	downloader := newFakeDownloader(doneEvent(nil))
	s := newSession(t, script(text(link), pick("Audio"), pick("MP3"), pick("Download"), pick("Quit")), func(o *app.Options) {
		o.Client.Runner, o.Downloader = innerLists, downloader
	})
	folderOf(t, filepath.Join(s.outputDir, "First [A1]"), "One [11] [MP3].mp3", "Two [12] [M4A].m4a")
	folderOf(t, filepath.Join(s.outputDir, "Second [second]"), "Three [13] [MP3].mp3")
	folderOf(t, filepath.Join(s.outputDir, "Not in the list [B1]"), "Four [14] [MP3].mp3")
	folderOf(t, filepath.Join(s.outputDir, "Artist [artist]"), "A single [HD] [15] [MP3].mp3")
	s.run()

	s.requireScripted()
	s.requireDrawn("You already have all of it", "3 files")
	// The same song can still be missing from another list.
	if filters := filtersOf(downloader.args); !slices.Equal(filters, []string{
		"!is_live & playlist_id = 'A1' & id !~= '^(?:11)$'",
		"!is_live & playlist_id = 'artist' & id !~= '^(?:15)$'",
		"!is_live & playlist_id = 'second' & id !~= '^(?:13)$'",
		"!is_live & playlist_id !=? 'A1' & playlist_id !=? 'artist' & playlist_id !=? 'second'",
	}) {
		t.Fatalf("the tags of the owner are not safe from yt-dlp with %q", filters)
	}
}

// filtersOf returns the filters of a run. An item has to pass one of them.
func filtersOf(args []string) (filters []string) {
	for index, arg := range args[1:] {
		if args[index] == "--match-filters" {
			filters = append(filters, arg)
		}
	}
	return filters
}

func TestAnItemMissingFromTheListsOfAListIsNamed(t *testing.T) {
	downloader := newFakeDownloader()
	s := newSession(t, script(text(link), pick("Audio"), pick("MP3"), pick("Download"), pick("Show what is missing"), pick("‹ Back"), pick("Try the missing"), pick("Quit")), func(o *app.Options) {
		o.Client.Runner, o.Downloader = innerLists, downloader
	})
	song := func(name string) ytdlp.RunEvent {
		return completedEvent(filepath.Join(s.outputDir, "First [A1]", name))
	}
	downloader.setScripts([]ytdlp.RunEvent{
		itemEvent(1, "One", false), song("One [1] [MP3].mp3"),
		itemEvent(2, "Two", false), logEvent("ERROR: unable to download video data: HTTP Error 404: Not Found"),
		logEvent("ERROR: [Site] A1: Private video"), doneEvent(errors.New("exit status 1")),
	}, []ytdlp.RunEvent{itemEvent(2, "Two", false), song("Two [2] [MP3].mp3"), doneEvent(nil)})
	s.run()

	s.requireScripted()
	s.requireDrawn("Some items were not saved", "Missing", "2 items", "Download complete")
	if missing := s.prompter.menuFor("What is missing"); !slices.Equal(missing, []string{"‹ Back", "1 · Two", "2 · First"}) {
		t.Fatalf("named as missing: %q", missing)
	}
}

func TestAnItemOfTwoListsCanBeMissingFromOne(t *testing.T) {
	in := func(list string) ytdlp.RunEvent {
		return ytdlp.RunEvent{Parsed: ytdlp.Event{Kind: ytdlp.EventItem, Item: ytdlp.Item{ID: "1", Site: "Site", Title: "One", Index: 1, Position: 1, List: "Singles", ListID: list}}}
	}
	downloader := newFakeDownloader()
	s := newSession(t, script(text(link), pick("Audio"), pick("MP3"), pick("Download"), pick("Quit")), func(o *app.Options) {
		o.Client.Runner, o.Downloader = innerLists, downloader
	})
	downloader.setScript(in("A1"), logEvent("ERROR: unable to download video data: HTTP Error 503: Service Unavailable"),
		in("second"), completedEvent(filepath.Join(s.outputDir, "Second [second]", "One [1] [MP3].mp3")), doneEvent(errors.New("exit status 1")))
	s.run()

	s.requireScripted()
	s.requireDrawn("Some items were not saved", "1 item")
}

func TestVideosInTheListsOfAListAreComparedFirst(t *testing.T) {
	downloader := newFakeDownloader()
	s := newSession(t, script(text(link), pick("Video"), pick("Best available"), pick("MKV"), pick("Download"), pick("Quit")), func(o *app.Options) {
		o.Client.Runner, o.Downloader = innerLists, downloader
	})
	folder := filepath.Join(s.outputDir, "First [A1]")
	folderOf(t, folder, "One [11] [720p].mkv", "Two [12] [360p].mkv")
	seen := func(id, name string) []ytdlp.RunEvent {
		return []ytdlp.RunEvent{{Parsed: ytdlp.Event{Kind: ytdlp.EventItem, Item: ytdlp.Item{ID: id, Index: 1, Position: 1}}},
			{Parsed: ytdlp.Event{Kind: ytdlp.EventName, FilePath: filepath.Join(folder, name)}}}
	}
	downloader.setScripts(append(append(seen("11", "One [11] [720p].mkv"), seen("12", "Two [12] [1080p].mkv")...), doneEvent(nil)), []ytdlp.RunEvent{doneEvent(nil)})
	var filters []string
	downloader.onStart = func(args []string) { filters = append(filters, filtersOf(args)...) }
	s.run()

	s.requireScripted()
	if want := []string{"id ~= '^(?:11|12|A1)$' & !is_live", "!is_live & playlist_id = 'A1' & id !~= '^(?:11)$'", "!is_live & playlist_id !=? 'A1'"}; !slices.Equal(filters, want) {
		t.Fatalf("yt-dlp ran with %q, want %q", filters, want)
	}
}

func TestVideosOfThisRunAreNotLookedAtAgain(t *testing.T) {
	downloader := newFakeDownloader()
	s := newSession(t, script(text(link), pick("Video"), pick("Best available"), pick("MKV"), pick("Download"), pick("Try the missing"), pick("Quit")), func(o *app.Options) {
		o.Client.Runner, o.Downloader = stubRunner{payload: []byte(`{"_type":"playlist","id":"PL1","title":"Clips","extractor":"youtube:tab","entries":[
			{"_type":"url","ie_key":"Youtube","id":"1","title":"One"},{"_type":"url","ie_key":"Youtube","id":"2","title":"Two"}]}`)}, downloader
	})
	path := filepath.Join(s.outputDir, "Clips [PL1]", "One [1] [720p].mkv")
	downloader.setScripts([]ytdlp.RunEvent{itemEvent(1, "One", false), completedEvent(path), doneEvent(errors.New("exit status 1"))}, []ytdlp.RunEvent{doneEvent(nil)})
	s.run()

	s.requireScripted()
	if s.downloader.runs != 2 || slices.Contains(s.downloader.args, "--simulate") {
		t.Fatalf("yt-dlp ran %d times, last with %q", s.downloader.runs, s.downloader.args)
	}
}

func TestOneItemOfAListIsDownloadedAlone(t *testing.T) {
	// The link stays that of the list, which may have grown since the lookup.
	s := newSession(t, script(text(link), pick("Audio"), pick("Original audio"), pick("Download"), pick("Quit")), func(o *app.Options) {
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
	s := playlistSession(t, downloader, pick("Open folder"), pick("Continue"), pick("Quit")).run()

	s.requireScripted()
	s.requireDrawn("Stopped", "1 file", "2 of 3 items")
	if downloader.runs != 2 {
		t.Fatalf("yt-dlp ran %d times, want the list continued", downloader.runs)
	}
	if entries := historyOf(t, s); len(entries) != 1 || entries[0].Items != 1 {
		t.Fatalf("history = %+v, want the file that is there", entries)
	}
}

func TestAPlaylistRefusesWhatBelongsToOneItem(t *testing.T) {
	s := newSession(t, script(text(link), pick("Audio"), pick("Opus")), func(o *app.Options) {
		o.Client.Runner = playlistRunner{}
	}).run()
	s.requireScripted()
	if menu := s.prompter.menuFor("What do you want"); slices.Contains(menu, "Subtitles") {
		t.Fatalf("subtitles come one item at a time, and the menu is %q", menu)
	}
	if menu := s.prompter.menuFor("Start?"); slices.Contains(menu, "Save only a part") {
		t.Fatalf("a playlist has no single timeline, and the menu is %q", menu)
	}

	clipped := newSession(t, script(), func(o *app.Options) {
		o.Client.Runner = playlistRunner{}
		o.InitialURL = link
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
	add := func(link string) []answer {
		return []answer{pick("Link"), text(link), pick("Audio"), pick("Opus"), pick("Add to queue")}
	}
	s := newSession(t, script(append(append(add(link), add(link+"&other=1")...), pick("Queue"), pick("Start queue"), pick("Quit"))...), func(o *app.Options) {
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

func TestSomeItemsOfAListCanBeChosen(t *testing.T) {
	folder := filepath.Join(t.TempDir(), "Example EP")
	downloader := newFakeDownloader(itemEvent(2, "Two", false), completedEvent(filepath.Join(folder, "Two.mp3")), doneEvent(nil))
	s := newSession(t, script(
		text(link), pick("Audio"), pick("Original audio"),
		pick("Choose items"), pick("By number"), text("7"), text("2-3"),
		pick("Choose items"), pick("Pick from a list"), pick("✓ 3 · Three"), pick("Done"),
		pick("Download"), pick("Quit"),
	), func(o *app.Options) {
		o.Client.Runner = playlistRunner{}
		o.Downloader = downloader
	}).run()

	s.requireScripted()
	s.requireDrawn("the numbers go from 1 to 3", "Download complete")
	if prefill := s.prompter.prefills[len(s.prompter.prefills)-1]; prefill != "7" {
		t.Fatalf("the refused numbers became %q, want them back to be corrected", prefill)
	}
	if got := s.argumentAfter("--playlist-items"); got != "2" {
		t.Fatalf("--playlist-items = %q, want the one that was left", got)
	}
}

func TestAListDoesNotWaitForALiveStream(t *testing.T) {
	downloader := newFakeDownloader()
	s := playlistSession(t, downloader, pick("Show what is missing"))
	downloader.setScript(
		itemEvent(1, "One", false), completedEvent(filepath.Join(s.outputDir, "Example EP", "One.mp3")),
		ytdlp.RunEvent{Parsed: ytdlp.Event{Kind: ytdlp.EventLive, Item: ytdlp.Item{Index: 2, Position: 2, ID: "2", Live: true}}},
		itemEvent(3, "Three", false), completedEvent(filepath.Join(s.outputDir, "Example EP", "Three.mp3")),
		doneEvent(nil),
	)
	s.run()

	if details := s.prompter.detailsFor("What is missing"); !slices.Equal(details, []string{"", "live right now, open it by itself"}) {
		t.Fatalf("reasons: %q", details)
	}
	if rows := s.prompter.menuFor("What now?"); slices.Contains(rows, "Try the missing ones again") {
		t.Fatalf("a stream that is still live is offered again: %q", rows)
	}
}

func TestAListWithoutASavedItemSaysWhyForEachOfThem(t *testing.T) {
	gone, private := "ERROR: [soundcloud] %d: This track is no longer available", "ERROR: [soundcloud] %d: Private video"
	for _, test := range []struct {
		name    string
		reasons []string
		rows    []answer
		want    []string
	}{
		{"different ones", []string{gone, gone, private}, []answer{pick("Show what is missing")}, []string{"Nothing was saved", "3 of 3 items"}},
		{"the same one", []string{gone, gone, gone}, []answer{pick("Quit")}, []string{"Media is unavailable", "None of the 3 items was saved."}},
	} {
		t.Run(test.name, func(t *testing.T) {
			var events []ytdlp.RunEvent
			for index, reason := range test.reasons {
				events = append(events, logEvent(fmt.Sprintf(reason, index+1)))
			}
			s := playlistSession(t, newFakeDownloader(append(events, doneEvent(errors.New("exit status 1")))...), test.rows...).run()

			s.requireScripted()
			s.requireDrawn(test.want...)
			if rows := s.prompter.menuFor("What now?"); slices.Contains(rows, "Open folder") {
				t.Fatalf("an empty folder is offered: %q", rows)
			}
		})
	}
}
