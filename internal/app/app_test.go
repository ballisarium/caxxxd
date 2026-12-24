package app_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ballisarium/caxxxd/internal/app"
	"github.com/ballisarium/caxxxd/internal/deps"
	"github.com/ballisarium/caxxxd/internal/domain"
	"github.com/ballisarium/caxxxd/internal/ytdlp"
)

func TestSessionOpensWithTheLogoAndItsTools(t *testing.T) {
	session := newSession(t, script()).run()

	if session.err != nil {
		t.Fatalf("Run() = %v, want nil", session.err)
	}
	session.requireDrawn("caxxxd  ·  test  ·  yt-dlp ✔  ffmpeg ✔")
}

func TestSessionEndsCleanlyWhenTheUserLeaves(t *testing.T) {
	session := newSession(t, script()).run()

	if session.err != nil {
		t.Fatalf("Run() = %v, want nil", session.err)
	}
	session.requireDrawn("Bye.")
}

func TestTheMenuDoesNotWaitForTheToolsToRun(t *testing.T) {
	asked := make(chan struct{})
	session := newSession(t, script(), func(options *app.Options) {
		options.Checker.Version = func(ctx context.Context, _ string) (string, error) {
			select {
			case <-asked:
				return "2026.01.01", nil
			case <-time.After(5 * time.Second):
				return "", errors.New("nothing was asked before the tools had run")
			}
		}
	})
	session.prompter.onAsk = sync.OnceFunc(func() { close(asked) })
	session.run()

	if session.err != nil {
		t.Fatalf("Run() = %v, want nil", session.err)
	}
	if session.prompter.questions[0] != "Paste a link" {
		t.Fatalf("first question = %q, want the link prompt", session.prompter.questions[0])
	}
}

func TestAToolThatDoesNotRunIsNamedBeforeTheLookup(t *testing.T) {
	session := newSession(t, script(text("https://example.com/v"), pick("Quit")), func(options *app.Options) {
		options.Checker.Version = func(_ context.Context, path string) (string, error) {
			if strings.HasSuffix(path, "ffprobe") {
				return "", errors.New("exec format error")
			}
			return "1", nil
		}
	}).run()

	if !errors.Is(session.err, app.ErrDependenciesMissing) {
		t.Fatalf("Run() = %v, want ErrDependenciesMissing", session.err)
	}
	session.requireDrawn("found at /opt/homebrew/bin/ffprobe, but it would not run", "brew reinstall ffmpeg")
}

func TestDependencyCheckExplainsMissingTools(t *testing.T) {
	session := newSession(t, script(pick("Quit")), func(options *app.Options) {
		options.Checker = missingChecker()
	}).run()

	if !errors.Is(session.err, app.ErrDependenciesMissing) {
		t.Fatalf("Run() = %v, want ErrDependenciesMissing", session.err)
	}
	session.requireDrawn(
		"caxxxd cannot run without them",
		"not found",
		"brew install yt-dlp",
	)
}

func TestDependencyCheckLooksAgainOnDemand(t *testing.T) {
	attempts := 0
	checker := deps.Checker{
		LookPath: func(name string) (string, error) {
			if name == "yt-dlp" {
				attempts++
				if attempts == 1 {
					return "", errors.New("not found")
				}
			}
			return "/opt/homebrew/bin/" + name, nil
		},
		Version: func(context.Context, string) (string, error) { return "2026.01.01", nil },
	}

	session := newSession(t, script(pick("Check again")), func(options *app.Options) {
		options.Checker = checker
	}).run()

	if session.err != nil {
		t.Fatalf("Run() = %v, want nil", session.err)
	}
	session.requireDrawn("caxxxd cannot run without them")
	session.requireScripted()
}

func TestALinkFromTheCommandLineIsOpenedAtOnce(t *testing.T) {
	session := newSession(t, script(pick("Quit")), func(options *app.Options) {
		options.InitialURL = "www.youtube.com/watch?v=abc123"
	})
	session.prompter.answers = nil
	session.run()

	session.requireDrawn("Example Video")
	session.requireNotAsked("Paste a link")
	session.requireAsked("What do you want out of it?")
}

func TestGoingBackToTheLinkOffersTheOneAlreadyLoaded(t *testing.T) {
	const link = "https://www.youtube.com/watch?v=abc123"

	session := newSession(t, script(pick("‹ Back"), text("")), func(options *app.Options) {
		options.InitialURL = link
	}).run()

	if len(session.prompter.prefills) != 1 || session.prompter.prefills[0] != link {
		t.Fatalf("the link prompt was prefilled with %q, want the loaded link once", session.prompter.prefills)
	}
	session.requireScripted()
}

