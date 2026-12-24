package ui

import (
	"bytes"
	"strings"
	"testing"
	"time"
)

func newTestConsole(t *testing.T) (*Console, *bytes.Buffer) {
	t.Helper()

	output := &bytes.Buffer{}
	console := NewConsole(output)
	console.SetWidth(80)
	// A buffer is not a terminal, so the live views would draw nothing at all.
	// Most tests here are about what they would have drawn.
	console.SetAnimated(true)
	return console, output
}

func TestConsoleWidthIsClamped(t *testing.T) {
	console, _ := newTestConsole(t)

	console.SetWidth(20)
	if console.Width() != MinWidth {
		t.Fatalf("width = %d, want it raised to %d", console.Width(), MinWidth)
	}

	console.SetWidth(400)
	if console.Width() != MaxWidth {
		t.Fatalf("width = %d, want it capped at %d", console.Width(), MaxWidth)
	}
}

func TestTheStepBarShowsWhatIsDoneAndWhatIsAhead(t *testing.T) {
	console, output := newTestConsole(t)
	console.SetSteps("Link", "Media", "Format", "Review", "Download")

	console.Step(2)

	for _, fragment := range []string{"✔ Link", "Media", "Format", "Review", "Download", "━", "─"} {
		if !strings.Contains(output.String(), fragment) {
			t.Fatalf("the step bar does not mention %q:\n%s", fragment, output.String())
		}
	}
	if strings.Contains(output.String(), "✔ Media") {
		t.Fatalf("the current step is shown as finished:\n%s", output.String())
	}
}

func TestTheStepBarSurvivesANarrowTerminal(t *testing.T) {
	console, output := newTestConsole(t)
	console.SetWidth(MinWidth)
	console.SetSteps("Link", "Media", "Format", "Review", "Download")

	console.Step(3)

	if !strings.Contains(output.String(), "3/5  Format") {
		t.Fatalf("the step itself must always survive:\n%s", output.String())
	}
	for _, line := range strings.Split(output.String(), "\n") {
		if visibleWidth(line) > console.Width() {
			t.Fatalf("a line is %d columns wide, want at most %d: %q", visibleWidth(line), console.Width(), line)
		}
	}
}

func TestTheStepBarIsNotRedrawnForTheSameStep(t *testing.T) {
	console, output := newTestConsole(t)
	console.SetSteps("Link", "Media", "Format")

	console.Step(3)
	console.Step(3)

	if count := strings.Count(output.String(), "✔ Link"); count != 1 {
		t.Fatalf("the bar was drawn %d times for one step, want 1", count)
	}
}

func TestPanelsKeepTheirBorderWhateverIsInThem(t *testing.T) {
	console, output := newTestConsole(t)

	console.PanelFields(strings.Repeat("Ready to download ", 8), []Field{
		{Label: "Title", Value: strings.Repeat("a very long title ", 12)},
		{Label: "Destination", Value: "/Volumes/" + strings.Repeat("deep/", 30) + "downloads"},
		{Label: "Mode", Value: "Video"},
	})

	for _, line := range strings.Split(strings.TrimRight(output.String(), "\n"), "\n") {
		if line == "" {
			continue
		}
		if visibleWidth(line) != console.Width() {
			t.Fatalf("panel line is %d columns wide, want %d:\n%q", visibleWidth(line), console.Width(), line)
		}
	}
}

func TestTheEdgeOfACardIsPlacedByColumn(t *testing.T) {
	// Terminals do not agree on how wide these are.
	console, output := newTestConsole(t)
	console.SetClearScreens(true)
	for _, title := range []string{"🇯🇵 Tokyo", "I ❤️ you 1️⃣", "समुद्र के किनारे"} {
		output.Reset()
		console.PanelFields("Media", []Field{{Label: "Title", Value: title}})
		if row := strings.Split(output.String(), "\n")[1]; !strings.Contains(row, "\x1b[80G│") {
			t.Errorf("the edge next to %q is not at the last column: %q", title, row)
		}
	}
	for _, character := range []string{"🇯🇵", "❤️", "1️⃣", "👩‍👩‍👧"} {
		if width := visibleWidth(character); width != 2 {
			t.Errorf("%q counts as %d columns, want 2", character, width)
		}
	}
}

