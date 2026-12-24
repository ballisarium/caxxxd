package ui

import (
	"regexp"
	"strings"

	"github.com/clipperhouse/uax29/v2/graphemes"
	"github.com/mattn/go-runewidth"
)

// measure counts terminal columns. The characters boxes and rules are made of
// are one column wide in every terminal, but a Chinese, Japanese or Korean locale
// makes runewidth count two for them.
var measure = func() *runewidth.Condition {
	condition := runewidth.NewCondition()
	condition.EastAsianWidth = false
	return condition
}()

// styleCode is what Style wraps text in.
var styleCode = regexp.MustCompile(`\x1b\[[0-9;]*m`)

// styleReset ends whatever a style code began.
const styleReset = "\x1b[0m"

// directionMarks turn the reading direction of everything after them, up to a
// closing mark that a shortened title has lost. None of them is ever drawn, so
// none can reach the rest of a row.
const directionMarks = "\u202a\u202b\u202c\u202d\u202e\u2066\u2067\u2068\u2069"

var withoutDirectionMarks = func() *strings.Replacer {
	var pairs []string
	for _, mark := range directionMarks {
		pairs = append(pairs, string(mark), "")
	}
	return strings.NewReplacer(pairs...)
}()

// characterWidth is how many columns one character takes, which can be several
// code points: a letter and its marks, a flag, an emoji made of others.
//
// Terminals do not agree on all of them. This errs on the wide side, so that text
// cut to a width does not turn out wider than it.
func characterWidth(character string) int {
	width := 0
	for _, r := range character {
		switch {
		case r == '\ufe0f', r >= 0x1f3fb && r <= 0x1f3ff:
			// Drawn as a picture, or with a skin tone.
			return 2
		case strings.ContainsRune(directionMarks, r):
		default:
			width += measure.RuneWidth(r)
			if width == 2 && measure.RuneWidth(r) == 2 {
				// What is joined to a wide character is drawn inside it.
				return 2
			}
		}
	}
	return width
}

// textWidth is the number of terminal columns plain text occupies.
func textWidth(text string) int {
	if isASCII(text) {
		return measure.StringWidth(text)
	}
	width := 0
	for characters := graphemes.FromString(text); characters.Next(); {
		width += characterWidth(characters.Value())
	}
	return width
}

func isASCII(text string) bool {
	for index := range len(text) {
		if text[index] >= 0x80 {
			return false
		}
	}
	return true
}

// visibleWidth is the number of terminal columns a styled string occupies.
func visibleWidth(text string) int {
	return textWidth(styleCode.ReplaceAllString(text, ""))
}

// cutVisible parts styled text after as many characters as fit in width columns.
// A style code belongs to the text before it.
func cutVisible(text string, width int) (fits, rest string) {
	at := 0
	for at < len(text) {
		if text[at] == '\x1b' {
			if code := styleCode.FindStringIndex(text[at:]); code != nil && code[0] == 0 {
				at += code[1]
				continue
			}
		}
		characters := graphemes.FromString(text[at:])
		characters.Next()
		width -= characterWidth(characters.Value())
		if width < 0 {
			break
		}
		at += len(characters.Value())
	}
	return text[:at], text[at:]
}

// truncateVisible shortens styled text to width columns. Colour sequences are
// kept, so a truncated string still ends in the reset its style opened with.
func truncateVisible(text string, width int) string {
	if width <= 0 {
		return ""
	}
	if visibleWidth(text) <= width {
		return text
	}
	shown, _ := cutVisible(text, width-1)
	if styleCode.MatchString(shown) {
		return shown + "…" + styleReset
	}
	return shown + "…"
}

// truncatePath shortens a path to width columns by dropping its front.
func truncatePath(path string, width int) string {
	if width <= 0 {
		return ""
	}
	if textWidth(path) <= width {
		return path
	}
	return "…" + lastColumns(path, width-1)
}

// lastColumns is the end of text, as much of it as fits in width columns.
func lastColumns(text string, width int) string {
	characters := graphemes.FromString(text)
	for over := textWidth(text) - width; over > 0 && characters.Next(); {
		over -= characterWidth(characters.Value())
	}
	return text[characters.End():]
}

// wrap breaks text into rows of at most width columns, at spaces and where it
// is broken already. A single word longer than the row, which is a path more
// often than not, goes on in the next one: whatever is wrapped is there to be
// read in full. A colour that spans several rows ends and begins again on each,
// so that it never reaches what is drawn next to them.
func wrap(text string, width int) []string {
	var rows []string
	for _, paragraph := range strings.Split(text, "\n") {
		rows = append(rows, wrapParagraph(paragraph, width)...)
	}

	open := ""
	for index, row := range rows {
		rows[index] = open + row
		for _, code := range styleCode.FindAllString(row, -1) {
			if open += code; code == styleReset {
				open = ""
			}
		}
		if open != "" {
			rows[index] += styleReset
		}
	}
	return rows
}

func wrapParagraph(text string, width int) []string {
	if width <= 0 || visibleWidth(text) <= width {
		return []string{text}
	}

	lines := make([]string, 0, 2)
	current := ""
	for _, word := range strings.Split(text, " ") {
		candidate := word
		if current != "" {
			candidate = current + " " + word
		}
		if visibleWidth(candidate) <= width {
			current = candidate
			continue
		}
		if current != "" {
			lines = append(lines, current)
		}
		for visibleWidth(word) > width {
			var row string
			row, word = breakWord(word, width)
			lines = append(lines, row)
		}
		current = word
	}
	if current != "" {
		lines = append(lines, current)
	}
	return lines
}

// breakWord cuts a word after width columns and returns both parts. The first
// one holds a character at least, however narrow the line.
func breakWord(word string, width int) (string, string) {
	for {
		if row, rest := cutVisible(word, width); visibleWidth(row) > 0 || rest == "" {
			return row, rest
		}
		width++
	}
}
