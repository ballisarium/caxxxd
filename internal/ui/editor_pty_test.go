package ui

import (
	"errors"
	"io"
	"os"
	"reflect"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/creack/pty"
	"golang.org/x/term"
)

// The line editor only exists on a real terminal: raw mode, escape sequences,
// bracketed paste. A buffer cannot exercise any of that, so these tests give
// it an actual pty and type into it.

// editorRun is one ReadLine running against a pty, with the keyboard on one
// end and everything it drew collected at the other.
type editorRun struct {
	t      *testing.T
	master *os.File
	result chan lineResult
	// read is closed once everything drawn has been collected.
	read chan struct{}

	mutex sync.Mutex
	drawn strings.Builder
}

type lineResult struct {
	line     string
	err      error
	restored bool
}

func startReadLine(t *testing.T, prompt, initial string) *editorRun {
	t.Helper()
	return startTerminalPrompt(t, func(console *Console, in *os.File) (string, error) {
		return console.ReadLine(in, prompt, initial)
	})
}

func startTerminalPrompt(t *testing.T, prompt func(*Console, *os.File) (string, error)) *editorRun {
	t.Helper()

	master, slave, err := pty.Open()
	if err != nil {
		t.Skipf("no pty available: %v", err)
	}
	// A freshly opened pty reports no size at all, which is not what a
	// terminal someone is typing into looks like.
	if err := pty.Setsize(master, &pty.Winsize{Rows: 24, Cols: 100}); err != nil {
		t.Fatalf("size the terminal: %v", err)
	}

	console := NewConsole(slave)
	console.SetWidth(80)
	before, err := term.GetState(int(slave.Fd()))
	if err != nil {
		t.Fatal(err)
	}

	run := &editorRun{t: t, master: master, result: make(chan lineResult, 1), read: make(chan struct{})}

	// The pty has a finite buffer, so what the editor draws has to be read as
	// it is written or the editor would block against a full pipe.
	go func() {
		defer close(run.read)
		buffer := make([]byte, 4096)
		for {
			read, err := master.Read(buffer)
			if read > 0 {
				run.mutex.Lock()
				run.drawn.Write(buffer[:read])
				run.mutex.Unlock()
			}
			if err != nil {
				return
			}
		}
	}()

	go func() {
		line, err := prompt(console, slave)
		after, stateErr := term.GetState(int(slave.Fd()))
		run.result <- lineResult{line: line, err: err, restored: stateErr == nil && reflect.DeepEqual(before, after)}
		_ = slave.Close()
	}()

	t.Cleanup(func() { _ = master.Close() })
	return run
}

// output is everything the editor has drawn so far.
func (r *editorRun) output() string {
	r.mutex.Lock()
	defer r.mutex.Unlock()
	return r.drawn.String()
}

// waitFor blocks until the editor has drawn text, so keys are only sent once
// there is something listening for them.
func (r *editorRun) waitFor(text string) {
	r.t.Helper()

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if strings.Contains(r.output(), text) {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	r.t.Fatalf("the editor never drew %q, it drew:\n%q", text, r.output())
}

func (r *editorRun) send(keys string) {
	r.t.Helper()
	if _, err := io.WriteString(r.master, keys); err != nil {
		r.t.Fatalf("write to the terminal: %v", err)
	}
}

// resize changes the window, and waits for the screen to be drawn again.
func (r *editorRun) resize(rows, columns uint16) {
	r.t.Helper()
	screens := strings.Count(r.output(), "\x1b[2J")
	if err := pty.Setsize(r.master, &pty.Winsize{Rows: rows, Cols: columns}); err != nil {
		r.t.Fatalf("resize the terminal: %v", err)
	}
	// The kernel signals the window's own programs, and to it the test is not
	// one of them.
	if err := syscall.Kill(os.Getpid(), syscall.SIGWINCH); err != nil {
		r.t.Fatalf("signal the new size: %v", err)
	}
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if strings.Count(r.output(), "\x1b[2J") > screens {
			return
		}
	}
	r.t.Fatalf("the screen was not drawn again for its new size, it drew:\n%q", r.output())
}

// requireFits checks the last screen: what it says, and that no line of it is
// too wide for the window.
func (r *editorRun) requireFits(columns int, fragments ...string) {
	r.t.Helper()
	output := r.output()
	screen := output[strings.LastIndex(output, "\x1b[2J"):]
	for _, fragment := range fragments {
		if !strings.Contains(screen, fragment) {
			r.t.Fatalf("the resized screen lost %q:\n%q", fragment, screen)
		}
	}
	for _, line := range strings.FieldsFunc(screen, func(r rune) bool { return r == '\r' || r == '\n' }) {
		if width := visibleWidth(controlCodes.ReplaceAllString(line, "")); width >= columns {
			r.t.Fatalf("a line is %d columns wide in a window of %d: %q", width, columns, line)
		}
	}
}

// controlCodes are the sequences that move or clear rather than colour.
var controlCodes = regexp.MustCompile("\x1b\\[[?0-9;]*[A-Za-ln-z]")

