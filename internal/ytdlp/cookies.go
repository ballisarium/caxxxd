package ytdlp

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
)

// CookieBrowser is a browser whose signed-in session yt-dlp can use.
type CookieBrowser struct {
	// ID is what the settings remember.
	ID string
	// Name is what the application is called on the Mac.
	Name string
}

const (
	chromium = "chromium"
	firefox  = "firefox"
)

type cookieSource struct {
	id string
	// apps are the names the application goes by.
	apps []string
	// engine and folder tell yt-dlp where to look when it has no name for the browser:
	// the browser it is built on, and its folder in Application Support.
	engine, folder string
	// account and service name the Keychain entry with the key of its cookies. yt-dlp
	// would ask for the entry of Chromium.
	account, service string
}

// cookieSources is every browser on offer. Those with an engine are unknown to yt-dlp,
// but keep their cookies the way the browser they are built on does.
var cookieSources = []cookieSource{
	{id: "safari", apps: []string{"Safari"}},
	{id: "chrome", apps: []string{"Google Chrome"}},
	{id: "firefox", apps: []string{"Firefox", "Firefox Developer Edition", "Firefox Nightly"}},
	{id: "brave", apps: []string{"Brave Browser"}},
	{id: "edge", apps: []string{"Microsoft Edge"}},
	{id: "chromium", apps: []string{"Chromium"}},
	{id: "opera", apps: []string{"Opera"}},
	{id: "vivaldi", apps: []string{"Vivaldi"}},
	{"helium", []string{"Helium"}, chromium, "net.imput.helium", "Helium", "Helium Storage Key"},
	{"arc", []string{"Arc"}, chromium, "Arc/User Data", "Arc", "Arc Safe Storage"},
	{"dia", []string{"Dia"}, chromium, "Dia/User Data", "Dia", "Dia Safe Storage"},
	{"comet", []string{"Comet"}, chromium, "Comet", "Comet", "Comet Safe Storage"},
	{id: "zen", apps: []string{"Zen", "Zen Browser"}, engine: firefox, folder: "zen"},
	{id: "librewolf", apps: []string{"LibreWolf"}, engine: firefox, folder: "librewolf"},
	{id: "waterfox", apps: []string{"Waterfox"}, engine: firefox, folder: "Waterfox"},
	{id: "floorp", apps: []string{"Floorp"}, engine: firefox, folder: "Floorp"},
}

// installed is the name the browser has in one of folders, or nothing.
func (s cookieSource) installed(folders []string) string {
	for _, folder := range folders {
		for _, app := range s.apps {
			if info, err := os.Stat(filepath.Join(folder, app+".app")); err == nil && info.IsDir() {
				return app
			}
		}
	}
	return ""
}

// argument is what --cookies-from-browser is given.
func (s cookieSource) argument() (string, error) {
	if s.engine == "" {
		return s.id, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return s.engine + ":" + filepath.Join(home, "Library", "Application Support", s.folder), nil
}

func cookieSourceOf(id string) (cookieSource, bool) {
	at := slices.IndexFunc(cookieSources, func(s cookieSource) bool { return s.id == id })
	if at < 0 {
		return cookieSource{}, false
	}
	return cookieSources[at], true
}

// CookieBrowsers lists the browsers whose applications are on this Mac.
func CookieBrowsers() []CookieBrowser {
	folders := []string{"/Applications", "/Applications/Setapp"}
	if home, err := os.UserHomeDir(); err == nil {
		folders = append(folders, filepath.Join(home, "Applications"))
	}
	var found []CookieBrowser
	for _, source := range cookieSources {
		if name := source.installed(folders); name != "" {
			found = append(found, CookieBrowser{ID: source.id, Name: name})
		}
	}
	return found
}

// CookieBrowserName is what the browser with this ID is called, installed or not.
func CookieBrowserName(id string) string {
	if source, ok := cookieSourceOf(id); ok {
		return source.apps[0]
	}
	return ""
}

// CookieArgs keeps authentication explicit and independent of global yt-dlp
// configuration. Never export a cookie jar or accept arbitrary profile paths.
func CookieArgs(browser string) ([]string, error) {
	args := []string{"--ignore-config"}
	if browser == "" {
		return args, nil
	}
	source, ok := cookieSourceOf(browser)
	if !ok {
		return nil, errors.New("unsupported cookie browser; run caxxxd --cookies to choose a browser")
	}
	argument, err := source.argument()
	if err != nil {
		return nil, err
	}
	return append(args, "--cookies-from-browser", argument), nil
}

// keychainTool is the program yt-dlp reads the key of a browser with.
var keychainTool = "/usr/bin/security"

// lendKey prepares a run that reads the cookies of a browser. yt-dlp copies all of them
// to a temporary file first, and leaves it there when it is stopped while macOS asks for
// the key, so the run gets a temporary folder of its own. The returned function removes it.
//
// yt-dlp knows the Keychain entries of a few browsers only, and asks for the one of
// Chromium otherwise. It finds the tool for that through PATH, so this one process gets a
// tool that asks for the right entry. The key itself never passes through caxxxd.
func lendKey(cmd *exec.Cmd) (func(), error) {
	none := func() {}
	at := slices.Index(cmd.Args, "--cookies-from-browser")
	if at < 0 || at+1 >= len(cmd.Args) {
		return none, nil
	}
	folder, err := os.MkdirTemp("", "caxxxd-key-")
	if err != nil {
		return none, fmt.Errorf("prepare the cookies: %w", err)
	}
	remove := func() { _ = os.RemoveAll(folder) }
	cmd.Env = append(cmd.Environ(), "TMPDIR="+folder)
	for _, source := range cookieSources {
		argument, err := source.argument()
		if source.service == "" || err != nil || argument != cmd.Args[at+1] {
			continue
		}
		script := fmt.Sprintf("#!/bin/sh\nexec '%s' find-generic-password -w -a '%s' -s '%s'\n", keychainTool, source.account, source.service)
		if err := os.WriteFile(filepath.Join(folder, "security"), []byte(script), 0o700); err != nil {
			remove()
			return none, fmt.Errorf("prepare the key of %s: %w", source.apps[0], err)
		}
		cmd.Env = append(cmd.Env, "PATH="+folder+string(os.PathListSeparator)+os.Getenv("PATH"))
		break
	}
	return remove, nil
}
