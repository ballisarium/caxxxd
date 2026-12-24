package ui

import (
	"io"
	"math"
	"strconv"
	"strings"
	"time"

	"golang.org/x/term"
)

// The wave is caxxxd's one piece of decoration: a sea of ASCII in Klein blue.
// On the opening screen the product's name stands in it; during a download it
// is the progress bar, lit as far as the file has arrived.
const (
	// waveDelay is one frame. Fifteen a second reads as motion without keeping
	// the terminal busy.
	waveDelay = 66 * time.Millisecond

	// waveRest is how long the opening screen keeps moving without a key. A
	// window left open in the background should not redraw all day.
	waveRest = 30 * time.Second

	waveRows     = 5
	waveTallRows = 7
	waveMinWidth = 64

	// With this many rows to spare the name gets water under it as well.
	logoTallRows = 9
	logoRows     = 5
)

// logoGlyphs spells the name on the same grid the wave is drawn on. A stroke
// is three columns wide and one row tall, a little heavier than square.
var logoGlyphs = map[rune][logoRows]string{
	'c': {" @@@@@@@", "@@@     ", "@@@     ", "@@@     ", " @@@@@@@"},
	'a': {" @@@@@@ ", "@@@  @@@", "@@@@@@@@", "@@@  @@@", "@@@  @@@"},
	'x': {"@@@  @@@", " @@@@@@ ", "  @@@@  ", " @@@@@@ ", "@@@  @@@"},
	'd': {"@@@@@@@ ", "@@@  @@@", "@@@  @@@", "@@@  @@@", "@@@@@@@ "},
}

// logoMask is the name as rows of '@' and spaces.
var logoMask = func() [logoRows]string {
	var mask [logoRows]string
	for index, letter := range "caxxxd" {
		for row, line := range logoGlyphs[letter] {
			if index > 0 {
				mask[row] += "  "
			}
			mask[row] += line
		}
	}
	return mask
}()

// wave is a band of rows on the current screen that can be redrawn in place.
type wave struct {
	top  int
	rows int
	logo bool
}

// openWave reserves a band at the cursor, or reports that this terminal has no
// room or no use for one. below is how many more rows the screen still needs.
func (c *Console) openWave(logo bool, below int) (*wave, bool) {
	columns, rows, ok := c.terminalSize()
	if !ok || !c.animates || c.width < waveMinWidth || columns <= c.width {
		return nil, false
	}
	if !logo && c.theme == (Theme{}) {
		// How far it is lit is a matter of colour, and there is none.
		return nil, false
	}
	height, tall := waveRows, waveTallRows
	if logo {
		tall = logoTallRows
	}
	room := rows - c.screenRows - below
	switch {
	case room >= tall:
		height = tall
	case room < height:
		return nil, false
	}

	band := &wave{top: c.screenRows + 1, rows: height, logo: logo}
	for range height {
		c.line("")
	}
	return band, true
}

// drawWave redraws the band where it stands and returns the cursor to where it
// was. A window that no longer holds the whole screen has scrolled the band
// away from its rows, so nothing is drawn into it.
func (c *Console) drawWave(band *wave, seconds, lit float64) {
	columns, rows, ok := c.terminalSize()
	if !ok || columns <= c.width || rows <= c.screenRows {
		return
	}

	var frame strings.Builder
	// The frame is applied at once where the terminal supports it.
	frame.WriteString("\x1b[?2026h\x1b7")
	for row, line := range c.waveFrame(band, seconds, lit) {
		frame.WriteString("\x1b[" + strconv.Itoa(band.top+row) + ";1H" + line)
	}
	frame.WriteString("\x1b8\x1b[?2026l")
	_, _ = io.WriteString(c.out, frame.String())
}