func TestEmptyLinkReturnsToTheOpeningMenu(t *testing.T) {
	prompter := script(pick("Link"), text(""), pick("Quit"))
	prompter.autoSource = false
	session := newSession(t, prompter).run()
	session.requireScripted()
	if len(prompter.menusFor(sourceQuestion)) != 2 {
		t.Fatal("an empty URL did not return to the opening menu")
	}
}

func TestMediaCardShowsWhatWasFound(t *testing.T) {
	session := newSession(t, script(text("https://www.youtube.com/watch?v=abc123"))).run()

	session.requireDrawn(
		"Example Video",
		"Example Channel",
		"YouTube",
		"2:05",
		"up to 1080p",
	)
}

func TestMetadataFailureIsClassifiedWithADetailOnDemand(t *testing.T) {
	session := newSession(t,
		script(text("https://www.youtube.com/watch?v=abc123"), pick("Show details"), pick("Quit")),
		func(options *app.Options) {
			options.Client = ytdlp.Client{
				Binary: "yt-dlp",
				Runner: stubRunner{
					payload: fixture(t, "video.json"),
					err:     errors.New("ERROR: Video unavailable"),
				},
			}
		}).run()

	if session.err != nil {
		t.Fatalf("Run() = %v, want nil", session.err)
	}
	session.requireDrawn(
		"That link did not resolve",
		"Media is unavailable",
		"It was removed, or the link is wrong.",
		"ERROR: Video unavailable",
	)
	session.requireScripted()
}

func TestMetadataFailureKeepsTheDetailOutOfTheWayUntilAsked(t *testing.T) {
	session := newSession(t,
		script(text("https://www.youtube.com/watch?v=abc123"), pick("Quit")),
		func(options *app.Options) {
			options.Client = ytdlp.Client{
				Binary: "yt-dlp",
				Runner: stubRunner{err: errors.New("ERROR: Video unavailable")},
			}
		}).run()

	session.requireDrawn("Media is unavailable")
	session.requireNotDrawn("ERROR: Video unavailable")
}

func TestAFailedLinkCanBeReplacedWithAnother(t *testing.T) {
	failing := &flakyRunner{payload: fixture(t, "video.json")}

	session := newSession(t,
		script(
			text("https://www.youtube.com/watch?v=abc123"),
			pick("Try another link"),
			text("https://www.youtube.com/watch?v=xyz789"),
		),
		func(options *app.Options) {
			options.Client = ytdlp.Client{Binary: "yt-dlp", Runner: failing}
		}).run()

	if len(session.prompter.prefills) != 2 {
		t.Fatalf("the link was asked %d times, want 2", len(session.prompter.prefills))
	}
	if session.prompter.prefills[1] != "" {
		t.Fatalf("retry link prefilled with %q, want empty", session.prompter.prefills[1])
	}
	session.requireDrawn("Network or site error", "Example Video")
	session.requireScripted()
}

func TestSectionIsShownAndPassedToDownloader(t *testing.T) {
	section := &domain.TimeRange{Start: 30, End: 80}
	session := newSession(t, script(videoPath(pick("Quit"))...), func(options *app.Options) {
		options.Section = section
	}).run()

	if session.err != nil {
		t.Fatalf("Run() = %v, want nil", session.err)
	}
	session.requireDrawn("Part", "0:30 – 1:20 · 0:50 long")
	session.requireNotAsked("Time range")
	session.requireArgs("--download-sections", "*0:30-1:20")
	session.requireScripted()
}

func TestBackKeepsTheSectionGivenOnTheCommandLine(t *testing.T) {
	session := newSession(t, script(
		text(link), pick("‹ Back"),
		text(link), pick("Video"), pick("Best available"), pick("MKV"), pick("Download"), pick("Quit"),
	), func(options *app.Options) {
		options.Section = &domain.TimeRange{Start: 30, End: 80}
	}).run()

	session.requireScripted()
	session.requireNotAsked("Time range")
	session.requireArgs("--download-sections", "*0:30-1:20")
}

// clipped is a video on its review, with the answers given there.
func clipped(answers ...answer) []answer {
	base := []answer{text(link), pick("Video"), pick("Best available"), pick("MKV")}
	return append(append(base, answers...), pick("Download"), pick("Quit"))
}

