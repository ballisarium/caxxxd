package ui

import (
	"cmp"
	"fmt"
	"io"
	"math"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"golang.org/x/term"
)

// MenuItem is one selectable entry in a menu that may update while open.
type MenuItem struct {
	ID     string
	Label  string
	Detail string
	// Search is what typing looks through besides the label and the detail, for
	// what the row does not show or calls by another name.
	Search string
	// Apart sets the item off from the ones above it with an empty row.
	Apart bool
	// Quiet is for ways out: present, but not competing with the choices.
	Quiet bool
	// Acts is for a row that does something at once, such as starting a download
	// or opening a file. It does not take an Enter before there was time to see
	// what the menu offers: that one was meant for the screen before.
	Acts bool
	// Marks is for a row that Enter only marks, among others that can be marked.
	Marks bool
}

// menuOptions is how one menu behaves beyond the rows it offers.
type menuOptions struct {
	height int
	filter bool
	live   bool
	// paste makes pasted text an answer of its own instead of a filter.
	paste bool
	// typing makes the first character typed an answer as well. Whoever starts to
	// type an address there has not looked for the field first. It is the opening
	// menu's, which also has nothing for Esc to go back to.
	typing bool
	// layout makes the prompt and the items again for another width.
	layout func(width int) (string, []MenuItem)
}

// ErrPasted carries text pasted into a menu that takes it as an answer, or the first
// character of what is being typed.
type ErrPasted struct{ Text string }

func (e *ErrPasted) Error() string { return "text was pasted into the menu" }

// SelectItems keeps complete descriptions separate from the compact list rows.
func (c *Console) SelectItems(in *os.File, prompt string, items []MenuItem, initialID string, height int, filter bool) (string, error) {
	return c.selectStatic(in, prompt, items, initialID, menuOptions{height: height, filter: filter})
}

