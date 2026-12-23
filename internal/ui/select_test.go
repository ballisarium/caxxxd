package ui

import (
	"strings"
	"testing"
)

func menuLines(items []MenuItem, room int) []string {
	label := menuLabelWidth(items, room)
	lines := make([]string, len(items))
	for index, item := range items {
		name, detail := menuText(item, label, room)
		lines[index] = name + detail
	}
	return lines
}

func TestAMenuAlignsTheDetailsAgainstEachOther(t *testing.T) {
	lines := menuLines([]MenuItem{
		{Label: "MKV", Detail: "maximum source quality"},
		{Label: "WebM", Detail: "VP9/AV1 + Opus"},
	}, 100)

	first := strings.Index(lines[0], "maximum")
	second := strings.Index(lines[1], "VP9")
	if first != second {
		t.Fatalf("details start at %d and %d, want one column:\n%s", first, second, strings.Join(lines, "\n"))
	}
}

func TestAMenuDoesNotAlignATableAgainstAWayBack(t *testing.T) {
	// A stream table is one long label per row with nothing after it. Padding
	// a short row to that width would strand its few words off to the right.
	row := "137      video  1920x1080   30   avc1         4500 kbps   71.5 MiB   mp4"
	lines := menuLines([]MenuItem{
		{Label: row},
		{Label: "‹ Back", Detail: "return to the previous step"},
	}, 100)

	if lines[0] != row {
		t.Fatalf("a table row was rewritten: %q", lines[0])
	}
	if lines[1] != "‹ Back   return to the previous step" {
		t.Fatalf("the way back was padded to the table's width: %q", lines[1])
	}
}

func TestNoMenuRowIsWiderThanTheTerminal(t *testing.T) {
	// A row that does not fit wraps, and the menu redraws by counting rows:
	// the overflow would stay on screen as the selection moved.
	const room = MinWidth - 2*margin

	for _, line := range menuLines([]MenuItem{
		{Label: "Manual format selection", Detail: "pick exact streams from the table"},
		{Label: "Best available", Detail: "whatever the site offers"},
		{Label: "MP4", Detail: "H.264 + AAC/M4A where available, better Apple compatibility"},
		{Label: strings.Repeat("very long label ", 8)},
		{Label: strings.Repeat("動画", 20), Detail: "wide characters"},
	}, room) {
		if width := visibleWidth(line); width > room {
			t.Fatalf("a row is %d columns wide in %d columns of room: %q", width, room, line)
		}
	}
}

func TestTheKeysStayReadableInTheNarrowestWindow(t *testing.T) {
	console, _ := newTestConsole(t)
	console.SetWidth(MinWidth)
	items := []MenuItem{{ID: "one", Label: "One"}}

	view, _ := console.menuView(nil, "Pick one", items, rankMenuItems("o", items), 0, 0, 0, "o", menuOptions{height: 8, filter: true})
	for _, line := range view {
		if visibleWidth(line) > MinWidth {
			t.Fatalf("a menu line is %d columns wide, want at most %d: %q", visibleWidth(line), MinWidth, line)
		}
	}
	for _, key := range []string{"Enter Select", "Ctrl+U Clear filter", "Esc Back", "Ctrl+C Quit"} {
		if !strings.Contains(strings.Join(view, "\n"), key) {
			t.Fatalf("the menu does not say %q:\n%s", key, strings.Join(view, "\n"))
		}
	}
}
