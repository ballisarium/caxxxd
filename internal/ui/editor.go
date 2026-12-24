package ui

import (
	"bufio"
	"io"
	"os"
	"slices"
	"strings"
	"unicode"

	"github.com/clipperhouse/uax29/v2/graphemes"
	"golang.org/x/term"
)

// ReadLine asks for one line and lets the terminal's own editing keys work on
// it: Ctrl+U to clear the line, Ctrl+W to drop a word, Ctrl+A and Ctrl+E to
// reach its ends, the arrows to move inside it, and Option with them to move by
// words. A URL is long enough that having to hold Backspace through it is a real
// cost.
//
// initial prefills the field, with the cursor after it.
//
// Paste arrives in one piece rather than character by character, which is what
// keeps a pasted URL from being read as a line of separate keystrokes. A line
// break at the end of it confirms, like Enter, and one inside it becomes a space.
// Pasted into a field that is still as it was opened, it replaces what is there.
func (c *Console) ReadLine(in *os.File, prompt, initial string) (string, error) {
	// Editing in place needs both halves of the terminal: keys to read, and a
	// screen to draw the line back onto. With either one redirected, the
	// escape codes would go into a file and the user would be typing blind.
	if in == nil || !c.clears || !term.IsTerminal(int(in.Fd())) {
		return readPlainLine(c, in, prompt, initial)
	}
	keys, err := c.openPrompt(in)
	if err != nil {
		return "", err
	}
	defer keys.close()

	// Said here rather than by the caller: these keys exist because the editor
	// below is running, and only while it is.
	c.drawUntil(withoutKeys, func() {
		for _, line := range c.keyLines(c.width-2*margin, "Enter", "Confirm", "Esc", "Back", "Ctrl+U", "Clear", "Ctrl+C", "Quit") {
			c.line(indent(line))
		}
		c.line("")
	})
	c.makeRoom(oneLine, 0)

	var line field
	for _, r := range initial {
		if !unicode.IsControl(r) {
			line.text = append(line.text, r)
		}
	}
	line.at = len(line.text)
	err = c.edit(keys, prompt, &line)

	// What was typed stays on the screen, as one more part of it.
	c.clearLine()
	answer := string(line.text)
	c.draw(func() { c.line(truncateVisible(prompt+answer, c.lineWidth())) })
	if err != nil {
		return "", err
	}
	return answer, nil
}

// edit draws the field and follows the keys until the line is confirmed.
func (c *Console) edit(keys *promptKeys, prompt string, line *field) error {
	broken, untouched := false, true
	for changed := true; ; {
		if c.resized() {
			c.relayout(oneLine)
			changed = true
		}
		if changed {
			_, _ = io.WriteString(c.out, "\r"+c.fieldRow(prompt, line))
		}

		ready, err := keys.ready(promptTick)
		changed = ready
		for ; ready && err == nil; ready = len(keys.arrived) > 0 {
			// Everything that came together is drawn together.
			var key rune
			if key, err = keys.next(); err != nil {
				break
			}
			if key == keyPasteStart && untouched {
				line.remove(0, len(line.text))
			}
			untouched = false
			lineBreak := key == '\r' || key == '\n'
			switch {
			case lineBreak && !keys.pasting, key == keyPasteEnd && broken:
				return nil
			case lineBreak:
				broken = true
				continue
			case keys.pasting && (key < 0 || unicode.IsControl(key)):
				continue
			case broken:
				broken = false
				if err = line.press(' '); err != nil {
					break
				}
			}
			err = line.press(key)
		}
		if err != nil {
			return err
		}
	}
}

// field is one line being typed, and the character the cursor is on.
type field struct {
	text []rune
	at   int
	// first is where the part that is shown begins. A line longer than the
	// window moves under it.
	first int
}

