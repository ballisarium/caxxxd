package ui

import (
	"errors"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/creack/pty"
)

func TestMenuReadsFragmentedAndBatchedNavigation(t *testing.T) {
	options := make([]string, 14)
	for index := range options {
		options[index] = "Track " + strconv.Itoa(index)
	}
	run := startTerminalPrompt(t, func(console *Console, in *os.File) (string, error) {
		selected, err := console.Select(in, "Choose a track", options, 0, 12, true)
		return strconv.Itoa(selected), err
	})
	run.waitFor("Choose a track")
	// A split arrow wraps up to the last row and scrolls it into view.
	run.send("\x1b")
	run.send("[")
	run.send("A")
	run.waitFor("Track 13")
	// Several arrows in one read must remain separate keys.
	run.send("\x1b[B\x1b[B")
	selected, err := run.finish()
	if err != nil || selected != "1" {
		t.Fatalf("menu returned (%q, %v), want Track 1", selected, err)
	}
}

func TestMenuSearchPreservesSelectionAndPaste(t *testing.T) {
	options := []string{"one", "two", "three", "four", "five", "второй поток", "seven", "eight", "nine"}
	run := startTerminalPrompt(t, func(console *Console, in *os.File) (string, error) {
		selected, err := console.Select(in, "Choose a track", options, 8, 12, true)
		return strconv.Itoa(selected), err
	})
	run.waitFor("Choose a track")
	run.send("no match\r")
	run.waitFor("no match")
	// Enter with no matches stays in the menu. Clear and paste a Cyrillic
	// search with a newline, which must not select until Enter is pressed.
	run.send("\x15\x1b[200~ВТОРОЙ\r\n\x1b[201~")
	run.waitFor("ВТОРОЙ")
	select {
	case <-run.result:
		t.Fatal("a pasted newline selected a menu option")
	default:
	}
	selected, err := run.finish()
	if err != nil || selected != "5" {
		t.Fatalf("menu returned (%q, %v), want the matching option's original index", selected, err)
	}
}

func TestMenuDescriptionRemainsReadableAndSearchable(t *testing.T) {
	run := startTerminalPrompt(t, func(console *Console, in *os.File) (string, error) {
		console.SetWidth(60)
		return console.SelectItems(in, "Captured media", []MenuItem{
			{ID: "video", Label: "MP4 · 512 MiB", Detail: "1080p · 2:00 · Original player on media.example.test · avc1,mp4a"},
			{ID: "audio", Label: "M4A · 12 MiB", Detail: "Audio only · Второй плеер"},
		}, "video", 8, true)
	})
	run.waitFor("Original player")
	run.waitFor("Ctrl+C")
	run.send("does not exist")
	run.waitFor("No matches")
	run.send("\x15ВТОРОЙ")
	run.waitFor("Второй плеер")
	selected, err := run.finish()
	if err != nil || selected != "audio" {
		t.Fatalf("description search returned (%q, %v), want audio", selected, err)
	}
}

func TestMenuKeepsSummaryAndControlsWithinTheTerminalHeight(t *testing.T) {
	run := startTerminalPrompt(t, func(console *Console, in *os.File) (string, error) {
		console.Screen()
		console.Panel("Ready to download", "Title", "Mode", "Quality", "Container", "Range", "Size", "Destination", "Source")
		items := make([]MenuItem, 10)
		for i := range items {
			items[i] = MenuItem{ID: strconv.Itoa(i), Label: "Track " + strconv.Itoa(i), Detail: "A captured stream"}
		}
		return console.SelectItems(in, "Streams", items, "0", 8, false)
	})
	run.waitFor("1/10")
	if lines := strings.Count(run.output(), "\n"); lines > 23 {
		t.Fatalf("menu uses %d lines before its cursor in a 24-line terminal", lines)
	}
	run.send("\x1b[A")
	run.waitFor("Track 9")
	selected, err := run.finish()
	if err != nil || selected != "9" {
		t.Fatalf("scrolled menu returned (%q, %v), want the last item", selected, err)
	}
}