// SelectOrPaste is SelectItems for a menu that can also be answered by pasting:
// the text comes back as an *ErrPasted. With typing, so does the first character
// typed.
func (c *Console) SelectOrPaste(in *os.File, prompt string, items []MenuItem, initialID string, height int, typing bool) (string, error) {
	return c.selectStatic(in, prompt, items, initialID, menuOptions{height: height, paste: true, typing: typing})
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
	keys, err := c.openPrompt(in)
	if err != nil {
		return "", err
	}
	defer keys.close()
	c.hideCursor()
	defer c.showCursor()

	matches := rankMenuItems("", items)
	selected, lines := menuIndexForID(matches, items, initialID, 0), 0
	page := menuPage{}
	// Nobody has chosen the first row of a list that is still filling up. The
	// cursor stays at the top, where the best match is, until a key is pressed.
	atTop := options.live && !slices.ContainsFunc(items, func(item MenuItem) bool { return item.ID == initialID })
	query := ""
	var pasted strings.Builder
	needsDraw := true
	needs := c.menuSpace(in, prompt, items, options)
	// replace puts other items in place, staying on the selected one.
	replace := func(updated []MenuItem) {
		selectedID := ""
		if len(matches) > 0 && !atTop {
			selectedID = items[matches[selected]].ID
		}
		items = updated
		matches = rankMenuItems(query, items)
		selected = menuIndexForID(matches, items, selectedID, selected)
		needs = c.menuSpace(in, prompt, items, options)
		needsDraw = true
	}

	opened, touched, refreshed := time.Now(), time.Now(), time.Now()
	for {
		if c.resized() {
			c.measure()
			updated := items
			if options.layout != nil {
				prompt, updated = options.layout(c.width)
			}
			replace(updated)
			c.relayout(needs)
			lines = 0
		}
		if needsDraw {
			if c.makeRoom(needs, lines) {
				lines = 0
			}
			var view []string
			view, page = c.menuView(in, prompt, items, matches, selected, page.first, lines, query, options)
			lines = c.drawMenu(in, lines, view)
			needsDraw = false
		}

		// Waiting is where the menu has time for anything else: a window that
		// changed size, new items from a live provider, and the next frame of
		// the wave above it.
		wait := promptTick
		moving := c.hero != nil && time.Since(touched) < waveRest
		if moving {
			wait = waveDelay
		}
		ready, err := keys.ready(wait)
		if err != nil {
			return "", err
		}
		if !ready {
			if moving {
				c.drawWave(c.hero, time.Since(opened).Seconds(), 1)
			}
			if !options.live || time.Since(refreshed) < promptTick {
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

		key, err := keys.next()
		if err != nil {
			return "", err
		}
		touched, atTop = time.Now(), false
		if key == keyPasteEnd {
			if text := strings.TrimSpace(pasted.String()); text != "" {
				return "", &ErrPasted{Text: text}
			}
			continue
		}
		if keys.pasting && options.paste && key != keyPasteStart {
			// Anything unprintable stays a break in the text. Dropping it would
			// join what it separated.
			if !unicode.IsPrint(key) {
				key = '\n'
			}
			pasted.WriteRune(key)
			continue
		}
		if keys.pasting && !unicode.IsPrint(key) {
			continue
		}
		if key != '\r' && key != '\n' {
			// Whoever has moved in between is not holding Enter down.
			c.entered = time.Time{}
		}
		previous := query
		switch key {
		case '\x04':
			return "", io.EOF
		case keyEscape:
			if query == "" {
				return "", ErrBack
			}
			query = ""
		case '\r', '\n':
			if len(matches) == 0 {
				break
			}
			choice := items[matches[selected]]
			before := time.Since(c.entered)
			c.entered = time.Now()
			if choice.Acts && (before < actingDelay || time.Since(opened) < actingDelay) {
				break
			}
			if choice.Acts && before < holdingDelay {
				// Either a second press, or a key that has been down since the last menu.
				// In that case it is about to come again.
				again, err := keys.ready(repeatDelay)
				if err != nil {
					return "", err
				}
				if again {
					break
				}
			}
			question, _, _ := strings.Cut(prompt, "\n")
			answer := indent(c.theme.Slate.Sprint(question+"  ") + c.theme.Ink.Sprint(choice.Label))
			c.drawMenu(in, lines, nil)
			c.draw(func() { c.line(truncateVisible(answer, c.width)) })
			return choice.ID, nil
		case keyUp, '\x10':
			if len(matches) > 0 {
				selected = (selected + len(matches) - 1) % len(matches)
			}
		case keyDown, '\x0e':
			if len(matches) > 0 {
				selected = (selected + 1) % len(matches)
			}
		case keyPageUp:
			selected = max(selected-page.rows, 0)
		case keyPageDown:
			selected = max(min(selected+page.rows, len(matches)-1), 0)
		case keyHome:
			selected = 0
		case keyEnd:
			selected = max(len(matches)-1, 0)
		case '\x7f', '\b':
			if query != "" {
				query = string([]rune(query)[:len([]rune(query))-1])
			}
		case '\x15':
			query = ""
		default:
			if options.typing && unicode.IsPrint(key) && key != ' ' {
				// The rest may be here already. It is for whoever asks next.
				c.typed = keys.arrived
				return "", &ErrPasted{Text: string(key)}
			}
			if options.filter && unicode.IsPrint(key) {
				query += string(key)
			}
		}
		if query != previous {
			matches = rankMenuItems(query, items)
			selected, page.first = 0, 0
		}
		needsDraw = true
	}
}

const (
	// actingDelay is how long a menu is on screen before a row that acts takes an
	// Enter, and how long the key has to rest before. The second one of a double
	// press comes well within it.
	actingDelay = 300 * time.Millisecond
	// holdingDelay is longer than macOS usually waits before a key that is held down
	// comes again, and repeatDelay is longer than it then takes from one to the next.
	holdingDelay = 700 * time.Millisecond
	repeatDelay  = 200 * time.Millisecond
)

// rankMenuItems is which items hold every word typed, in their own order, except
// that the ones someone typing this most likely means come first.
func rankMenuItems(query string, items []MenuItem) []int {
	query = strings.ToLower(strings.TrimSpace(query))
	ranks := make([]int, len(items))
	matches := make([]int, 0, len(items))
	for index, item := range items {
		if rank, found := menuRank(query, item); found {
			ranks[index] = rank
			matches = append(matches, index)
		}
	}
	slices.SortStableFunc(matches, func(a, b int) int { return cmp.Compare(ranks[a], ranks[b]) })
	return matches
}

// menuRank is how well an item fits what was typed: as well as the word of it
// that fits worst.
func menuRank(query string, item MenuItem) (rank int, found bool) {
	const (
		exact = iota
		wordStart
		inside
	)
	label, detail, search := strings.ToLower(item.Label), strings.ToLower(item.Detail), strings.ToLower(item.Search)
	if query == label || query == detail || query == search {
		return exact, true
	}

	text := label + " " + detail + " " + search
	named := strings.Fields(label)
	for _, word := range strings.Fields(query) {
		switch {
		case word == detail || word == search || slices.Contains(named, word):
		case startsWord(text, word):
			rank = max(rank, wordStart)
		case strings.Contains(text, word):
			rank = inside
		default:
			return 0, false
		}
	}
	return rank, true
}

// startsWord reports whether a word of text begins with prefix.
func startsWord(text, prefix string) bool {
	between := func(r rune) bool { return !partOfWord(r) }
	return slices.ContainsFunc(strings.FieldsFunc(text, between), func(word string) bool {
		return strings.HasPrefix(word, prefix)
	})
}

func menuIndexForID(matches []int, items []MenuItem, id string, fallback int) int {
	if len(matches) == 0 {
		return 0
	}
	for index, match := range matches {
		if items[match].ID == id {
			return index
		}
	}
	return clamp(fallback, 0, len(matches)-1)
}

// menuPage is the part of a list that is on screen: its first row, and how many.
type menuPage struct{ first, rows int }

// menuLeastRows is how much of a list has to be in view for it to read as one.
const menuLeastRows = 3

// menuSpace is how much of the window a menu asks for. What it needs at the very
// least is its question, the selected row, the line with the keys, and the one
// the cursor rests on.
func (c *Console) menuSpace(in *os.File, prompt string, items []MenuItem, options menuOptions) space {
	width := c.menuWidth(in)
	head := 1 + strings.Count(prompt, "\n")
	if options.filter {
		head++
	}
	wanted := head + min(len(items), menuLeastRows) + len(c.menuFoot(width, "", "Select", options)) + 1
	label := menuLabelWidth(items, width-2*margin)
	if slices.ContainsFunc(items, func(item MenuItem) bool {
		return menuUntold(item, label, width-2*margin) != ""
	}) {
		wanted += 2
	}
	return space{wanted: wanted, least: head + 3}
}

// menuFoot is the lines that say what the keys do.
func (c *Console) menuFoot(width int, query, enter string, options menuOptions) []string {
	keys := []string{"↑↓", "Move", "Enter", enter}
	switch {
	case query != "":
		keys = append(keys, "Esc", "Clear filter")
	case !options.typing:
		keys = append(keys, "Esc", "Back")
	}
	keys = append(keys, "Ctrl+C", "Quit")
	// The first line also carries the position in a long list.
	foot := c.keyLines(width-2*margin-len("  999/999"), keys...)
	if len(foot) > 1 {
		foot = append([]string{c.keys(keys[:4]...)}, c.keyLines(width-2*margin, keys[4:]...)...)
	}
	return foot
}

// menuView lays the menu out as finished lines, and reports which part of the
// list they show.
//
// The first line of prompt is the question; any further ones are column
// headings for the rows. Nothing may push the screen past the bottom of the
// terminal, because a redraw erases by counting rows up from the cursor: with
// little room the spacing goes first, and then the list scrolls.
func (c *Console) menuView(in *os.File, prompt string, items []MenuItem, matches []int, selected, first, drawn int, query string, options menuOptions) ([]string, menuPage) {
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
	apart := 0
	for index, match := range matches {
		ordered[index] = items[match]
		if index > 0 && ordered[index].Apart {
			apart++
		}
	}
	// The columns are measured over every item, not the matching ones, so the
	// list does not shift sideways while it is being filtered.
	label := menuLabelWidth(items, width-2*margin)

	var description []string
	enter := "Select"
	if len(ordered) > 0 {
		description = c.menuDescription(ordered[selected], label, width, menuMostLines)
		if ordered[selected].Marks {
			enter = "Mark"
		}
	}
	foot := c.menuFoot(width, query, enter, options)

	// What is above the menu is spoken for, and so are its question and the line
	// the cursor rests on. What is left goes to the selected row and the keys,
	// then to enough rows to choose from, to the rest of the keys, to what the
	// row had no room for, and only then to more rows and to spacing.
	left := math.MaxInt
	if c.rows > 0 {
		left = c.rows - (c.screenRows - drawn) - len(head) - strings.Count(prompt, "\n") - 1
	}
	take := func(wanted int) int {
		taken := clamp(wanted, 0, max(left, 0))
		left -= taken
		return taken
	}
	tallest := min(max(options.height, 1), max(len(ordered), 1))
	left--
	keyRows := take(1)
	visible := 1 + take(min(menuLeastRows, tallest)-1)
	keyRows += take(len(foot) - 1)
	foot = foot[:keyRows]
	if shown := take(len(description)); shown < 2 {
		left += shown
		description = nil
	} else if shown < len(description) {
		description = c.menuDescription(ordered[selected], label, width, shown-1)
	}
	roomForBlanks := c.crowding < withoutBlanks
	var below []string
	if roomForBlanks {
		below = make([]string, take(1))
	}
	visible += take(tallest - visible)
	spacious := roomForBlanks && visible >= len(ordered) && 1+apart <= left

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
	return view, menuPage{first: first, rows: visible}
}

// menuGutter is what separates a label from its explanation.
const menuGutter = 3

// menuLabelWidth is the column explanations start on. Only items that have one
// are aligned: a table row is one long label, and lining a short way back up
// with it would push its few words off to where the table ends.
//
// One long name does not take the explanations away from all the others: it is
// shortened, and spelled out below the list once it is selected. The names that
// caxxxd gives itself stay whole in any window.
func menuLabelWidth(items []MenuItem, room int) int {
	const own = 24
	label := 0
	for _, item := range items {
		if item.Detail != "" {
			label = max(label, visibleWidth(item.Label))
		}
	}
	return min(label, max(room*3/5, own), room)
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

// menuMostLines is how much of a description there is room for at most.
const menuMostLines = 3

// menuUntold is what a row had to shorten, in full, or nothing.
func menuUntold(item MenuItem, label, room int) string {
	name, detail := menuText(item, label, room)
	switch {
	case strings.TrimRight(name, " ") != strings.TrimRight(item.Label, " "):
		return strings.TrimSpace(item.Label + "  " + item.Detail)
	case detail != item.Detail:
		return item.Detail
	}
	return ""
}

// menuDescription spells the selected item out in full, for when its row had to
// be shortened.
func (c *Console) menuDescription(item MenuItem, label, width, most int) []string {
	text := menuUntold(item, label, width-2*margin)
	if text == "" {
		return nil
	}
	wrapped := wrap(text, width-2*margin)
	if len(wrapped) > most {
		fits, _ := cutVisible(wrapped[most-1], width-2*margin-1)
		wrapped = append(wrapped[:most-1], strings.TrimRight(fits, " ")+"…")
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
