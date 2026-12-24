package app_test

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ballisarium/caxxxd/internal/app"
	"github.com/ballisarium/caxxxd/internal/domain"
	"github.com/ballisarium/caxxxd/internal/ytdlp"
)

const link = "https://www.youtube.com/watch?v=abc123"

func TestVideoPresetsProduceExpectedRequests(t *testing.T) {
	tests := []struct {
		name      string
		quality   string
		container string
		want      []string
	}{
		{
			name:      "best quality in MKV",
			quality:   "Best available",
			container: "MKV",
			want:      []string{"-f", "bv*+ba/b[vcodec!~=?'^none']", "--merge-output-format", "mkv"},
		},
		{
			name:      "a smaller picture in MP4",
			quality:   "360p",
			container: "MP4",
			want: []string{
				"-f",
				"(bv*[vcodec!~=?'^(none|vp0?8)'][aspect_ratio<1][width<=360]/bv*[vcodec!~=?'^(none|vp0?8)'][height<=360])+ba",
				"--merge-output-format", "mp4",
			},
		},
		{
			name:      "compatible MP4",
			quality:   "Best available",
			container: "MP4 · H.264",
			want: []string{
				"-f",
				"bv*[vcodec~='^(avc|[hx]264)'][acodec~='^(none|aac|mp4a([.]67|[.]40([.](0?[1-5]|29|42))?)?$)']+ba[acodec~='^(aac|mp4a([.]67|[.]40([.](0?[1-5]|29|42))?)?$)']/b[vcodec~='^(avc|[hx]264)'][acodec~='^(none|aac|mp4a([.]67|[.]40([.](0?[1-5]|29|42))?)?$)']",
				"--merge-output-format", "mp4",
			},
		},
		{
			name:      "WebM",
			quality:   "Best available",
			container: "WebM",
			want:      []string{"-f", "bv*[vcodec~='^(av0?1|vp0?[89])']", "--merge-output-format", "webm"},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			session := newSession(t, script(
				text(link),
				pick("Video"),
				pick(test.quality),
				pick(test.container),
				pick("Download"),
				pick("Quit"),
			)).run()

			session.requireScripted()
			session.requireArgs(test.want...)
			session.requireArgs("-P", session.outputDir, link)
		})
	}
}

