package ui

import (
	"strings"
	"testing"
)

func TestTheNameStaysReadableInTheMovingWave(t *testing.T) {
	console, _ := newTestConsole(t)
	band := &wave{top: 1, rows: logoTallRows, logo: true}

	for _, seconds := range []float64{0, 1.7, 40} {
		for y, line := range console.waveFrame(band, seconds, 1) {
			if visibleWidth(line) != console.Width() {
				t.Fatalf("a wave row is %d columns wide, want %d", visibleWidth(line), console.Width())
			}
			if y < logoRows && !strings.HasPrefix(line, "  "+logoMask[y]+"  ") {
				t.Fatalf("at %vs the water runs into the letters on row %d:\n%s", seconds, y, line)
			}
		}
	}
}