func TestEveryRowOfACardIsAsWideAsTheCard(t *testing.T) {
	console, output := newTestConsole(t)
	console.SetTheme(NewTheme(TrueColor, BackgroundDark))
	coloured := console.Theme().Ink.Sprint("The best streams of this source are " + strings.Repeat("Opus and AV1 ", 8))

	for width := MinWidth; width <= MaxWidth; width++ {
		console.SetWidth(width)
		output.Reset()
		console.Notice("Notice", coloured, "broken\nbefore it was given to the card")
		for _, row := range strings.Split(strings.TrimSpace(output.String()), "\n") {
			if got := visibleWidth(row); got != width {
				t.Fatalf("a row is %d columns wide in a card of %d: %q", got, width, row)
			}
		}
	}
}

func TestDirectionMarksAreNotDrawn(t *testing.T) {
	console, output := newTestConsole(t)
	const title = "\u202bשלום\u202c \u2066clip \u202e4pm"

	console.Heading(title, title)
	console.PanelFields(title, []Field{{Label: "Title", Value: title}})
	console.Text(title)

	if strings.ContainsAny(output.String(), "\u202a\u202b\u202c\u202d\u202e\u2066\u2067\u2068\u2069") {
		t.Fatalf("a mark that turns the rest of the row around was sent:\n%q", output.String())
	}
	if !strings.Contains(output.String(), "שלום clip 4pm") {
		t.Fatalf("the text itself is gone:\n%q", output.String())
	}
}

func TestFieldsAlignTheirValues(t *testing.T) {
	console, _ := newTestConsole(t)

	lines := console.fieldRows([]Field{
		{Label: "Title", Value: "Example"},
		{Label: "Destination", Value: "~/Downloads"},
	})

	first := strings.Index(lines[0], "Example")
	second := strings.Index(lines[1], "~/Downloads")
	if first != second {
		t.Fatalf("values start at %d and %d, want one column:\n%s", first, second, strings.Join(lines, "\n"))
	}
}

func TestFieldsShortenPathsFromTheFront(t *testing.T) {
	console, _ := newTestConsole(t)

	lines := console.fieldRows([]Field{
		{Label: "Folder", Value: "/Volumes/" + strings.Repeat("deep/", 30) + "downloads"},
	})

	if !strings.HasSuffix(lines[0], "downloads") {
		t.Fatalf("the end of the path was lost: %q", lines[0])
	}
	if !strings.Contains(lines[0], "…") {
		t.Fatalf("a shortened path should say so: %q", lines[0])
	}
}

func TestACommandToRunIsNeverCut(t *testing.T) {
	console, output := newTestConsole(t)
	console.SetWidth(MinWidth)

	const path = "/opt/homebrew/Cellar/yt-dlp/2026.12.12/libexec/bin/yt-dlp"
	console.AlertFields("caxxxd cannot run without them", []Field{
		{Label: "yt-dlp", Value: "found at " + path + ", but it would not run", Whole: true},
		{Label: "Install with", Value: "brew install yt-dlp ffmpeg", Whole: true},
	})

	card := strings.Join(strings.Fields(strings.ReplaceAll(output.String(), "│", " ")), "")
	for _, whole := range []string{"foundat" + path + ",butitwouldnotrun", "brewinstallyt-dlpffmpeg"} {
		if !strings.Contains(card, whole) {
			t.Fatalf("the card lost a part of %q:\n%s", whole, output.String())
		}
	}
	for _, line := range strings.Split(strings.TrimSpace(output.String()), "\n") {
		if visibleWidth(line) != console.Width() {
			t.Fatalf("a line of the card is %d columns wide, want %d:\n%s", visibleWidth(line), console.Width(), output.String())
		}
	}
}

func TestResultPanelsAreLabelled(t *testing.T) {
	console, output := newTestConsole(t)

	console.Success("Download complete", "one line")
	console.Notice("About MP4", "another line")
	console.Alert("Invalid link", "a third line")

	for _, fragment := range []string{
		"✔ Download complete", "• About MP4", "✖ Invalid link",
		"one line", "another line", "a third line",
	} {
		if !strings.Contains(output.String(), fragment) {
			t.Fatalf("expected %q in:\n%s", fragment, output.String())
		}
	}
}

func TestBulletsRenderEveryItem(t *testing.T) {
	console, output := newTestConsole(t)

	console.Bullets([]string{"first line", "second line"})

	if !strings.Contains(output.String(), "first line") || !strings.Contains(output.String(), "second line") {
		t.Fatalf("bullets lost an item:\n%s", output.String())
	}
}

