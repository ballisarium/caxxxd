package ytdlp_test

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/ballisarium/caxxxd/internal/ytdlp"
)

func tracksOf(t *testing.T, fields string) []ytdlp.SubtitleTrack {
	t.Helper()
	payload := []byte(`{"id":"a","title":"A","formats":[{"format_id":"18","ext":"mp4","vcodec":"avc1","acodec":"mp4a"}],` + fields + `}`)
	client := ytdlp.Client{Binary: "yt-dlp", Runner: &fakeRunner{payload: payload}}
	info, err := client.Fetch(context.Background(), "https://example.test/video")
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	return info.Subtitles
}

func requireLabels(t *testing.T, tracks []ytdlp.SubtitleTrack, want ...string) {
	t.Helper()
	var got []string
	for _, track := range tracks {
		got = append(got, track.Language+" "+track.Label())
	}
	if !slices.Equal(got, want) {
		t.Fatalf("tracks = %q, want %q", got, want)
	}
}

func TestTracksInTheLanguageOfTheItemComeFirst(t *testing.T) {
	const captions = `"subtitles":{"de":[{"ext":"vtt","name":"German"}],"en":[{"ext":"vtt","name":"English"}]},
		"automatic_captions":{
			"aa":[{"ext":"srt","name":"Afar"}],
			"de":[{"ext":"vtt","protocol":"m3u8_native"}],
			"en":[{"ext":"srt","name":"English"}],
			"en-orig":[{"ext":"srt","name":"English (Original)"}]
		}`
	requireLabels(t, tracksOf(t, `"language":"en",`+captions),
		"en English · uploaded", "en-orig English · automatic · original", "de German · uploaded", "aa Afar · automatic translation")
	// Without a language the original captions tell it.
	requireLabels(t, tracksOf(t, captions),
		"en English · uploaded", "en-orig English · automatic · original", "de German · uploaded", "aa Afar · automatic translation")
	// The old code of a language is the same language.
	requireLabels(t, tracksOf(t, `"language":"he","subtitles":{"en":[{"ext":"vtt"}],"iw":[{"ext":"vtt"}]},"automatic_captions":{"iw":[{"ext":"vtt"}]}`),
		"iw Hebrew · uploaded", "iw Hebrew · automatic", "en English · uploaded")
}

func TestOnlyTracksThatCanBecomeTextAreOffered(t *testing.T) {
	requireLabels(t, tracksOf(t, `"subtitles":{
			"danmaku":[{"ext":"xml"}], "comments":[{"ext":"json"}], "live_chat":[{"name":"Live chat"}],
			"ja":[{"ext":"json3","name":"Japanese"}], "en":[{"ext":"json3","name":"English"},{"ext":"vtt","name":"English"}]
		}`), "en English · uploaded")
}

func TestTracksHaveNamesAndCanBeFoundByAnyCode(t *testing.T) {
	tracks := tracksOf(t, `"subtitles":{
			"iw":[{"ext":"vtt"}], "pt_BR":[{"ext":"vtt","name":"pt_BR"}], "tlh":[{"ext":"vtt"}],
			"uk":[{"ext":"vtt"},{"ext":"srt","name":"Українська"}]
		}`)
	requireLabels(t, tracks, "iw Hebrew · uploaded", "pt_BR Portuguese (Brazil) · uploaded", "tlh tlh · uploaded", "uk Українська · uploaded")
	for index, want := range [][]string{{"iw", "he", "Hebrew"}, {"pt_BR", "pt", "Portuguese"}, {"tlh"}, {"uk", "Ukrainian", "Українська"}} {
		words := strings.Fields(tracks[index].Search())
		for _, word := range want {
			if !slices.Contains(words, word) {
				t.Fatalf("search text %q has no %q", words, word)
			}
		}
	}
}
