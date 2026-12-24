package app_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/ballisarium/caxxxd/internal/app"
	"github.com/ballisarium/caxxxd/internal/browser"
)

func TestOpeningMenuExplainsSourcesAndReturnsToDownload(t *testing.T) {
	s := newSession(t, script(pick("Supported sources"), pick("‹ Back"), pick("Media URL"), text(link)))
	s.prompter.autoSource = false
	s.run()
	s.requireScripted()
	s.requireDrawn("YouTube", "HLS", "DASH", "Example Video")
	if s.prompter.questions[0] != sourceQuestion {
		t.Fatal("the opening screen must offer a source menu")
	}
}

func TestRunningBrowserUsesConnectedSessionAndStableMediaID(t *testing.T) {
	capture := &fakeCapture{items: []browser.Candidate{{Kind: "MP4", Host: "media.example.test", ID: 7, Size: 9000}}}
	connected := false
	s := newSession(t, script(pick("Web page"), text("https://example.test/player"), pick("My running Chrome"), pick("1 · MP4"), pick("‹ Back"), pick("‹ Back"), pick("Quit")), func(o *app.Options) {
		o.ConnectBrowser = func(context.Context, string, int) (browser.Capture, error) { connected = true; return capture, nil }
	})
	s.prompter.autoSource = false
	s.run()
	s.requireScripted()
	if !connected || capture.selected != 7 || !capture.closed {
		t.Fatal("running browser selection did not preserve media identity and cleanup")
	}
}

type fakeCapture struct {
	closed   bool
	err      error
	items    []browser.Candidate
	selected int
}

func (f *fakeCapture) Candidates() []browser.Candidate {
	if f.items != nil {
		return f.items
	}
	return []browser.Candidate{{Kind: "HLS", Host: "media.example.test"}}
}
func (f *fakeCapture) Prepare(_ context.Context, id int) (browser.Selection, error) {
	f.selected = id
	return browser.Selection{URL: "https://media.example.test/master.m3u8", ConfigFile: "/private/session/download.conf"}, nil
}
func (f *fakeCapture) Err() error   { return f.err }
func (f *fakeCapture) Close() error { f.closed = true; return nil }

func TestCapturedMediaUsesSameContextForMetadataAndDownload(t *testing.T) {
	capture := &fakeCapture{}
	runner := &cookieRunner{stubRunner: stubRunner{payload: fixture(t, "video.json")}}
	s := newSession(t, script(
		pick("Web page"), text("https://example.test/player"), pick("Separate browser"), pick("1 · HLS"),
		pick("Video"), pick("Best available"), pick("MKV"), pick("Download"), pick("Quit"),
	), func(o *app.Options) {
		o.Client.Runner = runner
		o.OpenBrowser = func(context.Context, string) (browser.Capture, error) { return capture, nil }
	})
	s.prompter.autoSource = false
	s.run()
	s.requireScripted()
	s.requireDrawn("Download complete")
	s.requireNotDrawn("master.m3u8")
	s.requireNotDrawn("download.conf")
	if !capture.closed || argumentAfter(runner.args, "--config-locations") != "/private/session/download.conf" {
		t.Fatal("browser session was not transferred and closed")
	}
	s.requireArgs("--config-locations", "/private/session/download.conf")
	if strings.Contains(strings.Join(append(runner.args, s.downloader.args...), " "), "media.example.test") {
		t.Fatal("the captured address must not be an argument")
	}
}

func TestACapturedLengthIsEnoughToClip(t *testing.T) {
	capture := &fakeCapture{items: []browser.Candidate{{ID: 3, Kind: "MP3", Host: "media.example.test", Duration: 60}}}
	s := newSession(t, script(
		pick("Web page"), text("https://example.test/player"), pick("Separate browser"), pick("1 · MP3"),
		pick("Audio"), pick("Original audio"),
		pick("Save only a part"), text("10"), text("20"), pick("Download"), pick("Quit"),
	), func(o *app.Options) {
		o.Client.Runner = stubRunner{payload: []byte(`{"id":"clip","title":"Browser media","extractor_key":"Generic",
			"formats":[{"format_id":"0","ext":"mp3","vcodec":"none","acodec":"mp3"}]}`)}
		o.OpenBrowser = func(context.Context, string) (browser.Capture, error) { return capture, nil }
	})
	s.prompter.autoSource = false
	s.run()

	s.requireScripted()
	s.requireArgs("--download-sections", "*0:10-0:20")
}

func TestClosedCaptureReturnsToSourceMenu(t *testing.T) {
	capture := &fakeCapture{err: errors.New("browser closed")}
	s := newSession(t, script(pick("Web page"), text("https://example.test/player"), pick("Separate browser"), pick("Quit")), func(o *app.Options) {
		o.OpenBrowser = func(context.Context, string) (browser.Capture, error) { return capture, nil }
	})
	s.prompter.autoSource = false
	s.run()
	s.requireScripted()
	s.requireDrawn("Browser capture ended")
	if !capture.closed {
		t.Fatal("closed browser was not cleaned up")
	}
}

