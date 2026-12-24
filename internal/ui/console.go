package ui

import (
	"bytes"
	"context"
	"io"
	"os"
	"strconv"
	"strings"
	"time"

	"golang.org/x/term"
)

// The layout is drawn to the terminal, but never narrower than MinWidth or
// wider than MaxWidth: a full-width panel on a maximised window reads as a
// stretched banner rather than as a card.
const (
	MinWidth = 40
	MaxWidth = 104

	// margin is the column every line of text starts on. Cards and the selected
	// row reach out over it, so their text lands on the same column.
	margin = 2
)

// Field is one label/value pair inside a panel.
type Field struct {
	Label string
	Value string
	// Whole is for a value that is no use in part, such as a command to run. It
	// goes on in the next row instead of being shortened.
	Whole bool
}

// Console draws every part of caxxxd that is not a prompt. All output goes
// through its writer, so a test can render the whole flow into a buffer.
type Console struct {
	theme Theme
	out   io.Writer
	// terminal is where out leads in the end. They differ while a screen is put
	// together before it is shown.
	terminal    io.Writer
	width       int
	widthPinned bool
	steps       []string
	clears      bool
	animates    bool
	raw         bool
	screenRows  int

	// drawnStep is the step the bar currently on screen shows, so several
	// questions in one step do not draw it again. Zero is no bar at all.
	drawnStep int

	// hero is the animated name on this screen, when it has one.
	hero *wave

	// parts is how the current screen was drawn, and columns and rows the window
	// it was drawn for, so that another window gets it drawn again. crowding is
	// how much of it was left out to make the rest fit. After that, cardExcess is
	// how many rows the cards and lists still have to lose, and noticeExcess the
	// notices.
	parts        []part
	drawing      bool
	columns      int
	rows         int
	crowding     crowding
	cardExcess   int
	noticeExcess int

	// typed is what was typed while the terminal was being asked about itself.
	// The first prompt reads it ahead of the keyboard.
	typed []byte

	// entered is when Enter last came, in whatever menu that was.
	entered time.Time

	// keyboard is what the live views hold on to while they are on screen.
	keyboard *os.File
	modes    terminalModes
	ctx      context.Context
}

// NewConsole returns a Console drawing to out at the terminal's width.
func NewConsole(out io.Writer) *Console {
	terminal := isTerminal(out)
	console := &Console{
		theme:    Theme{},
		out:      out,
		terminal: out,
		// Both are the same question asked twice: is there a screen to draw
		// on. A file keeps every frame an animation ever drew, so in one it
		// draws none of them.
		clears:   terminal,
		animates: terminal,
	}
	console.measure()
	return console
}

// isTerminal reports whether out is something a screen can be cleared on. A
// pipe or a file keeps everything that was written to it, and clearing it
// would only mean writing escape codes into the middle of the text.
func isTerminal(out io.Writer) bool {
	file, ok := out.(interface{ Fd() uintptr })
	if !ok {
		return false
	}
	return term.IsTerminal(int(file.Fd()))
}

// Screen starts a new screen. On a terminal it clears what the previous step
// left behind, so each decision is looked at on its own rather than at the
// bottom of everything that led to it.
func (c *Console) Screen() {
	c.parts = nil
	c.drawnStep = 0
	c.crowding = roomy
	c.startOver()
}

// startOver clears the window, and with it what was known about what is where.
func (c *Console) startOver() {
	if c.clears {
		_, _ = io.WriteString(c.out, "\x1b[H\x1b[2J")
	}
	c.measure()
	c.screenRows = 0
	c.hero = nil
}

// measure fits the layout to the window. The last column is left alone: a
// terminal wraps, or holds back a wrap, once something is written there.
func (c *Console) measure() {
	columns, rows, ok := c.terminalSize()
	if !ok {
		// What a file or a pipe is read at.
		columns = 80
	}
	c.columns, c.rows = columns, rows
	if !c.widthPinned {
		c.width = clamp(columns-1, MinWidth, MaxWidth)
	}
}

// crowding is how much of a screen is left out because the window is too short
// for all of it. Each step also leaves out what the ones before it did.
type crowding int

const (
	roomy        crowding = iota
	withoutPlace          // where in the flow this is
	withoutMedia          // what is being decided about
	withoutBlanks
	withoutKeys // what the keys do in a text field

	// always is for what a screen is there to say.
	always
)

// part is one piece of a screen, and the crowding it does not outlast.
type part struct {
	until crowding
	draw  func()
}

