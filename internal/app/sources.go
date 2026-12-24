package app

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/ballisarium/caxxxd/internal/browser"
	"github.com/ballisarium/caxxxd/internal/ui"
)

const sourceQuestion = "Paste a link, or choose a source"

// askSource is the opening menu. A link pasted into it is the answer to the
// question the first row would have asked, so it goes straight to the lookup.
func (a *App) askSource(ctx context.Context) (stage, error) {
	a.historyAt = 0
	queued := "empty"
	if len(a.queue) > 0 {
		queued = fmt.Sprintf("%d waiting", len(a.queue))
	}
	choices := []Choice{
		{Label: "Link", Detail: "a supported site or a direct media link"},
		{Label: "Web page · beta", Detail: "find media playing in a browser"},
		{Label: "Queue", Detail: queued},
		{Label: "Download history", Detail: "open or reveal completed files"},
		{Label: "Download folder", Detail: collapseHome(a.outputDir, a.options.Home), Apart: true},
		{Label: "Browser cookies", Detail: a.cookieBrowser()},
		{Label: "Supported sources", Detail: "where caxxxd can download from"},
		quitChoice,
	}
	stages := []stage{stageLink, stageBrowserPage, stageQueue, stageHistory, stageFolder, stageCookies, stageSources}

	picked, pasted, err := a.chooseOrPaste(sourceQuestion, choices, 0, true)
	if errors.Is(err, ErrBack) {
		return stageSource, nil
	}
	if err != nil {
		return stageSource, err
	}
	if len([]rune(pasted)) == 1 {
		// Someone is typing an address. The rest of it goes into the field.
		a.url, a.batch = pasted, nil
		return stageLink, nil
	}
	if pasted != "" {
		return a.openText(ctx, pasted, stageSource)
	}
	if picked < 0 || picked >= len(stages) {
		return stageSource, errQuit
	}
	return stages[picked], nil
}

func (a *App) showSources() (stage, error) {
	a.console.Panel("Supported sources",
		"Links: sites supported by your installed yt-dlp, including YouTube, Vimeo, Twitch, TikTok, SoundCloud, and many others.",
		"Direct files: video, audio, HLS (.m3u8), and DASH (.mpd).",
		"Web page · beta: play media in a capture tab, then select a stream.",
		"Availability depends on the site, your access, and the media format.",
		"Full extractor list: yt-dlp --list-extractors")
	_, err := a.prompt.Choose("Return to downloads", []Choice{{Label: backChoice.Label, Quiet: true}}, 0)
	return stageSource, err
}

func (a *App) askBrowserPage(ctx context.Context) (stage, error) {
	page := ""
	for {
		var err error
		page, err = a.ask("Web page address", "Play media in the browser. Blank goes back.", page)
		if errors.Is(err, ErrBack) {
			return stageSource, nil
		}
		if err != nil {
			return stageBrowserPage, err
		}
		page = strings.TrimSpace(page)
		if page == "" {
			return stageSource, nil
		}
		if full := bareAddress(page); full != "" {
			page = full
		}
		if !browser.ValidURL(page) {
			a.reject(page, "That is not a page caxxxd can open", "Start the address with https:// and leave out any name and password.")
			return stageBrowserPage, nil
		}
		open, err := a.askCaptureBrowser(page)
		if errors.Is(err, ErrBack) {
			a.screen(stageBrowserPage)
			continue
		}
		if err != nil {
			return stageBrowserPage, err
		}
		spinner := a.console.Spinner("Opening the capture browser")
		defer spinner.Stop()
		if interrupted(ctx, spinner, func(runCtx context.Context) {
			a.capture, err = open(runCtx, page)
		}) {
			if err := a.closeCapture(); err != nil {
				a.carry("Browser cleanup failed", err.Error())
			}
			a.carryHint("Stopped before the browser was ready.")
			return stageBrowserPage, nil
		}
		if err != nil {
			spinner.Fail("Browser capture could not start")
			a.carry("Browser capture unavailable", err.Error())
			return stageSource, nil
		}
		spinner.Done("Browser capture is ready")
		a.capture = newManagedCapture(a.capture)
		a.captureCursor = ""
		a.url, a.batch = "", nil
		if !a.sectionFixed {
			a.options.Section = nil
		}
		return stageCapture, nil
	}
}

