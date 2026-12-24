package app

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/ballisarium/caxxxd/internal/ui"
	"github.com/ballisarium/caxxxd/internal/ytdlp"
)

// pickSeveral lets any number of rows be marked. It reports false when it was left
// without an answer, and the marks are not to be used then.
func (a *App) pickSeveral(current stage, question string, rows []Choice, marked map[int]bool) (bool, error) {
	cursor := 1
	for index := range rows {
		if marked[index] {
			cursor = index + 1
			break
		}
	}
	for {
		count := 0
		choices := make([]Choice, 0, len(rows)+2)
		choices = append(choices, Choice{})
		for index, row := range rows {
			mark := "  "
			if marked[index] {
				mark = "✓ "
				count++
			}
			if row.Search == "" {
				row.Search = row.Label
			}
			row.Label = mark + row.Label
			choices = append(choices, row)
		}
		choices[0] = Choice{Label: "Done", Detail: fmt.Sprintf("%d of %d chosen", count, len(rows)), Search: "done"}
		choices = append(choices, backChoice)

		picked, err := a.prompt.Choose(question+" · Enter marks", choices, cursor)
		switch {
		case errors.Is(err, ErrBack), err == nil && picked == len(choices)-1:
			return false, nil
		case err != nil:
			return false, err
		case picked == 0 && count > 0:
			return true, nil
		case picked == 0:
			a.carryHint("Nothing is chosen yet. Move to a row and press Enter.")
		default:
			marked[picked-1] = !marked[picked-1]
			cursor = picked
		}
		a.screen(current)
	}
}

// entries are the items of the list that were asked for.
func (a *App) entries() []ytdlp.Entry {
	if len(a.items) == 0 {
		return a.info.Entries
	}
	chosen := make([]ytdlp.Entry, 0, len(a.items))
	for _, entry := range a.info.Entries {
		if slices.Contains(a.items, entry.Position) {
			chosen = append(chosen, entry)
		}
	}
	return chosen
}

// itemsOffered reports whether a part of the list can be chosen. yt-dlp would apply
// the numbers to each list inside the list as well.
func (a *App) itemsOffered() bool {
	return a.info.Playlist && !a.info.Nested && a.info.Items > 1 && len(a.batch) == 0
}

// chosenLabel says how much of the list is going to be downloaded.
func (a *App) chosenLabel() string {
	if len(a.items) == 0 {
		return "all " + strconv.Itoa(a.info.Items)
	}
	return fmt.Sprintf("%d of %d", len(a.items), a.info.Items)
}

// askItems chooses what to take from a list.
func (a *App) askItems() (stage, error) {
	initial := 0
	if len(a.items) > 0 {
		initial = 2
	}
	picked, err := a.prompt.Choose("Which items?", []Choice{
		{Label: "All of them", Detail: counted(a.info.Items, "item")},
		{Label: "By number", Detail: "for example " + numbersExample(a.info.Items)},
		{Label: "Pick from a list", Detail: "mark the ones you want"},
		backChoice,
	}, initial)
	if err != nil {
		return stageItems, err
	}
	switch picked {
	case 0:
		a.items = nil
		return stageReview, nil
	case 1:
		return stageItemNumbers, nil
	case 2:
		return a.pickItems()
	default:
		return stageReview, nil
	}
}

func (a *App) askItemNumbers() (stage, error) {
	last := a.info.Entries[len(a.info.Entries)-1].Position
	typed, err := a.ask("Which items?", fmt.Sprintf("Numbers from 1 to %d, for example %s", last, numbersExample(last)), ytdlp.ItemRanges(a.items))
	if errors.Is(err, ErrBack) {
		return stageItems, nil
	}
	if err != nil {
		return stageItemNumbers, err
	}
	if strings.TrimSpace(typed) == "" {
		return stageItems, nil
	}
	numbers, err := parseItems(typed, last)
	if err != nil {
		a.reject(typed, "Check the numbers", err.Error())
		return stageItemNumbers, nil
	}
	a.items = nil
	for _, entry := range a.info.Entries {
		if numbers[entry.Position] {
			a.items = append(a.items, entry.Position)
		}
	}
	if len(a.items) == len(a.info.Entries) {
		a.items = nil
	}
	return stageReview, nil
}

// numbersExample shows how numbers are written, with some that are there.
func numbersExample(last int) string {
	switch {
	case last < 4:
		return "1-2"
	case last < 8:
		return "1-2, 4"
	default:
		return "1-3, 7"
	}
}

// dash is the sign of a range, as a keyboard or copied text may have it.
var dash = regexp.MustCompile(`\s*[-–—]\s*`)

// parseItems reads numbers and ranges such as "3, 7, 12-20". "50-" goes to the end.
func parseItems(text string, last int) (map[int]bool, error) {
	text = dash.ReplaceAllString(text, "-")
	numbers := map[int]bool{}
	for _, part := range strings.FieldsFunc(text, func(char rune) bool { return char == ',' || char == ';' || unicode.IsSpace(char) }) {
		from, to, ranged := strings.Cut(part, "-")
		start, err := strconv.Atoi(from)
		if err != nil {
			return nil, fmt.Errorf("%q is not a number or a range such as 3-7", part)
		}
		end := start
		if ranged {
			end = last
			if to != "" {
				if end, err = strconv.Atoi(to); err != nil {
					return nil, fmt.Errorf("%q is not a range such as 3-7", part)
				}
			}
		}
		switch {
		case start < 1 || start > last || end > last:
			return nil, fmt.Errorf("%s is not there: the numbers go from 1 to %d", part, last)
		case end < start:
			return nil, fmt.Errorf("%s ends before it starts", part)
		}
		for number := start; number <= end; number++ {
			numbers[number] = true
		}
	}
	if len(numbers) == 0 {
		return nil, errors.New("enter numbers such as 1-3, 7")
	}
	return numbers, nil
}

func (a *App) pickItems() (stage, error) {
	rows := make([]Choice, 0, len(a.info.Entries))
	marked := map[int]bool{}
	for index, entry := range a.info.Entries {
		detail := ""
		if entry.Gone {
			detail = "not available"
		} else if entry.Duration > 0 {
			detail = ui.FormatDuration(entry.Duration)
		}
		title := fmt.Sprintf("%d · %s", entry.Position, entryTitle(entry))
		rows = append(rows, Choice{Label: title, Detail: detail})
		marked[index] = slices.Contains(a.items, entry.Position)
	}
	a.screen(stageItems)
	done, err := a.pickSeveral(stageItems, "Which items?", rows, marked)
	if err != nil || !done {
		return stageItems, err
	}
	a.items = nil
	for index, entry := range a.info.Entries {
		if marked[index] {
			a.items = append(a.items, entry.Position)
		}
	}
	if len(a.items) == len(a.info.Entries) {
		a.items = nil
	}
	return stageReview, nil
}

func entryTitle(entry ytdlp.Entry) string {
	switch {
	case entry.Title != "":
		return entry.Title
	case entry.ID != "":
		return entry.ID
	default:
		return "Untitled"
	}
}
