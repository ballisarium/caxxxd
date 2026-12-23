package ui

import (
	"strconv"
	"strings"
	"sync"
	"time"
)

// spinnerFrames is the animation the spinner and the waiting line share.
var spinnerFrames = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

// spinnerDelay is how long one frame stays on screen.
const spinnerDelay = 90 * time.Millisecond

// Spinner is a line that animates while something slow happens and resolves
// into a single ✔ or ✖, so a finished step reads like a finished panel.
//
// It is caxxxd's own rather than pterm's: pterm's spinner writes IsActive from
// Stop while its animation goroutine reads it, and the race detector is right
// to object. Nothing else may draw while a spinner is running — every caller
// resolves it first — and that is what keeps one goroutine on the writer.
type Spinner struct {
	console *Console

	mutex   sync.Mutex
	text    string
	stop    chan struct{}
	stopped chan struct{}
}

// Spinner starts a spinner with text next to it.
func (c *Console) Spinner(text string) *Spinner {
	spinner := &Spinner{
		console: c,
		text:    text,
		stop:    make(chan struct{}),
		stopped: make(chan struct{}),
	}

	if !c.animates {
		// Nothing to animate into: a transcript would keep every frame. The
		// ✔ or ✖ this resolves into still says what happened.
		close(spinner.stopped)
		return spinner
	}

	c.hideCursor()
	go spinner.animate()
	return spinner
}

func (s *Spinner) animate() {
	defer close(s.stopped)

	ticker := time.NewTicker(spinnerDelay)
	defer ticker.Stop()

	for frame := 0; ; frame++ {
		s.draw(frame)
		select {
		case <-s.stop:
			return
		case <-ticker.C:
		}
	}
}

func (s *Spinner) draw(frame int) {
	s.mutex.Lock()
	defer s.mutex.Unlock()

	if s.console.resized() {
		s.console.relayout()
	}
	glyph := s.console.theme.Glow.Sprint(spinnerFrames[frame%len(spinnerFrames)])
	s.console.rewrite(indent(glyph + " " + s.console.theme.Ink.Sprint(s.text)))
}

// Update replaces the message next to the spinner.
func (s *Spinner) Update(text string) {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	s.text = text
}

// Done stops the spinner and reports the step as finished.
func (s *Spinner) Done(text string) {
	s.Stop()
	s.resolve(s.console.theme.Success.Sprint("✔ "), text)
}

// Fail stops the spinner and reports the step as failed.
func (s *Spinner) Fail(text string) {
	s.Stop()
	s.resolve(s.console.theme.Danger.Sprint("✖ "), text)
}

func (s *Spinner) resolve(mark, text string) {
	c := s.console
	c.draw(func() {
		c.line(indent(mark + c.theme.Ink.Sprint(truncateVisible(text, c.width-2*margin-2))))
		c.line("")
	})
}

// Stop erases the spinner without saying anything about the outcome. It waits
// for the animation to end, so on return the caller owns the writer again.
func (s *Spinner) Stop() {
	select {
	case <-s.stopped:
		return
	default:
	}

	close(s.stop)
	<-s.stopped
	s.console.clearLine()
	s.console.showCursor()
}

// patienceDelay is how long a message stays unchanged before the line starts
// saying how long it has been there. It is the point at which someone watching
// begins to wonder whether anything is still happening.
const patienceDelay = 2 * time.Second

// The bar gives up its own columns first in a narrow window: the numbers next
// to it say more. barFrame is what the rest of the line needs.
const (
	barCells    = 24
	barMinCells = 8
	barFrame    = 56
)

// Sample is one refresh of the download view.
type Sample struct {
	// Known says whether a total size has been reported yet.
	Known bool
	// Fraction is completion between 0 and 1, only meaningful when Known.
	Fraction float64
	// Detail is the line of numbers or words shown next to the bar.
	Detail string
}

// Progress is the download view. With room on screen it is the wave, lit as far
// as the file has arrived, over a line of numbers. Otherwise it is that single
// line: a bar once a total size is known, a spinner until then, and the numbers
// next to either.
//
// It repaints on a timer as well as on new samples. yt-dlp goes quiet for as
// long as ffmpeg takes to merge a file, and a line that only moves when a
// sample arrives would spend that whole time looking like it had crashed.
// One line is redrawn in place throughout, so switching between the bar and
// the spinner never leaves an older version of itself on screen.
type Progress struct {
	console *Console
	wave    *wave
	opened  time.Time
	lit     float64

	mutex  sync.Mutex
	sample Sample
	shown  bool
	since  time.Time

	stop    chan struct{}
	stopped chan struct{}
}