func TestPastedTextAnswersAMenuThatTakesIt(t *testing.T) {
	// Two links must not run together into one address that looks valid,
	// whatever it was that stood between them.
	for _, separator := range []string{"\r", "\u2028"} {
		run := startTerminalPrompt(t, func(console *Console, in *os.File) (string, error) {
			_, err := console.SelectOrPaste(in, "Pick a source", []MenuItem{{ID: "one", Label: "One"}}, "one", 8, false)
			var pasted *ErrPasted
			if errors.As(err, &pasted) {
				return pasted.Text, nil
			}
			return "", err
		})
		run.waitFor("Pick a source")
		run.send("\x1b[200~ https://example.test/")
		run.send("видео" + separator + "https://second.test/\r\x1b[201~")
		text, err := run.finish()
		if err != nil || text != "https://example.test/видео\nhttps://second.test/" {
			t.Fatalf("menu returned (%q, %v) for %q, want the pasted lines", text, err, separator)
		}
	}
}

func TestTypingAnAddressInAMenuOpensTheField(t *testing.T) {
	run := startTerminalPrompt(t, func(console *Console, in *os.File) (string, error) {
		_, err := console.SelectOrPaste(in, "Pick a source", []MenuItem{{ID: "one", Label: "One"}}, "one", 8, true)
		var typed *ErrPasted
		if !errors.As(err, &typed) {
			return "", err
		}
		return console.ReadLine(in, "> ", typed.Text)
	})
	run.waitFor("Pick a source")
	run.send("видео.example/1")
	line, err := run.finish()
	if err != nil || line != "видео.example/1" {
		t.Fatalf("the field holds (%q, %v), want all that was typed", line, err)
	}
}

func TestIdenticalRowsStayDistinct(t *testing.T) {
	run := startTerminalPrompt(t, func(console *Console, in *os.File) (string, error) {
		return console.SelectItems(in, "Streams", []MenuItem{
			{ID: "first", Label: "MP4", Detail: "1080p"},
			{ID: "second", Label: "MP4", Detail: "1080p"},
		}, "first", 8, false)
	})
	run.waitFor("Streams")
	run.send("\x1b[B")
	selected, err := run.finish()
	if err != nil || selected != "second" {
		t.Fatalf("menu returned (%q, %v), want the second of two equal rows", selected, err)
	}
}

func TestAResizedMenuIsLaidOutAgain(t *testing.T) {
	run := startTerminalPrompt(t, func(console *Console, in *os.File) (string, error) {
		console.widthPinned = false
		console.Screen()
		console.Panel("Ready to download", "Title")
		return console.SelectItems(in, "Start?", []MenuItem{
			{ID: "now", Label: "Download", Detail: "save the file with these settings in the folder above"},
			{ID: "later", Label: "Add to queue", Detail: "save this selection for a later download"},
		}, "now", 8, false)
	})
	run.waitFor("Start?")
	run.resize(20, 45)
	run.send("\x1b[B")
	selected, err := run.finish()
	if err != nil || selected != "later" {
		t.Fatalf("menu returned (%q, %v), want the row below", selected, err)
	}
	run.requireFits(45, "Ready to download", "Add to queue")
}

func TestACardShowsMoreInAWiderWindow(t *testing.T) {
	const name = "AC/DC and a name that is far too long for the narrow window"
	run := startTerminalPrompt(t, func(console *Console, in *os.File) (string, error) {
		console.widthPinned = false
		if err := pty.Setsize(in, &pty.Winsize{Rows: 24, Cols: 45}); err != nil {
			return "", err
		}
		console.Screen()
		console.SuccessFields("Download complete", []Field{{Label: "File", Value: name}})
		return console.SelectItems(in, "What now?", []MenuItem{{ID: "quit", Label: "Quit"}}, "quit", 8, false)
	})
	run.waitFor("What now?")
	if !strings.Contains(run.output(), "AC/DC and a name") {
		t.Fatalf("the name lost its beginning, as only a path should:\n%q", run.output())
	}
	run.resize(24, 100)
	if _, err := run.finish(); err != nil {
		t.Fatal(err)
	}
	run.requireFits(100, name)
}

