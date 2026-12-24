package app

import (
	"strings"
	"testing"

	"github.com/ballisarium/caxxxd/internal/config"
	"github.com/ballisarium/caxxxd/internal/domain"
	"github.com/ballisarium/caxxxd/internal/ytdlp"
)

func TestItemNumbersAreReadOrRefused(t *testing.T) {
	for text, want := range map[string]string{
		"3, 1-2, 9": "1-3,9", "1-3 7": "1-3,7", " 2 – 4 ": "2-4", "8-": "8-10", "5": "5",
	} {
		numbers, err := parseItems(text, 10)
		var items []int
		for number := range numbers {
			items = append(items, number)
		}
		if got := ytdlp.ItemRanges(items); err != nil || got != want {
			t.Errorf("parseItems(%q) = %q, %v, want %q", text, got, err, want)
		}
	}
	for text, reason := range map[string]string{
		"0": "from 1 to 10", "11": "from 1 to 10", "4-2": "ends before it starts", "first": "not a number", "1-x": "not a range", ",": "enter numbers",
	} {
		if _, err := parseItems(text, 10); err == nil || !strings.Contains(err.Error(), reason) {
			t.Errorf("parseItems(%q) = %v, want %q", text, err, reason)
		}
	}
}

func TestTheShortcutIsTheLastDownloadOrNothing(t *testing.T) {
	item := ytdlp.MediaInfo{Cover: ytdlp.Cover{Found: true}, Formats: []ytdlp.Format{
		{ID: "1", Extension: "mp4", Height: 360, Kind: ytdlp.FormatKindVideo}, {ID: "2", Extension: "m4a", Kind: ytdlp.FormatKindAudio},
	}}
	for name, test := range map[string]struct {
		last func(*App)
		want string
	}{
		"sound":          {func(a *App) { a.mode, a.audioFormat = domain.MediaModeAudio, domain.AudioFormatMP3 }, "Audio · MP3"},
		"a cover":        {func(a *App) { a.mode = domain.MediaModeCover }, "Cover"},
		"subtitles":      {func(a *App) { a.mode = domain.MediaModeSubtitles }, ""},
		"picked streams": {func(a *App) { a.mode, a.manual = domain.MediaModeVideo, manualSelection{videoID: "1", audioID: "2"} }, ""},
		"a picked sound": {func(a *App) { a.mode, a.manual = domain.MediaModeAudio, manualSelection{audioID: "2"} }, ""},
	} {
		a := &App{info: item, preferences: config.Config{LastMode: domain.MediaModeAudio, AudioFormat: domain.AudioFormatM4A}}
		test.last(a)
		a.rememberChoices(&a.preferences)
		if got, _ := a.sameAgain(); got != test.want {
			t.Errorf("after %s the shortcut offers %q, want %q", name, got, test.want)
		}
	}
}
