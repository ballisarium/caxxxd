package ui

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/lithammer/fuzzysearch/fuzzy"
	"golang.org/x/term"
)

// MenuItem is one selectable entry in a menu that may update while open.
type MenuItem struct {
	ID     string
	Label  string
	Detail string
	// Search is what typing looks through when the row shows only a part of it.
	// Without one, it is the label and the detail.
	Search string
	// Apart sets the item off from the ones above it with an empty row.
	Apart bool
	// Quiet is for ways out: present, but not competing with the choices.
	Quiet bool
}

// menuOptions is how one menu behaves beyond the rows it offers.
type menuOptions struct {
	height int
	filter bool
	live   bool
	// paste makes pasted text an answer of its own instead of a filter. It is
	// the opening menu's, which also has nothing for Esc to go back to.
	paste bool
	// layout makes the prompt and the items again for another width.
	layout func(width int) (string, []MenuItem)
}

// ErrPasted carries text pasted into a menu that takes it as an answer.
type ErrPasted struct{ Text string }

func (e *ErrPasted) Error() string { return "text was pasted into the menu" }

// SelectItems keeps complete descriptions separate from the compact list rows.
func (c *Console) SelectItems(in *os.File, prompt string, items []MenuItem, initialID string, height int, filter bool) (string, error) {
	return c.selectStatic(in, prompt, items, initialID, menuOptions{height: height, filter: filter})
}

// SelectOrPaste is SelectItems for a menu that can also be answered by pasting:
// the text comes back as an *ErrPasted.
func (c *Console) SelectOrPaste(in *os.File, prompt string, items []MenuItem, initialID string, height int) (string, error) {
	return c.selectStatic(in, prompt, items, initialID, menuOptions{height: height, paste: true})
}

// SelectTable is SelectItems for rows that are columns of their own, which take
// a different shape in a window of a different width.
func (c *Console) SelectTable(in *os.File, layout func(width int) (string, []MenuItem), initialID string, height int, filter bool) (string, error) {
	prompt, items := layout(c.width)
	return c.selectStatic(in, prompt, items, initialID, menuOptions{height: height, filter: filter, layout: layout})
}

func (c *Console) selectStatic(in *os.File, prompt string, items []MenuItem, initialID string, options menuOptions) (string, error) {
	if in == nil || len(items) == 0 {
		return "", io.EOF
	}
	return c.selectMenu(in, prompt, func() ([]MenuItem, error) { return items, nil }, initialID, options)
}

// Select reads keys as a stream, independently of terminal read boundaries.
// Ctrl+C shares the line editor's interruption boundary, so neither a partial
// escape sequence nor several keys arriving together can swallow it.
func (c *Console) Select(in *os.File, prompt string, options []string, initial, height int, filter bool) (int, error) {
	if in == nil || len(options) == 0 {
		return 0, io.EOF
	}
	items := make([]MenuItem, len(options))
	for index, option := range options {
		items[index] = MenuItem{ID: strconv.Itoa(index), Label: option}
	}
	initial = clamp(initial, 0, len(options)-1)
	selected, err := c.SelectItems(in, prompt, items, strconv.Itoa(initial), height, filter)
	if err != nil {
		return 0, err
	}
	index, err := strconv.Atoi(selected)
	if err != nil {
		return 0, err
	}
	return index, nil
}

// SelectLive redraws a menu as items change, retaining the selected item by
// ID when the provider reorders or replaces entries. The provider is checked
// while waiting for input, so returning from this method leaves no input
// reader running in the background.
func (c *Console) SelectLive(in *os.File, prompt string, items func() ([]MenuItem, error), initialID string, height int, filter bool) (string, error) {
	if in == nil || items == nil {
		return "", io.EOF
	}
	return c.selectMenu(in, prompt, items, initialID, menuOptions{height: height, filter: filter, live: true})
}