// draw puts one part of a screen on it, and remembers how. A part made of
// smaller ones is remembered as a whole.
func (c *Console) draw(draw func()) { c.drawUntil(always, draw) }

func (c *Console) drawUntil(until crowding, draw func()) {
	if c.drawing {
		draw()
		return
	}
	drawn := part{until: until, draw: draw}
	if c.clears {
		c.parts = append(c.parts, drawn)
	}
	c.show(drawn)
}

func (c *Console) show(drawn part) {
	if c.crowding >= drawn.until {
		return
	}
	c.drawing = true
	drawn.draw()
	c.drawing = false
}

// resized reports whether the window is no longer the one the screen was drawn
// for.
func (c *Console) resized() bool {
	columns, rows, ok := c.terminalSize()
	return ok && (columns != c.columns || rows != c.rows)
}

// space is how many rows a prompt needs below the screen: to be comfortable, and
// to be of any use at all.
type space struct{ wanted, least int }

// oneLine is the space of a line that is redrawn in place.
var oneLine = space{wanted: 1, least: 1}

// relayout draws the current screen again for the window as it is now, and for
// the prompt or the live view below it. The terminal may have folded its lines
// or scrolled them away, so the rows counted so far say nothing about where
// anything is. Whatever a caller redraws in place below the screen has to be
// drawn again by that caller.
func (c *Console) relayout(below space) { c.compose(roomy, below) }

// makeRoom draws the screen again without what matters least on it, when a
// prompt would otherwise push the top of it out of the window. drawn is how many
// rows of the screen are the prompt itself. It reports whether it did.
func (c *Console) makeRoom(below space, drawn int) bool {
	if c.rows == 0 || c.crowding == withoutKeys || c.screenRows-drawn+below.wanted <= c.rows {
		return false
	}
	c.compose(c.crowding+1, below)
	return true
}

// compose puts the screen together, leaving out more until the rest fits, and
// shows it at once.
func (c *Console) compose(from crowding, below space) {
	var held bytes.Buffer
	c.out = &held
	assemble := func(crowded crowding, cards, notices int) (over int) {
		held.Reset()
		c.crowding, c.cardExcess, c.noticeExcess = crowded, cards, notices
		c.startOver()
		for _, drawn := range c.parts {
			c.show(drawn)
		}
		c.cardExcess, c.noticeExcess = 0, 0
		if c.rows == 0 {
			return 0
		}
		return c.screenRows - c.rows
	}

	over := assemble(from, 0, 0)
	for over+below.wanted > 0 && c.rows > 0 && c.crowding < withoutKeys {
		over = assemble(c.crowding+1, 0, 0)
	}
	// Nothing is left to leave out, so what is there gets shorter: first what
	// describes the choice, and only then what has gone wrong with it.
	if cards := over + below.least; cards > 0 && c.rows > 0 {
		if notices := assemble(c.crowding, cards, 0) + below.least; notices > 0 {
			assemble(c.crowding, cards, notices)
		}
	}
	c.out = c.terminal
	_, _ = c.out.Write(held.Bytes())
}

// SetClearScreens overrides the detection above. Tests use it to render the
// flow either way without needing a real terminal.
func (c *Console) SetClearScreens(clears bool) { c.clears = clears }

// SetAnimated overrides whether the live views redraw in place. Tests use it
// to read what a spinner or a progress bar would have shown.
func (c *Console) SetAnimated(animates bool) { c.animates = animates }

// SetTheme replaces the colours. Without one, everything is plain text.
func (c *Console) SetTheme(theme Theme) { c.theme = theme }

// Theme exposes the palette for the few callers that colour their own text.
func (c *Console) Theme() Theme { return c.theme }

// Width is the column count the chrome is drawn to.
func (c *Console) Width() int { return c.width }

// SetWidth pins the layout to a width. Tests use it to render a stable layout
// no matter what terminal they run under; a pinned width is never replaced by
// a later reading of the real one.
func (c *Console) SetWidth(width int) {
	c.width = clamp(width, MinWidth, MaxWidth)
	c.widthPinned = true
}

// SetSteps names the steps the bar counts through.
func (c *Console) SetSteps(steps ...string) { c.steps = steps }