// askCaptureBrowser keeps a canceled port edit inside the browser selection.
func (a *App) askCaptureBrowser(page string) (func(context.Context, string) (browser.Capture, error), error) {
	for {
		// A screen of its own: the page above it is answered already.
		a.screen(stageBrowserPage)
		a.console.Hint(ui.Truncate(page, a.console.Width()-4))
		separate := "install Google Chrome, Chromium, Microsoft Edge, or Helium first"
		if name := a.options.CaptureBrowser(); name != "" {
			separate = name + " · sign in there if needed"
		}
		mode, err := a.prompt.Choose("Which browser should play it?", []Choice{
			{Label: "Separate browser", Detail: separate},
			{Label: "My running Chrome", Detail: "existing profile · requires remote debugging"},
			{Label: "Chrome debugging port", Detail: "connect to a browser you started with a debug port"},
			backChoice,
		}, 0)
		if err != nil {
			return nil, err
		}
		if mode == 3 {
			return nil, ErrBack
		}
		open := a.options.OpenBrowser
		if mode == 1 || mode == 2 {
			port := 0
			if mode == 2 {
				a.screen(stageBrowserPage)
				value, askErr := a.prompt.Text("Chrome debug port", "The number you gave to --remote-debugging-port, such as 9222. Blank goes back.", "")
				if errors.Is(askErr, ErrBack) || (askErr == nil && strings.TrimSpace(value) == "") {
					continue
				}
				if askErr != nil {
					return nil, askErr
				}
				port, err = strconv.Atoi(strings.TrimSpace(value))
				if err != nil || port < 1 || port > 65535 {
					a.carry("Invalid browser port", "Use a port between 1 and 65535.")
					continue
				}
			}
			if mode == 1 {
				a.console.Hint("In Chrome, enable chrome://inspect/#remote-debugging and allow the connection.")
			}
			a.console.Hint("Capture opens a new tab. Your other tabs stay outside this scan.")
			open = func(ctx context.Context, page string) (browser.Capture, error) {
				return a.options.ConnectBrowser(ctx, page, port)
			}
		}
		return open, nil
	}
}

func (a *App) askCapture(ctx context.Context) (stage, error) {
	if err := a.capture.Err(); err != nil {
		cleanupErr := a.closeCapture()
		a.carry("Browser capture ended", err.Error())
		if cleanupErr != nil {
			a.carry("Browser cleanup failed", cleanupErr.Error())
		}
		return stageSource, nil
	}
	a.console.Hint("Play media to discover streams.")
	a.console.Hint("Keep browser open. ~ = estimated size.")
	a.console.Blank()
	picked, err := a.chooseCapture(ctx)
	if err != nil {
		if ended := a.capture.Err(); ended != nil {
			cleanupErr := a.closeCapture()
			a.carry("Browser capture ended", ended.Error())
			if cleanupErr != nil {
				a.carry("Browser cleanup failed", cleanupErr.Error())
			}
			return stageSource, nil
		}
		return stageCapture, err
	}
	if picked == -1 {
		return stageCapture, nil
	}
	if picked == -2 {
		if err := a.closeCapture(); err != nil {
			a.carry("Browser cleanup failed", err.Error())
		}
		return stageSource, nil
	}
	var selected browser.Selection
	spinner := a.console.Spinner("Opening the stream")
	defer spinner.Stop()
	if interrupted(ctx, spinner, func(runCtx context.Context) {
		selected, err = a.capture.Prepare(runCtx, picked)
	}) {
		return stageCapture, nil
	}
	spinner.Stop()
	if err != nil {
		a.carry("Could not prepare this stream", err.Error())
		return stageCapture, nil
	}
	a.url, a.captureConfig = selected.URL, selected.ConfigFile
	a.captureID = picked
	if !a.sectionFixed {
		a.options.Section = nil
	}
	return a.fetchMetadata(ctx)
}

// capturedDuration is how long the browser said the selected resource is, or
// zero when it did not say.
func (a *App) capturedDuration() float64 {
	if a.capture == nil {
		return 0
	}
	for _, item := range a.capture.Candidates() {
		if item.ID == a.captureID {
			return item.Duration
		}
	}
	return 0
}

func (a *App) closeCapture() error {
	if a.capture == nil {
		return nil
	}
	err := a.capture.Close()
	a.capture = nil
	a.captureConfig = ""
	a.url = ""
	return err
}