func TestTheSelectedRowStaysInAVeryShortWindow(t *testing.T) {
	run := startTerminalPrompt(t, func(console *Console, in *os.File) (string, error) {
		console.widthPinned = false
		console.Screen()
		console.Heading("Example Video", "Example Channel")
		return console.SelectItems(in, "Video quality", []MenuItem{
			{ID: "best", Label: "Best available", Detail: "whatever the site offers, in the best quality it has for this one item"},
			{ID: "manual", Label: "Manual format selection", Detail: "pick exact streams from the table"},
		}, "best", 8, true)
	})
	run.waitFor("Video quality")
	run.resize(8, 40)
	if _, err := run.finish(); err != nil {
		t.Fatal(err)
	}

	output := run.output()
	screen := output[strings.LastIndex(output, "\x1b[2J"):]
	_, below, _ := strings.Cut(screen, "❯")
	// The answer is drawn by moving back up over the menu.
	below, _, _ = strings.Cut(below, "A\r\x1b[J")
	if rows := strings.Count(below, "\n"); rows > 7 {
		t.Fatalf("%d lines follow the selected row in a window of 8:\n%q", rows, screen)
	}
}

func TestATableIsLaidOutForTheWindowItIsIn(t *testing.T) {
	run := startTerminalPrompt(t, func(console *Console, in *os.File) (string, error) {
		console.widthPinned = false
		console.Screen()
		return console.SelectTable(in, func(width int) (string, []MenuItem) {
			layout := "wide"
			if width < 60 {
				layout = "narrow"
			}
			return "Streams\n " + layout + " heading", []MenuItem{
				{ID: "one", Label: layout + " one"},
				{ID: "two", Label: layout + " two"},
			}
		}, "one", 8, false)
	})
	run.waitFor("wide heading")
	run.send("\x1b[B")
	run.resize(24, 45)
	run.waitFor("narrow heading")
	selected, err := run.finish()
	if err != nil || selected != "two" {
		t.Fatalf("menu returned (%q, %v), want the row selected before the resize", selected, err)
	}
	run.requireFits(45, "narrow heading", "narrow two")
}

func TestAFilterOutlivesTheColumnItMatched(t *testing.T) {
	run := startTerminalPrompt(t, func(console *Console, in *os.File) (string, error) {
		console.widthPinned = false
		console.Screen()
		return console.SelectTable(in, func(width int) (string, []MenuItem) {
			items := []MenuItem{
				{ID: "one", Label: "137 avc1", Search: "137 avc1"},
				{ID: "two", Label: "136 avc1", Search: "136 avc1"},
				{ID: "three", Label: "248 vp09", Search: "248 vp09"},
			}
			if width >= 60 {
				return "Streams\n ID  CODEC", items
			}
			for i := range items {
				items[i].Label, _, _ = strings.Cut(items[i].Label, " ")
			}
			return "Streams\n ID", items
		}, "three", 8, true)
	})
	run.waitFor("CODEC")
	run.send("avc1\x1b[B")
	run.waitFor("2/2")
	run.resize(24, 45)
	selected, err := run.finish()
	if err != nil || selected != "two" {
		t.Fatalf("menu returned (%q, %v), want the row selected before the resize", selected, err)
	}
	run.requireFits(45, "Streams", "avc1", "2/2")
}

func TestTheScreenAboveASpinnerFollowsTheWindow(t *testing.T) {
	stop := make(chan struct{})
	run := startTerminalPrompt(t, func(console *Console, _ *os.File) (string, error) {
		console.widthPinned = false
		console.SetSteps("Link", "Media", "Format", "Review", "Download")
		console.Screen()
		console.Step(2)
		spinner := console.Spinner("Reading media details")
		<-stop
		spinner.Done("Found it")
		return "", nil
	})
	run.waitFor("Reading media details")
	run.resize(20, 45)
	close(stop)
	if _, err := run.finish(); err != nil {
		t.Fatal(err)
	}
	run.requireFits(45, "2/5", "Found it")
}

