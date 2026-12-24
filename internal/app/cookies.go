package app

import (
	"errors"
	"slices"

	"github.com/ballisarium/caxxxd/internal/config"
	"github.com/ballisarium/caxxxd/internal/ytdlp"
)

// changeCookies opens the cookie settings from the opening menu. There, a
// setting that could not be saved is a note rather than the end of the session.
func (a *App) changeCookies() (stage, error) {
	err := a.configureCookies()
	if errors.Is(err, ErrInterrupted) {
		return stageCookies, err
	}
	if err != nil {
		a.carry("Browser cookies were not changed", err.Error())
	}
	return stageSource, nil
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

func (a *App) configureCookies() error {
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
	if errors.Is(err, ErrBack) {
		return nil
	}
	if err != nil {
		return err
	}
	if picked == len(choices)-1 {
		return nil
	}
	if picked < 0 || picked > len(browsers) {
		return errNoSuchChoice
	}
	chosen := ""
	if picked > 0 {
		chosen = browsers[picked-1].ID
	}
	if err := a.options.ConfigStore.Update(func(stored *config.Config) { stored.CookieBrowser = chosen }); err != nil {
		return err
	}
	a.preferences.CookieBrowser, a.options.Client.CookieBrowser = chosen, chosen
	return nil
}
