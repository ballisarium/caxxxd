package app

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/ballisarium/caxxxd/internal/config"
	"github.com/ballisarium/caxxxd/internal/domain"
	"github.com/ballisarium/caxxxd/internal/ui"
)

func (a *App) historyStore() config.HistoryStore {
	return config.HistoryStore{
		Path: filepath.Join(filepath.Dir(a.options.ConfigStore.Path), "history.json"),
	}
}

// recordHistory saves only the verified local output and the choices needed to
// repeat it. History is optional, so a failed save only leaves a quiet hint.
func (a *App) recordHistory() {
	entry := config.HistoryEntry{
		Path:        a.completedPath,
		CompletedAt: time.Now().UTC(),
		Mode:        a.mode,
	}
	switch a.mode {
	case domain.MediaModeVideo:
		// Streams picked by hand keep the container they come in.
		if !a.manual.chosen() {
			entry.VideoContainer, entry.MaxHeight = a.container, a.maxHeight
		}
	case domain.MediaModeAudio:
		entry.AudioFormat = a.audioFormat
	case domain.MediaModeSubtitles:
		entry.SubtitleFormat = a.subtitleFormat
	}

	// A playlist is remembered by its folder. A hundred songs would push out
	// everything else.
	var err error
	if a.completedPath != "" {
		for _, path := range slices.Backward(append([]string{a.completedPath}, a.others...)) {
			entry.Path = path
			err = errors.Join(err, a.addToHistory(entry))
		}
	}
	folders, files := folders(a.playlist.files)
	for _, folder := range folders {
		entry.Path, entry.Items, entry.Size = folder, len(files[folder]), sizeOf(files[folder])
		err = errors.Join(err, a.addToHistory(entry))
	}
	if err != nil {
		a.carryHint("Download history could not be saved.")
	}
}

// addToHistory starts a new history when the old one is damaged.
func (a *App) addToHistory(entry config.HistoryEntry) error {
	err := a.historyStore().Add(entry)
	if errors.Is(err, config.ErrDamaged) && a.renew("The download history", a.historyStore().Path) {
		err = a.historyStore().Add(entry)
	}
	return err
}

// renew puts a damaged file of settings aside, and says so once: the next time there
// is a new one.
func (a *App) renew(what, path string) bool {
	kept, err := config.SetAside(path)
	if err != nil {
		return false
	}
	a.carry(what+" was damaged", "A new one was started. The old file is kept as "+shown(collapseHome(kept, a.options.Home)))
	return true
}

// askHistory lets the user open a previous output or start again with its
// local preferences. History paths stay local; source URLs are never recorded.
func (a *App) askHistory() (stage, error) {
	entries, err := a.historyStore().Load()
	if err != nil {
		if !errors.Is(err, config.ErrDamaged) || !a.renew("The download history", a.historyStore().Path) {
			a.carryHint("Download history could not be read.")
		}
		return stageSource, nil
	}
	if len(entries) == 0 {
		a.carryHint("No completed downloads in history yet.")
		return stageSource, nil
	}

	available := make([]bool, len(entries))
	choices := make([]Choice, 0, len(entries)+1)
	for index, entry := range entries {
		name := shown(filepath.Base(entry.Path))
		if entry.Path == "" {
			name = "Unknown file"
		}
		available[index] = historyAvailable(entry)
		choices = append(choices, Choice{
			Label:  name,
			Detail: historyEntryDetail(entry, available[index]) + " · " + shown(collapseHome(filepath.Dir(entry.Path), a.options.Home)),
		})
	}
	choices = append(choices, backChoice)

	picked, err := a.prompt.Choose("Download history", choices, min(a.historyAt, len(entries)))
	if err != nil {
		return stageHistory, err
	}
	if picked == len(entries) {
		return stageSource, nil
	}
	if picked < 0 || picked >= len(entries) {
		return stageHistory, errNoSuchChoice
	}

	a.historyAt = picked
	entry := entries[picked]
	actions := make([]Choice, 0, 4)
	actionKinds := make([]historyAction, 0, 4)
	if available[picked] {
		actions = append(actions,
			Choice{Label: "Open", Detail: "open in the default app"},
			Choice{Label: "Show in Finder", Detail: "reveal the file in Finder"},
		)
		actionKinds = append(actionKinds, historyActionOpen, historyActionReveal)
	}
	actions = append(actions,
		Choice{Label: "Repeat with these settings", Detail: "give the link again"},
		backChoice,
	)
	actionKinds = append(actionKinds, historyActionRepeat, historyActionBack)

	selected, err := a.prompt.Choose("History item", actions, 0)
	if err != nil {
		return stageHistory, err
	}
	if selected < 0 || selected >= len(actionKinds) {
		return stageHistory, errNoSuchChoice
	}

	switch actionKinds[selected] {
	case historyActionOpen:
		if err := a.options.OpenFile(entry.Path); err != nil {
			a.carryHint("Could not open the selected file.")
		}
		return stageHistory, nil
	case historyActionReveal:
		if err := a.options.RevealFile(entry.Path); err != nil {
			a.carryHint("Could not reveal the selected file in Finder.")
		}
		return stageHistory, nil
	case historyActionRepeat:
		a.repeatHistoryEntry(entry)
		return stageLink, nil
	default:
		return stageHistory, nil
	}
}

type historyAction uint8

const (
	historyActionOpen historyAction = iota
	historyActionReveal
	historyActionRepeat
	historyActionBack
)

func historyAvailable(entry config.HistoryEntry) bool {
	if entry.Path == "" {
		return false
	}
	info, err := os.Lstat(entry.Path)
	if err != nil {
		return false
	}
	if entry.Items > 0 {
		return info.IsDir()
	}
	return info.Mode().IsRegular() && info.Size() > 0
}

func historyEntryDetail(entry config.HistoryEntry, available bool) string {
	var parts []string
	if !available {
		parts = append(parts, "missing")
	}
	if entry.Items > 0 {
		parts = append(parts, counted(entry.Items, "file"))
	}
	parts = append(parts, ui.FormatSize(entry.Size, false))
	if entry.CompletedAt.IsZero() {
		parts = append(parts, "time unknown")
	} else {
		parts = append(parts, entry.CompletedAt.Local().Format("2006-01-02 15:04"))
	}
	return strings.Join(parts, " · ")
}

func (a *App) repeatHistoryEntry(entry config.HistoryEntry) {
	a.resetForNextDownload()

	a.outputDir, a.borrowedFolder = filepath.Dir(entry.Path), true
	switch entry.Mode {
	case domain.MediaModeVideo:
		a.mode = domain.MediaModeVideo
		if entry.VideoContainer != "" {
			a.container, a.maxHeight = entry.VideoContainer, entry.MaxHeight
		}
	case domain.MediaModeAudio:
		a.mode = domain.MediaModeAudio
		if entry.AudioFormat != "" {
			a.audioFormat = entry.AudioFormat
		}
	case domain.MediaModeSubtitles:
		a.mode, a.subtitleFormat = domain.MediaModeSubtitles, entry.SubtitleFormat
	case domain.MediaModeCover:
		a.mode = domain.MediaModeCover
	}
}