// press does what a key does to the line.
func (f *field) press(key rune) error {
	switch key {
	case keyEscape:
		return ErrBack
	case '\x04':
		if len(f.text) == 0 {
			return io.EOF
		}
		f.remove(f.at, f.after())
	case keyDelete:
		f.remove(f.at, f.after())
	case '\x7f', '\b':
		f.remove(f.before(), f.at)
	case '\x17':
		f.remove(f.skipBack(func(r rune) bool { return r != ' ' }), f.at)
	case keyDeleteWord:
		f.remove(f.skipBack(partOfWord), f.at)
	case '\x0b':
		f.remove(f.at, len(f.text))
	case '\x15':
		f.remove(0, len(f.text))
	case keyLeft, '\x02':
		f.at = f.before()
	case keyRight, '\x06':
		f.at = f.after()
	case keyWordLeft:
		f.at = f.skipBack(partOfWord)
	case keyWordRight:
		f.at = f.skipForward(partOfWord)
	case keyHome, '\x01':
		f.at = 0
	case keyEnd, '\x05':
		f.at = len(f.text)
	default:
		if key >= 0 && !unicode.IsControl(key) {
			f.text = slices.Insert(f.text, f.at, key)
			f.at++
		}
	}
	return nil
}

func (f *field) remove(from, to int) {
	f.text = slices.Delete(f.text, from, to)
	f.at = from
}

// partOfWord is what Option moves over at once. In an address or a path that is
// one part of it, where Ctrl+W takes everything back to a space.
func partOfWord(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.IsMark(r)
}

// skipBack is the start of the word before the cursor.
func (f *field) skipBack(inWord func(rune) bool) int {
	at := f.at
	for at > 0 && !inWord(f.text[at-1]) {
		at--
	}
	for at > 0 && inWord(f.text[at-1]) {
		at--
	}
	return at
}

// skipForward is the end of the word after the cursor.
func (f *field) skipForward(inWord func(rune) bool) int {
	at := f.at
	for at < len(f.text) && !inWord(f.text[at]) {
		at++
	}
	for at < len(f.text) && inWord(f.text[at]) {
		at++
	}
	return at
}

// before and after are where the characters next to the cursor begin and end. A
// character can be several code points, and the cursor never stands inside one.
func (f *field) before() int {
	last := ""
	for characters := graphemes.FromString(string(f.text[:f.at])); characters.Next(); {
		last = characters.Value()
	}
	return f.at - len([]rune(last))
}

func (f *field) after() int {
	characters := graphemes.FromString(string(f.text[f.at:]))
	if !characters.Next() {
		return f.at
	}
	return f.at + len([]rune(characters.Value()))
}

// fieldRow is the part of the line that fits in one row of the window, with "…"
// where it goes on. The cursor is left where the terminal itself says that the
// text before it ended, so it is right whatever width that has there.
func (c *Console) fieldRow(prompt string, line *field) string {
	const (
		widest = 2 // columns of the character under the cursor
		mark   = 1
	)
	room := max(c.lineWidth()-visibleWidth(prompt), widest+2*mark)
	width := func(from, to int) int { return textWidth(string(line.text[from:to])) }

	line.first = min(line.first, line.at)
	switch {
	case width(0, len(line.text))+mark <= room:
		line.first = 0
	case width(line.first, line.at)+widest+2*mark > room:
		line.first = line.at - len([]rune(lastColumns(string(line.text[:line.at]), room-widest-2*mark)))
	case width(line.first, len(line.text))+2*mark < room:
		// Nothing is left on the right, so there is room for more on the left.
		line.first = len(line.text) - len([]rune(lastColumns(string(line.text), room-2*mark)))
	}

	before, after := string(line.text[line.first:line.at]), string(line.text[line.at:])
	room -= textWidth(before)
	ellipsis := c.theme.Slate.Sprint("…")
	if line.first > 0 {
		before = ellipsis + before
		room -= mark
	}
	if textWidth(after) > room {
		after, _ = cutVisible(after, room-mark)
		after += ellipsis
	}
	return prompt + c.oneRow(before) + "\x1b7" + c.oneRow(after) + "\x1b[K\x1b8"
}

// readPlainLine is the fallback for input that cannot be edited in place. The
// prompt is still shown, because something has to say what is being asked.
func readPlainLine(c *Console, in *os.File, prompt, initial string) (string, error) {
	_, _ = io.WriteString(c.out, prompt)
	if in == nil {
		c.line("")
		return initial, nil
	}

	line, err := bufio.NewReader(in).ReadString('\n')
	line = strings.TrimRight(line, "\r\n")
	switch {
	case err != nil && line == "":
		return "", err
	case line == "":
		return initial, nil
	default:
		return line, nil
	}
}
