package app

import (
	"errors"
	"slices"

	"github.com/ballisarium/caxxxd/internal/config"
	"github.com/ballisarium/caxxxd/internal/ytdlp"
)

// changeCookies opens the cookie settings in the middle of a session. There, a
// setting that could not be saved is a note rather than the end of it.
func (a *App) changeCookies() (chosen bool, err error) {
	chosen, err = a.configureCookies()
	if err != nil && !errors.Is(err, ErrInterrupted) {
		a.carry("Browser cookies were not changed", err.Error())
		return false, nil
	}
	return chosen, err
}

// cookieBrowser is what the chosen browser is called, as the menus show it.
func (a *App) cookieBrowser() string {
	for _, browser := range a.options.CookieBrowsers() {
		if browser.ID == a.preferences.CookieBrowser {
			return browser.Name
		}
	}
	if name := ytdlp.CookieBrowserName(a.preferences.CookieBrowser); name != "" {
		return name
	}
	return "off"
}

// configureCookies asks for the browser. It reports whether there was an answer, which
// can be the one that was in force already.
func (a *App) configureCookies() (chosen bool, err error) {
	a.console.Panel("Browser cookies",
		"Use the account already signed in to your local browser.",
		"yt-dlp reads cookies for each lookup and download; caxxxd stores only the browser name.",
		"macOS may ask for Keychain or browser-data access. Cookies are off by default.")
	browsers, current := a.options.CookieBrowsers(), a.preferences.CookieBrowser
	saved := func(browser ytdlp.CookieBrowser) bool { return browser.ID == current }
	if current != "" && !slices.ContainsFunc(browsers, saved) {
		browsers = append(browsers, ytdlp.CookieBrowser{ID: current, Name: ytdlp.CookieBrowserName(current)})
	}
	choices := []Choice{{Label: "Off", Detail: "download without browser cookies"}}
	for _, browser := range browsers {
		choices = append(choices, Choice{Label: browser.Name, Detail: "use its local signed-in session"})
	}
	// Nothing saved is -1, which makes it the row before the first browser.
	initial := slices.IndexFunc(browsers, saved) + 1
	choices = append(choices, Choice{Label: "Cancel", Detail: "keep the current setting", Apart: true, Quiet: true})
	picked, err := a.prompt.Choose("Use cookies from", choices, initial)
	if errors.Is(err, ErrBack) || err == nil && picked == len(choices)-1 {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if picked < 0 || picked > len(browsers) {
		return false, errNoSuchChoice
	}
	browser := ""
	if picked > 0 {
		browser = browsers[picked-1].ID
	}
	if err := a.options.ConfigStore.Update(func(stored *config.Config) { stored.CookieBrowser = browser }); err != nil {
		return false, err
	}
	a.preferences.CookieBrowser, a.options.Client.CookieBrowser = browser, browser
	return true, nil
}