func (c *Console) selectMenu(in *os.File, prompt string, provideItems func() ([]MenuItem, error), initialID string, options menuOptions) (string, error) {
	items, err := provideItems()
	if err != nil {
		return "", err
	}
	if len(items) == 0 {
		return "", io.EOF
	}
	items = append([]MenuItem(nil), items...)
	if term.IsTerminal(int(in.Fd())) {
		state, err := term.MakeRaw(int(in.Fd()))
		if err != nil {
			return "", err
		}
		c.setRaw(true)
		defer func() {
			_ = term.Restore(int(in.Fd()), state)
			c.setRaw(false)
		}()
	}
	c.hideCursor()
	defer c.showCursor()
	if c.clears {
		_, _ = io.WriteString(c.out, "\x1b[?2004h")
		defer io.WriteString(c.out, "\x1b[?2004l")
	}

	matches := rankMenuItems("", items)
	selected, first, lines := menuIndexForID(matches, items, initialID, 0), 0, 0
	// Nobody has chosen the first row of a list that is still filling up. The
	// cursor stays at the top, where the best match is, until a key is pressed.
	atTop := options.live && !slices.ContainsFunc(items, func(item MenuItem) bool { return item.ID == initialID })
	query := ""
	pasting := false
	var pasted strings.Builder
	early := len(c.typed) > 0
	reader := bufio.NewReader(c.promptReader(in))
	needsDraw := true
	// replace puts other items in place, staying on the selected one.
	replace := func(updated []MenuItem) {
		selectedID := ""
		if len(matches) > 0 && !atTop {
			selectedID = items[matches[selected].OriginalIndex].ID
		}
		items = updated
		matches = rankMenuItems(query, items)
		selected = menuIndexForID(matches, items, selectedID, selected)
		needsDraw = true
	}

	opened, touched, refreshed := time.Now(), time.Now(), time.Now()
	for {
		if c.resized() {
			c.relayout()
			lines, needsDraw = 0, true
			if options.layout != nil {
				var updated []MenuItem
				prompt, updated = options.layout(c.width)
				replace(updated)
			}
		}
		if needsDraw {
			var view []string
			view, first = c.menuView(in, prompt, items, matches, selected, first, lines, query, options)
			lines = c.drawMenu(in, lines, view)
			needsDraw = false
		}

		// Waiting is where the menu has time for anything else: a window that
		// changed size, new items from a live provider, and the next frame of
		// the wave above it.
		moving := c.hero != nil && time.Since(touched) < waveRest
		if options.live || c.clears {
			wait := menuRefresh
			if moving {
				wait = waveDelay
			}
			ready, err := waitPromptInput(in, reader, int(wait/time.Millisecond))
			if err != nil {
				return "", err
			}
			if !ready && !early {
				if moving {
					c.drawWave(c.hero, time.Since(opened).Seconds(), 1)
				}
				if !options.live || time.Since(refreshed) < menuRefresh {
					continue
				}
				refreshed = time.Now()
				updated, err := provideItems()
				if err != nil {
					return "", err
				}
				updated = append([]MenuItem(nil), updated...)
				if !slices.Equal(items, updated) {
					replace(updated)
				}
				continue
			}
		}

		early = false
		key, err := readMenuKey(reader)
		if err != nil {
			return "", err
		}
		touched, atTop = time.Now(), false
		if key == menuPasteStart || key == menuPasteEnd {
			pasting = key == menuPasteStart
			if text := strings.TrimSpace(pasted.String()); !pasting && text != "" {
				return "", &ErrPasted{Text: text}
			}
			continue
		}
		if pasting && options.paste {
			// Anything unprintable stays a break in the text. Dropping it would
			// join what it separated.
			if !unicode.IsPrint(key) {
				key = '\n'
			}
			pasted.WriteRune(key)
			continue
		}
		if pasting && !unicode.IsPrint(key) {
			continue
		}
		previous := query
		switch key {
		case '\x04':
			return "", io.EOF
		case '\r', '\n':
			if len(matches) > 0 {
				choice := items[matches[selected].OriginalIndex]
				question, _, _ := strings.Cut(prompt, "\n")
				answer := indent(c.theme.Slate.Sprint(question+"  ") + c.theme.Ink.Sprint(choice.Label))
				c.drawMenu(in, lines, nil)
				c.draw(func() { c.line(truncateVisible(answer, c.width)) })
				return choice.ID, nil
			}
		case menuUp, '\x10':
			if len(matches) > 0 {
				selected = (selected + len(matches) - 1) % len(matches)
			}
		case menuDown, '\x0e':
			if len(matches) > 0 {
				selected = (selected + 1) % len(matches)
			}
		case '\x7f', '\b':
			if query != "" {
				query = string([]rune(query)[:len([]rune(query))-1])
			}
		case '\x15':
			query = ""
		default:
			if options.filter && unicode.IsPrint(key) {
				query += string(key)
			}
		}
		if query != previous {
			matches = rankMenuItems(query, items)
			selected, first = 0, 0
		}
		needsDraw = true
	}
}

func rankMenuItems(query string, items []MenuItem) fuzzy.Ranks {
	texts := make([]string, len(items))
	for index, item := range items {
		texts[index] = item.Search
		if item.Search == "" {
			texts[index] = item.Label + " " + item.Detail
		}
	}
	matches := fuzzy.RankFindFold(query, texts)
	if len(matches) != len(items) {
		sort.Sort(matches)
	}
	return matches
}