// Logo opens a session: the name rising out of the wave where there is room for
// it, and one quiet line saying what is running.
func (c *Console) Logo(version string) {
	// What the opening menu still needs under the wave.
	const menuRows = 19
	c.drawUntil(withoutPlace, func() {
		if hero, ok := c.openWave(true, menuRows); ok {
			c.hero = hero
			c.drawWave(hero, 0, 1)
			c.line("")
		}

		label := c.theme.Glow.Sprint("caxxxd")
		if version != "" {
			label += c.theme.Slate.Sprint("  ·  " + version)
		}
		c.line(indent(truncateVisible(label, c.width-margin)))
		c.line("")
	})
}

// Step shows how far along the flow is: the steps behind are ticked, the
// current one is lit, and the ones ahead are only outlined.
//
// Several questions can belong to the same step — a quality, then a container,
// then an exact stream — so the bar is only drawn when it has news.
func (c *Console) Step(number int) {
	if number < 1 || number > len(c.steps) || c.drawnStep == number {
		return
	}
	c.drawnStep = number
	c.drawUntil(withoutPlace, func() { c.stepBar(number) })
}

func (c *Console) stepBar(number int) {
	const gap = 2
	count := len(c.steps)
	room := c.width - margin - gap*(count-1)
	cell := max(room/count, 1)

	// Every name needs its tick and its own column; without room for that the
	// current step alone is named.
	named := true
	for _, step := range c.steps {
		named = named && visibleWidth(step)+2 <= cell
	}

	names := make([]string, count)
	marks := make([]string, count)
	for index, step := range c.steps {
		// The columns left over go to the first steps, so the bar ends on the
		// same column as everything below it.
		width := cell
		if index < room-cell*count {
			width++
		}
		switch {
		case index+1 < number:
			names[index] = c.theme.Slate.Sprint(Pad("✔ "+step, width))
			marks[index] = c.theme.Lift.Sprint(strings.Repeat("━", width))
		case index+1 == number:
			names[index] = c.theme.Heading.Sprint(Pad(step, width))
			marks[index] = c.theme.Glow.Sprint(strings.Repeat("━", width))
		default:
			names[index] = c.theme.Slate.Sprint(Pad(step, width))
			marks[index] = c.theme.Line.Sprint(strings.Repeat("─", width))
		}
	}

	c.line("")
	if named {
		c.line(indent(strings.Join(names, strings.Repeat(" ", gap))))
	} else {
		position := strconv.Itoa(number) + "/" + strconv.Itoa(count)
		c.line(indent(c.theme.Slate.Sprint(position+"  ") + c.theme.Heading.Sprint(c.steps[number-1])))
	}
	c.line(indent(strings.Join(marks, strings.Repeat(" ", gap))))
	c.line("")
}

// Place names a screen that is not a step of the flow.
func (c *Console) Place(title string) {
	c.drawUntil(withoutPlace, func() {
		c.line("")
		c.line(indent(c.theme.Glow.Sprint("caxxxd") + c.theme.Slate.Sprint("  ›  "+title)))
		c.line("")
	})
}

// Heading prints what a screen is about, with an optional quiet line under it. A
// short window leaves it out in favour of the question below.
func (c *Console) Heading(title, detail string) { c.heading(withoutMedia, title, detail) }

// Question is Heading for what a text field asks, which is never left out.
func (c *Console) Question(title, detail string) { c.heading(always, title, detail) }

func (c *Console) heading(until crowding, title, detail string) {
	c.drawUntil(until, func() {
		c.line(indent(c.theme.Heading.Sprint(truncateVisible(title, c.width-2*margin))))
		if detail != "" {
			c.Hint(detail)
		}
		c.line("")
	})
}

// Panel draws a titled card the full width of the layout.
func (c *Console) Panel(title string, body ...string) {
	c.frame(title, c.theme.Line, &c.cardExcess, fixedRows(body))
}

// Success, Notice, and Alert are panels that carry the outcome of a step in
// their colour, so a result never has to be read to be recognised.
func (c *Console) Success(title string, body ...string) {
	c.frame("✔ "+title, c.theme.Success, &c.noticeExcess, fixedRows(body))
}

func (c *Console) Notice(title string, body ...string) {
	c.frame("• "+title, c.theme.Warning, &c.noticeExcess, fixedRows(body))
}

func (c *Console) Alert(title string, body ...string) {
	c.frame("✖ "+title, c.theme.Danger, &c.noticeExcess, fixedRows(body))
}

// PanelFields, SuccessFields, and AlertFields are the same cards for label/value
// pairs. The pairs are fitted to the card each time it is drawn, so a wider
// window brings back what a narrow one had no room for.
func (c *Console) PanelFields(title string, fields []Field) {
	c.frame(title, c.theme.Line, &c.cardExcess, func() []string { return c.fieldRows(fields) })
}