// finish presses Enter and reports what ReadLine returned, once everything it
// drew can be looked at.
func (r *editorRun) finish() (string, error) {
	r.t.Helper()
	r.send("\r")

	select {
	case result := <-r.result:
		select {
		case <-r.read:
		case <-time.After(5 * time.Second):
			r.t.Fatal("the terminal never closed")
		}
		if !result.restored {
			r.t.Fatal("prompt did not restore terminal settings")
		}
		return result.line, result.err
	case <-time.After(5 * time.Second):
		r.t.Fatal("ReadLine never returned")
		return "", nil
	}
}

func TestTypedTextIsReturned(t *testing.T) {
	run := startReadLine(t, "▸ Paste a media URL: ", "")
	run.waitFor("Paste a media URL")

	run.send("https://example.test/clip")
	run.waitFor("example.test/clip")

	line, err := run.finish()
	if err != nil {
		t.Fatalf("ReadLine() = %v", err)
	}
	if line != "https://example.test/clip" {
		t.Fatalf("ReadLine() = %q", line)
	}
}

func TestTheScreenAboveATypedLineFollowsTheWindow(t *testing.T) {
	run := startTerminalPrompt(t, func(console *Console, in *os.File) (string, error) {
		console.widthPinned = false
		if err := pty.Setsize(in, &pty.Winsize{Rows: 24, Cols: 45}); err != nil {
			return "", err
		}
		console.SetSteps("Link", "Media", "Format", "Review", "Download")
		console.Screen()
		console.Step(1)
		console.Heading("Paste a media URL", "One item per link")
		return console.ReadLine(in, "❯ ", "https://example.test/")
	})
	run.waitFor("https://example.test/")
	run.send("clip")
	run.waitFor("clip")

	run.resize(24, 100)
	run.send("-one")
	line, err := run.finish()
	if err != nil || line != "https://example.test/clip-one" {
		t.Fatalf("ReadLine() = (%q, %v), want what was typed before and after the resize", line, err)
	}
	run.requireFits(100, "Download", "Paste a media URL", "Clear   ", "https://example.test/clip")
	if screen := run.output(); strings.Contains(screen[strings.LastIndex(screen, "\x1b[2J"):], "1/5") {
		t.Fatalf("the narrow step bar outlived the narrow window:\n%q", screen)
	}
}

func TestAPastedLineIsAnAnswerAndNotAnError(t *testing.T) {
	// Pasting a URL is how caxxxd is normally used.
	run := startReadLine(t, "▸ Paste a media URL: ", "")
	run.waitFor("Paste a media URL")

	run.send("\x1b[200~https://www.youtube.com/watch?v=abc123\x1b[201~")
	run.waitFor("watch?v=abc123")

	line, err := run.finish()
	if err != nil {
		t.Fatalf("a pasted line came back as an error: %v", err)
	}
	if line != "https://www.youtube.com/watch?v=abc123" {
		t.Fatalf("ReadLine() = %q", line)
	}
}

func TestThePrefillIsEditable(t *testing.T) {
	run := startReadLine(t, "▸ Download folder: ", "~/Downloads/caxxxd")
	run.waitFor("~/Downloads/caxxxd")

	// The cursor sits after the prefill, so backspaces eat into it.
	run.send(strings.Repeat("\x7f", len("caxxxd")))
	run.send("Movies")
	run.waitFor("Movies")

	line, err := run.finish()
	if err != nil {
		t.Fatalf("ReadLine() = %v", err)
	}
	if line != "~/Downloads/Movies" {
		t.Fatalf("ReadLine() = %q, want the edited prefill", line)
	}
}

func TestAPasteReplacesAnUntouchedPrefill(t *testing.T) {
	for _, test := range []struct{ typed, want string }{
		{"\x1b[200~https://b.test/2\x1b[201~", "https://b.test/2"},
		// Moving the cursor says where the paste belongs.
		{"\x1b[D\x1b[C\x1b[200~?page=2\x1b[201~", "https://a.test/1?page=2"},
	} {
		run := startReadLine(t, "▸ ", "https://a.test/1")
		run.waitFor("https://a.test/1")
		run.send(test.typed)
		if line, err := run.finish(); err != nil || line != test.want {
			t.Fatalf("%q gave (%q, %v), want %q", test.typed, line, err, test.want)
		}
	}
}

func TestCtrlWDeletesBackToWhitespace(t *testing.T) {
	// A word here is what a terminal means by one: text back to the previous
	// space. On a path without spaces that is the whole path, which is worth
	// knowing rather than guessing at.
	run := startReadLine(t, "▸ Paste a media URL: ", "one two three")
	run.waitFor("one two three")

	run.send("\x17")

	line, err := run.finish()
	if err != nil {
		t.Fatalf("ReadLine() = %v", err)
	}
	if line != "one two " {
		t.Fatalf("ReadLine() = %q, want the last word gone", line)
	}
}

func TestCtrlUClearsTheWholeLine(t *testing.T) {
	run := startReadLine(t, "▸ Paste a media URL: ", "https://example.test/the-wrong-one")
	run.waitFor("the-wrong-one")

	run.send("\x15")
	run.send("https://example.test/right")
	run.waitFor("example.test/right")

	line, err := run.finish()
	if err != nil {
		t.Fatalf("ReadLine() = %v", err)
	}
	if line != "https://example.test/right" {
		t.Fatalf("ReadLine() = %q, want only what was typed after Ctrl+U", line)
	}
}