func TestAPartIsChosenOnTheReview(t *testing.T) {
	tests := []struct {
		name    string
		answers []answer
		want    string
	}{
		{"both ends", []answer{pick("Save only a part"), text("30"), text("01:20")}, "*0:30-1:20"},
		{"both ends at once", []answer{pick("Save only a part"), text("30-1:20")}, "*0:30-1:20"},
		// The fixture lasts 125.4 seconds, and the last of them is wanted too.
		{"a blank end", []answer{pick("Save only a part"), text("100"), text("")}, "*1:40-2:06"},
		{"after a mistake", []answer{
			pick("Save only a part"), text("not a time"), text("3:00"), text("0:30"), text("20"), text("3:00"), text("1:20"),
		}, "*0:30-1:20"},
		{"changed later", []answer{
			pick("Save only a part"), text("0:30"), text("1:20"),
			pick("Change the part"), pick("Change the times"), text("0:40"), text("1:10"),
		}, "*0:40-1:10"},
		{"kept when a change is given up", []answer{
			pick("Save only a part"), text("0:30"), text("1:20"),
			pick("Change the part"), pick("Change the times"), text("0:40"), {kind: answerText, err: app.ErrBack}, {kind: answerText, err: app.ErrBack},
		}, "*0:30-1:20"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			trimmer := &fakeTrimmer{}
			session := newSession(t, script(clipped(test.answers...)...), func(options *app.Options) {
				options.Trimmer = trimmer
			}).run()

			session.requireScripted()
			session.requireArgs("--download-sections", test.want)
			if got := trimmer.section.Selector(); got != test.want {
				t.Fatalf("trimmed to %s, want %s", got, test.want)
			}
		})
	}
}

func TestAMistakenTimeIsExplained(t *testing.T) {
	session := newSession(t, script(clipped(
		pick("Save only a part"), text("3:00"), text("0:30"), text("20"), text("3:00"), text("1:20"),
	)...)).run()

	session.requireScripted()
	session.requireDrawn("Check the time", "has to start before 2:05",
		"The end has to come after the start.", "3:00 is past the end of the item, which is at 2:05")
}

func TestTheWholeItemIsSavedUnlessAPartIsAskedFor(t *testing.T) {
	session := newSession(t, script(clipped(
		pick("Save only a part"), text("30"), text("80"), pick("Change the part"), pick("Save all of it"),
	)...)).run()

	session.requireScripted()
	for _, argument := range session.downloader.args {
		if argument == "--download-sections" {
			t.Fatal("the part that was given up is still asked for")
		}
	}
}

func TestALinkToAMomentStartsThePartThere(t *testing.T) {
	session := newSession(t, script(clipped(pick("Save only a part"), text(""), text("1:20"))...), func(options *app.Options) {
		options.Client = ytdlp.Client{Binary: "yt-dlp", Runner: stubRunner{payload: []byte(`{
			"id":"abc","title":"Example","duration":125.4,"start_time":42,"formats":[
			{"format_id":"1","height":720,"vcodec":"avc1","acodec":"none"},{"format_id":"2","vcodec":"none","acodec":"opus"}]}`)}}
	}).run()

	session.requireScripted()
	session.requireArgs("--download-sections", "*0:42-1:20")
}

func TestSectionBeyondVideoDurationStopsBeforeDownload(t *testing.T) {
	session := newSession(t, script(), func(options *app.Options) {
		options.InitialURL = link
		options.Section = &domain.TimeRange{Start: 120, End: 127}
	}).run()

	if session.err == nil || !strings.Contains(session.err.Error(), "past the end of the item") {
		t.Fatalf("Run() = %v, want a duration validation error", session.err)
	}
	if session.downloader.runs != 0 {
		t.Fatalf("downloader ran %d times, want zero", session.downloader.runs)
	}
}

func TestTextWithoutALinkIsNotLookedUp(t *testing.T) {
	session := newSession(t, script(text("not a link"), pick("Quit")), func(options *app.Options) {
		options.Client = ytdlp.Client{Binary: "yt-dlp", Runner: stubRunner{err: errors.New("a lookup was made")}}
	})
	session.prompter.answers = session.prompter.answers[:1]
	session.run()

	session.requireDrawn("That is not a link caxxxd can open", "starting with https://")
	session.requireNotDrawn("Asking yt-dlp")
	if given := session.prompter.prefills[1]; given != "not a link" {
		t.Fatalf("the field holds %q, want what was typed, to be corrected", given)
	}
}

