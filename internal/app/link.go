package app

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/ballisarium/caxxxd/internal/domain"
	"github.com/ballisarium/caxxxd/internal/ui"
	"github.com/ballisarium/caxxxd/internal/ytdlp"
)

var (
	addresses = regexp.MustCompile(`(?i)https?://[^\s<>"]+`)
	// runTogether is where one address was pasted right behind another. An address can
	// also hold a second one, after a sign that belongs to it.
	runTogether = regexp.MustCompile(`(?i)([^\s/=?&:%#])(https?://)`)
)

// linksIn takes the addresses out of what was typed or pasted. Copied text brings
// quotes, brackets, and whole sentences along, and often leaves out the scheme.
func linksIn(text string) []string {
	text = strings.Map(func(char rune) rune {
		// Invisible marks, such as a zero-width space, come with copied text.
		switch {
		case unicode.Is(unicode.Cf, char):
			return -1
		case unicode.IsSpace(char):
			return ' '
		}
		return char
	}, text)
	text = runTogether.ReplaceAllString(text, "$1 $2")

	var links []string
	add := func(link string) {
		if parsed, err := url.Parse(link); err == nil && parsed.Hostname() != "" && !slices.Contains(links, link) {
			links = append(links, link)
		}
	}
	// Where there is nothing but addresses, some may lack the scheme.
	words := strings.Fields(text)
	if !slices.ContainsFunc(words, func(word string) bool { return !addresses.MatchString(word) && bareAddress(word) == "" }) {
		for _, word := range words {
			if link := bareAddress(word); link != "" {
				add(link)
			} else {
				add(trimmedAddress(addresses.FindString(word)))
			}
		}
		return links
	}
	for _, link := range addresses.FindAllString(text, -1) {
		// A sentence ends here, not the address.
		add(strings.TrimRight(trimmedAddress(link), ".!"))
	}
	return links
}

// HasLink reports whether caxxxd can take a link out of a text.
func HasLink(text string) bool { return len(linksIn(text)) > 0 }

// trimmedAddress leaves out what the sentence around an address has put behind it.
func trimmedAddress(link string) string {
	link = strings.TrimRight(link, ",;'")
	if !strings.Contains(link, "(") {
		link = strings.TrimRight(link, ")")
	}
	return link
}

// bareAddress completes an address without a scheme, or returns nothing for a word
// that is none.
func bareAddress(word string) string {
	bare := strings.TrimPrefix(strings.Trim(word, " \"'<>,;"), "//")
	host, _, _ := strings.Cut(bare, "/")
	name, _, _ := strings.Cut(host, ":")
	if strings.Contains(bare, "://") || strings.ContainsAny(host, "@~") || !strings.Contains(strings.Trim(name, "."), ".") {
		return ""
	}
	return "https://" + bare
}

// openLinks takes several links at once. The first is looked at now, and what is
// chosen for it goes for the others, which are looked at when their turn comes.
func (a *App) openLinks(ctx context.Context, links []string) (stage, error) {
	a.batch = links[1:]
	a.screen(stageLink)
	return a.openLink(ctx, links[0])
}

// typedLinks is what the link field starts with: what was given last time.
func (a *App) typedLinks() string {
	if a.url == "" {
		return ""
	}
	return strings.Join(append([]string{a.url}, a.batch...), " ")
}

// startDownload begins with what has been reviewed. Several links are a queue.
func (a *App) startDownload() (stage, error) {
	if len(a.batch) == 0 {
		return stageDownload, nil
	}
	if err := a.enqueue(); err != nil {
		return stageReview, err
	}
	a.clearResults()
	return a.startNextQueued()
}

// readQueued looks at a link of a batch now that its turn has come. Without ready the
// item is done with, and next is where to go.
func (a *App) readQueued(ctx context.Context) (next stage, ready bool, err error) {
	chosen := a.subtitles
	a.console.Heading(linkLabel(a.url), "")
	result, err := a.resolve(ctx)
	var known *explained
	switch {
	case ctx.Err() != nil:
		return stageReview, false, ctx.Err()
	case result == outcomeCancelled:
		next, err = a.requeue()
		return next, false, err
	case errors.Is(err, errQuit), errors.Is(err, ErrDependenciesMissing):
		return stageReview, false, err
	case err != nil && !errors.As(err, &known):
		err = explain(Failure{Category: FailureChoice, NextStep: upperFirst(err.Error()) + "."})
	}
	if err == nil {
		if reason := a.misfit(chosen); reason != "" {
			err = explain(Failure{Category: FailureChoice, NextStep: reason})
			// Asked again, the answer has to be the same.
			a.subtitles = chosen
			// By itself it can be given other choices. In a queue there is no one to ask.
			a.unread = a.inBatch()
		} else {
			a.unread = false
		}
	}
	if err != nil {
		next, err = a.endFailed(ctx, err)
		return next, false, err
	}
	a.screen(stageDownload)
	return stageDownload, true, nil
}

// misfit says why an item cannot be saved the way that was chosen for another one, or
// nothing when it can.
func (a *App) misfit(subtitles []ytdlp.SubtitleTrack) string {
	if a.info.Live {
		return "It is live right now. Open it by itself to record it."
	}
	if a.info.Playlist && a.mode != domain.MediaModeSubtitles {
		// Every item in it has its own, and yt-dlp finds that out.
		return ""
	}
	switch a.mode {
	case domain.MediaModeVideo:
		switch {
		case a.info.SoundOnly:
			return "There is no picture here. Save it as audio."
		case len(a.info.Formats) > 0 && len(a.request().Streams) == 0:
			return "Nothing here fits " + qualityLabel(a.maxHeight) + " · " + containerLabel(a.container) + ". Choose something else for it."
		}
	case domain.MediaModeSubtitles:
		a.subtitles = nil
		var gone []ytdlp.SubtitleTrack
		for _, wanted := range subtitles {
			found := len(a.subtitles)
			for _, automatic := range []bool{wanted.Automatic, !wanted.Automatic} {
				index := slices.IndexFunc(a.info.Subtitles, func(track ytdlp.SubtitleTrack) bool {
					return track.Language == wanted.Language && track.Automatic == automatic
				})
				if index >= 0 {
					a.subtitles = append(a.subtitles, a.info.Subtitles[index])
					break
				}
			}
			if len(a.subtitles) == found {
				gone = append(gone, wanted)
			}
		}
		if len(a.subtitles) == 0 {
			return "It has no subtitles in " + subtitleLabel(subtitles) + "."
		}
		for _, track := range gone {
			a.noteOnce("no " + subtitleLabel([]ytdlp.SubtitleTrack{track}))
		}
	case domain.MediaModeCover:
		if !a.info.Cover.Found {
			return "The site gives no cover for it."
		}
	}
	return ""
}

// linkLabel names a link nobody has opened yet. A long query is left out: it can be a
// key that opens the item for anyone who reads it.
func linkLabel(link string) string {
	parsed, err := url.Parse(link)
	if err != nil {
		return "A link"
	}
	label := strings.TrimPrefix(parsed.Hostname(), "www.") + strings.TrimSuffix(parsed.Path, "/")
	if query := parsed.RawQuery; query != "" && len(query) <= 24 {
		label += "?" + query
	} else if query != "" {
		label += "?…"
	}
	return ui.Truncate(shown(label), 60)
}

// otherLinks is how many links come after this one, in words.
func (a *App) otherLinks() string { return fmt.Sprintf("%d more", len(a.batch)) }

func upperFirst(text string) string {
	if text == "" {
		return ""
	}
	return strings.ToUpper(text[:1]) + text[1:]
}
