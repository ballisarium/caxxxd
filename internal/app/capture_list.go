package app

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/ballisarium/caxxxd/internal/browser"
	"github.com/ballisarium/caxxxd/internal/ui"
)

type LiveChoice struct {
	Key string
	Choice
}
type livePrompter interface {
	ChooseLive(string, func() ([]LiveChoice, error), string) (string, error)
}

func captureDetail(item browser.Candidate) string {
	parts := []string{}
	if item.Size > 0 {
		parts = append(parts, ui.FormatSize(item.Size, item.Approximate))
	} else {
		parts = append(parts, "size unknown")
	}
	if item.Height > 0 {
		parts = append(parts, strconv.Itoa(item.Height)+"p")
	}
	if item.Duration > 0 {
		parts = append(parts, ui.FormatDuration(item.Duration))
	}
	if item.Source != "" {
		parts = append(parts, item.Source)
	} else {
		parts = append(parts, item.Host)
	}
	if item.Codecs != "" {
		parts = append(parts, item.Codecs)
	}
	return strings.Join(parts, " · ")
}

// The rows of the capture list that are no media.
const (
	captureWaiting = "waiting"
	captureBack    = "back"
)

// chooseCapture returns the ID of the chosen media, -1 to show the list again,
// or -2 to leave it.
func (a *App) chooseCapture(ctx context.Context) (int, error) {
	choices := func() ([]LiveChoice, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if err := a.capture.Err(); err != nil {
			return nil, err
		}
		items := a.capture.Candidates()
		rows := make([]LiveChoice, 0, len(items)+2)
		for i, item := range items {
			rows = append(rows, LiveChoice{Key: strconv.Itoa(item.ID), Choice: Choice{Label: fmt.Sprintf("%d · %s", i+1, item.Kind), Detail: captureDetail(item)}})
		}
		if len(rows) == 0 {
			// The first media takes the place of this row, and the cursor with it.
			rows = append(rows, LiveChoice{Key: captureWaiting, Choice: Choice{Label: "Nothing yet", Detail: "start playback in the browser, and the media appears here"}})
		}
		return append(rows, LiveChoice{Key: captureBack, Choice: backChoice}), nil
	}
	var key string
	if live, ok := a.prompt.(livePrompter); ok {
		var err error
		key, err = live.ChooseLive("Captured media", choices, a.captureCursor)
		if err != nil {
			return -1, err
		}
	} else {
		rows, err := choices()
		if err != nil {
			return -1, err
		}
		static := make([]Choice, len(rows))
		for i := range rows {
			static[i] = rows[i].Choice
		}
		picked, err := a.prompt.Choose("Captured media", static, 0)
		if err != nil {
			return -1, err
		}
		key = rows[picked].Key
	}
	a.captureCursor = key
	switch key {
	case captureWaiting:
		return -1, nil
	case captureBack:
		return -2, nil
	}
	return strconv.Atoi(key)
}
