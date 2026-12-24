package app_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ballisarium/caxxxd/internal/app"
	"github.com/ballisarium/caxxxd/internal/ytdlp"
)

// linkRunner answers by the link that is asked about.
type linkRunner map[string]string

func (r linkRunner) Output(_ context.Context, _ string, args ...string) ([]byte, error) {
	link := args[len(args)-1]
	if payload, ok := r[link]; ok {
		return []byte(payload), nil
	}
	return nil, errors.New("ERROR: Private video. Sign in if you've been granted access")
}

func TestSeveralLinksAreChosenForOnce(t *testing.T) {
	const video = `{"id":"ID","title":"Clip ID","duration":42,"formats":[
		{"format_id":"1","height":720,"vcodec":"avc1","acodec":"none"},{"format_id":"2","vcodec":"none","acodec":"opus"}]}`
	const song = `{"id":"song","title":"A song","duration":42,"formats":[{"format_id":"1","vcodec":"none","acodec":"opus"}]}`
	root := t.TempDir()
	downloader := newFakeDownloader()
	downloader.setScripts(
		[]ytdlp.RunEvent{completedEvent(filepath.Join(root, "Clip 1.mkv")), doneEvent(nil)},
		[]ytdlp.RunEvent{completedEvent(filepath.Join(root, "Clip 2.mkv")), doneEvent(nil)},
	)
	session := newSession(t, script(
		text("https://a.test/1 https://a.test/song https://a.test/gone https://a.test/2 https://a.test/1"),
		pick("Video"), pick("Best available"), pick("MKV"), pick("Download"),
		pick("Quit"),
	), func(options *app.Options) {
		options.Client = ytdlp.Client{Binary: "yt-dlp", Runner: linkRunner{
			"https://a.test/1":    strings.ReplaceAll(video, "ID", "1"),
			"https://a.test/2":    strings.ReplaceAll(video, "ID", "2"),
			"https://a.test/song": song,
		}}
		options.Downloader = downloader
	}).run()

	session.requireScripted()
	session.requireDrawn("4 links. What you choose here goes for all of them.", "3 more with the same settings", "Queue finished")
	if downloader.runs != 2 {
		t.Fatalf("yt-dlp ran %d times, want once for each video", downloader.runs)
	}
	rows := strings.Join(session.prompter.menuFor("What now?"), "\n")
	details := strings.Join(session.prompter.detailsFor("What now?"), "\n")
	for _, want := range []string{"Clip 1.mkv", "A song", "a.test/gone", "Clip 2.mkv"} {
		if !strings.Contains(rows, want) {
			t.Fatalf("%q is missing from what became of the links:\n%s", want, rows)
		}
	}
	if !strings.Contains(details, "this item is private") {
		t.Fatalf("it is not said why a link was not saved:\n%s", details)
	}
}

func TestALinkThatDoesNotOpenIsNotTheEndOfTheOthers(t *testing.T) {
	session := newSession(t, script(
		text("https://a.test/gone https://a.test/1"), pick("Skip this link"), pick("Audio"), pick("Original audio"), pick("Download"), pick("Quit"),
	), func(options *app.Options) {
		options.Client = ytdlp.Client{Binary: "yt-dlp", Runner: linkRunner{
			"https://a.test/1": `{"id":"1","title":"One","duration":42,"formats":[{"format_id":"1","vcodec":"none","acodec":"opus"}]}`,
		}}
	}).run()

	session.requireScripted()
	session.requireDrawn("Download complete")
}

func TestALanguageALinkDoesNotHaveIsNamed(t *testing.T) {
	const item = `{"id":"%s","title":"%s","duration":42,"formats":[{"format_id":"1","vcodec":"none","acodec":"opus"}],
		"subtitles":{"en":[{"ext":"vtt","url":"https://a.test/en.vtt"}]%s}}`
	downloader := newFakeDownloader()
	s := newSession(t, script(
		text("https://a.test/1 https://a.test/2"), pick("Subtitles"), pick("English · uploaded"),
		pick("Several languages"), pick("  German"), pick("Done"), pick("Download"), pick("Quit"),
	), func(o *app.Options) {
		o.Client.Runner = linkRunner{
			"https://a.test/1": fmt.Sprintf(item, "1", "One", `,"de":[{"ext":"vtt","url":"https://a.test/de.vtt"}]`),
			"https://a.test/2": fmt.Sprintf(item, "2", "Two", ""),
		}
		o.Downloader = downloader
	})
	downloader.setScript(doneEvent(nil))
	downloader.onStart = func(args []string) {
		for _, language := range [][]string{{"en", "de"}, {"en"}}[downloader.runs-1] {
			path := filepath.Join(argumentAfter(args, "-P"), fmt.Sprintf("Talk [%d].%s.srt", downloader.runs, language))
			if err := os.WriteFile(path, []byte("1\n00:00:01,000 --> 00:00:02,000\nHello\n"), 0o600); err != nil {
				t.Error(err)
			}
		}
	}
	s.run()

	s.requireScripted()
	if details := strings.Join(s.prompter.detailsFor("What now"), "\n"); !strings.Contains(details, "no German") {
		t.Fatalf("the missing language is not named:\n%s", details)
	}
}

func TestADeadLinkDoesNotTakeTheOthersWithIt(t *testing.T) {
	const others = "https://a.test/1 https://a.test/2"
	esc := answer{kind: answerChoice, err: app.ErrBack}
	for name, ways := range map[string][]answer{
		"another link":      {pick("Try another link")},
		"a step back":       {esc},
		"no browser chosen": {pick("Browser cookies"), pick("Cancel"), esc},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSession(t, script(append([]answer{text("https://a.test/gone " + others)}, ways...)...), func(o *app.Options) {
				o.Client.Runner = linkRunner{}
			}).run()

			s.requireScripted()
			if got := s.prompter.prefills; len(got) != 2 || got[1] != others {
				t.Fatalf("the link field started with %q, want the links that were not looked at", got)
			}
		})
	}
}
