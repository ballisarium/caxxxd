package browser

import (
	"context"
	"regexp"
	"slices"
	"strings"
	"unicode"
)

const (
	fallbackTitle = "Browser media"
	maxTitle      = 200
)

// addressLike finds an address, or a part of one that may carry a token.
var addressLike = regexp.MustCompile(`(?i)://|\bwww\.|[?&][^\s=&]+=|^[\w-]+(\.[\w-]+)+(:\d+)?/\S*$|^[\w.-]+:\d+(/\S*)?$`)

// name asks the tab what it is showing. That is done when a resource is first
// seen, because the tab may move on to an advertisement. For an embedded player
// it is the outer page that has the name. Caller holds s.mu.
func (s *Session) name(item *resource) {
	if s.conn == nil || item.title != "" || item.naming || item.page == "" {
		return
	}
	item.naming = true
	go s.readTitle(s.conn, item.page, item.ID)
}

func (s *Session) readTitle(conn *connection, page string, id int) {
	var result struct {
		Result struct {
			Value string `json:"value"`
		} `json:"result"`
	}
	// The address of the tab, which Chrome gives for a page without a title, is
	// not in document.title.
	err := conn.call(context.Background(), page, "Runtime.evaluate", map[string]any{"returnByValue": true, "expression": `(()=>{const m=document.querySelector('meta[property="og:title"],meta[name="og:title"]');return String(m&&m.content.trim()||document.title).slice(0,1000)})()`}, &result)
	title := ""
	if err == nil {
		title = cleanTitle(result.Result.Value)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if at := slices.IndexFunc(s.items, func(item resource) bool { return item.ID == id }); at >= 0 {
		s.items[at].title, s.items[at].naming = title, false
	}
}

// cleanTitle makes one plain line of what a page calls itself, or nothing when
// that is an address.
func cleanTitle(title string) string {
	title = strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return ' '
		}
		if !unicode.IsPrint(r) {
			return -1
		}
		return r
	}, strings.ToValidUTF8(title, ""))
	title = strings.Join(strings.Fields(title), " ")
	if addressLike.MatchString(title) {
		return ""
	}
	if runes := []rune(title); len(runes) > maxTitle {
		title = strings.TrimSpace(string(runes[:maxTitle]))
	}
	return title
}

// titleRule is the --parse-metadata value that sets a title word for word. A
// colon would end the first part and a percent sign begin a field. A single word
// would be taken for the name of a field, which the space after it prevents.
func titleRule(title string) string {
	if title == "" {
		title = fallbackTitle
	}
	return strings.NewReplacer("%", "%%", ":", `\:`).Replace(title) + ` :(?P<title>.+?)\s*$`
}
