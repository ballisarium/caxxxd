package app

import (
	"strings"
	"testing"

	"github.com/ballisarium/caxxxd/internal/ytdlp"
)

func TestItemNumbersAreReadOrRefused(t *testing.T) {
	for text, want := range map[string]string{
		"3, 1-2, 9": "1-3,9", "1-3 7": "1-3,7", " 2 – 4 ": "2-4", "8-": "8-10", "5": "5",
	} {
		numbers, err := parseItems(text, 10)
		var items []int
		for number := range numbers {
			items = append(items, number)
		}
		if got := ytdlp.ItemRanges(items); err != nil || got != want {
			t.Errorf("parseItems(%q) = %q, %v, want %q", text, got, err, want)
		}
	}
	for text, reason := range map[string]string{
		"0": "from 1 to 10", "11": "from 1 to 10", "4-2": "ends before it starts", "first": "not a number", "1-x": "not a range", ",": "enter numbers",
	} {
		if _, err := parseItems(text, 10); err == nil || !strings.Contains(err.Error(), reason) {
			t.Errorf("parseItems(%q) = %v, want %q", text, err, reason)
		}
	}
}
