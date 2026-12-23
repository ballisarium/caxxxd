package app_test

import (
	"context"
	"testing"

	"github.com/ballisarium/caxxxd/internal/app"
)

type cookieRunner struct {
	stubRunner
	args []string
}

func (r *cookieRunner) Output(ctx context.Context, binary string, args ...string) ([]byte, error) {
	r.args = args
	return r.stubRunner.Output(ctx, binary, args...)
}

func TestRememberedCookiesReachTheWholeWorkflow(t *testing.T) {
	configured := newSession(t, script(pick("firefox")), func(o *app.Options) {
		o.ConfigureCookies = true
	}).run()
	runner := &cookieRunner{stubRunner: stubRunner{payload: fixture(t, "video.json")}}
	session := newSession(t, script(videoPath(pick("Quit"))...), func(o *app.Options) {
		o.ConfigStore = configured.store
		o.Client.Runner = runner
	}).run()
	session.requireScripted()
	if session.err != nil || argumentAfter(runner.args, "--cookies-from-browser") != "firefox" {
		t.Fatal("saved browser did not reach metadata lookup")
	}
	session.requireArgs("--cookies-from-browser", "firefox")
}

func TestCookiePreferenceCanBeEnabledAndDisabled(t *testing.T) {
	first := newSession(t, script(pick("firefox")), func(o *app.Options) {
		o.ConfigureCookies = true
	}).run()
	if first.err != nil {
		t.Fatal(first.err)
	}
	stored, err := first.store.Load()
	if err != nil || stored.CookieBrowser != "firefox" {
		t.Fatal("browser choice was not saved")
	}
	second := newSession(t, script(pick("Off")), func(o *app.Options) {
		o.ConfigureCookies = true
		o.ConfigStore = first.store
	}).run()
	if second.err != nil {
		t.Fatal(second.err)
	}
	stored, err = first.store.Load()
	if err != nil || stored.CookieBrowser != "" {
		t.Fatal("browser cookies were not disabled")
	}
}

func TestCancelingCookieConfigurationPreservesTheCurrentBrowser(t *testing.T) {
	first := newSession(t, script(pick("firefox")), func(o *app.Options) {
		o.ConfigureCookies = true
	}).run()
	second := newSession(t, script(answer{kind: answerChoice, err: app.ErrBack}), func(o *app.Options) {
		o.ConfigureCookies = true
		o.ConfigStore = first.store
	}).run()
	second.requireScripted()
	stored, err := first.store.Load()
	if second.err != nil || err != nil || stored.CookieBrowser != "firefox" {
		t.Fatal("canceling cookie configuration changed the remembered browser")
	}
}

func TestTheOpeningMenuRemembersItsSettings(t *testing.T) {
	folder := t.TempDir()
	prompter := script(pick("Browser cookies"), pick("firefox"), pick("Download folder"), text(folder), pick("Quit"))
	prompter.autoSource = false
	session := newSession(t, prompter).run()

	session.requireScripted()
	stored, err := session.store.Load()
	if session.err != nil || err != nil {
		t.Fatalf("Run() = %v, Load() = %v", session.err, err)
	}
	if stored.CookieBrowser != "firefox" || stored.OutputDir != folder {
		t.Fatalf("stored browser %q and folder %q", stored.CookieBrowser, stored.OutputDir)
	}
}