func (c *Console) SuccessFields(title string, fields []Field) {
	c.frame("✔ "+title, c.theme.Success, &c.noticeExcess, func() []string { return c.fieldRows(fields) })
}

func (c *Console) AlertFields(title string, fields []Field) {
	c.frame("✖ "+title, c.theme.Danger, &c.noticeExcess, func() []string { return c.fieldRows(fields) })
}

// fixedRows is a card body that reads the same at any width.
func fixedRows(rows []string) func() []string {
	return func() []string { return rows }
}

// frame draws the card itself: a rounded border in accent, the title sitting
// in the top edge, and the body padded one column in from each side. excess is
// how many rows it is to do without.
func (c *Console) frame(title string, accent Style, excess *int, body func() []string) {
	c.draw(func() {
		inner := c.width - 4
		title := truncateVisible(title, inner)
		rule := strings.Repeat("─", max(inner-visibleWidth(title), 0))

		var rows []string
		for _, row := range body() {
			if row != "" || c.crowding < withoutBlanks {
				rows = append(rows, wrap(row, inner)...)
			}
		}

		c.cardRow(accent.Sprint("╭ ")+c.theme.Heading.Sprint(title)+accent.Sprint(" "+rule), accent.Sprint("╮"))
		for _, row := range shortened(rows, excess) {
			c.cardRow(accent.Sprint("│")+" "+row, accent.Sprint("│"))
		}
		c.line(accent.Sprint("╰" + strings.Repeat("─", inner+2) + "╯"))
		c.line("")
	})
}

// cardRow ends a row of a card with its right edge. A terminal is told which
// column that goes in: how wide a flag, an emoji or an Indic letter turns out is
// up to each of them, and counting spaces would only be right in some.
func (c *Console) cardRow(row, edge string) {
	if c.clears {
		c.line(row + "\x1b[" + strconv.Itoa(c.width) + "G" + edge + "\x1b[K")
		return
	}
	c.line(row + strings.Repeat(" ", max(c.width-1-visibleWidth(row), 0)) + edge)
}

// shortened leaves out the last rows of a card or a list, up to excess of them,
// and shows that there is more. The first row stays whatever happens.
func shortened(rows []string, excess *int) []string {
	cut := min(*excess, len(rows)-2)
	if cut <= 0 {
		return rows
	}
	*excess -= cut
	return append(rows[:len(rows)-cut-1], "…")
}

// fieldRows renders label/value pairs as panel body lines with aligned values.
//
// A value that will not fit is shortened here rather than wrapped, so the
// column stays a column. Paths lose their front, because the end of a path is
// the part that says which file it is. A slash alone does not make a path:
// titles have them too.
func (c *Console) fieldRows(fields []Field) []string {
	label := 0
	for _, field := range fields {
		label = max(label, visibleWidth(field.Label))
	}

	const gutter = 3
	room := c.width - 4 - label - gutter

	lines := make([]string, 0, len(fields))
	for _, field := range fields {
		var values []string
		switch value := field.Value; {
		case field.Whole:
			values = wrap(value, room)
		case strings.HasPrefix(value, "/") || strings.HasPrefix(value, "~/"):
			values = []string{truncatePath(value, room)}
		default:
			values = []string{truncateVisible(value, room)}
		}

		name := field.Label
		for _, value := range values {
			padded := name + strings.Repeat(" ", label-visibleWidth(name))
			lines = append(lines, c.theme.Slate.Sprint(padded)+strings.Repeat(" ", gutter)+c.theme.Ink.Sprint(value))
			name = ""
		}
	}
	return lines
}

// Bullets prints a list. It holds messages of other tools among other things,
// and the reason they give is as often as not at the end.
func (c *Console) Bullets(items []string) {
	if len(items) == 0 {
		return
	}
	c.draw(func() {
		var rows []string
		for _, item := range items {
			mark := c.theme.Lift.Sprint("·")
			for _, row := range wrap(item, c.width-2*margin-2) {
				rows = append(rows, mark+" "+c.theme.Slate.Sprint(row))
				mark = " "
			}
		}
		for _, row := range shortened(rows, &c.cardExcess) {
			c.line(indent(row))
		}
		c.line("")
	})
}

// Text prints a plain paragraph in the body colour.
func (c *Console) Text(text string) {
	c.draw(func() {
		for _, row := range wrap(text, c.width-2*margin) {
			c.line(indent(c.theme.Ink.Sprint(row)))
		}
	})
}