func TestEachContainerSaysWhatItGives(t *testing.T) {
	// H.264 ends below the best picture here, the way it does on YouTube.
	payload := []byte(`{
		"id":"abc123","title":"Example Video","extractor_key":"Youtube","duration":125,
		"formats":[
			{"format_id":"140","ext":"m4a","vcodec":"none","acodec":"mp4a.40.2","filesize":5242880},
			{"format_id":"251","ext":"webm","vcodec":"none","acodec":"opus","filesize":5242880},
			{"format_id":"137","ext":"mp4","height":1080,"fps":24,"vcodec":"avc1.640028","acodec":"none","filesize":157286400},
			{"format_id":"401","ext":"mp4","height":2160,"fps":60,"vcodec":"av01.0.12M.08","acodec":"none","filesize_approx":681574400}
		]
	}`)
	session := newSession(t, script(
		text(link),
		pick("Video"),
		pick("Best available"),
		pick("MP4"),
		pick("Quit"),
	), func(options *app.Options) {
		options.Client = ytdlp.Client{Binary: "yt-dlp", Runner: stubRunner{payload: payload}}
	}).run()

	session.requireScripted()
	want := []string{
		"2160p60 · AV1 + Opus · ~655.0 MiB · recommended",
		"2160p60 · AV1 + AAC · ~655.0 MiB · may not open in QuickTime",
		"1080p · H.264 + AAC · 155.0 MiB · opens in QuickTime",
		"2160p60 · AV1 + Opus · ~655.0 MiB",
		"",
	}
	if got := session.prompter.detailsFor("Container"); !slices.Equal(got, want) {
		t.Fatalf("the containers say\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	session.requireDrawn("MP4 · may not open in QuickTime", "Streams", "2160p60 · AV1 + AAC · ~655.0 MiB")
}

func TestAFileThatIsVideoAlreadyLeavesNothingToChoose(t *testing.T) {
	// "mp4a" is also how a playlist spells MP3, and only the rest tells it from AAC.
	payload := []byte(`{
		"id":"abc123","title":"Example Video","extractor_key":"Generic","duration":125,
		"formats":[{"format_id":"0","ext":"mp4","height":720,"vcodec":"avc1.64001F","acodec":"mp4a.6B"}]
	}`)
	session := newSession(t, script(text(link), pick("Video"), pick("Download"), pick("Quit")), func(options *app.Options) {
		options.Client = ytdlp.Client{Binary: "yt-dlp", Runner: stubRunner{payload: payload}}
	}).run()

	session.requireScripted()
	session.requireNotAsked("Video quality")
	session.requireNotAsked("Container")
	session.requireDrawn("youtube.com · 2:05", "720p · H.264 + MP3")
	session.requireArgs("--remux-video mp4")

	// What this item left no choice in is not what is wanted from the next.
	preferences, err := session.store.Load()
	if err != nil || preferences.VideoContainer != domain.VideoContainerMKV {
		t.Fatalf("the preferences became %+v (%v)", preferences, err)
	}
}

func TestAContainerNothingFitsIsNotAccepted(t *testing.T) {
	payload := []byte(`{
		"id":"abc123","title":"Example Video","extractor_key":"Generic","duration":125,
		"formats":[
			{"format_id":"1","ext":"mp4","height":720,"vcodec":"avc1.64001F","acodec":"none"},
			{"format_id":"2","ext":"m4a","vcodec":"none","acodec":"mp4a.40.2"}
		]
	}`)
	session := newSession(t, script(
		text(link), pick("Video"), pick("Best available"), pick("WebM"), pick("MP4 · H.264"), pick("Quit"),
	), func(options *app.Options) {
		options.Client = ytdlp.Client{Binary: "yt-dlp", Runner: stubRunner{payload: payload}}
	}).run()

	session.requireScripted()
	session.requireDrawn("WebM is not available for this item", "does not re-encode video")
	if got := session.prompter.detailsFor("Container")[3]; got != "not available for this item" {
		t.Fatalf("the WebM row says %q", got)
	}
}

func TestTheLastChoicesAreOneAnswerAway(t *testing.T) {
	replies := append(videoPath(), pick("Download another"), text(link), pick("Same as last time"), pick("Download"), pick("Quit"))
	session := newSession(t, script(replies...)).run()

	session.requireScripted()
	if session.downloader.runs != 2 {
		t.Fatalf("yt-dlp ran %d times, want 2", session.downloader.runs)
	}
	menus := session.prompter.menus
	for _, offered := range menus {
		if offered.question == "What do you want out of it?" && offered.labels[0] == "Same as last time" {
			if offered.details[0] != "Video · Best available · MKV" {
				t.Fatalf("the shortcut says %q", offered.details[0])
			}
			return
		}
	}
	t.Fatal("the last choices were not offered again")
}

func TestAnUprightVideoIsNamedByItsShorterSide(t *testing.T) {
	payload := []byte(`{
		"id":"abc123","title":"Example Short","extractor_key":"Youtube","duration":25,
		"formats":[
			{"format_id":"2","ext":"m4a","vcodec":"none","acodec":"mp4a.40.2"},
			{"format_id":"608","ext":"mp4","width":608,"height":1080,"vcodec":"avc1.640028","acodec":"none"},
			{"format_id":"1080","ext":"mp4","width":1080,"height":1920,"vcodec":"avc1.640028","acodec":"none"}
		]
	}`)
	session := newSession(t, script(text(link), pick("Video"), pick("Quit")), func(options *app.Options) {
		options.Client = ytdlp.Client{Binary: "yt-dlp", Runner: stubRunner{payload: payload}}
	})
	session.prompter.answers = session.prompter.answers[:2]
	session.run()

	session.requireDrawn("up to 1080p")
	if got := session.prompter.menuFor("Video quality"); !slices.Equal(got, []string{"Best available", "608p", "Exact streams", "‹ Back"}) {
		t.Fatalf("the sizes offered are %q", got)
	}
}

func TestAudioPresetsProduceExpectedRequests(t *testing.T) {
	tests := []struct {
		name   string
		preset string
		want   []string
	}{
		{
			name:   "untouched source audio",
			preset: "Original audio",
			want:   []string{"-f", "ba/b", "-x", "--audio-format", "best"},
		},
		{
			name:   "opus",
			preset: "Opus",
			want:   []string{"-x", "--audio-format", "opus"},
		},
		{
			name:   "mp3 at the best encoder setting",
			preset: "MP3",
			want:   []string{"-x", "--audio-format", "mp3", "--audio-quality", "0"},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			session := newSession(t, script(
				text(link),
				pick("Audio"),
				pick(test.preset),
				pick("Download"),
				pick("Quit"),
			)).run()

			session.requireScripted()
			session.requireArgs(test.want...)
		})
	}
}

func TestSubtitleTrackCanBeReviewedWithoutChoosingMediaFormats(t *testing.T) {
	session := newSession(t, script(
		text(link),
		pick("Subtitles"),
		pick("Russian · uploaded"),
		pick("Quit"),
	)).run()

	session.requireScripted()
	session.requireAsked("Subtitle language")
	session.requireNotAsked("Video quality")
	session.requireNotAsked("Audio format")
	session.requireDrawn(
		"Ready to download",
		"Subtitles · plain text",
		"Russian · uploaded · ru",
	)
}

func TestAutomaticSubtitleTracksAreClearlyLabelled(t *testing.T) {
	session := newSession(t, script(
		text(link),
		pick("Subtitles"),
		pick("Russian · automatic"),
		pick("Quit"),
	)).run()

	session.requireScripted()
	labels := strings.Join(session.prompter.menuFor("Subtitle language"), "\n")
	if !strings.Contains(labels, "English · uploaded") ||
		!strings.Contains(labels, "Russian · uploaded") ||
		!strings.Contains(labels, "Russian · automatic") {
		t.Fatalf("subtitle choices = %q", labels)
	}
	session.requireDrawn("Russian · automatic")
}

func TestWhatAnItemDoesNotHaveIsNotOffered(t *testing.T) {
	tests := []struct {
		name    string
		payload []byte
		want    []string
	}{
		{"a song", fixture(t, "audio_only.json"), []string{"Audio", "Cover", "‹ Back"}},
		{"a transcript", []byte(`{"id":"text-only","title":"Transcript","duration":10,
			"subtitles":{"en":[{"ext":"vtt","name":"English"}]},"formats":[]}`), []string{"Subtitles", "‹ Back"}},
		{"a recording with no codec named", []byte(`{"id":"talk","title":"Talk","duration":10,
			"thumbnails":[{"width":600,"height":600}],"formats":[{"format_id":"0","ext":"mp3"}]}`), []string{"Audio", "Cover", "‹ Back"}},
		{"an album", []byte(`{"_type":"playlist","id":"a","title":"Album","extractor_key":"BandcampAlbum","entries":[
			{"_type":"url","id":"1","title":"One","url":"https://example.test/1","ie_key":"Bandcamp"},
			{"_type":"url","id":"2","title":"Two","url":"https://example.test/2","ie_key":"Bandcamp"}]}`), []string{"Video", "Audio", "Cover", "‹ Back"}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			session := newSession(t, script(text(link)), func(options *app.Options) {
				options.Client = ytdlp.Client{Binary: "yt-dlp", Runner: stubRunner{payload: test.payload}}
			}).run()

			if got := session.prompter.menuFor("What do you want"); !slices.Equal(got, test.want) {
				t.Fatalf("offered %q, want %q", got, test.want)
			}
		})
	}
}

