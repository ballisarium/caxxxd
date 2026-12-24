package app_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ballisarium/caxxxd/internal/app"
	"github.com/ballisarium/caxxxd/internal/domain"
	"github.com/ballisarium/caxxxd/internal/ytdlp"
)

// downloadSession scripts an ordinary video download over a given event stream.
func downloadSession(t *testing.T, downloader *fakeDownloader, extra ...answer) *session {
	t.Helper()

	return newSession(t, script(videoPath(extra...)...), func(options *app.Options) {
		options.Downloader = downloader
	})
}

func TestDownloadReportsProgressAndSucceeds(t *testing.T) {
	completed := "Example Video [abc123].mkv"
	downloader := newFakeDownloader(
		progressEvent(1_000_000, 4_000_000, 500_000, 6),
		progressEvent(2_000_000, 4_000_000, 500_000, 4),
		completedEvent(filepath.Join(t.TempDir(), completed)),
		doneEvent(nil),
	)

	session := downloadSession(t, downloader, pick("Quit")).run()

	session.requireScripted()
	session.requireDrawn(
		"Download complete",
		completed,
		"1.9 MiB / 3.8 MiB",
		"488.3 KiB/s",
		"4s left",
	)
}

func TestDownloadCreatesTheOutputDirectory(t *testing.T) {
	session := downloadSession(t, newFakeDownloader(doneEvent(nil)), pick("Quit")).run()

	if _, err := os.Stat(session.outputDir); err != nil {
		t.Fatalf("the destination was not created: %v", err)
	}
	session.requireArgs("-P", session.outputDir)
}