// Hint prints a quiet aside: something worth knowing, never a decision.
func (c *Console) Hint(text string) {
	c.draw(func() {
		for _, row := range wrap(text, c.width-2*margin) {
			c.line(indent(c.theme.Slate.Sprint(row)))
		}
	})
}

// Accent prints a line in the accent colour, used for step-level headings.
func (c *Console) Accent(text string) {
	c.draw(func() {
		c.line(indent(c.theme.Glow.Sprint(truncateVisible(text, c.width-2*margin))))
	})
}

// Blank prints one empty line.
func (c *Console) Blank() { c.draw(func() { c.line("") }) }

// keys prints the keys that work right now, the key itself brighter than what
// it does.
func (c *Console) keys(pairs ...string) string {
	parts := make([]string, 0, len(pairs)/2)
	for index := 0; index+1 < len(pairs); index += 2 {
		parts = append(parts, c.theme.Mist.Sprint(pairs[index])+" "+c.theme.Slate.Sprint(pairs[index+1]))
	}
	return strings.Join(parts, "   ")
}

// keyLines is keys over as many lines as it takes to keep each within width.
func (c *Console) keyLines(width int, pairs ...string) []string {
	var lines []string
	start := 0
	for end := 2; end <= len(pairs); end += 2 {
		if end-start > 2 && visibleWidth(c.keys(pairs[start:end]...)) > width {
			lines = append(lines, c.keys(pairs[start:end-2]...))
			start = end - 2
		}
	}
	return append(lines, c.keys(pairs[start:]...))
}

func indent(text string) string { return strings.Repeat(" ", margin) + text }

func (c *Console) line(text string) {
	if c.drawing && c.crowding >= withoutBlanks && strings.TrimSpace(text) == "" {
		return
	}
	_, _ = io.WriteString(c.out, c.oneRow(text)+c.newline())
	c.screenRows++
}

// oneRow is text as it is sent to the terminal: without the marks that would turn
// the rest of the row around, and kept from going on in the next one. Everything
// is cut to the window, but not every terminal gives an emoji the width counted
// for it here, and a row more than counted breaks whatever is redrawn below.
func (c *Console) oneRow(text string) string {
	if isASCII(text) {
		return text
	}
	text = withoutDirectionMarks.Replace(text)
	if !c.clears || c.columns <= c.width {
		return text
	}
	return "\x1b[?7l" + text + "\x1b[?7h"
}

// newline is what ends a line. Raw mode turns off the translation that makes a
// bare newline return to the first column, so anything drawn while a line
// editor holds the terminal has to carry the carriage return itself — without
// it every following line starts where the last one ended.
func (c *Console) newline() string {
	if c.raw {
		return "\r\n"
	}
	return "\n"
}

// setRaw records that the terminal is in raw mode.
func (c *Console) setRaw(raw bool) { c.raw = raw }

// rewrite redraws a single line in place, without ending it. Trailing spaces
// clear whatever the previous, possibly longer, version of the line left
// behind. Whoever opens a rewritten line owes it a newline before printing
// anything else.
func (c *Console) rewrite(text string) {
	width := c.lineWidth()
	text = truncateVisible(text, width)
	_, _ = io.WriteString(c.out, "\r"+c.oneRow(text)+strings.Repeat(" ", max(width-visibleWidth(text), 0)))
}

// clearLine erases the line the cursor sits on and returns to its start, so a
// transient line can be replaced by something permanent.
func (c *Console) clearLine() {
	_, _ = io.WriteString(c.out, "\r"+strings.Repeat(" ", c.lineWidth())+"\r")
}

// lineWidth is what fits on one row of the window as it is now. The screen may
// still be laid out for a wider one, and a transient line that wrapped would
// leave a copy of itself behind on every redraw.
func (c *Console) lineWidth() int {
	if columns, _, ok := c.terminalSize(); ok {
		return min(c.width, columns-1)
	}
	return c.width
}

// hideCursor and showCursor bracket a line that redraws itself. Without them
// the terminal leaves its cursor parked at the end of the padding, blinking
// away in the middle of a progress bar that is not asking for input.
func (c *Console) hideCursor() { c.setMode("\x1b[?25l") }

func (c *Console) showCursor() { c.setMode("\x1b[?25h") }

func clamp(value, low, high int) int {
	if value < low {
		return low
	}
	if value > high {
		return high
	}
	return value
}