func TestLogoNamesTheProduct(t *testing.T) {
	console, output := newTestConsole(t)

	console.Logo("1.2.3")

	if !strings.Contains(output.String(), "caxxxd") {
		t.Fatalf("the product name is missing:\n%s", output.String())
	}
	if !strings.Contains(output.String(), "1.2.3") {
		t.Fatalf("the version is missing:\n%s", output.String())
	}
	if len(strings.Split(strings.TrimSpace(output.String()), "\n")) > 3 {
		t.Fatal("the opening header uses too much room for the download menu")
	}
}

func TestWrapNeverExceedsTheLineItIsGiven(t *testing.T) {
	tests := []string{
		"short",
		strings.Repeat("word ", 40),
		strings.Repeat("x", 200),
		"label   " + strings.Repeat("y", 120),
		"at /Volumes/External/" + strings.Repeat("Записи/録画/", 9) + "clip.mp4, not found",
	}

	for _, text := range tests {
		lines := wrap(text, 30)
		for _, line := range lines {
			if visibleWidth(line) > 30 {
				t.Fatalf("wrap produced a %d column line from %q", visibleWidth(line), text)
			}
		}
		unspaced := strings.NewReplacer(" ", "")
		if got, want := unspaced.Replace(strings.Join(lines, "")), unspaced.Replace(text); got != want {
			t.Fatalf("wrap turned %q into %q", want, got)
		}
	}
}

func TestNothingThatExplainsIsCutShort(t *testing.T) {
	console, output := newTestConsole(t)
	console.SetWidth(MinWidth)
	const path = "/Volumes/External/Projects/Recordings/December/FinalVideos"

	console.Text("Saved to " + path)
	console.Hint("Completed in " + path)
	console.Bullets([]string{"ERROR: could not write to " + path})
	for _, line := range console.menuDescription(MenuItem{Label: "Download folder", Detail: path}, 15, MinWidth, menuMostLines) {
		console.line(line)
	}

	if found := strings.Count(strings.Join(strings.Fields(output.String()), ""), path); found != 4 {
		t.Fatalf("the path is there in full %d times, want 4:\n%s", found, output.String())
	}
}

func TestTruncatePathKeepsTheTail(t *testing.T) {
	got := truncatePath("/Users/someone/Movies/incoming/downloads", 20)

	if visibleWidth(got) != 20 {
		t.Fatalf("truncatePath = %q, %d columns, want 20", got, visibleWidth(got))
	}
	if !strings.HasSuffix(got, "downloads") {
		t.Fatalf("truncatePath = %q, want it to end at the folder", got)
	}
	if !strings.HasPrefix(got, "…") {
		t.Fatalf("truncatePath = %q, want it to say what it dropped", got)
	}
}

func TestTheDownloadLineKeepsMovingWithoutNewSamples(t *testing.T) {
	console, output := newTestConsole(t)
	progress := console.Progress()

	// ffmpeg reports nothing while it merges, so this is the whole of what the
	// view has to work with for as long as that takes.
	progress.Show(Sample{Detail: "Merging streams and writing metadata"})
	time.Sleep(spinnerDelay * 4)
	progress.Stop()

	frames := 0
	for _, frame := range spinnerFrames {
		if strings.Contains(output.String(), frame) {
			frames++
		}
	}
	if frames < 2 {
		t.Fatalf("the line drew %d frames while nothing changed, want it to keep moving", frames)
	}
}

func TestTheDownloadLineNeverLeavesAnOlderVersionOfItself(t *testing.T) {
	console, output := newTestConsole(t)
	progress := console.Progress()

	// Switching between the spinner and the bar is normal: the size becomes
	// known, then a merge starts. None of it may stack up.
	progress.Show(Sample{Detail: "1.0 MiB downloaded, size unknown"})
	progress.Show(Sample{Known: true, Fraction: 0.4, Detail: "4.0 MiB / 10.0 MiB"})
	progress.Show(Sample{Detail: "Merging streams and writing metadata"})
	progress.Stop()

	if strings.Contains(output.String(), "\n") {
		t.Fatalf("the download view broke onto a second line:\n%q", output.String())
	}
}

