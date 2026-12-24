package app_test

import (
	"errors"
	"testing"

	"github.com/ballisarium/caxxxd/internal/app"
)

func TestCanceledPromptsReturnToTheirOwningScreen(t *testing.T) {
	backText := answer{kind: answerText, err: app.ErrBack}
	backMenu := answer{kind: answerChoice, err: app.ErrBack}
	for _, tc := range []struct {
		name    string
		replies []answer
	}{
		{"URL", []answer{pick("Media URL"), backText, pick("Quit")}},
		{"web page", []answer{pick("Web page"), backText, pick("Quit")}},
		{"browser port", []answer{pick("Web page"), text("https://example.test/player"), pick("Chrome debugging port"), backText, pick("‹ Back"), backText, pick("Quit")}},
		{"clip start", []answer{pick("Media URL"), text("https://example.test/video"), pick("Audio"), pick("Opus"), pick("Save only a part"), backText, pick("Quit")}},
		{"clip end", []answer{pick("Media URL"), text("https://example.test/video"), pick("Audio"), pick("Opus"), pick("Save only a part"), text("5"), backText, backText, pick("Quit")}},
		{"cover", []answer{pick("Media URL"), text("https://example.test/video"), pick("Audio"), pick("Opus"), pick("Cover"), pick("‹ Back"), pick("Quit")}},
		{"folder", []answer{pick("Media URL"), text("https://example.test/video"), pick("Video"), pick("Best available"), pick("MKV"), pick("Change download folder"), backText, pick("Quit")}},
		{"lossy confirmation", []answer{pick("Media URL"), text("https://example.test/video"), pick("Audio"), pick("WAV"), backMenu, pick("MP3"), pick("Quit")}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			prompter := script(tc.replies...)
			prompter.autoSource = false
			session := newSession(t, prompter).run()
			session.requireScripted()
			if session.downloader.runs != 0 {
				t.Fatal("canceling navigation started a download")
			}
			if session.err != nil {
				t.Fatalf("canceling navigation failed: %v", session.err)
			}
		})
	}
}

func TestEscapeFromDownloadFailureDoesNotRetryTheOperation(t *testing.T) {
	replies := append([]answer{pick("Media URL")}, videoPath(answer{kind: answerChoice, err: app.ErrBack}, pick("Quit"))...)
	prompter := script(replies...)
	prompter.autoSource = false
	downloader := newFakeDownloader(doneEvent(errors.New("fixture download failure")))
	session := newSession(t, prompter, func(o *app.Options) { o.Downloader = downloader }).run()
	session.requireScripted()
	if session.err != nil || downloader.runs != 1 {
		t.Fatalf("canceling the failure ran %d downloads and returned %v", downloader.runs, session.err)
	}
}
