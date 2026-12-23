package ui

import (
	"bytes"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/mattn/go-runewidth"
	"github.com/pterm/pterm"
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
	theme       Theme
	out         io.Writer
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
	// it was drawn for, so that another window gets it drawn again.
	parts   []func()
	drawing bool
	columns int
	rows    int
}

// NewConsole returns a Console drawing to out at the terminal's width.
func NewConsole(out io.Writer) *Console {
	terminal := isTerminal(out)
	console := &Console{
		theme: NewTheme(),
		out:   out,
		// Both are the same question asked twice: is there a screen to draw
		// on. A file keeps every frame an animation ever drew, so in one it
		// draws none of them.
		clears:   terminal,
		animates: terminal,
	}
	console.measure()
	return console
}

// MatchOutput adjusts styling to what out can actually show, and honours
// NO_COLOR. Colour is for a screen: redirected into a file or a pipe, the same
// run should read as plain text rather than as a transcript peppered with
// escape codes. It affects pterm globally, so it belongs to the program's
// start-up, not to a package that happens to draw.
func MatchOutput(out *os.File) {
	if _, quiet := os.LookupEnv("NO_COLOR"); quiet || !isTerminal(out) {
		pterm.DisableStyling()
	}
}

// Restore puts back whatever this program turned off on the terminal. It is
// deferred by the program's entry point, so an ordinary exit — or a panic that
// unwinds through it — never leaves a hidden cursor behind.
func (c *Console) Restore() {
	c.showCursor()
	if c.clears {
		// Bracketed paste is a terminal mode; nothing about exiting turns it off.
		_, _ = io.WriteString(c.out, "\x1b[?2004l")
	}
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
	if c.clears {
		_, _ = io.WriteString(c.out, "\x1b[H\x1b[2J")
	}
	c.measure()
	c.drawnStep = 0
	c.screenRows = 0
	c.hero = nil
	c.parts = nil
}

// measure fits the layout to the window. The last column is left alone: a
// terminal wraps, or holds back a wrap, once something is written there.
func (c *Console) measure() {
	columns, rows, ok := c.terminalSize()
	if !ok {
		columns = pterm.GetTerminalWidth()
	}
	c.columns, c.rows = columns, rows
	if !c.widthPinned {
		c.width = clamp(columns-1, MinWidth, MaxWidth)
	}
}

// draw puts one part of a screen on it, and remembers how. A part made of
// smaller ones is remembered as a whole.
func (c *Console) draw(part func()) {
	if c.drawing {
		part()
		return
	}
	if c.clears {
		c.parts = append(c.parts, part)
	}
	c.drawing = true
	part()
	c.drawing = false
}

// resized reports whether the window is no longer the one the screen was drawn
// for.
func (c *Console) resized() bool {
	columns, rows, ok := c.terminalSize()
	return ok && (columns != c.columns || rows != c.rows)
}

// relayout draws the current screen again for the window as it is now. The
// terminal may have folded its lines or scrolled them away, so the rows counted
// so far say nothing about where anything is. Whatever a caller redraws in
// place below the screen has to be drawn again by that caller.
func (c *Console) relayout() {
	parts := c.parts
	c.Screen()
	for _, part := range parts {
		c.draw(part)
	}
}

// heldScreen collects what is drawn, and still answers for the size of the
// terminal it is meant for.
type heldScreen struct {
	bytes.Buffer
	terminal interface{ Fd() uintptr }
}

func (h *heldScreen) Fd() uintptr { return h.terminal.Fd() }

// relaidOut is relayout for something else that owns the terminal at the moment
// and has to write the result itself.
func (c *Console) relaidOut() []byte {
	out := c.out
	terminal, ok := out.(interface{ Fd() uintptr })
	if !ok {
		return nil
	}
	held := &heldScreen{terminal: terminal}
	c.out = held
	c.relayout()
	c.out = out
	return held.Bytes()
}

// SetClearScreens overrides the detection above. Tests use it to render the
// flow either way without needing a real terminal.
func (c *Console) SetClearScreens(clears bool) { c.clears = clears }

