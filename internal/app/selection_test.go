package app_test

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ballisarium/caxxxd/internal/app"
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
			name:      "capped height in MP4",
			quality:   "Up to 1080p",
			container: "MP4",
			want: []string{
				"-f",
				"bv*[vcodec!~=?'^(none|vp0?8)'][height<=1080]+ba[acodec~='^(aac|mp4a([.]67|[.]40([.](0?[1-5]|29|42))?)?$)']/bv*[vcodec!~=?'^(none|vp0?8)'][height<=1080]+ba/b[vcodec!~=?'^(none|vp0?8)'][height<=1080]",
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
			name:      "capped height in WebM",
			quality:   "Up to 720p",
			container: "WebM",
			want: []string{
				"-f",
				"bv*[vcodec~='^(av0?1|vp0?[89])'][acodec~=?'^(none|opus|vorbis)'][height<=720]+ba[acodec~='^(opus|vorbis)']/b[vcodec~='^(av0?1|vp0?[89])'][acodec~=?'^(none|opus|vorbis)'][height<=720]/b[ext=webm][vcodec!~=?'^none'][height<=720]",
				"--merge-output-format", "webm",
			},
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

func TestMP3InsideAVideoIsNotCalledAAC(t *testing.T) {
	// Both are spelled "mp4a" in a playlist, and only the rest tells them apart.
	payload := []byte(`{
		"id":"abc123","title":"Example Video","extractor_key":"Generic","duration":125,
		"formats":[{"format_id":"0","ext":"mp4","height":720,"vcodec":"avc1.64001F","acodec":"mp4a.6B"}]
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
		"720p · H.264 + MP3 · recommended",
		"720p · H.264 + MP3",
		"not available for this item",
		"not available for this item",
		"",
	}
	if got := session.prompter.detailsFor("Container"); !slices.Equal(got, want) {
		t.Fatalf("the containers say\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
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
			preset: "Best source audio",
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
		"Subtitles",
		"Russian",
		"Uploaded",
		"Plain text (UTF-8)",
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
	session.requireDrawn("Automatic")
}

func TestMissingSubtitlesAreExplainedWithoutStartingADownload(t *testing.T) {
	session := newSession(t, script(
		text(link),
		pick("Subtitles"),
	), func(options *app.Options) {
		options.Client = ytdlp.Client{Binary: "yt-dlp", Runner: stubRunner{payload: fixture(t, "audio_only.json")}}
	}).run()

	session.requireScripted()
	session.requireDrawn("No subtitles available", "no uploaded or automatic subtitle tracks")
	if session.downloader.runs != 0 {
		t.Fatalf("downloader ran %d times without a subtitle track", session.downloader.runs)
	}
}

func TestSubtitleOnlyMetadataRefusesMediaModesBeforeDownload(t *testing.T) {
	payload := []byte(`{
		"id":"text-only",
		"title":"Transcript",
		"duration":10,
		"subtitles":{"en":[{"ext":"vtt","name":"English"}]},
		"formats":[]
	}`)
	session := newSession(t, script(
		text(link),
		pick("Video"),
		pick("Audio"),
	), func(options *app.Options) {
		options.Client = ytdlp.Client{Binary: "yt-dlp", Runner: stubRunner{payload: payload}}
	}).run()

	session.requireScripted()
	session.requireDrawn("No media streams available", "Choose Subtitles instead")
	if session.downloader.runs != 0 {
		t.Fatalf("downloader ran %d times without media formats", session.downloader.runs)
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

	session.requireDrawn("Converting to FLAC cannot recover quality", "already lossy")
	session.requireArgs("--audio-format", "flac")
}

func TestTheLosslessWarningCanBeDeclined(t *testing.T) {
	session := newSession(t, script(
		text(link),
		pick("Audio"),
		pick("WAV"),
		pick("No, choose another format"),
		pick("Best source audio"),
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
		pick("Manual format selection"),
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
		pick("Manual format selection"),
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
		pick("Manual format selection"),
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
		pick("Manual audio stream selection"),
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
		pick("Manual format selection"),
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
		pick("Manual audio stream selection"),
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
		pick("Manual format selection"),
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
		pick("Video"),
		pick("Audio"),
		pick("Best source audio"),
		pick("Download"),
		pick("Quit"),
	), func(options *app.Options) {
		options.Client = ytdlp.Client{
			Binary: "yt-dlp",
			Runner: stubRunner{payload: fixture(t, "audio-only.json")},
		}
	}).run()

	session.requireScripted()
	session.requireDrawn("No picture here")
	session.requireArgs("-f", "ba/b", "-x")
}

func TestAVideoOnlyStreamIsRefusedWhenThereIsNoSoundToPairIt(t *testing.T) {
	session := newSession(t, script(
		text("https://example.test/silent"),
		pick("Video"),
		pick("Manual format selection"),
		pick("v1"),
		pick("‹ Back"),
	), func(options *app.Options) {
		options.Client = ytdlp.Client{
			Binary: "yt-dlp",
			Runner: stubRunner{payload: fixture(t, "video-only.json")},
		}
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

func TestBackTransitions(t *testing.T) {
	tests := []struct {
		name      string
		script    []answer
		want      string
		skipRange bool
	}{
		{
			name:      "the media choice returns to the link",
			script:    []answer{text(link), pick("Whole video"), pick("‹ Back"), pick("‹ Back")},
			want:      "Paste a media URL",
			skipRange: true,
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
				text(link), pick("Video"), pick("Manual format selection"), pick("18"), pick("‹ Back"),
			},
			want: "Choose a video stream",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			session := newSession(t, script(test.script...))
			session.prompter.autoWholeVideo = !test.skipRange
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