func TestEveryFailureCategoryOffersANextStep(t *testing.T) {
	tests := []struct {
		message  string
		category string
		nextStep string
	}{
		{"ERROR: Unsupported URL: x", "Page not supported", "the link of the media itself"},
		{"ERROR: Private video", "This item is private", "choose your signed-in browser under"},
		{
			message:  "ERROR: Unable to download webpage: connection refused",
			category: "Network or site error",
			nextStep: "Check your connection",
		},
		{"ERROR: something nobody predicted", "yt-dlp failed", "brew upgrade yt-dlp"},
	}

	for _, test := range tests {
		t.Run(test.category, func(t *testing.T) {
			session := newSession(t,
				script(text("https://example.test/video"), pick("Quit")),
				func(options *app.Options) {
					options.Client = ytdlp.Client{
						Binary: "yt-dlp",
						Runner: stubRunner{err: errors.New(test.message)},
					}
				}).run()

			// A category on its own only names the problem. What makes the
			// report worth showing is the line under it.
			session.requireDrawn(test.category, test.nextStep)
		})
	}
}

// flakyRunner fails the first lookup and answers every later one.
type flakyRunner struct {
	payload []byte
	calls   int
}

func (f *flakyRunner) Output(context.Context, string, ...string) ([]byte, error) {
	f.calls++
	if f.calls == 1 {
		return nil, errors.New("ERROR: unable to download webpage: connection refused")
	}
	return f.payload, nil
}

// guardedRunner gives an item only to someone who is signed in.
type guardedRunner struct {
	stubRunner
	links []string
}

func (r *guardedRunner) Output(ctx context.Context, binary string, args ...string) ([]byte, error) {
	r.links = append(r.links, args[len(args)-1])
	if argumentAfter(args, "--cookies-from-browser") == "" {
		return nil, errors.New("ERROR: [Site] abc: This video is only available for registered users")
	}
	return r.stubRunner.Output(ctx, binary, args...)
}

func TestALinkThatNeedsASessionIsOpenedWithOne(t *testing.T) {
	runner := &guardedRunner{stubRunner: stubRunner{payload: fixture(t, "video.json")}}
	s := newSession(t, script(text(link), pick("Browser cookies"), pick("Firefox"), pick("Video"), pick("Best available"), pick("MKV"), pick("Quit")),
		func(o *app.Options) { o.Client.Runner = runner }).run()

	s.requireScripted()
	if s.err != nil || len(runner.links) < 2 || runner.links[1] != link {
		t.Fatalf("Run() = %v, asked for %v, want the same link opened with the session", s.err, runner.links)
	}
}

func TestALinkThatFailedInPassingIsAskedForOnceMore(t *testing.T) {
	calls := 0
	s := newSession(t, script(text(link), pick("Try again"), pick("Video"), pick("Best available"), pick("MKV"), pick("Quit")), func(o *app.Options) {
		o.Client.Runner = runnerFunc(func() ([]byte, error) {
			if calls++; calls == 1 {
				return nil, errors.New("ERROR: [Site] abc: HTTP Error 503: Service Unavailable")
			}
			return fixture(t, "video.json"), nil
		})
	}).run()

	s.requireScripted()
	if calls < 2 {
		t.Fatalf("the link was asked for %d times", calls)
	}
}

type runnerFunc func() ([]byte, error)

func (f runnerFunc) Output(context.Context, string, ...string) ([]byte, error) { return f() }

func TestTheSameBrowserIsAskedAgain(t *testing.T) {
	// Its owner may just have signed in, or let the terminal read its cookies.
	calls := 0
	s := newSession(t, script(text(link), pick("Browser cookies"), pick("Off"), pick("Video"), pick("Best available"), pick("MKV"), pick("Quit")), func(o *app.Options) {
		o.Client.Runner = runnerFunc(func() ([]byte, error) {
			if calls++; calls == 1 {
				return nil, errors.New("ERROR: [Site] abc: This video is only available for registered users")
			}
			return fixture(t, "video.json"), nil
		})
	}).run()

	s.requireScripted()
}

func TestALaterLinkThatIsTooShortForTheSectionIsNotTheEnd(t *testing.T) {
	const item = `{"id":"%[1]s","title":"%[1]s","duration":%[1]s,"formats":[{"format_id":"1","vcodec":"none","acodec":"opus"}]}`
	s := newSession(t, script(
		text("https://a.test/60"), pick("Audio"), pick("Original audio"), pick("Download"),
		pick("Download another"), text("https://a.test/4"), pick("Try another link"), text("https://a.test/60"),
	), func(o *app.Options) {
		o.Section = &domain.TimeRange{Start: 5, End: 9}
		o.Client.Runner = linkRunner{"https://a.test/60": fmt.Sprintf(item, "60"), "https://a.test/4": fmt.Sprintf(item, "4")}
	}).run()

	s.requireScripted()
	if s.err != nil {
		t.Fatalf("Run() = %v, want the session to go on", s.err)
	}
	s.requireDrawn("past the end of the item")
}
