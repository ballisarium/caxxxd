package ytdlp

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestCookiesAreOptInAndRejectProfileArguments(t *testing.T) {
	args, err := CookieArgs("")
	if err != nil || len(args) != 1 || args[0] != "--ignore-config" {
		t.Fatal("anonymous mode must ignore external authentication settings")
	}
	if _, err := CookieArgs("chrome:/private/profile"); err == nil {
		t.Fatal("unsupported browser specifications must be rejected")
	}
}

func TestBrowsersAreFoundByTheirApplications(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	if slices.Contains(CookieBrowsers(), CookieBrowser{ID: "zen", Name: "Zen"}) {
		t.Skip("Zen is installed on this Mac")
	}
	if err := os.MkdirAll(filepath.Join(home, "Applications", "Zen.app"), 0o755); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(CookieBrowsers(), CookieBrowser{ID: "zen", Name: "Zen"}) {
		t.Fatalf("CookieBrowsers() = %v, want Zen among them", CookieBrowsers())
	}
}

func TestABrowserYtdlpDoesNotKnowKeepsItsFolderAndItsKey(t *testing.T) {
	folder := t.TempDir()
	write := func(name, script string) string {
		path := filepath.Join(folder, name)
		if err := os.WriteFile(path, []byte("#!/bin/sh\n"+script+"\n"), 0o700); err != nil {
			t.Fatal(err)
		}
		return path
	}
	// Nothing here may reach the real Keychain, so both tools are stand-ins.
	real := keychainTool
	t.Cleanup(func() { keychainTool = real })
	keychainTool = write("keychain", `echo "$@"`)
	write("security", `echo "Keychain entry of yt-dlp"`)
	// What yt-dlp leaves behind when it is stopped goes with the folder it was given.
	downloader := write("yt-dlp", `echo cookies > "$TMPDIR/temporary.sqlite"; security find-generic-password -w -a Chromium -s "Chromium Safe Storage"`)
	left := filepath.Join(folder, "tmp")
	if err := os.Mkdir(left, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", folder)
	t.Setenv("TMPDIR", left)
	t.Setenv("PATH", folder+":"+os.Getenv("PATH"))

	ask := func(browser string) string {
		args, err := CookieArgs(browser)
		if err != nil {
			t.Fatal(err)
		}
		output, err := ExecOutputRunner{}.Output(context.Background(), downloader, args...)
		if err != nil {
			t.Fatal(err)
		}
		events, err := Downloader{Binary: downloader}.Start(context.Background(), args)
		if err != nil {
			t.Fatal(err)
		}
		for event := range events {
			if event.Err != nil || (event.Log != "" && event.Log != strings.TrimSpace(string(output))) {
				t.Fatalf("the download asked for %q and the lookup for %q (%v)", event.Log, output, event.Err)
			}
		}
		return strings.TrimSpace(string(output))
	}
	args, _ := CookieArgs("helium")
	if want := "chromium:" + folder + "/Library/Application Support/net.imput.helium"; args[2] != want {
		t.Fatalf("--cookies-from-browser %q, want %q", args[2], want)
	}
	if got, want := ask("helium"), "find-generic-password -w -a Helium -s Helium Storage Key"; got != want {
		t.Fatalf("asked the Keychain with %q, want %q", got, want)
	}
	if got := ask("chrome"); got != "Keychain entry of yt-dlp" {
		t.Fatalf("a browser yt-dlp knows went through another tool: %q", got)
	}
	if entries, err := os.ReadDir(left); err != nil || len(entries) > 0 {
		t.Fatalf("left behind: %v, %v", entries, err)
	}
}