func menuIndexForID(matches fuzzy.Ranks, items []MenuItem, id string, fallback int) int {
	if len(matches) == 0 {
		return 0
	}
	for index, match := range matches {
		if items[match.OriginalIndex].ID == id {
			return index
		}
	}
	return clamp(fallback, 0, len(matches)-1)
}

// menuRefresh is how often a live menu asks its provider for new items. The
// wait is bounded rather than handed to a reader goroutine, which could go on
// consuming terminal input after the menu has returned.
const menuRefresh = 250 * time.Millisecond

// menuView lays the menu out as finished lines, and reports the first item it
// scrolled to.
//
// The first line of prompt is the question; any further ones are column
// headings for the rows. Nothing may push the screen past the bottom of the
// terminal, because a redraw erases by counting rows up from the cursor: with
// little room the spacing goes first, and then the list scrolls.
func (c *Console) menuView(in *os.File, prompt string, items []MenuItem, matches fuzzy.Ranks, selected, first, drawn int, query string, options menuOptions) ([]string, int) {
	width := c.menuWidth(in)
	question, columns, _ := strings.Cut(prompt, "\n")

	head := []string{indent(c.theme.Heading.Sprint(question))}
	if options.filter {
		filter := c.theme.Slate.Sprint("Type to filter")
		if query != "" {
			filter = c.theme.Slate.Sprint("Filter  ") + c.theme.Ink.Sprint(query) + c.theme.Glow.Sprint("▏")
		}
		head = append(head, indent(filter))
	}

	ordered := make([]MenuItem, len(matches))
	for index, match := range matches {
		ordered[index] = items[match.OriginalIndex]
	}
	// The columns are measured over every item, not the matching ones, so the
	// list does not shift sideways while it is being filtered.
	label := menuLabelWidth(items, width-2*margin)

	var description []string
	if len(ordered) > 0 {
		description = c.menuDescription(ordered[selected], label, width)
	}

	keys := []string{"↑↓", "Move", "Enter", "Select"}
	if query != "" {
		keys = append(keys, "Ctrl+U", "Clear filter")
	}
	if !options.paste {
		keys = append(keys, "Esc", "Back")
	}
	keys = append(keys, "Ctrl+C", "Quit")
	// The first line also carries the position in a long list.
	foot := c.keyLines(width-2*margin-len("  999/999"), keys...)
	if len(foot) > 1 {
		foot = append([]string{c.keys(keys[:4]...)}, c.keyLines(width-2*margin, keys[4:]...)...)
	}

	apart := 0
	for index, item := range ordered {
		if index > 0 && item.Apart {
			apart++
		}
	}
	columnRows := 0
	if columns != "" {
		columnRows = 1
	}

	visible := min(max(options.height, 1), max(len(ordered), 1))
	spacious := visible >= len(ordered)
	below := []string{""}
	if _, rows, err := term.GetSize(int(in.Fd())); err == nil && rows > 0 && c.clears {
		// The question, the selected row and the line the cursor rests on come
		// first. In a window too short for the rest, the rest gives way.
		over := func() int {
			return len(head) + columnRows + len(description) + len(below) + len(foot) + 2 - rows
		}
		if over() > 0 {
			description = nil
		}
		if over() > 0 {
			below = nil
		}
		if over() > 0 {
			foot = foot[:max(len(foot)-over(), 0)]
		}

		// What is above the menu is spoken for as well.
		room := rows - (c.screenRows - drawn) - len(head) - columnRows - len(description) - len(below) - len(foot) - 1
		spacious = spacious && len(ordered)+apart+1 <= room
		visible = min(visible, max(room, 1))
	}
	first = clamp(first, 0, max(len(ordered)-visible, 0))
	first = clamp(first, max(selected-visible+1, 0), selected)

	view := head
	if spacious {
		view = append(view, "")
	}
	if columns != "" {
		view = append(view, " "+c.theme.Slate.Sprint(columns))
	}
	for index := first; index < min(first+visible, len(ordered)); index++ {
		if spacious && index > 0 && ordered[index].Apart {
			view = append(view, "")
		}
		view = append(view, c.menuRow(ordered[index], label, width, index == selected))
	}
	if len(ordered) == 0 {
		view = append(view, indent(c.theme.Mist.Sprint("No matches")))
	}
	view = append(view, description...)
	view = append(view, below...)

	if len(foot) > 0 && (query != "" || visible < len(ordered)) {
		position := "0/0"
		if len(ordered) > 0 {
			position = fmt.Sprintf("%d/%d", selected+1, len(ordered))
		}
		gap := max(width-2*margin-visibleWidth(foot[0])-len(position), 2)
		foot[0] += strings.Repeat(" ", gap) + c.theme.Slate.Sprint(position)
	}
	for _, line := range foot {
		view = append(view, indent(line))
	}
	return view, first
}