func TestALongWaitIsCountedSoItLooksSlowRatherThanStuck(t *testing.T) {
	console, output := newTestConsole(t)
	progress := console.Progress()

	progress.Show(Sample{Detail: "Merging streams and writing metadata"})
	time.Sleep(patienceDelay + spinnerDelay*3)
	progress.Stop()

	if !strings.Contains(output.String(), "  ·  ") {
		t.Fatalf("a message that sat still for %v never said how long:\n%q", patienceDelay, output.String())
	}
}

func TestTheBarReportsAPercentage(t *testing.T) {
	console, output := newTestConsole(t)
	progress := console.Progress()

	progress.Show(Sample{Known: true, Fraction: 0.635, Detail: "6.3 MiB / 10.0 MiB"})
	progress.Stop()

	if !strings.Contains(output.String(), "64%") {
		t.Fatalf("the bar did not report where it had got to:\n%q", output.String())
	}
}

func TestProgressShowsBothHalvesOfADownload(t *testing.T) {
	console, output := newTestConsole(t)
	progress := console.Progress()

	progress.Show(Sample{Detail: "1.0 MiB downloaded, size unknown"})
	progress.Show(Sample{Known: true, Fraction: 0.5, Detail: "2.0 MiB / 4.0 MiB"})
	progress.Stop()

	screen := output.String()
	if !strings.Contains(screen, "size unknown") {
		t.Fatalf("the waiting line never appeared:\n%s", screen)
	}
	if !strings.Contains(screen, "2.0 MiB / 4.0 MiB") {
		t.Fatalf("the bar never showed its numbers:\n%s", screen)
	}
}

func TestProgressRestartsForASecondStream(t *testing.T) {
	console, output := newTestConsole(t)
	progress := console.Progress()

	progress.Show(Sample{Known: true, Fraction: 0.9, Detail: "part 1"})
	progress.Show(Sample{Known: true, Fraction: 0.1, Detail: "part 2"})
	progress.Stop()

	if !strings.Contains(output.String(), "part 2") {
		t.Fatalf("the bar did not restart for the second stream:\n%s", output.String())
	}
}

func TestScreenClearsOnATerminal(t *testing.T) {
	console, output := newTestConsole(t)
	console.SetClearScreens(true)

	console.Screen()

	if !strings.HasPrefix(output.String(), "\x1b[H\x1b[2J") {
		t.Fatalf("a new screen should start by wiping the last one, got %q", output.String())
	}
}

func TestScreenLeavesAPlainStreamAlone(t *testing.T) {
	console, output := newTestConsole(t)

	// A buffer is not a terminal, so there is nothing to clear and escape
	// codes would only end up in the middle of the text.
	console.Screen()

	if output.String() != "" {
		t.Fatalf("a plain stream was written to on a screen change: %q", output.String())
	}
}

func TestANewScreenRedrawsTheStepBar(t *testing.T) {
	console, output := newTestConsole(t)
	console.SetSteps("Link", "Media", "Format")

	console.Step(3)
	console.Screen()
	console.Step(3)

	// Within one screen an unchanged bar is not repeated; across a wipe it has
	// to come back, because nothing survives the wipe.
	if count := strings.Count(output.String(), "✔ Link"); count != 2 {
		t.Fatalf("the bar was drawn %d times across two screens, want 2", count)
	}
}

func TestSpinnerResolvesIntoOneLine(t *testing.T) {
	console, output := newTestConsole(t)

	spinner := console.Spinner("Looking for yt-dlp")
	spinner.Done("yt-dlp is ready")

	if !strings.Contains(output.String(), "✔ yt-dlp is ready") {
		t.Fatalf("the spinner did not resolve:\n%q", output.String())
	}
}

func TestSpinnerFailureIsMarkedDifferently(t *testing.T) {
	console, output := newTestConsole(t)

	console.Spinner("Reading the page").Fail("that link did not resolve")

	if !strings.Contains(output.String(), "✖ that link did not resolve") {
		t.Fatalf("a failed spinner should be marked as one:\n%q", output.String())
	}
}

func TestALongLookupSaysHowToStopIt(t *testing.T) {
	console, output := newTestConsole(t)

	spinner := console.Spinner("Asking yt-dlp what this is")
	spinner.mutex.Lock()
	spinner.started = time.Now().Add(-12 * time.Second)
	spinner.mutex.Unlock()
	time.Sleep(spinnerDelay * 3)
	spinner.Stop()

	if !strings.Contains(output.String(), "Asking yt-dlp what this is · 12s · Ctrl+C to stop") {
		t.Fatalf("the spinner did not say how long it has taken:\n%q", output.String())
	}
}