// Progress opens the download view. Nothing is drawn until the first Show.
func (c *Console) Progress() *Progress {
	progress := &Progress{
		console: c,
		opened:  time.Now(),
		since:   time.Now(),
		stop:    make(chan struct{}),
		stopped: make(chan struct{}),
	}

	if !c.animates {
		close(progress.stopped)
		return progress
	}

	c.hideCursor()
	progress.openWave()
	go progress.animate()
	return progress
}

// openWave takes the wave if the window has room for it under the screen.
func (p *Progress) openWave() {
	band, ok := p.console.openWave(false, 3)
	p.wave = band
	if ok {
		p.console.line("")
	}
}

func (p *Progress) animate() {
	defer close(p.stopped)

	for {
		select {
		case <-p.stop:
			return
		case <-time.After(p.delay()):
			p.draw()
		}
	}
}

// delay is how long the current frame stays. It is asked for every time, since
// the wave comes and goes with the size of the window.
func (p *Progress) delay() time.Duration {
	p.mutex.Lock()
	defer p.mutex.Unlock()

	if p.wave != nil {
		return waveDelay
	}
	return spinnerDelay
}

// Show reports the latest sample and redraws immediately, rather than leaving
// the news until the next tick.
func (p *Progress) Show(sample Sample) {
	p.mutex.Lock()
	if sample.Detail != p.sample.Detail {
		p.since = time.Now()
	}
	p.sample = sample
	p.shown = true
	p.mutex.Unlock()

	p.draw()
}

// Stop clears the line and waits for the animation to end, so on return the
// caller owns the writer again.
func (p *Progress) Stop() {
	select {
	case <-p.stopped:
		return
	default:
	}

	close(p.stop)
	<-p.stopped
	p.console.clearLine()
	p.console.showCursor()
}

func (p *Progress) draw() {
	p.mutex.Lock()
	defer p.mutex.Unlock()

	if !p.shown || !p.console.animates {
		return
	}
	if p.console.resized() {
		p.console.relayout()
		p.openWave()
	}
	if p.wave != nil {
		p.console.drawWave(p.wave, time.Since(p.opened).Seconds(), p.advance())
	}
	p.console.rewrite(p.render())
}

// advance moves the lit edge toward the latest sample. Samples arrive a few
// times a second, and jumping between them would look like stuttering. Work
// with no measure of its own, such as merging, lights the whole wave.
func (p *Progress) advance() float64 {
	target := 1.0
	if p.sample.Known {
		target = p.sample.Fraction
	}
	if target < p.lit {
		// A second stream starts over rather than draining the first.
		p.lit = target
	}
	p.lit += (target - p.lit) * 0.25
	return p.lit
}

// render is the whole line: the bar or a spinner, then what it is doing.
func (p *Progress) render() string {
	theme := p.console.theme
	detail := p.sample.Detail
	if waited := time.Since(p.since); waited >= patienceDelay {
		// Nothing has changed for a while. Saying how long makes a slow merge
		// look slow rather than stuck.
		detail += "  ·  " + FormatETA(int64(waited.Seconds()))
	}

	lead := ""
	switch {
	case !p.sample.Known:
		frame := int(time.Since(p.opened) / spinnerDelay)
		lead = theme.Glow.Sprint(spinnerFrames[frame%len(spinnerFrames)])
	default:
		percent := strconv.Itoa(clamp(int(p.sample.Fraction*100+0.5), 0, 100)) + "%"
		lead = theme.Heading.Sprint(Pad(percent, 4))
		if p.wave == nil {
			lead = p.bar() + "  " + lead
		}
	}

	room := p.console.width - 2*margin - visibleWidth(lead) - 2
	return indent(lead + "  " + p.numbers(truncateVisible(detail, room)))
}

// numbers sets the figures apart from the marks between them.
func (p *Progress) numbers(detail string) string {
	parts := strings.Split(detail, " | ")
	for index := range parts {
		parts[index] = p.console.theme.Ink.Sprint(parts[index])
	}
	return strings.Join(parts, p.console.theme.Slate.Sprint(" · "))
}

// bar draws the filled part with a brighter cell at its head, so the edge of
// the progress stays visible. The two halves use different strokes as well as
// different colours, so it still reads without any.
func (p *Progress) bar() string {
	cells := clamp(p.console.width-barFrame, barMinCells, barCells)
	filled := clamp(int(p.sample.Fraction*float64(cells)+0.5), 0, cells)
	head := min(filled, 1)

	return p.console.theme.Lift.Sprint(strings.Repeat("━", filled-head)) +
		p.console.theme.Mist.Sprint(strings.Repeat("━", head)) +
		p.console.theme.Line.Sprint(strings.Repeat("─", cells-filled))
}
