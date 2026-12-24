package app

import (
	"errors"
	"io"
	"os"
	"strconv"

	"github.com/ballisarium/caxxxd/internal/ui"
)

// ErrInterrupted is what a prompt returns when the user presses Ctrl+C.
var ErrInterrupted = errors.New("interrupted")

// ErrBack cancels a prompt while keeping the session running.
var ErrBack = ui.ErrBack

// errNoSuchChoice means the menu returned something that was never offered.
var errNoSuchChoice = errors.New("the menu returned an unknown option")

// Choice is one option in a menu. Detail is the quiet half of the row, Search is
// what typing looks through when the row does not show all of it, Apart starts a
// new group of rows, and Quiet marks a way out rather than a choice. Acts is for
// a row that does something at once: an Enter pressed too early to have seen the
// menu does not count there. Marks is for a row that Enter marks among others.
type Choice struct {
	Label  string
	Detail string
	Search string
	Apart  bool
	Quiet  bool
	Acts   bool
	Marks  bool
}

func (c Choice) item(id string) ui.MenuItem {
	return ui.MenuItem{ID: id, Label: c.Label, Detail: c.Detail, Search: c.Search, Apart: c.Apart, Quiet: c.Quiet, Acts: c.Acts, Marks: c.Marks}
}

// Prompter asks the user for one decision at a time.
//
// Everything caxxxd needs to know is either a line of text or a pick from a
// list, and a pick is made with the arrow keys. There is no letter shortcut
// anywhere in the flow, so no keyboard layout can leave a step unreachable —
// on a Cyrillic layout the D key reports "в", which is exactly the kind of
// thing a menu never has to care about.
type Prompter interface {
	// Text asks for one line. initial prefills the field; hint, when set, is
	// printed above the prompt.
	Text(question, hint, initial string) (string, error)

	// Choose shows a menu and returns the index that was picked. initial is
	// the option the cursor starts on.
	Choose(question string, choices []Choice, initial int) (int, error)
}

// pastePrompter is a Prompter whose menus can also be answered by pasting. The
// pasted text is returned instead of an index when there is any.
type pastePrompter interface {
	ChooseOrPaste(question string, choices []Choice, initial int, typing bool) (int, string, error)
}

// tablePrompter is a Prompter that asks for a table again in another shape when
// the window changes width. The rows and their order stay the same.
type tablePrompter interface {
	ChooseRow(layout func(width int) (string, []Choice), initial int) (int, error)
}

// filterThreshold is the menu size past which type-to-search is worth showing.
// The stream tables are the only lists that ever reach it.
const filterThreshold = 9

// filterable reports whether a menu of this many options will offer
// type-to-search, so a hint can promise it only when it is true.
func filterable(options int) bool { return options >= filterThreshold }

// menuHeight is the tallest a menu is allowed to be before it starts scrolling.
// A shorter terminal scrolls sooner.
const menuHeight = 16

// TerminalPrompter asks through the terminal with arrow-key menus and editable
// text fields. Both restore the terminal before returning an interruption.
type TerminalPrompter struct {
	console *ui.Console
	in      *os.File
}

// NewTerminalPrompter returns a Prompter styled to match console.
func NewTerminalPrompter(console *ui.Console) TerminalPrompter {
	return TerminalPrompter{console: console, in: os.Stdin}
}

// Text asks for one line of input.
func (p TerminalPrompter) Text(question, hint, initial string) (string, error) {
	p.console.Question(question, hint)
	value, err := p.console.ReadLine(p.in, "  "+p.console.Theme().Glow.Sprint("❯")+" ", initial)
	p.console.Blank()

	if err != nil {
		// The editor reports both Ctrl+C and a closed input as the end of it.
		if errors.Is(err, io.EOF) {
			return "", ErrInterrupted
		}
		return "", err
	}
	return value, nil
}

// Choose shows a menu of choices.
func (p TerminalPrompter) Choose(question string, choices []Choice, initial int) (int, error) {
	return p.choose(choices, initial, func(items []ui.MenuItem, selected string) (string, error) {
		return p.console.SelectItems(p.in, question, items, selected, menuHeight, filterable(len(items)))
	})
}

// ChooseOrPaste shows a menu of choices that pasted text answers as well, and with
// typing the first character typed.
func (p TerminalPrompter) ChooseOrPaste(question string, choices []Choice, initial int, typing bool) (int, string, error) {
	picked, err := p.choose(choices, initial, func(items []ui.MenuItem, selected string) (string, error) {
		return p.console.SelectOrPaste(p.in, question, items, selected, menuHeight, typing)
	})
	var pasted *ui.ErrPasted
	if errors.As(err, &pasted) {
		return 0, pasted.Text, nil
	}
	return picked, "", err
}

// ChooseRow shows a menu that is a table.
func (p TerminalPrompter) ChooseRow(layout func(width int) (string, []Choice), initial int) (int, error) {
	_, choices := layout(p.console.Width())
	return p.choose(choices, initial, func(items []ui.MenuItem, selected string) (string, error) {
		return p.console.SelectTable(p.in, func(width int) (string, []ui.MenuItem) {
			question, choices := layout(width)
			return question, menuItems(choices)
		}, selected, menuHeight, filterable(len(items)))
	})
}

func menuItems(choices []Choice) []ui.MenuItem {
	items := make([]ui.MenuItem, len(choices))
	for i, choice := range choices {
		items[i] = choice.item(strconv.Itoa(i))
	}
	return items
}

func (p TerminalPrompter) choose(choices []Choice, initial int, ask func([]ui.MenuItem, string) (string, error)) (int, error) {
	if len(choices) == 0 {
		return 0, errNoSuchChoice
	}
	if initial < 0 || initial >= len(choices) {
		initial = 0
	}

	key, err := ask(menuItems(choices), strconv.Itoa(initial))
	p.console.Blank()
	if errors.Is(err, ErrBack) {
		for i, choice := range choices {
			if choice.Label == backChoice.Label {
				return i, nil
			}
		}
		return 0, ErrBack
	}
	if errors.Is(err, io.EOF) {
		return 0, ErrInterrupted
	}
	if err != nil {
		return 0, err
	}
	selected, err := strconv.Atoi(key)
	if err != nil || selected < 0 || selected >= len(choices) {
		return 0, errNoSuchChoice
	}
	return selected, nil
}

func (p TerminalPrompter) ChooseLive(question string, choices func() ([]LiveChoice, error), initial string) (string, error) {
	items := func() ([]ui.MenuItem, error) {
		rows, err := choices()
		if err != nil {
			return nil, err
		}
		menu := make([]ui.MenuItem, len(rows))
		for i, row := range rows {
			menu[i] = row.item(row.Key)
		}
		return menu, nil
	}
	selected, err := p.console.SelectLive(p.in, question, items, initial, menuHeight, true)
	p.console.Blank()
	if errors.Is(err, ErrBack) {
		rows, readErr := choices()
		if readErr != nil {
			return "", readErr
		}
		for _, row := range rows {
			if row.Label == backChoice.Label {
				return row.Key, nil
			}
		}
	}
	if errors.Is(err, io.EOF) {
		return "", ErrInterrupted
	}
	return selected, err
}

// backChoice is the row every menu that can go back ends with.
var backChoice = Choice{Label: "‹ Back", Apart: true, Quiet: true}

// quitChoice leaves caxxxd.
var quitChoice = Choice{Label: "Quit", Quiet: true}