func TestStoppingASpinnerTwiceIsSafe(t *testing.T) {
	console, _ := newTestConsole(t)

	spinner := console.Spinner("Working")
	spinner.Stop()
	spinner.Stop()
}

// firstLine is the first non-empty line of what was drawn.
func firstLine(text string) string {
	for _, line := range strings.Split(text, "\n") {
		if strings.TrimSpace(line) != "" {
			return line
		}
	}
	return ""
}

func TestNothingDriftsRightWhileTheTerminalIsRaw(t *testing.T) {
	console, output := newTestConsole(t)

	// Raw mode turns off the translation that returns the carriage, so a line
	// drawn without one leaves the next thing starting where it ended.
	console.setRaw(true)
	console.Hint("Ctrl+U clears the line")
	console.setRaw(false)

	if !strings.HasSuffix(output.String(), "\r\n") {
		t.Fatalf("a line drawn in raw mode must carry its own carriage return: %q", output.String())
	}
}

func TestOrdinaryLinesDoNotCarryACarriageReturn(t *testing.T) {
	console, output := newTestConsole(t)

	console.Hint("Ctrl+U clears the line")

	if strings.Contains(output.String(), "\r") {
		t.Fatalf("a line outside raw mode needs no carriage return: %q", output.String())
	}
}

func TestTruncatePathSurvivesWideCharacters(t *testing.T) {
	// The tail is measured in columns. Taking it by rune count reads before
	// the start of the string as soon as a path holds anything wider than one
	// column, which is a panic rather than a short line.
	tests := []struct {
		path  string
		width int
	}{
		{"/" + strings.Repeat("漢", 30), 40},
		{"/Users/someone/" + strings.Repeat("動画", 10) + "/downloads", 24},
		{strings.Repeat("🎬", 20), 10},
		{strings.Repeat("漢", 5), 2},
	}

	for _, test := range tests {
		got := truncatePath(test.path, test.width)
		if visibleWidth(got) > test.width {
			t.Fatalf("truncatePath(%q, %d) = %q, %d columns wide",
				test.path, test.width, got, visibleWidth(got))
		}
	}
}

func TestTruncatePathKeepsAsMuchOfTheTailAsFits(t *testing.T) {
	got := truncatePath("/Users/someone/"+strings.Repeat("動画", 10)+"/downloads", 24)

	if !strings.HasSuffix(got, "downloads") {
		t.Fatalf("truncatePath = %q, want it to end at the folder", got)
	}
}

func TestLiveViewsDrawNothingIntoATranscript(t *testing.T) {
	// A file keeps every frame an animation ever drew: a spinner would land in
	// it as the same sentence over and over. The outcome still gets printed.
	console, output := newTestConsole(t)
	console.SetAnimated(false)

	progress := console.Progress()
	progress.Show(Sample{Known: true, Fraction: 0.5, Detail: "2.0 MiB / 4.0 MiB"})
	progress.Stop()

	spinner := console.Spinner("Looking for yt-dlp and ffmpeg")
	spinner.Done("yt-dlp and ffmpeg are ready")

	if strings.Contains(output.String(), "2.0 MiB / 4.0 MiB") {
		t.Fatalf("the progress bar drew into a transcript:\n%q", output.String())
	}
	if strings.Contains(output.String(), "Looking for") {
		t.Fatalf("the spinner drew into a transcript:\n%q", output.String())
	}
	if !strings.Contains(output.String(), "yt-dlp and ffmpeg are ready") {
		t.Fatalf("the outcome should still be reported:\n%q", output.String())
	}
}

func TestTheProgressLineLeavesOutWhatDoesNotFit(t *testing.T) {
	progress := &Progress{console: &Console{}}
	for room, want := range map[int]string{
		60: "1.6 MiB / 4.6 MiB · 1.2 MiB/s · 3s left", 30: "1.6 MiB / 4.6 MiB · 1.2 MiB/s", 20: "1.6 MiB / 4.6 MiB", 10: "1.6 MiB /…",
	} {
		if got := progress.numbers("1.6 MiB / 4.6 MiB | 1.2 MiB/s | 3s left", room); styleCode.ReplaceAllString(got, "") != want {
			t.Errorf("%d columns hold %q, want %q", room, got, want)
		}
	}
}