func TestAWindowCanChangeSizeAsADownloadOpens(t *testing.T) {
	run := startTerminalPrompt(t, func(console *Console, in *os.File) (string, error) {
		console.widthPinned = false
		console.SetTheme(NewTheme(TrueColor, BackgroundDark))
		console.Screen()
		progress := console.Progress()
		defer progress.Stop()
		if err := pty.Setsize(in, &pty.Winsize{Rows: 20, Cols: 50}); err != nil {
			return "", err
		}
		// The first sample is drawn while the animation is still starting.
		progress.Show(Sample{Known: true, Fraction: 0.5, Detail: "49.2 MiB / 98.5 MiB"})
		return "", nil
	})
	if _, err := run.finish(); err != nil {
		t.Fatal(err)
	}
	run.requireFits(50, "50%")
}

func TestAResizedDownloadIsLaidOutAgain(t *testing.T) {
	stop := make(chan struct{})
	run := startTerminalPrompt(t, func(console *Console, _ *os.File) (string, error) {
		console.widthPinned = false
		console.SetTheme(NewTheme(TrueColor, BackgroundDark))
		console.Screen()
		console.Heading("Example Video", "Ctrl+C stops the download")
		progress := console.Progress()
		defer progress.Stop()
		progress.Show(Sample{Known: true, Fraction: 0.5, Detail: "49.2 MiB / 98.5 MiB | 7.2 MiB/s | 9s left"})
		<-stop
		return "", nil
	})
	run.waitFor("50%")
	run.resize(20, 45)
	run.waitFor("━")
	close(stop)
	if _, err := run.finish(); err != nil {
		t.Fatal(err)
	}
	run.requireFits(45, "Example Video", "50%")
}

func TestEscapeClearsAFilterBeforeItGoesBack(t *testing.T) {
	run := startTerminalPrompt(t, func(console *Console, in *os.File) (string, error) {
		return console.SelectItems(in, "Subtitles", []MenuItem{{ID: "en", Label: "English"}, {ID: "de", Label: "German"}}, "en", 8, true)
	})
	run.waitFor("Type to filter")
	run.send("ger")
	run.waitFor("Clear filter")
	drawn := len(run.output())
	run.send("\x1b")
	for deadline := time.Now().Add(3 * time.Second); !strings.Contains(run.output()[drawn:], "Type to filter"); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("Esc did not clear the filter:\n%q", run.output()[drawn:])
		}
	}
	run.send("\x1b")
	select {
	case result := <-run.result:
		if !errors.Is(result.err, ErrBack) {
			t.Fatalf("the second Esc returned %v, want Back", result.err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the second Esc did not go back")
	}
}

func TestALongMenuMovesByPages(t *testing.T) {
	options := make([]string, 40)
	for index := range options {
		options[index] = "Track " + strconv.Itoa(index)
	}
	run := startTerminalPrompt(t, func(console *Console, in *os.File) (string, error) {
		selected, err := console.Select(in, "Choose a track", options, 0, 8, true)
		return strconv.Itoa(selected), err
	})
	run.waitFor("1/40")
	for _, step := range []struct{ key, position string }{
		{"\x1b[6~", "9/40"}, {"\x1b[F", "40/40"}, {"\x1b[5~", "32/40"}, {"\x1b[H", "1/40"}, {"\x1b[6~\x1b[6~", "17/40"},
	} {
		drawn := len(run.output())
		run.send(step.key)
		for deadline := time.Now().Add(3 * time.Second); !strings.Contains(run.output()[drawn:], " "+step.position); time.Sleep(5 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("%q did not lead to %s:\n%q", step.key, step.position, run.output()[drawn:])
			}
		}
	}
	if selected, err := run.finish(); err != nil || selected != "16" {
		t.Fatalf("menu returned (%q, %v), want two pages down", selected, err)
	}
}

func TestARowThatActsWaitsToBeSeen(t *testing.T) {
	typed := make(chan struct{})
	run := startTerminalPrompt(t, func(console *Console, in *os.File) (string, error) {
		<-typed
		return console.SelectItems(in, "Start?", []MenuItem{{ID: "now", Label: "Download", Acts: true}, {ID: "back", Label: "Back"}}, "now", 8, false)
	})
	// The second half of a double press, already there when the menu opens.
	run.send("\r")
	close(typed)
	run.waitFor("Start?")
	select {
	case result := <-run.result:
		t.Fatalf("an Enter from the screen before chose %q", result.line)
	case <-time.After(actingDelay + 50*time.Millisecond):
	}
	if selected, err := run.finish(); err != nil || selected != "now" {
		t.Fatalf("menu returned (%q, %v), want the row that acts", selected, err)
	}
}

