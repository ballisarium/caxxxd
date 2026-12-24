package ui

import (
	"io"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
	"golang.org/x/term"
)

// backgroundWait is how long a terminal gets to say what colour it is drawn on.
// It also has to answer a question every terminal knows, so one that ignores the
// first is not waited for.
const backgroundWait = 250 * time.Millisecond

// MatchTerminal fits the colours to the terminal: how many it can show, and
// whether its background is light or dark. It honours NO_COLOR. Colour is for a
// screen: redirected into a file or a pipe, the same run should read as plain
// text rather than as a transcript peppered with escape codes.
func (c *Console) MatchTerminal(in *os.File) {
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
	state, err := term.MakeRaw(int(in.Fd()))
	if err != nil {
		return BackgroundUnknown
	}
	defer term.Restore(int(in.Fd()), state)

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
//
// Not poll: on macOS it refuses /dev/tty, which is what standard input is when a
// script hands the terminal over with "caxxxd </dev/tty".
func waitReadable(in *os.File, timeout time.Duration) (bool, error) {
	descriptor := int(in.Fd())
	deadline := time.Now().Add(timeout)
	for {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return false, nil
		}
		var readable unix.FdSet
		readable.Set(descriptor)
		wait := unix.NsecToTimeval(remaining.Nanoseconds())
		ready, err := unix.Select(descriptor+1, &readable, nil, nil, &wait)
		if err == unix.EINTR {
			continue
		}
		return ready > 0, err
	}
}
