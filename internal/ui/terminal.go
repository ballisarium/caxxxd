package ui

import (
	"context"
	"errors"
	"io"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/unix"
	"golang.org/x/term"
)

// ErrClosed ends a prompt that nobody is going to answer: the context of the
// console was cancelled, or the terminal has been given back.
var ErrClosed = errors.New("the terminal was closed")

// terminalModes is what this program has changed about the terminal. It lives
// apart from the prompts, because a signal can end the program while one of them
// is still waiting.
type terminalModes struct {
	mutex sync.Mutex
	// in is the terminal whose line settings are changed, and before what they
	// were. Without a change there is none.
	in     *os.File
	before *term.State
	// flush drops what was typed before the settings go back.
	flush    bool
	restored bool
}

// undo puts the line settings back. The caller holds the mutex.
func (m *terminalModes) undo() {
	if m.in == nil {
		return
	}
	descriptor := int(m.in.Fd())
	if m.flush {
		_ = unix.IoctlSetPointerInt(descriptor, unix.TIOCFLUSH, unix.TCIFLUSH)
	}
	_ = term.Restore(descriptor, m.before)
	m.in, m.before, m.flush = nil, nil, false
}

// takeInput changes the line settings of the terminal until giveBackInput.
func (c *Console) takeInput(in *os.File, flush bool, change func(descriptor int) error) error {
	c.modes.mutex.Lock()
	defer c.modes.mutex.Unlock()

	if c.modes.restored {
		return ErrClosed
	}
	before, err := term.GetState(int(in.Fd()))
	if err != nil {
		return err
	}
	if err := change(int(in.Fd())); err != nil {
		return err
	}
	c.modes.in, c.modes.before, c.modes.flush = in, before, flush
	return nil
}

func (c *Console) giveBackInput() {
	c.modes.mutex.Lock()
	defer c.modes.mutex.Unlock()
	c.modes.undo()
}

// setMode switches a mode of the screen, unless the terminal is no longer ours.
func (c *Console) setMode(code string) {
	c.modes.mutex.Lock()
	defer c.modes.mutex.Unlock()
	if c.clears && !c.modes.restored {
		_, _ = io.WriteString(c.terminal, code)
	}
}

// Restore gives the terminal back as it was found: its line settings, the cursor,
// and bracketed paste, which nothing about exiting turns off. It is deferred by
// the program's entry point, and can be called from any goroutine and at any
// moment, such as by a signal handler while a menu is waiting. That menu then
// returns ErrClosed, and nothing changes the terminal any more.
func (c *Console) Restore() {
	c.modes.mutex.Lock()
	defer c.modes.mutex.Unlock()
	if c.modes.restored {
		return
	}
	c.modes.restored = true
	c.modes.undo()
	if c.clears {
		_, _ = io.WriteString(c.terminal, "\x1b[?25h\x1b[?2004l")
	}
}

// SetContext makes every menu and text field return ErrClosed once ctx is
// cancelled, within a quarter of a second. It is for the entry point, before the
// first of them.
func (c *Console) SetContext(ctx context.Context) { c.ctx = ctx }

// closed reports whether prompts have to end.
func (c *Console) closed() bool {
	if c.ctx != nil && c.ctx.Err() != nil {
		return true
	}
	c.modes.mutex.Lock()
	defer c.modes.mutex.Unlock()
	return c.modes.restored
}

// rawInput hands over every key as it is pressed, Ctrl+C included.
func rawInput(descriptor int) error {
	_, err := term.MakeRaw(descriptor)
	return err
}

// silentInput shows and collects nothing, and leaves Ctrl+C the one key that
// still does something. Suspending would stop this program and not the download,
// which runs in a process group of its own.
func silentInput(descriptor int) error {
	settings, err := unix.IoctlGetTermios(descriptor, unix.TIOCGETA)
	if err != nil {
		return err
	}
	const disabled = 0xff
	settings.Lflag &^= unix.ECHO | unix.ECHONL | unix.ICANON | unix.IEXTEN
	// Ctrl+C would also throw away the part of a frame that is still on its way out.
	settings.Lflag |= unix.NOFLSH
	settings.Iflag &^= unix.IXON
	settings.Cc[unix.VSUSP], settings.Cc[unix.VQUIT] = disabled, disabled
	settings.Cc[unix.VMIN], settings.Cc[unix.VTIME] = 1, 0
	return unix.IoctlSetTermios(descriptor, unix.TIOCSETA, settings)
}

// backgroundWait is how long a terminal gets to say what colour it is drawn on.
// It also has to answer a question every terminal knows, so one that ignores the
// first is not waited for.
const backgroundWait = 250 * time.Millisecond

// MatchTerminal fits the colours to the terminal: how many it can show, and
// whether its background is light or dark. It honours NO_COLOR. Colour is for a
// screen: redirected into a file or a pipe, the same run should read as plain
// text rather than as a transcript peppered with escape codes.
//
// in is also the keyboard that a spinner and a download keep to themselves.
func (c *Console) MatchTerminal(in *os.File) {
	c.keyboard = in
	depth := NoColor
	if c.clears {
		depth = colorDepth(os.LookupEnv)
	}
	background := BackgroundUnknown
	if depth != NoColor {
		if background = c.askBackground(in); background == BackgroundUnknown {
			background = namedBackground(os.Getenv("COLORFGBG"))
		}
	}
	c.SetTheme(NewTheme(depth, background))
}

