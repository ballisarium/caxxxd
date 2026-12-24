package app

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ballisarium/caxxxd/internal/config"
	"github.com/ballisarium/caxxxd/internal/domain"
	"github.com/ballisarium/caxxxd/internal/ui"
	"github.com/ballisarium/caxxxd/internal/ytdlp"
)

type historyTestPrompter struct {
	picks     []int
	questions []string
	menus     [][]Choice
	initial   []int
}

func (p *historyTestPrompter) Text(string, string, string) (string, error) {
	return "", ErrInterrupted
}

func (p *historyTestPrompter) Choose(question string, choices []Choice, initial int) (int, error) {
	p.questions = append(p.questions, question)
	p.menus = append(p.menus, append([]Choice(nil), choices...))
	p.initial = append(p.initial, initial)
	if len(p.picks) == 0 {
		return 0, ErrInterrupted
	}
	pick := p.picks[0]
	p.picks = p.picks[1:]
	return pick, nil
}

func newHistoryTestApp(t *testing.T, picks ...int) (*App, config.HistoryStore, *historyTestPrompter) {
	t.Helper()
	root := t.TempDir()
	prompt := &historyTestPrompter{picks: picks}
	configStore := config.NewStore(filepath.Join(root, "config.json"))
	app := &App{
		options: Options{
			ConfigStore: configStore,
			OpenFile:    func(string) error { return nil },
			RevealFile:  func(string) error { return nil },
		},
		prompt:      prompt,
		preferences: config.Default(),
	}
	history := config.HistoryStore{Path: filepath.Join(root, "history.json")}
	return app, history, prompt
}

func writeHistoryMedia(t *testing.T, history config.HistoryStore, name string, entry config.HistoryEntry) string {
	t.Helper()
	path := filepath.Join(filepath.Dir(history.Path), name)
	if err := os.WriteFile(path, []byte("verified media"), 0o600); err != nil {
		t.Fatal(err)
	}
	entry.Path = path
	if err := history.Add(entry); err != nil {
		t.Fatalf("add history entry: %v", err)
	}
	return path
}

func TestAskHistoryListsUnavailableFileAndRepeatRestoresSettings(t *testing.T) {
	app, history, prompt := newHistoryTestApp(t, 0, 0)
	completedAt := time.Date(2026, time.January, 2, 3, 4, 0, 0, time.UTC)
	path := writeHistoryMedia(t, history, "song.mp3", config.HistoryEntry{
		Name:        "ignored-name.mp3",
		Size:        999,
		CompletedAt: completedAt,
		Mode:        domain.MediaModeAudio,
		AudioFormat: domain.AudioFormatFLAC,
	})
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}

	app.outputDir = "previous-output"
	app.preferences.OutputDir = "previous-output"
	app.preferences.AudioFormat = domain.AudioFormatMP3
	app.audioFormat = domain.AudioFormatMP3
	app.url = "UNSAVED_URL_SENTINEL"
	app.initialURL = "UNSAVED_PREFILL_SENTINEL"
	app.info = ytdlp.MediaInfo{Title: "UNSAVED_TITLE_SENTINEL"}
	app.mode = domain.MediaModeVideo
	openCalls, revealCalls := 0, 0
	app.options.OpenFile = func(string) error { openCalls++; return nil }
	app.options.RevealFile = func(string) error { revealCalls++; return nil }

	next, err := app.askHistory()
	if err != nil {
		t.Fatalf("askHistory: %v", err)
	}
	if next != stageLink {
		t.Fatalf("repeat returned stage %v, want stageLink", next)
	}
	if app.url != "" || app.initialURL != "" || app.info.Title != "" {
		t.Fatalf("repeat retained old link state: url=%q initial=%q info=%#v", app.url, app.initialURL, app.info)
	}
	if app.outputDir != filepath.Dir(path) {
		t.Fatalf("repeat output directory = %q, want %q", app.outputDir, filepath.Dir(path))
	}
	if app.mode != domain.MediaModeAudio || app.audioFormat != domain.AudioFormatFLAC {
		t.Fatalf("repeat audio settings = mode %q, format %q", app.mode, app.audioFormat)
	}
	// Nothing has been downloaded with them yet, so they are not remembered.
	if app.preferences.OutputDir != "previous-output" || app.preferences.AudioFormat != domain.AudioFormatMP3 {
		t.Fatalf("repeat changed the preferences: %+v", app.preferences)
	}
	if openCalls != 0 || revealCalls != 0 {
		t.Fatalf("missing file actions were invoked: open=%d reveal=%d", openCalls, revealCalls)
	}
	if len(prompt.menus) != 2 {
		t.Fatalf("got %d menus, want history list and item actions", len(prompt.menus))
	}
	item := prompt.menus[0][0]
	if item.Label != filepath.Base(path) {
		t.Fatalf("history label = %q, want basename %q", item.Label, filepath.Base(path))
	}
	if !strings.HasPrefix(item.Detail, "missing") || !strings.Contains(item.Detail, ui.FormatSize(int64(len("verified media")), false)) || !strings.Contains(item.Detail, completedAt.Local().Format("2006-01-02 15:04")) {
		t.Fatalf("history detail does not describe missing file, size, and time: %q", item.Detail)
	}
	for _, choice := range prompt.menus[1] {
		if choice.Label == "Open" || choice.Label == "Show in Finder" {
			t.Fatalf("missing file offered action %q", choice.Label)
		}
	}

	payload, err := os.ReadFile(history.Path)
	if err != nil {
		t.Fatalf("read history: %v", err)
	}
	for _, forbidden := range []string{"UNSAVED_URL_SENTINEL", "UNSAVED_PREFILL_SENTINEL", "UNSAVED_TITLE_SENTINEL"} {
		if strings.Contains(string(payload), forbidden) {
			t.Fatalf("history persisted private session state %q", forbidden)
		}
	}
}

