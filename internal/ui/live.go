package ui

import (
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/term"
)

// liveView is what a spinner and the download view have in common: it redraws
// until it is stopped, and until then the keyboard is its own. There is nothing
// to answer yet, and what is typed regardless would show up in the middle of the
// line and then answer whatever is asked next.
type liveView struct {
	console *Console
	stop    chan struct{}
	running sync.WaitGroup
	// alarm ends the wait for a key when it is closed. Without the keyboard there
	// is none.
	alarm *os.File
}

// open starts drawing. escape is called for every Esc.
func (v *liveView) open(c *Console, delay func() time.Duration, draw, escape func()) {
	stop := make(chan struct{})
	v.console, v.stop = c, stop
	c.hideCursor()
	if wake := v.takeKeyboard(); wake != nil {
		v.running.Go(func() { v.watchKeys(wake, escape) })
	}
	v.running.Go(func() {
		for {
			draw()
			select {
			case <-stop:
				return
			case <-time.After(delay()):
			}
		}
	})
}

// takeKeyboard returns what tells that the view has been stopped, or nil when
// there is no keyboard to take.
func (v *liveView) takeKeyboard() *os.File {
	c := v.console
	if !c.clears || c.keyboard == nil || !term.IsTerminal(int(c.keyboard.Fd())) {
		return nil
	}
	wake, alarm, err := os.Pipe()
	if err != nil {
		return nil
	}
	if err := c.takeInput(c.keyboard, true, silentInput); err != nil {
		_, _ = wake.Close(), alarm.Close()
		return nil
	}
	v.alarm = alarm
	return wake
}

// watchKeys drops what is typed, except that an Esc is passed on. It sleeps in
// between, so that a view nobody types into costs what its frames do.
func (v *liveView) watchKeys(wake *os.File, escape func()) {
	defer wake.Close()

	keyboard := v.console.keyboard
	// arrived is the start of a key whose rest is missing.
	var arrived []byte
	chunk := make([]byte, 256)
	for {
		wait, alone := time.Hour, string(arrived) == "\x1b"
		if alone {
			wait = escapeWait
		}
		ready, err := waitForAny(wait, wake, keyboard)
		if err != nil || ready == wake {
			return
		}
		if ready == nil {
			if alone {
				arrived = nil
				escape()
			}
			continue
		}

		n, err := keyboard.Read(chunk)
		if err != nil {
			return
		}
		arrived = append(arrived, chunk[:n]...)
		for {
			key, size := decodeKey(arrived)
			if size == 0 {
				break
			}
			arrived = arrived[size:]
			if key == keyEscape {
				escape()
			}
		}
	}
}

// close ends the drawing and waits for it, so on return the caller owns the
// writer and the keyboard again.
func (v *liveView) close() {
	if v.stop == nil {
		return
	}
	close(v.stop)
	v.stop = nil
	if v.alarm != nil {
		_ = v.alarm.Close()
	}
	v.running.Wait()
	v.console.clearLine()
	if v.alarm != nil {
		v.console.giveBackInput()
	}
	v.console.showCursor()
}

// spinnerFrames is the animation the spinner and the waiting line share.
var spinnerFrames = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

// spinnerDelay is how long one frame stays on screen.
const spinnerDelay = 90 * time.Millisecond

// stopHintDelay is how long a spinner turns before it says for how long it has,
// and what to do about it.
const stopHintDelay = 5 * time.Second

// Spinner is a line that animates while something slow happens and resolves
// into a single ✔ or ✖, so a finished step reads like a finished panel.
//
// It is caxxxd's own rather than pterm's: pterm's spinner writes IsActive from
// Stop while its animation goroutine reads it, and the race detector is right
// to object. Nothing else may draw while a spinner is running — every caller
// resolves it first — and that is what keeps one goroutine on the writer.
type Spinner struct {
	console *Console
	view    liveView

	mutex    sync.Mutex
	text     string
	started  time.Time
	onEscape func()
}

// Spinner starts a spinner with text next to it.
func (c *Console) Spinner(text string) *Spinner {
	spinner := &Spinner{console: c, text: text, started: time.Now()}
	if !c.animates {
		// Nothing to animate into: a transcript would keep every frame. The
		// ✔ or ✖ this resolves into still says what happened.
		return spinner
	}
	c.makeRoom(oneLine, 0)
	spinner.view.open(c, func() time.Duration { return spinnerDelay }, spinner.draw, spinner.escaped)
	return spinner
}

// OnEscape has cancel called when Esc is pressed, once, while the spinner goes
// on: it is for the caller to stop it when the work has ended. cancel must not
// stop the spinner itself, which waits for cancel to return.
func (s *Spinner) OnEscape(cancel func()) {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	s.onEscape = cancel
}

func (s *Spinner) escaped() {
	s.mutex.Lock()
	cancel := s.onEscape
	s.onEscape = nil
	s.mutex.Unlock()

	if cancel != nil {
		cancel()
	}
}

func (s *Spinner) draw() {
	s.mutex.Lock()
	defer s.mutex.Unlock()

	if s.console.resized() {
		s.console.relayout(oneLine)
	}
	theme := s.console.theme
	took := time.Since(s.started)
	frame := int(took / spinnerDelay)
	glyph := theme.Glow.Sprint(spinnerFrames[frame%len(spinnerFrames)])
	waited := ""
	if took >= stopHintDelay {
		waited = " · " + FormatETA(int64(took.Seconds())) + " · Ctrl+C to stop"
	}
	room := s.console.lineWidth() - margin - 2 - visibleWidth(waited)
	s.console.rewrite(indent(glyph + " " + theme.Ink.Sprint(truncateVisible(s.text, room)) + theme.Slate.Sprint(waited)))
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
func (s *Spinner) Stop() { s.view.close() }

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
	view    liveView
	wave    *wave
	opened  time.Time
	lit     float64

	mutex  sync.Mutex
	sample Sample
	shown  bool
	since  time.Time
}

// Progress opens the download view. Nothing is drawn until the first Show.
func (c *Console) Progress() *Progress {
	progress := &Progress{console: c, opened: time.Now(), since: time.Now()}
	if !c.animates {
		return progress
	}
	c.makeRoom(oneLine, 0)
	progress.openWave()
	progress.view.open(c, progress.delay, progress.draw, func() {})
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
func (p *Progress) Stop() { p.view.close() }

func (p *Progress) draw() {
	p.mutex.Lock()
	defer p.mutex.Unlock()

	if !p.shown || !p.console.animates {
		return
	}
	if p.console.resized() {
		p.console.relayout(oneLine)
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
	return indent(lead + "  " + p.numbers(detail, room))
}

// numbers sets the figures apart from the marks between them. The last ones are left
// out where there is no room for them.
func (p *Progress) numbers(detail string, room int) string {
	const between = " · "
	parts := strings.Split(detail, " | ")
	for len(parts) > 1 && visibleWidth(strings.Join(parts, between)) > room {
		parts = parts[:len(parts)-1]
	}
	for index := range parts {
		parts[index] = p.console.theme.Ink.Sprint(truncateVisible(parts[index], room))
	}
	return strings.Join(parts, p.console.theme.Slate.Sprint(between))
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