func TestTheCursorMovesByWholeWordsAndCharacters(t *testing.T) {
	tests := []struct{ initial, keys, want string }{
		{"one two", "\x1b\x7fX", "one X"},
		{"one two", "\x1bbX", "one Xtwo"},
		{"one two", "\x01\x1bfX", "oneX two"},
		{"one two", "\x1b[D\x15X", "X"},
		{"~/音楽/映画", "\x1b[D\x7fX", "~/音楽/X画"},
		{"trip 👩‍👩‍👧", "\x7fX", "trip X"},
		{"cafe\u0301", "\x7fX", "cafX"},
		{"שלום", "\x1b[D\x7fX", "שלXם"},
	}
	for _, test := range tests {
		run := startReadLine(t, "Prompt: ", test.initial)
		run.waitFor("Prompt")
		run.send(test.keys)
		if line, err := run.finish(); err != nil || line != test.want {
			t.Errorf("%q and then %q gave (%q, %v), want %q", test.initial, test.keys, line, err, test.want)
		}
	}
}

func TestALongLinkStaysOnOneRow(t *testing.T) {
	link := "https://example.test/watch?list=" + strings.Repeat("0123456789", 60) + "&end=here"
	run := startReadLine(t, "❯ ", "")
	run.waitFor("❯ ")
	run.send("\x1b[200~" + link + "\x1b[201~")
	run.waitFor("end=here")
	run.send("\x01")
	run.waitFor("https://example.test/watch")
	line, err := run.finish()
	if err != nil || line != link {
		t.Fatalf("ReadLine() = (%q, %v), want all of the link", line, err)
	}
	for _, row := range strings.FieldsFunc(run.output(), func(r rune) bool { return r == '\r' || r == '\n' }) {
		row = strings.NewReplacer("\x1b7", "", "\x1b8", "").Replace(controlCodes.ReplaceAllString(row, ""))
		if width := visibleWidth(row); width > 80 {
			t.Fatalf("a row is %d columns wide: %q", width, row)
		}
	}
}

func TestEnterOnAPrefillAcceptsIt(t *testing.T) {
	run := startReadLine(t, "▸ Download folder: ", "~/Movies")
	run.waitFor("~/Movies")

	line, err := run.finish()
	if err != nil {
		t.Fatalf("ReadLine() = %v", err)
	}
	if line != "~/Movies" {
		t.Fatalf("ReadLine() = %q", line)
	}
}

func TestCtrlCEndsTheEditor(t *testing.T) {
	run := startReadLine(t, "▸ Paste a media URL: ", "")
	run.waitFor("Paste a media URL")

	run.send("\x03")

	select {
	case result := <-run.result:
		// io.EOF is what the caller turns into "the user left".
		if !result.restored {
			t.Fatal("Ctrl+C did not restore terminal settings")
		}
		if !errors.Is(result.err, io.EOF) {
			t.Fatalf("Ctrl+C returned %v, want io.EOF", result.err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Ctrl+C did not end the editor")
	}
}

func TestCtrlCAfterEscapeEndsTheEditor(t *testing.T) {
	run := startReadLine(t, "▸ Paste a media URL: ", "")
	run.waitFor("Paste a media URL")

	// Escape leaves the key decoder waiting for more bytes. Ctrl+C must
	// still interrupt, even when it arrives in the same terminal read.
	run.send("\x1b\x03")
	select {
	case result := <-run.result:
		if !result.restored {
			t.Fatal("Ctrl+C after Escape did not restore terminal settings")
		}
		if !errors.Is(result.err, io.EOF) {
			t.Fatalf("Ctrl+C after Escape returned %v, want io.EOF", result.err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Ctrl+C after Escape did not end the editor")
	}
}

func TestBracketedPasteIsTurnedOffOnTheWayOut(t *testing.T) {
	// It is a mode set on the terminal, not on the file descriptor, so
	// restoring the descriptor does not turn it off. Left on, it follows
	// caxxxd out into the shell.
	run := startReadLine(t, "▸ Paste a media URL: ", "")
	run.waitFor("Paste a media URL")

	if _, err := run.finish(); err != nil {
		t.Fatalf("ReadLine() = %v", err)
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if strings.Contains(run.output(), "\x1b[?2004l") {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("bracketed paste was left enabled:\n%q", run.output())
}

func TestAPasteOfSeveralLinesStaysInTheField(t *testing.T) {
	run := startTerminalPrompt(t, func(console *Console, in *os.File) (string, error) {
		return console.ReadLine(in, "> ", "")
	})
	run.waitFor("Confirm")
	run.send("\x1b[200~https://a.test/1\r\nhttps://b.test/2\x1b[201~")
	run.waitFor("https://b.test/2")
	line, err := run.finish()
	if err != nil || line != "https://a.test/1 https://b.test/2" {
		t.Fatalf("the field returned (%q, %v), want both lines", line, err)
	}
}