func TestAskHistoryRepeatRestoresVideoContainer(t *testing.T) {
	app, history, prompt := newHistoryTestApp(t, 0, 2)
	path := writeHistoryMedia(t, history, "video.mkv", config.HistoryEntry{
		CompletedAt:    time.Now(),
		Mode:           domain.MediaModeVideo,
		VideoContainer: domain.VideoContainerWebM,
	})

	next, err := app.askHistory()
	if err != nil {
		t.Fatalf("askHistory: %v", err)
	}
	if next != stageLink || app.mode != domain.MediaModeVideo {
		t.Fatalf("repeat returned stage %v with mode %q", next, app.mode)
	}
	if app.container != domain.VideoContainerWebM {
		t.Fatalf("repeat video container = %q", app.container)
	}
	if app.outputDir != filepath.Dir(path) {
		t.Fatalf("repeat output directory = %q, want %q", app.outputDir, filepath.Dir(path))
	}
	if len(prompt.menus) != 2 || prompt.menus[1][2].Label != "Repeat with these settings" {
		t.Fatalf("history actions = %#v", prompt.menus)
	}
}

func TestAskHistoryOpenAndRevealUseInjectedActions(t *testing.T) {
	for _, test := range []struct {
		name       string
		pick       int
		wantOpen   bool
		wantReveal bool
	}{
		{name: "open", pick: 0, wantOpen: true},
		{name: "reveal", pick: 1, wantReveal: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			app, history, prompt := newHistoryTestApp(t, 0, test.pick)
			path := writeHistoryMedia(t, history, "item.mp4", config.HistoryEntry{
				CompletedAt: time.Now(),
				Mode:        domain.MediaModeVideo,
			})
			var opened, revealed string
			app.options.OpenFile = func(value string) error { opened = value; return nil }
			app.options.RevealFile = func(value string) error { revealed = value; return nil }

			next, err := app.askHistory()
			if err != nil {
				t.Fatalf("askHistory: %v", err)
			}
			if next != stageHistory {
				t.Fatalf("action returned stage %v, want stageHistory", next)
			}
			if test.wantOpen && opened != path || !test.wantOpen && opened != "" {
				t.Fatalf("OpenFile received %q, wantOpen=%v", opened, test.wantOpen)
			}
			if test.wantReveal && revealed != path || !test.wantReveal && revealed != "" {
				t.Fatalf("RevealFile received %q, wantReveal=%v", revealed, test.wantReveal)
			}
			if len(prompt.menus) != 2 {
				t.Fatalf("got %d menus, want 2", len(prompt.menus))
			}
		})
	}
}

