package ui

import (
	"math"
	"os"
	"strings"
	"testing"
	"time"
)

func contrast(first, second string) float64 {
	luminance := func(hex string) float64 {
		red, green, blue := hexRGB(hex)
		linear := func(value int) float64 {
			share := float64(value) / 255
			if share <= 0.04045 {
				return share / 12.92
			}
			return math.Pow((share+0.055)/1.055, 2.4)
		}
		return 0.2126*linear(red) + 0.7152*linear(green) + 0.0722*linear(blue)
	}
	one, two := luminance(first), luminance(second)
	return (max(one, two) + 0.05) / (min(one, two) + 0.05)
}

func TestTextReadsOnItsBackground(t *testing.T) {
	for _, test := range []struct {
		background string
		palette    palette
	}{
		{"#000000", darkPalette}, {"#1E1E2E", darkPalette},
		{"#FFFFFF", lightPalette}, {"#FDF6E3", lightPalette},
	} {
		text := map[string]string{
			"ink": test.palette.ink, "slate": test.palette.slate, "glow": test.palette.glow, "mist": test.palette.mist,
			"success": test.palette.success, "warning": test.palette.warning, "danger": test.palette.danger,
		}
		for name, colour := range text {
			// 4.5 is what WCAG asks for text.
			if ratio := contrast(colour, test.background); ratio < 4.5 {
				t.Errorf("%s %s on %s has a contrast of %.1f", name, colour, test.background, ratio)
			}
		}
	}
	for _, colour := range []string{HexOnKlein, HexOnQuiet} {
		if ratio := contrast(colour, HexKlein); ratio < 4.5 {
			t.Errorf("%s on Klein has a contrast of %.1f", colour, ratio)
		}
	}
}

func TestTheAccentsAreAllTheSameBlue(t *testing.T) {
	if HexKlein != "#002FA7" {
		t.Fatalf("the primary accent is %s, not International Klein Blue", HexKlein)
	}
	for _, colours := range []palette{darkPalette, lightPalette} {
		for _, hex := range []string{HexKlein, colours.deep, colours.lift, colours.glow, colours.mist} {
			if red, green, blue := hexRGB(hex); blue <= red || blue <= green {
				t.Errorf("%s is not a blue", hex)
			}
		}
	}
}

func TestColoursAreSentTheWayTheTerminalReadsThem(t *testing.T) {
	for _, test := range []struct {
		name        string
		environment map[string]string
		want        ColorDepth
		row         string
	}{
		{"Terminal.app before macOS 26", map[string]string{"TERM": "xterm-256color", "TERM_PROGRAM": "Apple_Terminal"}, Colors256, "\x1b[38;5;231;48;5;19;1mrow\x1b[0m"},
		{"one that says so", map[string]string{"TERM": "xterm-256color", "COLORTERM": "truecolor"}, TrueColor, "\x1b[38;2;244;247;255;48;2;0;47;167;1mrow\x1b[0m"},
		{"Ghostty over ssh", map[string]string{"TERM": "xterm-ghostty"}, TrueColor, "\x1b[38;2;244;247;255;48;2;0;47;167;1mrow\x1b[0m"},
		{"sixteen colours", map[string]string{"TERM": "xterm"}, Colors16, "\x1b[97;44;1mrow\x1b[0m"},
		{"no colour wanted", map[string]string{"TERM": "xterm-256color", "COLORTERM": "truecolor", "NO_COLOR": "1"}, NoColor, "row"},
		{"dumb", map[string]string{"TERM": "dumb"}, NoColor, "row"},
	} {
		depth := colorDepth(func(name string) (string, bool) { value, ok := test.environment[name]; return value, ok })
		if depth != test.want {
			t.Errorf("%s: colour depth = %d, want %d", test.name, depth, test.want)
		}
		if row := NewTheme(depth, BackgroundDark).OnKlein.Sprint("row"); row != test.row {
			t.Errorf("%s: the selected row is %q, want %q", test.name, row, test.row)
		}
	}
}

func TestTheTerminalSaysWhatItsBackgroundIs(t *testing.T) {
	for reply, want := range map[string]Background{
		"\x1b]11;rgb:ffff/ffff/ffff\x1b\\":  BackgroundLight,
		"\x1b]11;rgb:fd/f6/e3\x07":          BackgroundLight,
		"\x1b]11;rgb:1e1e/1e1e/2e2e\x1b\\":  BackgroundDark,
		"\x1b]11;rgba:0000/0000/0000/f\x07": BackgroundDark,
		"\x1b[?62;22c":                      BackgroundUnknown,
	} {
		if got := parseBackground([]byte(reply)); got != want {
			t.Errorf("parseBackground(%q) = %d, want %d", reply, got, want)
		}
	}
	if got := namedBackground("0;15"); got != BackgroundLight {
		t.Errorf("COLORFGBG 0;15 = %d, want light", got)
	}
	if got := namedBackground(""); got != BackgroundUnknown {
		t.Errorf("no COLORFGBG = %d, want unknown", got)
	}
}

func TestKeysPressedDuringTheQuestionReachThePrompt(t *testing.T) {
	run := startTerminalPrompt(t, func(console *Console, in *os.File) (string, error) {
		background := console.askBackground(in)
		if background != BackgroundLight {
			return "the background is not light", nil
		}
		return console.ReadLine(in, "> ", "")
	})
	run.waitFor("\x1b]11;?")
	run.send("early\x1b]11;rgb:ffff/ffff/ffff\x1b\\\x1b[?62c")
	run.waitFor("early")
	run.send("\r")
	if line, err := run.finish(); err != nil || line != "early" {
		t.Fatalf("the prompt returned %q, %v, want what was typed before it", line, err)
	}
}

func TestATerminalThatDoesNotAnswerIsNotWaitedFor(t *testing.T) {
	started := time.Now()
	run := startTerminalPrompt(t, func(console *Console, in *os.File) (string, error) {
		if background := console.askBackground(in); background != BackgroundUnknown {
			return "it is known", nil
		}
		return "", nil
	})
	if line, err := run.finish(); line != "" || err != nil {
		t.Fatalf("askBackground returned %q, %v", line, err)
	}
	if waited := time.Since(started); waited > 2*time.Second {
		t.Fatalf("the program waited %v for an answer", waited)
	}
}

func TestWidthDoesNotDependOnTheLocale(t *testing.T) {
	// A Japanese locale makes runewidth count these as two columns each.
	if got := visibleWidth("╭ ✔ ·─╮"); got != 7 {
		t.Fatalf("a border of 7 columns is measured as %d", got)
	}
}

func TestACharacterIsNeverCutInHalf(t *testing.T) {
	family := "👩‍👩‍👧"
	for width := 2; width < 8; width++ {
		styled := truncateVisible("\x1b[1m"+strings.Repeat(family, 4)+"\x1b[0m", width)
		if got := visibleWidth(styled); got > width {
			t.Errorf("cut to %d columns, it takes %d", width, got)
		}
		plain := styleCode.ReplaceAllString(styled, "")
		if rest := strings.ReplaceAll(plain, family, ""); rest != "…" {
			t.Errorf("cut to %d columns, it leaves parts of a character: %q", width, rest)
		}
	}
	if first, rest := breakWord(family+family, 3); first != family || rest != family {
		t.Errorf("breakWord = %q, %q", first, rest)
	}
	if got := truncateVisible("plain text", 6); got != "plain…" {
		t.Errorf("plain text gains codes when it is cut: %q", got)
	}
}