func TestSubtitleDownloadProducesOnlyAPlainTextFile(t *testing.T) {
	downloader := newFakeDownloader(doneEvent(nil))
	downloader.onStart = func(args []string) {
		directory := argumentAfter(args, "-P")
		source := filepath.Join(directory, "Example Video [abc123].ru.srt")
		contents := "1\n00:00:00,000 --> 00:00:02,000\nПривет, мир!\n"
		if err := os.WriteFile(source, []byte(contents), 0o600); err != nil {
			t.Fatalf("write subtitle source: %v", err)
		}
	}

	session := newSession(t, script(
		text(link),
		pick("Subtitles"),
		pick("Russian · uploaded"),
		pick("Download"),
		pick("Quit"),
	), func(options *app.Options) {
		options.Downloader = downloader
	}).run()

	session.requireScripted()
	session.requireArgs("--skip-download", "--write-subs", "--no-write-auto-subs")
	files, err := os.ReadDir(session.outputDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 1 || files[0].Name() != "Example Video [abc123].ru.txt" {
		t.Fatalf("output files = %v, want one TXT", directoryNames(files))
	}
	payload, err := os.ReadFile(filepath.Join(session.outputDir, files[0].Name()))
	if err != nil {
		t.Fatal(err)
	}
	if string(payload) != "Привет, мир!\n" {
		t.Fatalf("transcript = %q", payload)
	}
	session.requireDrawn("Download complete", "Example Video [abc123].ru.txt")
}

func TestSubtitleTemporaryFilesAreGoneBeforeFinderCanOpen(t *testing.T) {
	downloader := newFakeDownloader(doneEvent(nil))
	downloader.onStart = func(args []string) {
		directory := argumentAfter(args, "-P")
		contents := "1\n00:00:00,000 --> 00:00:02,000\nReady\n"
		if err := os.WriteFile(filepath.Join(directory, "captions.en.srt"), []byte(contents), 0o600); err != nil {
			t.Fatalf("write subtitle source: %v", err)
		}
	}
	revealed := false
	visible := ""

	session := newSession(t, script(
		text(link),
		pick("Subtitles"),
		pick("English · uploaded"),
		pick("Download"),
		pick("Reveal in Finder"),
		pick("Quit"),
	), func(options *app.Options) {
		options.Downloader = downloader
		options.RevealFile = func(target string) error {
			revealed = true
			entries, err := os.ReadDir(filepath.Dir(target))
			if err != nil {
				visible = err.Error()
				return nil
			}
			if len(entries) != 1 || entries[0].Name() != filepath.Base(target) {
				visible = directoryNames(entries)
			}
			return nil
		}
	}).run()

	session.requireScripted()
	if !revealed {
		t.Fatal("Finder was not asked to reveal the transcript")
	}
	if visible != "" {
		t.Fatalf("unexpected files visible in Finder: %s", visible)
	}
}

func TestCancelledSubtitleDownloadLeavesNoPartialTranscript(t *testing.T) {
	downloader := newFakeDownloader(doneEvent(context.Canceled))
	downloader.onStart = func(args []string) {
		directory := argumentAfter(args, "-P")
		if err := os.WriteFile(filepath.Join(directory, "partial.ru.srt"), []byte("partial"), 0o600); err != nil {
			t.Fatalf("write partial subtitles: %v", err)
		}
	}

	session := newSession(t, script(
		text(link),
		pick("Subtitles"),
		pick("Russian · uploaded"),
		pick("Download"),
		pick("Quit"),
	), func(options *app.Options) {
		options.Downloader = downloader
	}).run()

	session.requireScripted()
	session.requireDrawn("Download cancelled", "Nothing was saved")
	session.requireNotDrawn(".part file")
	files, err := os.ReadDir(session.outputDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 0 {
		t.Fatalf("cancelled subtitle files = %v", directoryNames(files))
	}
}

func TestInvalidDownloadedSubtitlesDoNotReportSuccess(t *testing.T) {
	downloader := newFakeDownloader(doneEvent(nil))
	downloader.onStart = func(args []string) {
		directory := argumentAfter(args, "-P")
		if err := os.WriteFile(filepath.Join(directory, "broken.ru.srt"), []byte("not SRT"), 0o600); err != nil {
			t.Fatalf("write broken subtitles: %v", err)
		}
	}

	session := newSession(t, script(
		text(link),
		pick("Subtitles"),
		pick("Russian · uploaded"),
		pick("Download"),
		pick("Show details"),
		pick("Quit"),
	), func(options *app.Options) {
		options.Downloader = downloader
	}).run()

	session.requireScripted()
	session.requireDrawn("No subtitles were saved", "no valid timing line")
	session.requireNotDrawn("Download complete")
	files, err := os.ReadDir(session.outputDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 0 {
		t.Fatalf("failed subtitle files = %v", directoryNames(files))
	}
}

func TestSubtitleRangeFiltersTextLocallyWithoutDownloadingMedia(t *testing.T) {
	downloader := newFakeDownloader(doneEvent(nil))
	downloader.onStart = func(args []string) {
		directory := argumentAfter(args, "-P")
		source := filepath.Join(directory, "Example Video [abc123].ru.srt")
		contents := "1\n00:00:00,000 --> 00:00:02,000\nBefore\n\n" +
			"2\n00:00:02,000 --> 00:00:03,000\nInside\n\n" +
			"3\n00:00:04,000 --> 00:00:05,000\nAfter\n"
		if err := os.WriteFile(source, []byte(contents), 0o600); err != nil {
			t.Fatalf("write subtitle source: %v", err)
		}
	}
	section := &domain.TimeRange{Start: 2, End: 4}

	session := newSession(t, script(
		text(link),
		pick("Subtitles"),
		pick("Russian · uploaded"),
		pick("Download"),
		pick("Quit"),
	), func(options *app.Options) {
		options.Section = section
		options.Downloader = downloader
	}).run()

	session.requireScripted()
	session.requireArgs("--skip-download")
	if strings.Contains(strings.Join(downloader.args, "\n"), "--download-sections") {
		t.Fatalf("subtitle command used media-only range flag: %q", downloader.args)
	}
	path := filepath.Join(session.outputDir, "Example Video [abc123].ru.txt")
	payload, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(payload) != "Inside\n" {
		t.Fatalf("range transcript = %q", payload)
	}
}

func argumentAfter(args []string, flag string) string {
	for index := range args {
		if args[index] == flag && index+1 < len(args) {
			return args[index+1]
		}
	}
	return ""
}

func directoryNames(entries []os.DirEntry) string {
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	return strings.Join(names, ", ")
}

func TestAnEstimatedTotalIsStillATotal(t *testing.T) {
	downloader := newFakeDownloader(
		estimatedProgressEvent(1_000_000, 8_000_000),
		doneEvent(nil),
	)

	session := downloadSession(t, downloader, pick("Quit")).run()

	session.requireDrawn("976.6 KiB / 7.6 MiB")
	session.requireNotDrawn("size unknown")
}

func TestAnUnknownTotalIsSaidPlainly(t *testing.T) {
	downloader := newFakeDownloader(
		ytdlp.RunEvent{Parsed: ytdlp.Event{
			Kind:     ytdlp.EventProgress,
			Progress: ytdlp.Progress{Status: "downloading", DownloadedBytes: 3_000_000},
		}},
		doneEvent(nil),
	)

	session := downloadSession(t, downloader, pick("Quit")).run()

	session.requireDrawn("2.9 MiB downloaded, size unknown", "time left unknown")
}

func TestPostProcessingIsNamed(t *testing.T) {
	downloader := newFakeDownloader(
		progressEvent(4_000_000, 4_000_000, 500_000, 0),
		postProcessEvent(),
		doneEvent(nil),
	)

	session := downloadSession(t, downloader, pick("Quit")).run()

	session.requireDrawn("Joining picture and sound")

	// There is nothing to join yet when yt-dlp reads the title.
	early := downloadSession(t, newFakeDownloader(stepEvent("started", "MetadataParser"), doneEvent(nil)), pick("Quit")).run()
	early.requireNotDrawn("Joining picture and sound")
}

func TestASectionIsNormalizedAfterTheDownloadCompletes(t *testing.T) {
	section := &domain.TimeRange{Start: 30, End: 80}
	trimmer := &fakeTrimmer{}
	session := newSession(t, script(videoPath(pick("Quit"))...), func(options *app.Options) {
		options.Section = section
		options.Trimmer = trimmer
	}).run()

	if trimmer.calls != 1 {
		t.Fatalf("trimmer calls = %d, want one", trimmer.calls)
	}
	if trimmer.section != *section {
		t.Fatalf("trimmed section = %#v, want %#v", trimmer.section, *section)
	}
	if filepath.Base(trimmer.path) != "Example Video.mkv" {
		t.Fatalf("trimmed path = %q, want the downloaded file", trimmer.path)
	}
	session.requireDrawn("Clipped file is ready", "Download complete")
}

func TestSectionTrimFailureDoesNotReportASuccess(t *testing.T) {
	trimmer := &fakeTrimmer{err: errors.New("ffmpeg exited with status 1")}
	session := newSession(t, script(videoPath(pick("Show details"), pick("Quit"))...), func(options *app.Options) {
		options.Section = &domain.TimeRange{Start: 30, End: 80}
		options.Trimmer = trimmer
	}).run()

	session.requireDrawn("Clipping failed", "ffmpeg exited with status 1")
	session.requireNotDrawn("Download complete")
}

func TestAMergedDownloadNamesItsSecondStream(t *testing.T) {
	downloader := newFakeDownloader(
		progressEvent(4_000_000, 4_000_000, 500_000, 0),
		finishedStreamEvent(),
		progressEvent(500_000, 2_000_000, 400_000, 3),
		doneEvent(nil),
	)

	session := downloadSession(t, downloader, pick("Quit")).run()

	session.requireDrawn("part 2")
}

func TestASingleStreamIsNeverCalledPartOne(t *testing.T) {
	downloader := newFakeDownloader(
		progressEvent(1_000_000, 4_000_000, 500_000, 6),
		doneEvent(nil),
	)

	session := downloadSession(t, downloader, pick("Quit")).run()

	session.requireNotDrawn("part 1")
}

func TestDownloadFailureIsClassifiedWithDetailsOnDemand(t *testing.T) {
	downloader := newFakeDownloader(
		logEvent("ERROR: unable to download video data: HTTP Error 403: Forbidden"),
		doneEvent(errors.New("exit status 1")),
	)

	session := downloadSession(t, downloader, pick("Show details"), pick("Quit")).run()

	session.requireScripted()
	session.requireDrawn(
		"The site refused access",
		"HTTP Error 403: Forbidden",
	)
}

func TestDownloadKeepsOnlyTheDiagnosticTail(t *testing.T) {
	events := []ytdlp.RunEvent{}
	for line := 1; line <= 30; line++ {
		events = append(events, logEvent("line "+strconv.Itoa(line)))
	}
	events = append(events, doneEvent(errors.New("exit status 1")))

	session := downloadSession(t, newFakeDownloader(events...), pick("Show details"), pick("Quit")).run()

	session.requireDrawn("line 30", "line 11")
	session.requireNotDrawn("line 10 ")
}

func TestOutputDirectoryFailureIsItsOwnCategory(t *testing.T) {
	// A file where the folder should go is the simplest way to make the
	// destination unusable without depending on permissions.
	blocked := filepath.Join(t.TempDir(), "blocked")
	if err := os.WriteFile(blocked, []byte("not a folder"), 0o600); err != nil {
		t.Fatalf("seed blocker: %v", err)
	}

	session := newSession(t, script(
		text(link),
		pick("Video"),
		pick("Best available"),
		pick("MKV"),
		pick("Change download folder"),
		text(filepath.Join(blocked, "downloads")),
		pick("Download"),
		pick("Quit"),
	)).run()

	session.requireScripted()
	session.requireDrawn("Output directory error", "could not use that folder")
}

func TestAFailureToStartIsReported(t *testing.T) {
	downloader := newFakeDownloader()
	downloader.startErr = errors.New("fork/exec yt-dlp: no such file or directory")

	session := downloadSession(t, downloader, pick("Quit")).run()

	session.requireDrawn("yt-dlp could not start")
}

func TestARetryRunsTheDownloadAgain(t *testing.T) {
	downloader := newFakeDownloader()
	downloader.setScripts(
		[]ytdlp.RunEvent{doneEvent(errors.New("exit status 1"))},
		[]ytdlp.RunEvent{completedEvent(filepath.Join(t.TempDir(), "Example Video.mkv")), doneEvent(nil)},
	)

	session := downloadSession(t, downloader, pick("Try again"), pick("Quit")).run()

	session.requireScripted()
	if downloader.runs != 2 {
		t.Fatalf("yt-dlp ran %d times, want 2", downloader.runs)
	}
	session.requireDrawn("Download complete")
}

func TestAFailureCanBeAnsweredByChangingSomething(t *testing.T) {
	downloader := newFakeDownloader(doneEvent(errors.New("exit status 1")))

	session := downloadSession(t, downloader, pick("Change something")).run()

	session.requireScripted()
	session.requireAsked("Start?")
}

func TestCancellationIsNotAFailure(t *testing.T) {
	path := filepath.Join(t.TempDir(), "Example Video.webm")
	downloader := newFakeDownloader(ytdlp.RunEvent{Parsed: ytdlp.Event{Kind: ytdlp.EventName, FilePath: path}}, doneEvent(context.Canceled))
	downloader.onStart = func([]string) {
		if err := os.WriteFile(path+".part", []byte("what came"), 0o600); err != nil {
			t.Error(err)
		}
	}

	session := downloadSession(t, downloader).run()

	// yt-dlp is not told --no-part, so a cancelled download really does leave what
	// it had. The message has to match the disk.
	session.requireDrawn("Download cancelled", "already downloaded is kept")
	session.requireNotDrawn("discarded")
	session.requireNotDrawn("yt-dlp failed")
	session.requireAsked("Start?")
}

func TestDownloadRemembersThePreferences(t *testing.T) {
	session := newSession(t, script(
		text(link),
		pick("Video"),
		pick("Best available"),
		pick("WebM"),
		pick("Download"),
		pick("Quit"),
	)).run()

	saved, err := session.store.Load()
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	if saved.VideoContainer != domain.VideoContainerWebM {
		t.Fatalf("saved container = %q, want webm", saved.VideoContainer)
	}
	if saved.OutputDir != session.outputDir {
		t.Fatalf("saved output dir = %q, want %q", saved.OutputDir, session.outputDir)
	}
}

func TestAudioPreferencesAreRememberedToo(t *testing.T) {
	session := newSession(t, script(
		text(link),
		pick("Audio"),
		pick("Opus"),
		pick("Download"),
		pick("Quit"),
	)).run()

	saved, err := session.store.Load()
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	if saved.AudioFormat != domain.AudioFormatOpus {
		t.Fatalf("saved audio format = %q, want opus", saved.AudioFormat)
	}
	if saved.VideoContainer != domain.VideoContainerMKV {
		t.Fatalf("an audio download changed the video container to %q", saved.VideoContainer)
	}
}

func TestDownloadWithoutAReportedPathDoesNotClaimSuccess(t *testing.T) {
	session := downloadSession(t, newFakeDownloader(doneEvent(nil)), pick("Quit")).run()

	session.requireNotDrawn("Download complete")
	session.requireDrawn("No file was saved")
}

func TestReportedButMissingFileDoesNotClaimSuccess(t *testing.T) {
	downloader := newFakeDownloader(completedEvent(filepath.Join(t.TempDir(), "missing.mkv")), doneEvent(nil))
	downloader.skipFiles = true
	session := downloadSession(t, downloader, pick("Quit")).run()
	session.requireNotDrawn("Download complete")
	session.requireDrawn("No file was saved")
}

func TestRevealFailureIsNotFatal(t *testing.T) {
	session := newSession(t, script(videoPath(pick("Reveal in Finder"), pick("Quit"))...),
		func(options *app.Options) {
			options.RevealFile = func(string) error { return errors.New("no Finder here") }
		}).run()

	if session.err != nil {
		t.Fatalf("Run() = %v, want nil", session.err)
	}
	session.requireScripted()
	session.requireDrawn("Could not open Finder")
}

func TestCompletedDownloadCanBeOpenedWithoutLosingTheResult(t *testing.T) {
	path := filepath.Join(t.TempDir(), "Example Video.mkv")
	var opened string
	session := newSession(t, script(videoPath(pick("Open file"), pick("Quit"))...),
		func(options *app.Options) {
			options.Downloader = newFakeDownloader(completedEvent(path), doneEvent(nil))
			options.OpenFile = func(target string) error {
				opened = target
				return errors.New("no player here")
			}
		}).run()
	session.requireScripted()
	if opened != path {
		t.Fatalf("opened %q, want the verified output %q", opened, path)
	}
	session.requireDrawn("Could not open the file", "Download complete")
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("completed file is unavailable: %v", err)
	}
}

func TestDownloadingAnotherStartsFromAnEmptyLink(t *testing.T) {
	session := newSession(t, script(videoPath(pick("Download another"))...)).run()

	if len(session.prompter.prefills) != 2 {
		t.Fatalf("the link was asked %d times, want 2", len(session.prompter.prefills))
	}
	if session.prompter.prefills[1] != "" {
		t.Fatalf("the second link prompt offered %q, want an empty field", session.prompter.prefills[1])
	}
}

func TestTheDownloadStepNamesWhatIsRunning(t *testing.T) {
	session := downloadSession(t, newFakeDownloader(doneEvent(nil)), pick("Quit")).run()

	session.requireDrawn("✔ Review", "Example Video", "Ctrl+C stops the download")
}

func TestAFailedRunKeepsTheLogsOutOfTheNextOne(t *testing.T) {
	downloader := newFakeDownloader()
	downloader.setScripts(
		[]ytdlp.RunEvent{logEvent("ERROR: first attempt exploded"), doneEvent(errors.New("exit status 1"))},
		[]ytdlp.RunEvent{doneEvent(errors.New("exit status 1"))},
	)

	session := downloadSession(t, downloader, pick("Try again"), pick("Show details"), pick("Quit")).run()

	session.requireScripted()

	// Only the second failure's details were ever asked for, so the first
	// run's output must not appear anywhere on screen.
	session.requireNotDrawn("first attempt exploded")
	session.requireDrawn("exit status 1")
}

// withMetadata makes the lookup name the item, so that its files can be told apart.
func withMetadata(downloader *fakeDownloader) func(*app.Options) {
	return func(o *app.Options) {
		o.Client.Runner = stubRunner{payload: []byte(`{"id":"77","title":"Song","extractor_key":"Soundcloud","duration":30,"thumbnail":"x",
			"formats":[{"format_id":"mp3","ext":"mp3","vcodec":"none","acodec":"mp3"}]}`)}
		o.Downloader = downloader
	}
}

func TestAFileThatIsThereIsReplacedOnlyWhenAsked(t *testing.T) {
	for _, test := range []struct {
		name string
		end  ytdlp.RunEvent
		want string
	}{
		{"by a finished one", doneEvent(nil), "downloaded fixture"},
		{"not by a failure", doneEvent(errors.New("exit status 1")), "with my own tags"},
	} {
		t.Run(test.name, func(t *testing.T) {
			downloader := newFakeDownloader()
			s := newSession(t, script(
				text(link), pick("Audio"), pick("Original audio"), pick("Download"),
				pick("Open file"), pick("Download again"), pick("Quit"),
			), withMetadata(downloader))
			path := filepath.Join(s.outputDir, "Song, as I call it [77] [audio].mp3")
			if err := os.MkdirAll(s.outputDir, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte("with my own tags"), 0o600); err != nil {
				t.Fatal(err)
			}
			if test.end.Err == nil {
				downloader.setScript(completedEvent(path), test.end)
			} else {
				downloader.setScript(test.end)
			}
			downloader.onStart = func([]string) {
				if _, err := os.Lstat(path); err == nil {
					t.Error("yt-dlp would have taken the old file for the new one")
				}
			}
			s.run()

			s.requireScripted()
			s.requireDrawn("You already have this file")
			if downloader.runs != 1 {
				t.Fatalf("yt-dlp ran %d times, want once and only when asked", downloader.runs)
			}
			if got, err := os.ReadFile(path); err != nil || string(got) != test.want {
				t.Fatalf("the file holds %q (%v), want %q", got, err, test.want)
			}
			if left, _ := os.ReadDir(s.outputDir); len(left) != 1 {
				t.Fatalf("%d files, want the one", len(left))
			}
		})
	}
}

func TestAPictureWithTheNameOfTheSongIsKept(t *testing.T) {
	downloader := newFakeDownloader()
	s := newSession(t, script(text(link), pick("Audio"), pick("MP3"), pick("Download"), pick("Quit")), withMetadata(downloader))
	song, picture := filepath.Join(s.outputDir, "Song, as I call it [77] [MP3].mp3"), filepath.Join(s.outputDir, "Song, as I call it [77] [MP3].jpg")
	look := folderOf(t, s.outputDir, filepath.Base(picture))
	downloader.setScript(completedEvent(song), doneEvent(nil))
	downloader.onStart = func([]string) {
		if _, err := os.Lstat(picture); err == nil {
			t.Error("yt-dlp would have put its cover over the picture, and then removed it")
		}
	}
	s.run()

	s.requireDrawn("Download complete")
	if left := look(); left[filepath.Base(picture)] != filepath.Base(picture) {
		t.Fatalf("left behind: %v, want the picture as it was", left)
	}
}

func TestTwoWindowsDoNotSaveOneFileAtOnce(t *testing.T) {
	first := newFakeDownloader()
	s := newSession(t, script(text(link), pick("Audio"), pick("MP3"), pick("Download"), pick("Quit")), withMetadata(first))
	second := func(choice string, more ...answer) (*session, *fakeDownloader) {
		downloader := newFakeDownloader(doneEvent(errors.New("exit status 1")))
		replies := append([]answer{text(link), pick("Audio"), pick(choice), pick("Download")}, more...)
		return newSession(t, script(append(replies, pick("Quit"))...), withMetadata(downloader), func(o *app.Options) {
			o.ConfigStore = s.store
		}).run(), downloader
	}
	first.setScript(completedEvent(filepath.Join(s.outputDir, "Song [77] [MP3].mp3")), doneEvent(nil))
	first.onStart = func([]string) {
		same, downloader := second("MP3")
		same.requireDrawn("Another window is saving this")
		if downloader.runs != 0 {
			t.Error("both windows write to the same file")
		}
		if _, downloader = second("Opus"); downloader.runs != 1 {
			t.Error("another format has to wait as well")
		}
	}
	s.prompter.onAsk = func() {
		if first.runs == 0 {
			return
		}
		// The first window shows its result now, and saves nothing any more.
		if _, downloader := second("MP3", pick("Download again")); downloader.runs != 1 {
			t.Error("the file cannot be saved again while its result is on the screen")
		}
	}
	s.run()
	s.requireDrawn("Download complete")
}

func TestTwoWindowsCanShareAList(t *testing.T) {
	window := func(items string, more ...func(*app.Options)) (*session, *fakeDownloader) {
		downloader := newFakeDownloader(doneEvent(errors.New("exit status 1")))
		replies := []answer{text(link), pick("Audio"), pick("MP3"), pick("Choose items"), pick("By number"), text(items), pick("Download"), pick("Quit")}
		return newSession(t, script(replies...), append(more, func(o *app.Options) { o.Client.Runner, o.Downloader = playlistRunner{}, downloader })...), downloader
	}
	s, first := window("1-2")
	first.onStart = func([]string) {
		for items, runs := range map[string]int{"3": 1, "2-3": 0} {
			other, downloader := window(items, func(o *app.Options) { o.ConfigStore = s.store })
			if other.run(); downloader.runs != runs {
				t.Errorf("a window that wants %s ran yt-dlp %d times while another one saves 1-2, want %d", items, downloader.runs, runs)
			}
		}
	}
	s.run()
	if first.runs != 1 {
		t.Fatal("the first window has saved nothing")
	}
}

func TestWhatFFmpegCannotReadIsLoadedAnew(t *testing.T) {
	downloader := newFakeDownloader()
	s := newSession(t, script(text(link), pick("Audio"), pick("MP3"), pick("Download"), pick("Quit")), withMetadata(downloader))
	name := ytdlp.RunEvent{Parsed: ytdlp.Event{Kind: ytdlp.EventName, FilePath: filepath.Join(s.outputDir, "Song [77] [MP3].m4a")}}
	downloader.setScript(name, stepEvent("started", "ExtractAudio"), logEvent("ERROR: WARNING: unable to obtain file audio codec with ffprobe"), doneEvent(errors.New("exit status 1")))
	downloader.meanwhile = func() { folderOf(t, s.outputDir, "Song [77] [MP3].m4a") }
	s.run()

	s.requireDrawn("Processing failed")
	if left, _ := filepath.Glob(filepath.Join(s.outputDir, "*")); len(left) != 0 {
		t.Fatalf("the next try would start from %v again", left)
	}
}

func TestTheOldFileOfADownloadThatWasKilledIsNamed(t *testing.T) {
	s := newSession(t, script(text(link), pick("Audio"), pick("MP3"), pick("Download"), pick("Quit")), withMetadata(newFakeDownloader()))
	folderOf(t, s.outputDir, "Song, as I call it [77] [MP3].mp3", "Song, as I call it [77] [MP3] (old).mp3")
	s.run()
	s.requireDrawn("You already have this file", "Old file", "(old).mp3")
}

func TestAFileThatCannotBeMovedAwayIsNamed(t *testing.T) {
	downloader := newFakeDownloader(doneEvent(nil))
	s := newSession(t, script(text(link), pick("Audio"), pick("MP3"), pick("Download"), pick("Quit")), withMetadata(downloader))
	folderOf(t, s.outputDir, "Song, as I call it [77] [MP3].m4a")
	if err := os.Chmod(s.outputDir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(s.outputDir, 0o700) })
	s.run()
	s.requireDrawn("Output directory error", "[MP3].m4a, and caxxxd could not", "locked in Finder")
	if downloader.runs != 0 {
		t.Fatal("yt-dlp was started, and would have used the file up")
	}
}

func stepEvent(stage, step string) ytdlp.RunEvent {
	return ytdlp.RunEvent{Parsed: ytdlp.Event{Kind: ytdlp.EventPostProcess, Stage: stage, Step: step}}
}

func TestABrokenCoverDoesNotSpoilTheSound(t *testing.T) {
	replies := []answer{text(link), pick("Audio"), pick("MP3"), pick("Download"), pick("Quit")}
	run := func(step string) *session {
		path := filepath.Join(t.TempDir(), "Song [77] [MP3].mp3")
		return newSession(t, script(replies...), withMetadata(newFakeDownloader(
			stepEvent("started", "ExtractAudio"), stepEvent("finished", "ExtractAudio"),
			stepEvent("started", step), completedEvent(path), doneEvent(errors.New("exit status 1")),
		))).run()
	}

	cover := run("EmbedThumbnail")
	cover.requireDrawn("Download complete", "The cover could not be added.")

	// yt-dlp prints a path after a failed conversion too.
	sound := run("ExtractAudio")
	sound.requireDrawn("yt-dlp failed")
	sound.requireNotDrawn("Download complete")
}

func TestAnOldYtdlpStillSavesTheSongWithTheListedCover(t *testing.T) {
	path := filepath.Join(t.TempDir(), "Song [77] [MP3].mp3")
	downloader := newFakeDownloader()
	downloader.setScripts(
		[]ytdlp.RunEvent{{Log: "yt-dlp: error: no such option: --plugin-dirs"}, doneEvent(errors.New("exit status 2"))},
		[]ytdlp.RunEvent{completedEvent(path), doneEvent(nil)},
	)
	s := newSession(t, script(text(link), pick("Audio"), pick("MP3"), pick("Download"), pick("Quit")), func(o *app.Options) {
		o.Client.Runner = stubRunner{payload: []byte(`{"id":"77","title":"Song","extractor_key":"Bandcamp","duration":30,
			"thumbnails":[{"id":"0","url":"https://f4.bcbits.com/img/a1_5.jpg"}],
			"formats":[{"format_id":"mp3","ext":"mp3","vcodec":"none","acodec":"mp3","abr":128}]}`)}
		o.Downloader = downloader
	}).run()

	s.requireDrawn("original size", "Download complete")
	s.requireNotDrawn("yt-dlp failed")
	if downloader.runs != 2 || slices.Contains(downloader.args, "--use-postprocessor") || !slices.Contains(downloader.args, "--embed-thumbnail") {
		t.Fatalf("after %d runs the last one was %q", downloader.runs, downloader.args)
	}
}

func TestABrokenCoverLeavesNothingNextToTheSong(t *testing.T) {
	folder := t.TempDir()
	file := func(name, content string) string {
		path := filepath.Join(folder, name)
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		return path
	}
	mine := file("Song [77] [M4A].temp.txt", "my own notes")
	song, picture, half := "Song [77] [M4A].m4a", "Song [77] [M4A].jpg", "Song [77] [M4A].temp.m4a"
	downloader := newFakeDownloader(
		stepEvent("started", "EmbedThumbnail"),
		ytdlp.RunEvent{Parsed: ytdlp.Event{Kind: ytdlp.EventCover, FilePath: filepath.Join(folder, picture)}},
		completedEvent(filepath.Join(folder, song)), doneEvent(errors.New("exit status 1")),
	)
	downloader.onStart = func([]string) {
		file(song, "sound")
		file(picture, "<html>Not found</html>")
		file(half, "")
	}
	s := newSession(t, script(text(link), pick("Audio"), pick("M4A"), pick("Download"), pick("Quit")), func(o *app.Options) {
		o.Client.Runner = stubRunner{payload: []byte(`{"id":"77","title":"Song","extractor_key":"Youtube","duration":30,
			"thumbnails":[{"id":"0","url":"https://example.test/x.jpg","width":500,"height":500}],
			"formats":[{"format_id":"140","ext":"m4a","vcodec":"none","acodec":"mp4a.40.2","abr":128}]}`)}
		o.Downloader = downloader
	}).run()

	s.requireDrawn("Download complete", "The cover did not load, so the file has none.")
	s.requireNotDrawn("The cover could not be added.")
	left, err := os.ReadDir(folder)
	if err != nil || len(left) != 2 || left[0].Name() != song || !strings.HasSuffix(mine, left[1].Name()) {
		t.Fatalf("the folder holds %v (%v), want the song and what was there before", left, err)
	}
}

func TestAFailedConversionOnAFullDiskIsNotBlamedOnFfmpeg(t *testing.T) {
	downloader := newFakeDownloader(logEvent("ERROR: Postprocessing: Conversion failed!"), doneEvent(errors.New("exit status 1")))
	s := newSession(t, script(videoPath(pick("Quit"))...), func(o *app.Options) {
		o.Downloader = downloader
		o.FreeSpace = func(string) (int64, error) { return 1 << 20, nil }
	}).run()
	s.requireDrawn("Not enough disk space")
}

func TestTheReviewSaysWhenTheDiskIsTooSmall(t *testing.T) {
	review := func(free int64) *session {
		return newSession(t, script(videoPath(pick("Quit"))...), func(o *app.Options) {
			o.FreeSpace = func(string) (int64, error) { return free, nil }
		}).run()
	}
	review(40<<20).requireDrawn("Space", "40.0 MiB free")
	review(500 << 30).requireNotDrawn("GiB free")
}

func TestSeveralLanguagesAreSavedTogetherWithTheirTimes(t *testing.T) {
	downloader := newFakeDownloader(logEvent("ERROR: Unable to download video subtitles for 'de': HTTP Error 429: Too Many Requests"), doneEvent(errors.New("exit status 1")))
	downloader.onStart = func(args []string) {
		for language, said := range map[string]string{"en": "Hello", "ru": "Привет"} {
			path := filepath.Join(argumentAfter(args, "-P"), "Talk [7]."+language+".srt")
			if err := os.WriteFile(path, []byte("1\n00:00:01,000 --> 00:00:02,000\n"+said+"\n"), 0o600); err != nil {
				t.Error(err)
			}
		}
	}
	s := newSession(t, script(
		text(link), pick("Subtitles"), pick("English · uploaded"),
		pick("Several languages"), pick("  Russian"), pick("  German"), pick("Done"), pick("Save as SRT with times"),
		pick("Download"), pick("Quit"),
	), func(o *app.Options) {
		o.Client.Runner = stubRunner{payload: []byte(`{"id":"7","title":"Talk","extractor_key":"Youtube","duration":30,"subtitles":{
			"en":[{"ext":"vtt","name":"English"}],"de":[{"ext":"vtt","name":"German"}]},
			"automatic_captions":{"ru":[{"ext":"vtt","name":"Russian"}]}}`)}
		o.Downloader = downloader
	}).run()

	s.requireScripted()
	s.requireArgs("--write-subs", "--write-auto-subs")
	s.requireDrawn("Download complete", "German: the site did not send it")
	files, err := os.ReadDir(s.outputDir)
	if got := directoryNames(files); err != nil || got != "Talk [7] [automatic].ru.srt, Talk [7].en.srt" {
		t.Fatalf("files = %q (%v)", got, err)
	}
	if got, _ := os.ReadFile(filepath.Join(s.outputDir, "Talk [7].en.srt")); !strings.Contains(string(got), "00:00:01,000 --> 00:00:02,000\nHello") {
		t.Fatalf("subtitles = %q", got)
	}
	if entries := historyOf(t, s); len(entries) != 2 {
		t.Fatalf("history = %+v, want both files", entries)
	}
}

// unfinished is a run that is stopped while yt-dlp works on a file.
func unfinished(t *testing.T, left ...string) *session {
	t.Helper()
	downloader := newFakeDownloader()
	s := newSession(t, script(text(link), pick("Audio"), pick("MP3"), pick("Download"), pick("Quit")), func(o *app.Options) {
		o.Downloader = downloader
	})
	downloader.setScript(ytdlp.RunEvent{Parsed: ytdlp.Event{
		Kind: ytdlp.EventName, FilePath: filepath.Join(s.outputDir, "Example [abc123] [MP3].webm"),
	}}, doneEvent(context.Canceled))
	downloader.meanwhile = func() {
		for _, name := range left {
			if err := os.WriteFile(filepath.Join(s.outputDir, name), []byte("media"), 0o600); err != nil {
				t.Error(err)
			}
		}
	}
	return s.run()
}

func TestAStoppedDownloadLeavesNothingThatPassesForTheResult(t *testing.T) {
	for _, test := range []struct {
		name       string
		left, kept []string
		said       string
	}{
		{"nothing came", nil, nil, "Nothing was saved."},
		{"some of it", []string{"Example [abc123] [MP3].webm.part"}, []string{"Example [abc123] [MP3].webm.part"}, "picks up from there"},
		{"stopped while it was converted", []string{"Example [abc123] [MP3].webm", "Example [abc123] [MP3].mp3"},
			[]string{"Example [abc123] [MP3].webm"}, "picks up from there"},
		{"stopped before the tags", []string{"Example [abc123] [MP3].mp3", "Example [abc123] [MP3].jpg"},
			[]string{"Example [abc123] [MP3] (no tags).mp3"}, "complete but for its tags and cover"},
	} {
		t.Run(test.name, func(t *testing.T) {
			s := unfinished(t, test.left...)
			s.requireScripted()
			s.requireDrawn("Download cancelled", test.said)
			entries, err := os.ReadDir(s.outputDir)
			if err != nil {
				t.Fatal(err)
			}
			var kept []string
			for _, entry := range entries {
				kept = append(kept, entry.Name())
			}
			if !slices.Equal(kept, test.kept) {
				t.Fatalf("the folder holds %q, want %q", kept, test.kept)
			}
		})
	}
}

// folderOf writes files that hold their own names, and reads what a run has made of them.
func folderOf(t *testing.T, folder string, names ...string) func() map[string]string {
	t.Helper()
	if err := os.MkdirAll(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range names {
		if err := os.WriteFile(filepath.Join(folder, name), []byte(name), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return func() map[string]string {
		t.Helper()
		entries, err := os.ReadDir(folder)
		if err != nil {
			t.Fatal(err)
		}
		held := map[string]string{}
		for _, entry := range entries {
			content, err := os.ReadFile(filepath.Join(folder, entry.Name()))
			if err != nil {
				t.Fatal(err)
			}
			held[entry.Name()] = string(content)
		}
		return held
	}
}

func TestAStoppedDownloadLeavesTheOtherFilesOfAnItemAlone(t *testing.T) {
	const mp4, wav, picture = "Example [abc123] [1080p].mp4", "Example [abc123] [1080p].wav", "Example [abc123] [1080p].jpg"
	downloader := newFakeDownloader()
	s := newSession(t, script(videoPath(pick("Quit"))...), func(o *app.Options) { o.Downloader = downloader })
	held := folderOf(t, s.outputDir, mp4, wav, picture)
	long := time.Now().Add(-time.Hour)
	if err := os.Chtimes(filepath.Join(s.outputDir, picture), long, long); err != nil {
		t.Fatal(err)
	}
	downloader.setScript(ytdlp.RunEvent{Parsed: ytdlp.Event{
		Kind: ytdlp.EventName, FilePath: filepath.Join(s.outputDir, "Example [abc123] [1080p].mkv"),
	}}, doneEvent(context.Canceled))
	// Another window finishes the same item in another container.
	const webm = "Example [abc123] [1080p].webm"
	downloader.meanwhile = func() { folderOf(t, s.outputDir, webm) }
	s.run()

	s.requireScripted()
	s.requireDrawn("Download cancelled")
	if got := held(); len(got) != 4 || got[mp4] != mp4 || got[wav] != wav || got[picture] != picture || got[webm] != webm {
		t.Fatalf("the folder holds %v", got)
	}
}

func TestAFileOfTheOwnerIsNotUsedUpAsASource(t *testing.T) {
	const theirs, result = "Song [77] [MP3].wav", "Song [77] [MP3].mp3"
	downloader := newFakeDownloader()
	s := newSession(t, script(text(link), pick("Audio"), pick("MP3"), pick("Download"), pick("Quit")), withMetadata(downloader))
	held := folderOf(t, s.outputDir, theirs)
	downloader.setScript(completedEvent(filepath.Join(s.outputDir, result)), doneEvent(nil))
	downloader.onStart = func([]string) {
		if got := held(); got[theirs] != "" {
			t.Error("yt-dlp would have made the song out of it, and removed it")
		}
	}
	s.run()

	s.requireDrawn("Download complete")
	if got := held(); len(got) != 2 || got[theirs] != theirs || got[result] == "" {
		t.Fatalf("the folder holds %v", got)
	}
}

func TestARefusedDownloadIsTriedAgainWithASession(t *testing.T) {
	downloader := newFakeDownloader()
	downloader.setScripts(
		[]ytdlp.RunEvent{logEvent("ERROR: unable to download video data: HTTP Error 403: Forbidden"), doneEvent(errors.New("exit status 1"))},
		[]ytdlp.RunEvent{completedEvent(filepath.Join(t.TempDir(), "Example Video.mkv")), doneEvent(nil)},
	)
	s := newSession(t, script(videoPath(pick("Browser cookies"), pick("Cancel"), pick("Browser cookies"), pick("Firefox"), pick("Quit"))...), func(o *app.Options) {
		o.Downloader = downloader
	}).run()

	s.requireScripted()
	s.requireArgs("--cookies-from-browser", "firefox")
	s.requireDrawn("Download complete")
}

func TestALinkCanBePastedOverAFileThatIsThereAndOverAFailure(t *testing.T) {
	const other = "https://a.test/other"
	song := []answer{text(link), pick("Audio"), pick("Original audio"), pick("Download")}
	for name, end := range map[string]ytdlp.RunEvent{"a file that is there": doneEvent(nil), "a failure": doneEvent(errors.New("exit status 1"))} {
		t.Run(name, func(t *testing.T) {
			downloader := newFakeDownloader(end)
			prompter := &pastingPrompter{scriptPrompter: script(song...), after: "Download", pastes: []string{other}}
			s := newSession(t, prompter.scriptPrompter, withMetadata(downloader), func(o *app.Options) { o.Prompter = prompter })
			if end.Err == nil {
				if err := os.MkdirAll(s.outputDir, 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(s.outputDir, "Song [77] [audio].mp3"), []byte("song"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			s.run()

			s.requireScripted()
			if len(prompter.pastes) != 0 {
				t.Fatal("the menu does not take a link")
			}
			if menus := s.prompter.menusFor("What do you want out of it?"); len(menus) != 2 {
				t.Fatalf("the pasted link was not opened: %d items were asked about", len(menus))
			}
		})
	}
}
