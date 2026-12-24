package ui

import (
	"bytes"
	"errors"
	"io"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/term"
)

// ErrBack cancels the current prompt without ending the session.
var ErrBack = errors.New("back requested")

// Keys that are not characters.
const (
	keyUp rune = -1 - iota
	keyDown
	keyLeft
	keyRight
	keyWordLeft
	keyWordRight
	keyHome
	keyEnd
	keyPageUp
	keyPageDown
	keyDelete
	keyDeleteWord
	keyEscape
	keyPasteStart
	keyPasteEnd
	keyUnknown
)

// numberedKeys are the keys that end in a tilde.
var numberedKeys = map[string]rune{
	"1": keyHome, "7": keyHome, "4": keyEnd, "8": keyEnd,
	"3": keyDelete, "5": keyPageUp, "6": keyPageDown,
	"200": keyPasteStart, "201": keyPasteEnd,
}

// escapeWait is how long after an Esc the rest of a key may still arrive. An
// arrow starts with the same byte.
const escapeWait = 100 * time.Millisecond

// promptTick is how often a waiting prompt looks at anything but the keyboard:
// a window that changed size, or the end of the program.
const promptTick = 250 * time.Millisecond

// promptKeys reads the keyboard for one prompt. It never waits in another
// goroutine, which could take keys that were meant for the next screen.
type promptKeys struct {
	console *Console
	in      *os.File
	// arrived is what has been read and not been taken yet.
	arrived []byte
	pasting bool
}

// openPrompt hands the keyboard over to one prompt, together with what was typed
// before there was anything to answer. The prompt has to be closed.
func (c *Console) openPrompt(in *os.File) (*promptKeys, error) {
	if term.IsTerminal(int(in.Fd())) {
		if err := c.takeInput(in, false, rawInput); err != nil {
			return nil, err
		}
		c.setRaw(true)
	}
	c.setMode("\x1b[?2004h")
	keys := &promptKeys{console: c, in: in, arrived: c.typed}
	c.typed = nil
	return keys, nil
}

// close gives the terminal back. Bracketed paste is a mode of the terminal and
// not of the descriptor: left on, it would follow caxxxd out and into the shell.
func (k *promptKeys) close() {
	k.console.setMode("\x1b[?2004l")
	k.console.giveBackInput()
	k.console.setRaw(false)
}

// ready waits until a key has arrived, for no longer than wait.
func (k *promptKeys) ready(wait time.Duration) (bool, error) {
	if len(k.arrived) == 0 {
		if err := k.read(wait); err != nil {
			return false, err
		}
	}
	// Ctrl+C counts from wherever it is, in the middle of a paste or after half
	// a key, and whatever came with it does not.
	if bytes.IndexByte(k.arrived, '\x03') >= 0 {
		return false, io.EOF
	}
	return len(k.arrived) > 0, nil
}

// read adds what arrives within wait.
func (k *promptKeys) read(wait time.Duration) error {
	if k.console.closed() {
		return ErrClosed
	}
	ready, err := waitReadable(k.in, wait)
	if err != nil || !ready {
		return err
	}
	chunk := make([]byte, 1024)
	n, err := k.in.Read(chunk)
	if n == 0 && err != nil {
		return err
	}
	// A slow terminal may answer what it was asked after it was given up on.
	// Nobody typed that.
	k.arrived = append(k.arrived, backgroundReply.ReplaceAll(chunk[:n], nil)...)
	return nil
}

// next takes one key, and waits for the rest of it when only a part is there.
func (k *promptKeys) next() (rune, error) {
	for {
		if key, size := decodeKey(k.arrived); size > 0 {
			k.arrived = k.arrived[size:]
			switch key {
			case keyPasteStart:
				k.pasting = true
			case keyPasteEnd:
				k.pasting = false
			}
			return key, nil
		}

		held, wait := len(k.arrived), promptTick
		alone := held == 1 && k.arrived[0] == '\x1b' && !k.pasting
		if alone {
			wait = escapeWait
		}
		if err := k.read(wait); err != nil {
			return 0, err
		}
		if _, err := k.ready(0); err != nil {
			return 0, err
		}
		if alone && len(k.arrived) == held {
			k.arrived = nil
			return keyEscape, nil
		}
	}
}

// decodeKey reads the first key of what has arrived and how many bytes it took,
// which is none while a part of it is missing.
func decodeKey(arrived []byte) (rune, int) {
	if len(arrived) == 0 {
		return 0, 0
	}
	if arrived[0] != '\x1b' {
		if !utf8.FullRune(arrived) {
			return 0, 0
		}
		key, size := utf8.DecodeRune(arrived)
		if key == utf8.RuneError && size == 1 {
			key = keyUnknown
		}
		return key, size
	}
	if len(arrived) == 1 {
		return 0, 0
	}

	switch arrived[1] {
	case '\x1b':
		return keyEscape, 1
	case '[':
		return decodeSequence(arrived)
	case 'O':
		if len(arrived) < 3 {
			return 0, 0
		}
		return sequenceKey(string(arrived[2])), 3
	case 'b':
		return keyWordLeft, 2
	case 'f':
		return keyWordRight, 2
	case '\x7f', '\b':
		return keyDeleteWord, 2
	}
	// Option with a key that means nothing here.
	if !utf8.FullRune(arrived[1:]) {
		return 0, 0
	}
	_, size := utf8.DecodeRune(arrived[1:])
	return keyUnknown, 1 + size
}

// decodeSequence reads a key that is spelled out: "ESC [", numbers, and a letter
// or a tilde at the end. Anything else in between ends what was no key.
func decodeSequence(arrived []byte) (rune, int) {
	const longest = 32
	for index := 2; index < len(arrived); index++ {
		switch letter := arrived[index]; {
		case letter < ' ' || letter > '~' || index > longest:
			return keyUnknown, index
		case letter >= '@':
			return sequenceKey(string(arrived[2 : index+1])), index + 1
		}
	}
	return 0, 0
}

// sequenceKey names a key by its last letter. The numbers before it say which
// one a tilde stands for, and after a semicolon what was held down with it.
func sequenceKey(sequence string) rune {
	last := len(sequence) - 1
	number, held, _ := strings.Cut(sequence[:last], ";")
	// Option and Control.
	byWord := held == "3" || held == "5"

	switch sequence[last] {
	case 'A':
		return keyUp
	case 'B':
		return keyDown
	case 'C':
		if byWord {
			return keyWordRight
		}
		return keyRight
	case 'D':
		if byWord {
			return keyWordLeft
		}
		return keyLeft
	case 'H':
		return keyHome
	case 'F':
		return keyEnd
	case '~':
		if key, known := numberedKeys[number]; known {
			return key
		}
	}
	return keyUnknown
}