func TestAHeldEnterDoesNotAct(t *testing.T) {
	run := startTerminalPrompt(t, func(console *Console, in *os.File) (string, error) {
		return console.SelectItems(in, "What now?", []MenuItem{{ID: "open", Label: "Open file", Acts: true}, {ID: "back", Label: "Back"}}, "open", 8, false)
	})
	run.waitFor("What now?")
	for range 8 {
		run.send("\r")
		time.Sleep(actingDelay / 5)
	}
	select {
	case result := <-run.result:
		t.Fatalf("a key that was held chose %q", result.line)
	case <-time.After(actingDelay):
	}
	if selected, err := run.finish(); err != nil || selected != "open" {
		t.Fatalf("menu returned (%q, %v), want the row that acts", selected, err)
	}
}

func TestAKeyHeldSinceTheMenuBeforeDoesNotAct(t *testing.T) {
	for _, test := range []struct {
		name string
		// more is how often the key comes again, once it has been down long enough.
		more int
		want string
	}{{"held", 4, "back"}, {"pressed twice", 0, "now"}} {
		t.Run(test.name, func(t *testing.T) {
			run := startTerminalPrompt(t, func(console *Console, in *os.File) (string, error) {
				if _, err := console.SelectItems(in, "Format?", []MenuItem{{ID: "mp4", Label: "MP4"}}, "mp4", 8, false); err != nil {
					return "", err
				}
				return console.SelectItems(in, "Start?", []MenuItem{{ID: "now", Label: "Download", Acts: true}, {ID: "back", Label: "Back"}}, "now", 8, false)
			})
			run.waitFor("Format?")
			run.send("\r")
			run.waitFor("Start?")
			time.Sleep(actingDelay + 100*time.Millisecond)
			for range 1 + test.more {
				run.send("\r")
				time.Sleep(90 * time.Millisecond)
			}
			if test.more > 0 {
				run.send("\x1b[B\r")
			}
			if result := <-run.result; result.err != nil || result.line != test.want {
				t.Fatalf("menu returned (%q, %v), want %q", result.line, result.err, test.want)
			}
		})
	}
}

func TestAShortWindowKeepsWhatTheScreenIsFor(t *testing.T) {
	for _, window := range []pty.Winsize{{Rows: 15, Cols: 40}, {Rows: 12, Cols: 80}} {
		run := startTerminalPrompt(t, func(console *Console, in *os.File) (string, error) {
			console.widthPinned = false
			if err := pty.Setsize(in, &window); err != nil {
				return "", err
			}
			console.SetSteps("Link", "Media", "Format", "Review", "Download")
			console.Screen()
			console.Step(5)
			console.Heading("Example Video", "Example Channel")
			console.Alert("Not enough disk space", "Free some space or choose another folder.")
			return console.SelectItems(in, "What now?", []MenuItem{
				{ID: "again", Label: "Try again", Detail: "resume the same download where supported"},
				{ID: "folder", Label: "Change download folder", Detail: "~/Downloads/caxxxd"},
				{ID: "details", Label: "Show details", Detail: "the raw output"},
				{ID: "quit", Label: "Quit"},
			}, "again", 16, false)
		})
		run.waitFor("Try again")
		if _, err := run.finish(); err != nil {
			t.Fatal(err)
		}

		output := run.output()
		screen, _, _ := strings.Cut(output[strings.LastIndex(output, "\x1b[2J"):], "A\r\x1b[J")
		for _, needed := range []string{"Not enough disk space", "Free some space", "What now?", "❯ ", "Try again", "Select"} {
			if !strings.Contains(screen, needed) {
				t.Errorf("a window of %dx%d lost %q:\n%q", window.Cols, window.Rows, needed, screen)
			}
		}
		if rows := strings.Count(screen, "\n") + 1; rows > int(window.Rows) {
			t.Errorf("the screen is %d rows tall in a window of %dx%d:\n%q", rows, window.Cols, window.Rows, screen)
		}
	}
}