// menuGutter is what separates a label from its explanation.
const menuGutter = 3

// menuLabelWidth is the column explanations start on. Only items that have one
// are aligned: a table row is one long label, and lining a short way back up
// with it would push its few words off to where the table ends.
func menuLabelWidth(items []MenuItem, room int) int {
	label := 0
	for _, item := range items {
		if item.Detail != "" {
			label = max(label, visibleWidth(item.Label))
		}
	}
	return min(label, room)
}

// menuText is one row as its two halves, together never wider than room. A row
// that wrapped would leave its overflow behind when the menu redraws, so the
// explanation is shortened first: the label is what is being chosen.
func menuText(item MenuItem, label, room int) (string, string) {
	if item.Detail == "" {
		return Truncate(item.Label, room), ""
	}
	name := Truncate(item.Label, label)
	left := room - label - menuGutter
	if left < 1 {
		return name, ""
	}
	return Pad(name, label+menuGutter), Truncate(item.Detail, left)
}

func (c *Console) menuRow(item MenuItem, label, width int, selected bool) string {
	name, detail := menuText(item, label, width-2*margin)
	if selected {
		rest := width - margin - visibleWidth(name)
		return c.theme.OnKlein.Sprint("❯ "+name) + c.theme.OnKleinQuiet.Sprint(Pad(detail, rest))
	}
	style := c.theme.Ink
	if item.Quiet {
		style = c.theme.Slate
	}
	return indent(style.Sprint(name) + c.theme.Slate.Sprint(detail))
}

// menuDescription spells the selected item out in full, for when its row had to
// be shortened.
func (c *Console) menuDescription(item MenuItem, label, width int) []string {
	name, detail := menuText(item, label, width-2*margin)
	text := item.Detail
	switch {
	case strings.TrimRight(name, " ") != strings.TrimRight(item.Label, " "):
		text = strings.TrimSpace(item.Label + "  " + item.Detail)
	case detail == item.Detail:
		return nil
	}
	const most = 3
	wrapped := wrap(text, width-2*margin)
	if len(wrapped) > most {
		wrapped = wrapped[:most]
		wrapped[most-1] = Truncate(wrapped[most-1], width-2*margin-2) + " …"
	}
	lines := []string{""}
	for _, line := range wrapped {
		lines = append(lines, indent(c.theme.Mist.Sprint(line)))
	}
	return lines
}

// drawMenu keeps each row on one physical terminal line so a redraw erases
// exactly the previous menu, including when a filter leaves no matches.
func (c *Console) drawMenu(in *os.File, previous int, lines []string) int {
	if previous > 0 && c.clears {
		_, _ = fmt.Fprintf(c.out, "\x1b[%dA\r\x1b[J", previous)
		c.screenRows -= previous
	}
	width := c.menuWidth(in)
	for _, line := range lines {
		c.line(truncateVisible(line, width))
	}
	return len(lines)
}

func (c *Console) menuWidth(in *os.File) int {
	width := c.Width()
	if columns, _, err := term.GetSize(int(in.Fd())); err == nil && columns > 1 {
		width = min(width, columns-1)
	}
	return width
}

const (
	menuUp rune = -1 - iota
	menuDown
	menuPasteStart
	menuPasteEnd
	menuIgnore
)

func readMenuKey(reader *bufio.Reader) (rune, error) {
	key, _, err := reader.ReadRune()
	if err != nil || key != '\x1b' {
		return key, err
	}
	key, _, err = reader.ReadRune()
	if err != nil || (key != '[' && key != 'O') {
		return menuIgnore, err
	}
	// CSI / SS3 keys may arrive one byte at a time. A bounded sequence also
	// keeps malformed input from growing an unbounded buffer.
	var sequence strings.Builder
	for range 32 {
		key, _, err = reader.ReadRune()
		if err != nil {
			return menuIgnore, err
		}
		sequence.WriteRune(key)
		if key >= '@' && key <= '~' {
			switch key {
			case 'A':
				return menuUp, nil
			case 'B':
				return menuDown, nil
			}
			switch sequence.String() {
			case "200~":
				return menuPasteStart, nil
			case "201~":
				return menuPasteEnd, nil
			}
			break
		}
	}
	return menuIgnore, nil
}
