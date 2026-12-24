// Package ui owns everything about how caxxxd looks: the palette, the chrome
// drawn around every step of the flow, the prompts, and the live views. Hex
// values live here and nowhere else.
package ui

import (
	"fmt"
	"strconv"
	"strings"
)

// The palette starts at International Klein Blue and never leaves it. Klein
// itself fills the selected row, the one solid run of it on a screen, where
// light text sits on top and the blue is at its most legible. Everything else is
// a neutral or one of the three states a step can end in.
const (
	HexKlein   = "#002FA7" // International Klein Blue: the primary accent
	HexOnKlein = "#F4F7FF" // text on top of Klein
	HexOnQuiet = "#A9BEFF" // the explanation on top of Klein
)

// palette is the colours that have to be told apart from the background, once
// for each kind of it.
type palette struct {
	deep  string // water far from the eye
	lift  string // borders and rules
	glow  string // Klein as accent text
	mist  string // Klein as labels and secondary text
	ink   string // primary text
	slate string // hints and help
	line  string // card borders and steps still ahead

	success, warning, danger string
}

var (
	// On a dark background Klein is raised until it reads.
	darkPalette = palette{
		deep: HexKlein, lift: "#4775E6", glow: "#5B87FF", mist: "#A9BEFF",
		ink: "#F4F7FF", slate: "#A2ACC2", line: "#46506B",
		success: "#3DD68C", warning: "#FFC66D", danger: "#FF7A8A",
	}
	// On a light one it reads as it is, and it is the water that gets paler with
	// distance.
	lightPalette = palette{
		deep: "#B4C4F0", lift: "#4775E6", glow: HexKlein, mist: "#2F55B8",
		ink: "#171B26", slate: "#566077", line: "#B3BCCF",
		success: "#0F7A43", warning: "#8A5700", danger: "#BE2439",
	}
)

// ColorDepth is how many colours a terminal can show.
type ColorDepth int

const (
	NoColor ColorDepth = iota
	Colors16
	Colors256
	TrueColor
)

// Background is what the text is drawn on.
type Background int

const (
	BackgroundUnknown Background = iota
	BackgroundDark
	BackgroundLight
)

// Style is a set of terminal attributes. The zero value changes nothing.
type Style struct{ codes string }

// Sprint renders its operands in the style and returns to the default after
// them.
func (s Style) Sprint(operands ...any) string {
	text := fmt.Sprint(operands...)
	if s.codes == "" || text == "" {
		return text
	}
	return "\x1b[" + s.codes + "m" + text + "\x1b[0m"
}

// Theme carries the styles the chrome is drawn with.
type Theme struct {
	Deep  Style
	Lift  Style
	Glow  Style
	Mist  Style
	Ink   Style
	Slate Style
	Line  Style

	Success Style
	Warning Style
	Danger  Style

	// Heading is the one bold line a screen is about.
	Heading Style

	// OnKlein is the selected row, and OnKleinQuiet the explanation in it.
	OnKlein      Style
	OnKleinQuiet Style
}

// NewTheme fits caxxxd's colours to a terminal.
func NewTheme(depth ColorDepth, background Background) Theme {
	switch depth {
	case NoColor:
		return Theme{}
	case Colors16:
		return namedTheme(background)
	}

	colours := darkPalette
	if background == BackgroundLight {
		colours = lightPalette
	}
	text := func(hex string) Style { return Style{colourCode(hex, depth, false)} }
	bold := func(style Style) Style { return Style{strings.TrimPrefix(style.codes+";1", ";")} }

	theme := Theme{
		Deep:    text(colours.deep),
		Lift:    text(colours.lift),
		Glow:    text(colours.glow),
		Mist:    text(colours.mist),
		Ink:     text(colours.ink),
		Slate:   text(colours.slate),
		Line:    text(colours.line),
		Success: text(colours.success),
		Warning: text(colours.warning),
		Danger:  text(colours.danger),

		OnKlein:      Style{colourCode(HexOnKlein, depth, false) + ";" + colourCode(HexKlein, depth, true) + ";1"},
		OnKleinQuiet: Style{colourCode(HexOnQuiet, depth, false) + ";" + colourCode(HexKlein, depth, true)},
	}
	if background == BackgroundUnknown {
		// The terminal did not say. Its own text colour is legible on whatever
		// it is, and these two are on both.
		theme.Ink, theme.Slate, theme.Line = Style{}, text("#7C879F"), text("#7C879F")
	}
	theme.Heading = bold(theme.Ink)
	return theme
}

// namedTheme uses the sixteen colours a terminal names, which its own theme
// already fits to its background.
func namedTheme(background Background) Theme {
	blue := Style{"94"}
	if background == BackgroundLight {
		blue = Style{"34"}
	}
	quiet := Style{"2"}
	return Theme{
		Deep: Style{"34"}, Lift: blue, Glow: blue, Mist: blue, Slate: quiet, Line: quiet,
		Success: Style{"32"}, Warning: Style{"33"}, Danger: Style{"31"},
		Heading: Style{"1"}, OnKlein: Style{"97;44;1"}, OnKleinQuiet: Style{"97;44"},
	}
}

// colourCode is a palette constant as the terminal wants to hear it.
func colourCode(hex string, depth ColorDepth, background bool) string {
	red, green, blue := hexRGB(hex)
	layer := "38"
	if background {
		layer = "48"
	}
	if depth == Colors256 {
		return layer + ";5;" + strconv.Itoa(nearest256(red, green, blue))
	}
	return fmt.Sprintf("%s;2;%d;%d;%d", layer, red, green, blue)
}

// hexRGB parses a palette constant. The inputs are literals from this file, so a
// failure is a typo in the palette rather than anything a user can cause.
func hexRGB(hex string) (red, green, blue int) {
	value, err := strconv.ParseUint(strings.TrimPrefix(hex, "#"), 16, 24)
	if err != nil {
		panic("ui: invalid palette colour " + hex + ": " + err.Error())
	}
	return int(value >> 16), int(value >> 8 & 0xff), int(value & 0xff)
}

// nearest256 is the closest colour of the 256 every terminal agrees on: a cube
// of six levels for each channel, and a ramp of greys.
func nearest256(red, green, blue int) int {
	levels := [6]int{0, 95, 135, 175, 215, 255}
	closest := func(value int) int {
		best := 0
		for index, level := range levels {
			if abs(level-value) < abs(levels[best]-value) {
				best = index
			}
		}
		return best
	}
	distance := func(r, g, b int) int {
		return (r-red)*(r-red) + (g-green)*(g-green) + (b-blue)*(b-blue)
	}

	r, g, b := closest(red), closest(green), closest(blue)
	step := clamp(((red+green+blue)/3-8+5)/10, 0, 23)
	grey := 8 + 10*step
	if distance(grey, grey, grey) < distance(levels[r], levels[g], levels[b]) {
		return 232 + step
	}
	return 16 + 36*r + 6*g + b
}

func abs(value int) int {
	if value < 0 {
		return -value
	}
	return value
}