func TestLosslessFormatsWarnBeforeTheyAreUsed(t *testing.T) {
	session := newSession(t, script(
		text(link),
		pick("Audio"),
		pick("FLAC"),
		pick("Yes, use FLAC"),
		pick("Download"),
		pick("Quit"),
	)).run()

	session.requireDrawn("Converting to FLAC cannot recover quality", "lossy already")
	session.requireArgs("--audio-format", "flac")
}

func TestTheLosslessWarningCanBeDeclined(t *testing.T) {
	session := newSession(t, script(
		text(link),
		pick("Audio"),
		pick("WAV"),
		pick("No, choose another format"),
		pick("Original audio"),
		pick("Download"),
		pick("Quit"),
	)).run()

	session.requireScripted()
	if format := session.argumentAfter("--audio-format"); format != "best" {
		t.Fatalf("--audio-format = %q, want the declined format gone", format)
	}
}

func TestManualMuxedSelectionSkipsTheAudioStep(t *testing.T) {
	session := newSession(t, script(
		text(link),
		pick("Video"),
		pick("Exact streams"),
		pick("18"),
		pick("Download"),
		pick("Quit"),
	)).run()

	session.requireScripted()
	session.requireArgs("-f", "18")

	for _, question := range session.prompter.questions {
		if strings.HasPrefix(question, "Choose an audio stream") {
			t.Fatal("a combined stream needs no audio stream to go with it")
		}
	}
}