func TestBackFromCapturedMediaReturnsToTheStreamList(t *testing.T) {
	capture := &fakeCapture{}
	s := newSession(t, script(
		pick("Web page"), text("https://example.test/player"), pick("Separate browser"), pick("1 · HLS"),
		pick("‹ Back"), pick("‹ Back"), pick("Quit"),
	), func(o *app.Options) {
		o.OpenBrowser = func(context.Context, string) (browser.Capture, error) { return capture, nil }
	})
	s.prompter.autoSource = false
	s.run()
	s.requireScripted()
	if len(s.prompter.menusFor("Captured media")) != 2 || !capture.closed {
		t.Fatal("Back must return to captured resources, then close the browser")
	}
}

func TestChoosingACapturedStreamAsksNothingElse(t *testing.T) {
	capture := &fakeCapture{items: []browser.Candidate{
		{ID: 9, Kind: "HLS", Height: 1080, Duration: 120, Codecs: "avc1,mp4a", Source: "player 1 · example.test"},
		{ID: 4, Kind: "HLS", Height: 720, Duration: 120},
	}}
	s := newSession(t, script(pick("Web page"), text("https://example.test/player"), pick("Separate browser"),
		pick("2 · HLS"), pick("‹ Back"), pick("‹ Back"), pick("Quit")), func(o *app.Options) {
		o.OpenBrowser = func(context.Context, string) (browser.Capture, error) { return capture, nil }
	})
	s.prompter.autoSource = false
	s.run()
	s.requireScripted()
	menus := s.prompter.menusFor("Captured media")
	if capture.selected != 4 || len(menus) != 2 {
		t.Fatalf("a stream must be prepared by its stable ID without another menu: %d, %#v", capture.selected, menus)
	}
}

// watchingPrompter reads the capture list while media arrives in the browser.
type watchingPrompter struct {
	*scriptPrompter
	arrive func()
	seen   [][]app.LiveChoice
}

func (p *watchingPrompter) ChooseLive(_ string, rows func() ([]app.LiveChoice, error), _ string) (string, error) {
	for range 2 {
		now, err := rows()
		if err != nil {
			return "", err
		}
		p.seen = append(p.seen, now)
		p.arrive()
	}
	last := p.seen[1]
	return last[len(last)-1].Key, nil
}

func TestTheFirstMediaTakesThePlaceOfTheEmptyList(t *testing.T) {
	capture := &fakeCapture{items: []browser.Candidate{}}
	var watching *watchingPrompter
	s := newSession(t, script(pick("Web page"), text("https://example.test/player"), pick("Separate browser"), pick("Quit")), func(o *app.Options) {
		o.OpenBrowser = func(context.Context, string) (browser.Capture, error) { return capture, nil }
		watching = &watchingPrompter{scriptPrompter: o.Prompter.(*scriptPrompter), arrive: func() {
			capture.items = []browser.Candidate{{ID: 3, Kind: "HLS", Host: "media.example.test"}}
		}}
		o.Prompter = watching
	})
	s.prompter.autoSource = false
	s.run()
	s.requireScripted()
	empty, found := watching.seen[0], watching.seen[1]
	if len(empty) != 2 || empty[0].Label != "Nothing yet" || !strings.Contains(empty[0].Detail, "start playback") {
		t.Fatalf("the empty list must say what to do: %#v", empty)
	}
	if len(found) != 2 || found[0].Key != "3" || found[0].Label != "1 · HLS" {
		t.Fatalf("the media must come first, with nothing left of the empty list: %#v", found)
	}
	s.requireNotDrawn("No media captured yet")
}

func TestFailedCapturedDownloadOffersRecapture(t *testing.T) {
	capture := &fakeCapture{}
	downloader := newFakeDownloader(logEvent("ERROR: HTTP Error 403: Forbidden"), doneEvent(errors.New("download failed")))
	s := newSession(t, script(pick("Web page"), text("https://example.test/player"), pick("Separate browser"),
		pick("1 · HLS"), pick("Video"), pick("Best available"), pick("MKV"), pick("Download"),
		pick("Recapture stream"), pick("‹ Back"), pick("Quit")), func(o *app.Options) {
		o.OpenBrowser = func(context.Context, string) (browser.Capture, error) { return capture, nil }
		o.Downloader = downloader
	})
	s.prompter.autoSource = false
	s.run()
	s.requireScripted()
	if len(s.prompter.menusFor("Captured media")) != 2 || !capture.closed {
		t.Fatal("failed capture must return to its stream picker and release the browser on exit")
	}
}
