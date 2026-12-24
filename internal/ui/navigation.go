package ui

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"os"
	"strings"
	"time"
)

// ErrBack cancels the current prompt without ending the session.
var ErrBack = errors.New("back requested")

// promptReader distinguishes a standalone Esc from CSI/SS3 keys and paste.
// No background reader survives the prompt and consumes the next screen's input.
type promptReader struct {
	in       *os.File
	reader   *bufio.Reader
	paste    bool
	sequence string
}

// promptReader reads keys for one prompt. The first one starts with what was
// typed before there was anything to answer.
func (c *Console) promptReader(in *os.File) *promptReader {
	keys := io.MultiReader(bytes.NewReader(c.typed), in)
	c.typed = nil
	return &promptReader{in: in, reader: bufio.NewReader(interruptReader{keys})}
}

func (r *promptReader) Read(p []byte) (int, error) {
	n := 0
	for n < len(p) {
		key, err := r.reader.ReadByte()
		if err != nil {
			return n, err
		}
		if key == '\x1b' && !r.paste {
			ready, err := waitPromptInput(r.in, r.reader, 100)
			if err != nil {
				return 0, err
			}
			if !ready {
				return 0, ErrBack
			}
			next, err := r.reader.Peek(1)
			if err != nil {
				return 0, err
			}
			if next[0] == '\x1b' {
				return 0, ErrBack
			}
		}
		if key == '\x1b' {
			r.sequence = "\x1b"
		} else if r.sequence != "" {
			r.sequence += string(key)
			switch r.sequence {
			case "\x1b[200~":
				r.paste = true
				r.sequence = ""
			case "\x1b[201~":
				r.paste = false
				r.sequence = ""
			default:
				if !strings.HasPrefix("\x1b[200~", r.sequence) && !strings.HasPrefix("\x1b[201~", r.sequence) {
					r.sequence = ""
				}
			}
		}
		p[n] = key
		n++
		if r.reader.Buffered() == 0 {
			break
		}
	}
	return n, nil
}

func waitPromptInput(in *os.File, reader *bufio.Reader, timeout int) (bool, error) {
	if reader.Buffered() > 0 {
		return true, nil
	}
	return waitReadable(in, time.Duration(timeout)*time.Millisecond)
}