// colorDepth reads what the environment says about the terminal. Terminal.app
// before macOS 26 has 256 colours and takes the codes of any other for
// attributes, so a terminal has to claim more to be sent more.
func colorDepth(lookup func(string) (string, bool)) ColorDepth {
	if _, quiet := lookup("NO_COLOR"); quiet {
		return NoColor
	}
	value := func(name string) string {
		text, _ := lookup(name)
		return strings.ToLower(text)
	}

	name := value("TERM")
	if name == "" || name == "dumb" {
		return NoColor
	}
	if claimed := value("COLORTERM"); claimed == "truecolor" || claimed == "24bit" {
		return TrueColor
	}
	if slices.Contains([]string{"iterm.app", "wezterm", "ghostty", "warpterminal", "vscode"}, value("TERM_PROGRAM")) {
		return TrueColor
	}
	for _, capable := range []string{"direct", "kitty", "ghostty", "alacritty", "wezterm"} {
		if strings.Contains(name, capable) {
			return TrueColor
		}
	}
	if strings.Contains(name, "256color") {
		return Colors256
	}
	return Colors16
}

// namedBackground reads COLORFGBG, which some terminals set to the numbers of
// their text and background colours.
func namedBackground(value string) Background {
	number, err := strconv.Atoi(value[strings.LastIndex(value, ";")+1:])
	switch {
	case err != nil:
		return BackgroundUnknown
	case number == 7 || number == 15:
		return BackgroundLight
	default:
		return BackgroundDark
	}
}

var (
	backgroundReply = regexp.MustCompile(`\x1b\]11;rgba?:([0-9a-fA-F]{1,4})/([0-9a-fA-F]{1,4})/([0-9a-fA-F]{1,4})[^\x07\x1b]*(?:\x07|\x1b\\)`)
	attributesReply = regexp.MustCompile(`\x1b\[\?[0-9;]*c`)
)

// askBackground asks the terminal for the colour it draws on. Keys that were
// pressed meanwhile are kept for the first prompt.
func (c *Console) askBackground(in *os.File) Background {
	if in == nil || !term.IsTerminal(int(in.Fd())) {
		return BackgroundUnknown
	}
	if err := c.takeInput(in, false, rawInput); err != nil {
		return BackgroundUnknown
	}
	defer c.giveBackInput()

	if _, err := io.WriteString(c.out, "\x1b]11;?\x1b\\\x1b[c"); err != nil {
		return BackgroundUnknown
	}

	var answer []byte
	buffer := make([]byte, 256)
	for deadline := time.Now().Add(backgroundWait); !attributesReply.Match(answer); {
		ready, err := waitReadable(in, time.Until(deadline))
		if err != nil || !ready {
			break
		}
		n, err := in.Read(buffer)
		if err != nil || n == 0 {
			break
		}
		answer = append(answer, buffer[:n]...)
	}

	background := parseBackground(answer)
	c.typed = attributesReply.ReplaceAll(backgroundReply.ReplaceAll(answer, nil), nil)
	return background
}

func parseBackground(answer []byte) Background {
	channels := backgroundReply.FindSubmatch(answer)
	if channels == nil {
		return BackgroundUnknown
	}
	var level [3]float64
	for index, channel := range channels[1:] {
		value, err := strconv.ParseUint(string(channel), 16, 16)
		if err != nil {
			return BackgroundUnknown
		}
		level[index] = float64(value) / float64(uint64(1)<<(4*len(channel))-1)
	}
	if 0.299*level[0]+0.587*level[1]+0.114*level[2] > 0.5 {
		return BackgroundLight
	}
	return BackgroundDark
}

// waitReadable waits until there is something to read.
func waitReadable(in *os.File, timeout time.Duration) (bool, error) {
	ready, err := waitForAny(timeout, in)
	return ready == in, err
}

// waitForAny returns the first of files that has something to read, or nil when
// none has in time.
//
// Not poll: on macOS it refuses /dev/tty, which is what standard input is when a
// script hands the terminal over with "caxxxd </dev/tty".
func waitForAny(timeout time.Duration, files ...*os.File) (*os.File, error) {
	deadline := time.Now().Add(timeout)
	for {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return nil, nil
		}
		var readable unix.FdSet
		highest := 0
		for _, file := range files {
			readable.Set(int(file.Fd()))
			highest = max(highest, int(file.Fd()))
		}
		wait := unix.NsecToTimeval(remaining.Nanoseconds())
		ready, err := unix.Select(highest+1, &readable, nil, nil, &wait)
		if err == unix.EINTR {
			continue
		}
		if err != nil || ready == 0 {
			return nil, err
		}
		for _, file := range files {
			if readable.IsSet(int(file.Fd())) {
				return file, nil
			}
		}
	}
}
