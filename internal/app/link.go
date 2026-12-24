package app

import (
	"context"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode"
)

var addresses = regexp.MustCompile(`(?i)https?://[^\s<>"']+`)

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

	var links []string
	add := func(link string) {
		if parsed, err := url.Parse(link); err == nil && parsed.Hostname() != "" && !slices.Contains(links, link) {
			links = append(links, link)
		}
	}
	for _, link := range addresses.FindAllString(text, -1) {
		link = strings.TrimRight(link, ",;")
		if !strings.Contains(link, "(") {
			link = strings.TrimRight(link, ")")
		}
		add(link)
	}
	if len(links) > 0 {
		return links
	}

	bare := strings.TrimPrefix(strings.Trim(text, " \"'<>"), "//")
	host, _, _ := strings.Cut(bare, "/")
	name, _, _ := strings.Cut(host, ":")
	if strings.ContainsFunc(bare, unicode.IsSpace) || strings.ContainsAny(host, "@~") ||
		!strings.Contains(strings.Trim(name, "."), ".") {
		return nil
	}
	add("https://" + bare)
	return links
}

// openLinks takes several links at once.
func (a *App) openLinks(ctx context.Context, links []string) (stage, error) {
	a.carry("One link at a time", "Paste them one by one, and add each to the queue from the review.")
	return stageSource, nil
}