// waveFrame renders one moment of the band. lit is the share of its width that
// is lit, from 0 to 1.
func (c *Console) waveFrame(band *wave, seconds, lit float64) []string {
	edge := lit * float64(c.width)
	swells := make([][3]float64, c.width)
	for x := range swells {
		swells[x] = c.swells(band, float64(x), seconds)
	}

	lines := make([]string, band.rows)
	for y := range lines {
		var (
			line    strings.Builder
			run     strings.Builder
			current Style
		)
		for x := range c.width {
			character, colour := byte(' '), current
			switch {
			case band.logo && y < logoRows && x < margin+len(logoMask[y])+margin:
				if x >= margin && x < margin+len(logoMask[y]) {
					character = logoMask[y][x-margin]
				}
				// A band of light travels along the name.
				colour = c.theme.Ink
				if math.Sin(float64(x)*0.07+float64(y)*0.4-seconds*1.7) < -0.3 {
					colour = c.theme.Mist
				}
			default:
				character, colour = c.water(swells[x], float64(y))
				if float64(x) >= edge {
					colour = c.theme.Line
				}
			}
			if character != ' ' && colour != current {
				line.WriteString(paint(current, run.String()))
				run.Reset()
				current = colour
			}
			run.WriteByte(character)
		}
		lines[y] = line.String() + paint(current, run.String())
	}
	return lines
}

func paint(colour Style, text string) string {
	if strings.TrimSpace(text) == "" {
		return text
	}
	return colour.Sprint(text)
}

// swells is where the three layers of water surface at one column, back to
// front, in rows from the top of the band. Each moves at its own pace, which is
// what gives the sea its depth.
func (c *Console) swells(band *wave, x, t float64) [3]float64 {
	rows := float64(band.rows)
	calm, base := 1.0, 0.0
	if band.logo && band.rows > logoRows {
		// Low under the name, rising past the end of it.
		shore := float64(len(logoMask[0]))
		rise := min(max((x-shore+6)/30, 0), 1)
		base = 0.30 * rows * (1 - rise)
		calm = 0.55 + 0.45*rise
	}
	surface := func(level, long, k1, s1, short, k2, s2 float64) float64 {
		return rows*level + base + calm*(long*math.Sin(x*k1-t*s1)+short*math.Sin(x*k2+t*s2))
	}
	return [3]float64{
		surface(0.22, 1.20, 0.050, 0.6, 0.50, 0.12, 0.4),
		surface(0.42, 1.30, 0.075, 1.0, 0.60, 0.16, -0.7),
		surface(0.62, 1.25, 0.105, 1.5, 0.55, 0.21, 0.9),
	}
}

// water is one cell of the sea: the nearest layer it lies in, drawn denser
// toward the crest. How much of the cell the crest covers picks its character,
// so the surface moves by less than a row at a time.
func (c *Console) water(swells [3]float64, y float64) (byte, Style) {
	back, middle, front := y+1-swells[0], y+1-swells[1], y+1-swells[2]
	crest := func(ramp string, depth float64) byte {
		return ramp[min(int(depth*float64(len(ramp))), len(ramp)-1)]
	}
	switch {
	case front > 2:
		return ':', c.theme.Lift
	case front > 1:
		return '=', c.theme.Glow
	case front > 0.55:
		return crest(".:-=+*#", front), c.theme.Ink
	case front > 0:
		return crest(".:-=+*#", front), c.theme.Mist
	case middle > 1:
		return '-', c.theme.Deep
	case middle > 0:
		return crest(".:-=+", middle), c.theme.Glow
	case back > 1:
		return '.', c.theme.Deep
	case back > 0:
		return crest(".:-", back), c.theme.Lift
	default:
		return ' ', c.theme.Deep
	}
}

// terminalSize is the real size of the screen being drawn to, when there is one.
func (c *Console) terminalSize() (columns, rows int, ok bool) {
	file, isFile := c.terminal.(interface{ Fd() uintptr })
	if !isFile || !c.clears {
		return 0, 0, false
	}
	columns, rows, err := term.GetSize(int(file.Fd()))
	return columns, rows, err == nil && columns > 0 && rows > 0
}