func TestRecordHistoryStoresCompletedFileWithoutSessionData(t *testing.T) {
	app, history, _ := newHistoryTestApp(t)
	path := filepath.Join(filepath.Dir(history.Path), "done.mkv")
	if err := os.WriteFile(path, []byte("verified media"), 0o600); err != nil {
		t.Fatal(err)
	}
	app.completedPath = path
	app.mode = domain.MediaModeVideo
	app.container = domain.VideoContainerMP4
	app.url = "UNSAVED_URL_SENTINEL"
	app.preferences.CookieBrowser = "UNSAVED_COOKIE_SENTINEL"
	app.logs = []string{"UNSAVED_LOG_SENTINEL"}

	app.recordHistory()

	entries, err := history.Load()
	if err != nil {
		t.Fatalf("Load history: %v", err)
	}
	if len(entries) != 1 || entries[0].Path != path || entries[0].Mode != domain.MediaModeVideo || entries[0].VideoContainer != domain.VideoContainerMP4 {
		t.Fatalf("recorded entry = %#v", entries)
	}
	payload, err := os.ReadFile(history.Path)
	if err != nil {
		t.Fatalf("read history: %v", err)
	}
	for _, forbidden := range []string{"UNSAVED_URL_SENTINEL", "UNSAVED_COOKIE_SENTINEL", "UNSAVED_LOG_SENTINEL"} {
		if strings.Contains(string(payload), forbidden) {
			t.Fatalf("history persisted %q", forbidden)
		}
	}
}

func TestHistoryDoesNotGuessTheContainerOfHandPickedStreams(t *testing.T) {
	app, history, _ := newHistoryTestApp(t)
	path := filepath.Join(filepath.Dir(history.Path), "done.mp4")
	if err := os.WriteFile(path, []byte("verified media"), 0o600); err != nil {
		t.Fatal(err)
	}
	app.completedPath = path
	app.mode = domain.MediaModeVideo
	app.container = domain.VideoContainerMKV
	app.manual = manualSelection{muxedID: "18"}

	app.recordHistory()

	entries, err := history.Load()
	if err != nil || len(entries) != 1 {
		t.Fatalf("history = %#v, %v", entries, err)
	}
	if entries[0].VideoContainer != "" {
		t.Fatalf("history says %q about an MP4 picked by hand", entries[0].VideoContainer)
	}
}

func TestRecordHistoryFailureIsNonFatalAndCarriesHint(t *testing.T) {
	app, _, _ := newHistoryTestApp(t)
	app.completedPath = filepath.Join(t.TempDir(), "missing.mp4")
	app.mode = domain.MediaModeAudio
	app.audioFormat = domain.AudioFormatMP3

	app.recordHistory()

	if len(app.pending) != 1 || !app.pending[0].quiet {
		t.Fatalf("history failure did not queue one quiet hint: %#v", app.pending)
	}
	if app.pending[0].title == "" {
		t.Fatal("history failure queued an empty hint")
	}
}

func TestADamagedHistoryIsKeptAndANewOneStarted(t *testing.T) {
	app, history, _ := newHistoryTestApp(t)
	damaged := []byte(`[{"path":"/half`)
	if err := os.WriteFile(history.Path, damaged, 0o600); err != nil {
		t.Fatal(err)
	}
	app.mode = domain.MediaModeAudio
	app.completedPath = filepath.Join(filepath.Dir(history.Path), "song.mp3")
	if err := os.WriteFile(app.completedPath, []byte("verified media"), 0o600); err != nil {
		t.Fatal(err)
	}

	app.recordHistory()

	if entries, err := history.Load(); err != nil || len(entries) != 1 {
		t.Fatalf("the download is not in the new history: %v, %v", entries, err)
	}
	if kept, err := os.ReadFile(history.Path + ".broken"); err != nil || string(kept) != string(damaged) {
		t.Fatalf("the old history is lost: %q, %v", kept, err)
	}
	if len(app.pending) != 1 || !strings.Contains(app.pending[0].title, "was damaged") {
		t.Fatalf("nothing is said about it: %+v", app.pending)
	}
}

