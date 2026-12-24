package ui

import (
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestALiveViewKeepsTheKeyboardToItself(t *testing.T) {
	views := map[string]func(*Console) interface{ Stop() }{
		"spinner": func(console *Console) interface{ Stop() } { return console.Spinner("Working on it") },
		"download": func(console *Console) interface{ Stop() } {
			progress := console.Progress()
			progress.Show(Sample{Detail: "Working on it"})
			return progress
		},
	}
	for name, open := range views {
		t.Run(name, func(t *testing.T) {
			typed := make(chan struct{})
			run := startTerminalPrompt(t, func(console *Console, in *os.File) (string, error) {
				console.MatchTerminal(in)
				view := open(console)
				<-typed
				// Ctrl+C would throw away the half of a frame the terminal has not read.
				if settings, err := unix.IoctlGetTermios(int(in.Fd()), unix.TIOCGETA); err != nil || settings.Lflag&unix.NOFLSH == 0 {
					t.Errorf("Ctrl+C drops what is still on its way to the screen (%v)", err)
				}
				view.Stop()
				return console.SelectItems(in, "What now?", []MenuItem{{ID: "one", Label: "One"}, {ID: "two", Label: "Two"}}, "one", 8, false)
			})
			run.waitFor("Working on it")
			run.send("\x1b[Bq\r")
			// Long enough for an echo, which must not come.
			time.Sleep(100 * time.Millisecond)
			close(typed)
			run.waitFor("What now?")

			select {
			case result := <-run.result:
				t.Fatalf("keys pressed before the menu was there answered it: (%q, %v)", result.line, result.err)
			case <-time.After(200 * time.Millisecond):
			}
			if output := run.output(); strings.Contains(output, "^[") {
				t.Fatalf("what was typed is on the screen:\n%q", output)
			}
			// finish also checks that the terminal got its settings back.
			if selected, err := run.finish(); err != nil || selected != "one" {
				t.Fatalf("menu returned (%q, %v), want the row it opened on", selected, err)
			}
		})
	}
}

func TestEscapeReachesTheOwnerOfASpinner(t *testing.T) {
	var pressed atomic.Int32
	stop := make(chan struct{})
	run := startTerminalPrompt(t, func(console *Console, in *os.File) (string, error) {
		console.MatchTerminal(in)
		spinner := console.Spinner("Working on it")
		spinner.OnEscape(func() { pressed.Add(1) })
		<-stop
		spinner.Stop()
		return "", nil
	})
	run.waitFor("Working on it")
	// An arrow starts with the same byte.
	run.send("\x1b[A")
	time.Sleep(escapeWait + 2*spinnerDelay)
	if pressed.Load() != 0 {
		t.Fatal("an arrow counted as Esc")
	}
	run.send("\x1b")
	for deadline := time.Now().Add(3 * time.Second); pressed.Load() == 0 && time.Now().Before(deadline); {
		time.Sleep(5 * time.Millisecond)
	}
	run.send("\x1b")
	time.Sleep(escapeWait + 2*spinnerDelay)
	if count := pressed.Load(); count != 1 {
		t.Fatalf("two presses of Esc were reported %d times, want once", count)
	}
	close(stop)
	if _, err := run.finish(); err != nil {
		t.Fatal(err)
	}
}

func TestWithoutColourADownloadIsABar(t *testing.T) {
	run := startTerminalPrompt(t, func(console *Console, _ *os.File) (string, error) {
		console.SetTheme(NewTheme(NoColor, BackgroundUnknown))
		console.Screen()
		progress := console.Progress()
		progress.Show(Sample{Known: true, Fraction: 0.5, Detail: "49.2 MiB / 98.5 MiB"})
		progress.Stop()
		return "", nil
	})
	if _, err := run.finish(); err != nil {
		t.Fatal(err)
	}
	if output := run.output(); !strings.Contains(output, "━━━") || !strings.Contains(output, "───") {
		t.Fatalf("the line does not show how far the download is:\n%q", output)
	}
}