func TestManualVideoSelectionAsksForAnAudioStream(t *testing.T) {
	session := newSession(t, script(
		text(link),
		pick("Video"),
		pick("Exact streams"),
		pick("137"),
		pick("140"),
		pick("Download"),
		pick("Quit"),
	)).run()

	session.requireScripted()
	session.requireArgs("-f", "137+140")
	session.requireAsked("Choose an audio stream to pair with 137")
}

func TestBackFromTheAudioPairingDropsTheHalfMadePair(t *testing.T) {
	session := newSession(t, script(
		text(link),
		pick("Video"),
		pick("Exact streams"),
		pick("137"),
		pick("‹ Back"),
		pick("18"),
		pick("Download"),
		pick("Quit"),
	)).run()

	session.requireScripted()
	if selector := session.argumentAfter("-f"); selector != "18" {
		t.Fatalf("-f = %q, want the combined stream and no trace of the abandoned one", selector)
	}
}

func TestManualAudioSelectionKeepsTheSourceFormat(t *testing.T) {
	session := newSession(t, script(
		text(link),
		pick("Audio"),
		pick("Exact stream"),
		pick("251"),
		pick("Download"),
		pick("Quit"),
	)).run()

	session.requireScripted()
	session.requireArgs("-f", "251", "--audio-format", "best")
}

func TestManualVideoTableOffersOnlyStreamsWithPicture(t *testing.T) {
	session := newSession(t, script(
		text(link),
		pick("Video"),
		pick("Exact streams"),
		pick("18"),
		pick("Quit"),
	)).run()

	rows := session.prompter.menuFor("Choose a video stream")
	if len(rows) != 4 {
		t.Fatalf("the video table offered %d rows, want 3 streams and a way back:\n%v", len(rows), rows)
	}
	for _, row := range rows[:3] {
		if strings.Contains(row, "audio only") {
			t.Fatalf("an audio-only stream reached the video table: %q", row)
		}
	}
}

func TestManualAudioTableOffersOnlyAudioStreams(t *testing.T) {
	session := newSession(t, script(
		text(link),
		pick("Audio"),
		pick("Exact stream"),
		pick("140"),
		pick("Quit"),
	)).run()

	rows := session.prompter.menuFor("Choose an audio stream")
	if len(rows) != 3 {
		t.Fatalf("the audio table offered %d rows, want 2 streams and a way back:\n%v", len(rows), rows)
	}
	for _, row := range rows[:2] {
		if !strings.Contains(row, "audio only") {
			t.Fatalf("a stream with picture reached the audio table: %q", row)
		}
	}
}

func TestManualTableColumnsStayAligned(t *testing.T) {
	session := newSession(t, script(
		text(link),
		pick("Video"),
		pick("Exact streams"),
		pick("18"),
		pick("Quit"),
	)).run()

	rows := session.prompter.menuFor("Choose a video stream")
	if len(rows) < 3 {
		t.Fatalf("expected the stream table, got %v", rows)
	}

	// Every row is built from the same column widths, so the extension — the
	// last column — has to start at the same place on each of them.
	want := -1
	for _, row := range rows[:3] {
		start := strings.LastIndex(row, " ") + 1
		if want == -1 {
			want = start
			continue
		}
		if start != want {
			t.Fatalf("column drift between rows:\n%s", strings.Join(rows[:3], "\n"))
		}
	}
}

