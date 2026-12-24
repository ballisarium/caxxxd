package ui

import (
	"context"
	"errors"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"golang.org/x/term"
)

// A signal ends the program from another goroutine, while the prompt is still
// waiting for a key.
func TestTheTerminalIsGivenBackFromAnyState(t *testing.T) {
	prompts := map[string]func(*Console, *os.File) (string, error){
		"menu": func(console *Console, in *os.File) (string, error) {
			return console.SelectItems(in, "Prompt", []MenuItem{{ID: "one", Label: "One"}}, "one", 8, true)
		},
		"text field": func(console *Console, in *os.File) (string, error) {
			return console.ReadLine(in, "Prompt: ", "draft")
		},
		"spinner": func(console *Console, in *os.File) (string, error) {
			console.keyboard = in
			spinner := console.Spinner("Prompt")
			for !console.closed() {
				time.Sleep(time.Millisecond)
			}
			spinner.Stop()
			return "", ErrClosed
		},
	}
	for name, prompt := range prompts {
		for _, ending := range []string{"Restore", "context"} {
			t.Run(name+", "+ending, func(t *testing.T) {
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				var (
					console  *Console
					terminal *os.File
					before   *term.State
				)
				opened := make(chan struct{})
				run := startTerminalPrompt(t, func(c *Console, in *os.File) (string, error) {
					c.SetContext(ctx)
					console, terminal = c, in
					before, _ = term.GetState(int(in.Fd()))
					close(opened)
					return prompt(c, in)
				})
				<-opened
				run.waitFor("Prompt")

				if ending == "Restore" {
					console.Restore()
					// The program may end right here, without the prompt returning.
					if after, err := term.GetState(int(terminal.Fd())); err != nil || !reflect.DeepEqual(before, after) {
						t.Fatalf("the line settings are not back (%v)", err)
					}
					console.Restore()
					run.waitFor("\x1b[?25h\x1b[?2004l")
				} else {
					cancel()
				}

				select {
				case result := <-run.result:
					if !errors.Is(result.err, ErrClosed) || !result.restored {
						t.Fatalf("the prompt returned %v, restored=%v; want ErrClosed and the terminal as it was", result.err, result.restored)
					}
				case <-time.After(3 * time.Second):
					t.Fatal("the prompt went on waiting")
				}
				<-run.read
				output := run.output()
				if strings.LastIndex(output, "\x1b[?25l") > strings.LastIndex(output, "\x1b[?25h") {
					t.Fatalf("the cursor stayed hidden:\n%q", output)
				}
				if strings.LastIndex(output, "\x1b[?2004h") > strings.LastIndex(output, "\x1b[?2004l") {
					t.Fatalf("bracketed paste stayed on:\n%q", output)
				}
			})
		}
	}
}