// SetAnimated overrides whether the live views redraw in place. Tests use it
// to read what a spinner or a progress bar would have shown.
func (c *Console) SetAnimated(animates bool) { c.animates = animates }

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
	c.draw(func() {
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
	c.draw(func() { c.stepBar(number) })
}

func (c *Console) stepBar(number int) {
	c.drawnStep = number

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
	c.draw(func() {
		c.line("")
		c.line(indent(c.theme.Glow.Sprint("caxxxd") + c.theme.Slate.Sprint("  ›  "+title)))
		c.line("")
	})
}

// Heading prints what a screen is about, with an optional quiet line under it.
func (c *Console) Heading(title, detail string) {
	c.draw(func() {
		c.line(indent(c.theme.Heading.Sprint(truncateVisible(title, c.width-2*margin))))
		if detail != "" {
			c.Hint(detail)
		}
		c.line("")
	})
}

// truncatePath shortens a path to width columns by dropping its front.
//
// The tail is measured in columns and taken rune by rune. Slicing by rune
// count against a column budget reads before the start of the string as soon
// as the path holds anything wider than one column.
func truncatePath(path string, width int) string {
	if width <= 0 {
		return ""
	}
	if visibleWidth(path) <= width {
		return path
	}
	if width == 1 {
		return "…"
	}

	runes := []rune(pterm.RemoveColorFromString(path))
	budget := width - 1
	kept := len(runes)
	for used := 0; kept > 0; kept-- {
		size := runewidth.RuneWidth(runes[kept-1])
		if used+size > budget {
			break
		}
		used += size
	}
	return "…" + string(runes[kept:])
}

// Panel draws a titled card the full width of the layout.
func (c *Console) Panel(title string, body ...string) {
	c.frame(title, c.theme.Line, fixedRows(body))
}

// Success, Notice, and Alert are panels that carry the outcome of a step in
// their colour, so a result never has to be read to be recognised.
func (c *Console) Success(title string, body ...string) {
	c.frame("✔ "+title, c.theme.Success, fixedRows(body))
}

func (c *Console) Notice(title string, body ...string) {
	c.frame("• "+title, c.theme.Warning, fixedRows(body))
}

func (c *Console) Alert(title string, body ...string) {
	c.frame("✖ "+title, c.theme.Danger, fixedRows(body))
}

// PanelFields, SuccessFields, and AlertFields are the same cards for label/value
// pairs. The pairs are fitted to the card each time it is drawn, so a wider
// window brings back what a narrow one had no room for.
func (c *Console) PanelFields(title string, fields []Field) {
	c.frame(title, c.theme.Line, func() []string { return c.fieldRows(fields) })
}

func (c *Console) SuccessFields(title string, fields []Field) {
	c.frame("✔ "+title, c.theme.Success, func() []string { return c.fieldRows(fields) })
}

func (c *Console) AlertFields(title string, fields []Field) {
	c.frame("✖ "+title, c.theme.Danger, func() []string { return c.fieldRows(fields) })
}

// fixedRows is a card body that reads the same at any width.
func fixedRows(rows []string) func() []string {
	return func() []string { return rows }
}

// frame draws the card itself: a rounded border in accent, the title sitting
// in the top edge, and the body padded one column in from each side.
func (c *Console) frame(title string, accent pterm.RGB, body func() []string) {
	c.draw(func() {
		inner := c.width - 4
		title := truncateVisible(title, inner)
		rule := strings.Repeat("─", max(inner-visibleWidth(title), 0))

		c.line(accent.Sprint("╭ ") + c.theme.Heading.Sprint(title) + accent.Sprint(" "+rule+"╮"))
		for _, row := range body() {
			for _, wrapped := range wrap(row, inner) {
				padding := strings.Repeat(" ", max(inner-visibleWidth(wrapped), 0))
				c.line(accent.Sprint("│") + " " + wrapped + padding + " " + accent.Sprint("│"))
			}
		}
		c.line(accent.Sprint("╰" + strings.Repeat("─", inner+2) + "╯"))
		c.line("")
	})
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
		for _, item := range items {
			mark := c.theme.Lift.Sprint("·")
			for _, row := range wrap(item, c.width-2*margin-2) {
				c.line(indent(mark + " " + c.theme.Slate.Sprint(row)))
				mark = " "
			}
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
	_, _ = io.WriteString(c.out, text+c.newline())
	c.screenRows++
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
	_, _ = io.WriteString(c.out, "\r"+text+strings.Repeat(" ", max(width-visibleWidth(text), 0)))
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
func (c *Console) hideCursor() {
	if c.clears {
		_, _ = io.WriteString(c.out, "\x1b[?25l")
	}
}

func (c *Console) showCursor() {
	if c.clears {
		_, _ = io.WriteString(c.out, "\x1b[?25h")
	}
}

// visibleWidth is the number of terminal columns a styled string occupies.
func visibleWidth(text string) int {
	return runewidth.StringWidth(pterm.RemoveColorFromString(text))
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

	var (
		builder strings.Builder
		used    int
		inCode  bool
	)
	for _, character := range text {
		switch {
		case character == '\x1b':
			inCode = true
		case inCode:
			if character == 'm' {
				inCode = false
			}
		default:
			size := runewidth.RuneWidth(character)
			if used+size > width-1 {
				builder.WriteString("…\x1b[0m")
				return builder.String()
			}
			used += size
		}
		builder.WriteRune(character)
	}
	return builder.String()
}

// wrap breaks text into lines of at most width columns, splitting on spaces. A
// single word longer than the line, which is a path more often than not, goes
// on in the next one: whatever is wrapped is there to be read in full. Colour
// goes on afterwards, line by line, because a style that ends on another line
// is counted as text.
func wrap(text string, width int) []string {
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
	used := 0
	for index, character := range word {
		used += runewidth.RuneWidth(character)
		if used > width && index > 0 {
			return word[:index], word[index:]
		}
	}
	return word, ""
}

func clamp(value, low, high int) int {
	if value < low {
		return low
	}
	if value > high {
		return high
	}
	return value
}