func TestASongIsNotTakenForAVideo(t *testing.T) {
	session := newSession(t, script(
		text("https://example.test/track"),
		pick("Audio"),
		pick("Original audio"),
		pick("Download"),
		pick("Quit"),
	), func(options *app.Options) {
		options.Client = ytdlp.Client{
			Binary: "yt-dlp",
			Runner: stubRunner{payload: fixture(t, "audio-only.json")},
		}
	}).run()

	session.requireScripted()
	session.requireArgs("-f", "ba/b", "-x")
}

func TestAVideoOnlyStreamIsRefusedWhenThereIsNoSoundToPairIt(t *testing.T) {
	session := newSession(t, script(
		text("https://example.test/video"),
		pick("Video"),
		pick("Exact streams"),
		pick("v1"),
		pick("‹ Back"),
	), func(options *app.Options) {
		options.Client = ytdlp.Client{Binary: "yt-dlp", Runner: stubRunner{payload: []byte(`{
			"id":"abc","title":"Example","duration":42,"formats":[
			{"format_id":"v1","height":720,"vcodec":"avc1","acodec":"none"},
			{"format_id":"b1","height":360,"vcodec":"avc1","acodec":"mp4a.40.2"}]}`)}}
	}).run()

	session.requireScripted()
	session.requireDrawn("Nothing to pair v1 with", "no separate audio stream")

	// The table is offered again rather than an empty one being opened.
	for _, question := range session.prompter.questions {
		if strings.HasPrefix(question, "Choose an audio stream") {
			t.Fatal("an audio table was opened with no audio streams in it")
		}
	}
}

func TestAnItemWithoutSoundSaysSoAndIsSavedAsItIs(t *testing.T) {
	session := newSession(t, script(
		text("https://example.test/silent"),
		pick("Video"),
		pick("Exact streams"),
		pick("v1"),
		pick("Download"),
		pick("Quit"),
	), func(options *app.Options) {
		options.Client = ytdlp.Client{
			Binary: "yt-dlp",
			Runner: stubRunner{payload: fixture(t, "video-only.json")},
		}
	}).run()

	session.requireScripted()
	session.requireDrawn("720p · H.264 · no sound")
	session.requireArgs("-f", "v1")
}

func TestTheStreamTableNamesLanguagesAndHDR(t *testing.T) {
	session := newSession(t, script(
		text("https://example.test/dubbed"),
		pick("Video"),
		pick("Exact streams"),
		pick("v2"),
		pick("a2"),
	), func(options *app.Options) {
		options.Client = ytdlp.Client{Binary: "yt-dlp", Runner: stubRunner{payload: []byte(`{
			"id":"abc","title":"Example","duration":42,"uploader":"someone@example.test","formats":[
			{"format_id":"a1","vcodec":"none","acodec":"opus","language":"en"},
			{"format_id":"a2","vcodec":"none","acodec":"opus","language":"de","format_note":"German dubbed"},
			{"format_id":"v1","height":1080,"vcodec":"av01","acodec":"none","dynamic_range":"SDR"},
			{"format_id":"v2","height":1080,"vcodec":"av01","acodec":"none","dynamic_range":"HDR10"}]}`)}}
	}).run()

	session.requireScripted()
	for question, want := range map[string]string{"Choose a video stream": "av01 HDR", "Choose an audio stream": "audio de"} {
		if rows := strings.Join(session.prompter.menuFor(question), "\n"); !strings.Contains(rows, want) {
			t.Fatalf("%q is not in the table:\n%s", want, rows)
		}
	}
	session.requireNotDrawn("someone@")
}

func TestAStreamInPiecesIsOnlySavedWhole(t *testing.T) {
	payload := []byte(`{"id":"abc","title":"Example","duration":42,"formats":[
		{"format_id":"1","height":720,"vcodec":"avc1","acodec":"none","protocol":"http_dash_segments"},
		{"format_id":"2","vcodec":"none","acodec":"opus","protocol":"http_dash_segments"}]}`)
	whole := newSession(t, script(text("https://example.test/dash"), pick("Audio"), pick("Original audio")), func(options *app.Options) {
		options.Client = ytdlp.Client{Binary: "yt-dlp", Runner: stubRunner{payload: payload}}
	}).run()
	if rows := strings.Join(whole.prompter.menuFor("Start?"), "\n"); rows == "" || strings.Contains(rows, "Save only a part") {
		t.Fatalf("a part is offered of what can only be saved whole:\n%s", rows)
	}

	clip := newSession(t, script(text("https://example.test/dash"), pick("Audio"), pick("Original audio"), pick("Download")), func(options *app.Options) {
		options.Client = ytdlp.Client{Binary: "yt-dlp", Runner: stubRunner{payload: payload}}
		options.Section = &domain.TimeRange{Start: 1, End: 5}
	}).run()
	clip.requireDrawn("in pieces that cannot be cut")
	if clip.downloader.runs != 0 {
		t.Fatal("a clip that cannot work was asked for")
	}
}