func TestARepeatRestoresTheResolutionAndTheCover(t *testing.T) {
	app, history, _ := newHistoryTestApp(t, 0, 2)
	path := filepath.Join(filepath.Dir(history.Path), "small.mp4")
	if err := os.WriteFile(path, []byte("verified media"), 0o600); err != nil {
		t.Fatal(err)
	}
	app.mode, app.completedPath = domain.MediaModeVideo, path
	app.container, app.maxHeight = domain.VideoContainerMP4, 360
	app.recordHistory()
	app.maxHeight = 0

	if _, err := app.askHistory(); err != nil {
		t.Fatal(err)
	}
	if app.maxHeight != 360 || app.container != domain.VideoContainerMP4 {
		t.Fatalf("a repeat asks for %dp in %s", app.maxHeight, app.container)
	}
	if app.repeatHistoryEntry(config.HistoryEntry{Path: path, Mode: domain.MediaModeCover}); app.mode != domain.MediaModeCover {
		t.Fatalf("a repeated cover starts as %q", app.mode)
	}
}

func TestTheHistoryStaysWhereItWas(t *testing.T) {
	app, history, prompt := newHistoryTestApp(t, 1, 3, 2)
	for _, name := range []string{"a.mp3", "b.mp3"} {
		writeHistoryMedia(t, history, name, config.HistoryEntry{Mode: domain.MediaModeAudio})
	}
	for range 2 {
		if next, err := app.askHistory(); err != nil {
			t.Fatal(next, err)
		}
	}
	if want := []int{0, 0, 1}; !slices.Equal(prompt.initial, want) {
		t.Fatalf("the menus started on the rows %v, want %v", prompt.initial, want)
	}
}

func TestARepeatGivesTheFolderBack(t *testing.T) {
	app, history, _ := newHistoryTestApp(t)
	usual := app.preferences.OutputDir
	app.outputDir = usual
	other := filepath.Join(filepath.Dir(history.Path), "other")
	entry := config.HistoryEntry{Path: filepath.Join(other, "talk.srt"), Mode: domain.MediaModeSubtitles, SubtitleFormat: domain.SubtitleFormatSRT}
	app.repeatHistoryEntry(entry)
	if app.outputDir != other || app.subtitleFormat != domain.SubtitleFormatSRT {
		t.Fatalf("a repeat saves %q to %q", app.subtitleFormat, app.outputDir)
	}
	app.savePreferences()
	if kept, err := app.options.ConfigStore.Load(); err != nil || kept.OutputDir != usual {
		t.Fatalf("the folder of an old download became the setting: %q, %v", kept.OutputDir, err)
	}
	if app.resetForNextDownload(); app.outputDir != usual {
		t.Fatalf("the next download goes to %q", app.outputDir)
	}
}

func TestASmallerSizeThanThereIsStartsOnTheSmallest(t *testing.T) {
	app, _, prompt := newHistoryTestApp(t)
	app.maxHeight = 360
	for _, height := range []int{1080, 720} {
		app.info.Formats = append(app.info.Formats, ytdlp.Format{ID: strconv.Itoa(height), Kind: ytdlp.FormatKindVideo, Width: height * 16 / 9, Height: height})
	}
	if _, err := app.askVideoQuality(); !errors.Is(err, ErrInterrupted) {
		t.Fatal(err)
	}
	if label := prompt.menus[0][prompt.initial[0]].Label; label != "720p" {
		t.Fatalf("the menu starts on %q, want the size closest to 360p", label)
	}
}