func TestBackTransitions(t *testing.T) {
	tests := []struct {
		name   string
		script []answer
		want   string
	}{
		{
			name:   "the media choice returns to the link",
			script: []answer{text(link), pick("‹ Back")},
			want:   "Paste a media URL",
		},
		{
			name:   "video quality returns to the media choice",
			script: []answer{text(link), pick("Video"), pick("‹ Back")},
			want:   "What do you want out of it?",
		},
		{
			name:   "the container returns to the quality",
			script: []answer{text(link), pick("Video"), pick("Best available"), pick("‹ Back")},
			want:   "Video quality",
		},
		{
			name: "the review returns to the container",
			script: []answer{
				text(link), pick("Video"), pick("Best available"), pick("MKV"), pick("‹ Back"),
			},
			want: "Container",
		},
		{
			name:   "the audio format returns to the media choice",
			script: []answer{text(link), pick("Audio"), pick("‹ Back")},
			want:   "What do you want out of it?",
		},
		{
			name: "the audio review returns to the audio format",
			script: []answer{
				text(link), pick("Audio"), pick("Opus"), pick("‹ Back"),
			},
			want: "Audio format",
		},
		{
			name:   "the subtitle track returns to the media choice",
			script: []answer{text(link), pick("Subtitles"), pick("‹ Back")},
			want:   "What do you want out of it?",
		},
		{
			name: "the subtitle review returns to the language list",
			script: []answer{
				text(link), pick("Subtitles"), pick("Russian · uploaded"), pick("‹ Back"),
			},
			want: "Subtitle language",
		},
		{
			name: "a manual review returns to the stream table",
			script: []answer{
				text(link), pick("Video"), pick("Exact streams"), pick("18"), pick("‹ Back"),
			},
			want: "Choose a video stream",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			session := newSession(t, script(test.script...))
			session.run()
			session.requireScripted()

			asked := session.prompter.questions
			last := asked[len(asked)-1]
			if !strings.HasPrefix(last, test.want) {
				t.Fatalf("after going back the flow asked %q, want %q\nquestions:\n%s",
					last, test.want, strings.Join(asked, "\n"))
			}
		})
	}
}

func TestTheDownloadFolderCanBeChanged(t *testing.T) {
	elsewhere := filepath.Join(t.TempDir(), "elsewhere")

	session := newSession(t, script(
		text(link),
		pick("Video"),
		pick("Best available"),
		pick("MKV"),
		pick("Change download folder"),
		text(elsewhere),
		pick("Download"),
		pick("Quit"),
	)).run()

	session.requireScripted()
	session.requireArgs("-P", elsewhere)
}

func TestARelativeDownloadFolderIsRefused(t *testing.T) {
	session := newSession(t, script(
		text(link),
		pick("Video"),
		pick("Best available"),
		pick("MKV"),
		pick("Change download folder"),
		text("somewhere/relative"),
		answer{kind: answerText, err: app.ErrBack},
		pick("Download"),
		pick("Quit"),
	)).run()

	session.requireScripted()
	session.requireDrawn("not a folder caxxxd can use")
	session.requireArgs("-P", session.outputDir)
}

func TestTheDownloadFolderUnderstandsHome(t *testing.T) {
	session := newSession(t, script(
		text(link),
		pick("Video"),
		pick("Best available"),
		pick("MKV"),
		pick("Change download folder"),
		text("~/Movies"),
		pick("Quit"),
	)).run()

	session.requireScripted()
	session.requireDrawn("~/Movies")
}
