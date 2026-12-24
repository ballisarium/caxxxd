package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/ballisarium/caxxxd/internal/domain"
)

const maxHistoryEntries = 100

// HistoryEntry records the local result of a completed download.
type HistoryEntry struct {
	Path string `json:"path"`
	Name string `json:"name"`
	Size int64  `json:"size"`
	// Items is how many files a playlist left in the folder at Path. It is zero
	// for a single file.
	Items          int                   `json:"items,omitempty"`
	CompletedAt    time.Time             `json:"completed_at"`
	Mode           domain.MediaMode      `json:"mode"`
	VideoContainer domain.VideoContainer `json:"video_container,omitempty"`
	// MaxHeight is zero for the best there was, and in entries of older versions.
	MaxHeight   int                `json:"max_height,omitempty"`
	AudioFormat domain.AudioFormat `json:"audio_format,omitempty"`
	// SubtitleFormat is empty for plain text, and in entries of older versions.
	SubtitleFormat domain.SubtitleFormat `json:"subtitle_format,omitempty"`
}

// HistoryStore reads and writes download history at a fixed path.
type HistoryStore struct {
	Path string
}

// Load reads saved history. A missing file yields an empty list, and one that makes
// no sense is reported as ErrDamaged. Entries whose media files have since
// disappeared remain available to the caller.
func (s HistoryStore) Load() ([]HistoryEntry, error) {
	payload, err := os.ReadFile(s.Path)
	if errors.Is(err, fs.ErrNotExist) {
		return []HistoryEntry{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read history: %w", err)
	}

	var entries []HistoryEntry
	if err := json.Unmarshal(payload, &entries); err != nil {
		return nil, fmt.Errorf("parse history: %w: %w", ErrDamaged, err)
	}
	if entries == nil {
		return nil, fmt.Errorf("parse history: %w: expected a JSON array", ErrDamaged)
	}
	return entries, nil
}

// Add records a completed local file after verifying it exists as a nonempty
// regular file. The file's basename and size are read from the filesystem. An
// entry with Items is a folder, and its Size is what the caller verified in it.
func (s HistoryStore) Add(entry HistoryEntry) error {
	return locked(s.Path, func() error { return s.add(entry) })
}

func (s HistoryStore) add(entry HistoryEntry) error {
	entries, err := s.Load()
	if err != nil {
		return err
	}

	info, err := os.Lstat(entry.Path)
	if err != nil {
		return fmt.Errorf("inspect completed file: %w", err)
	}
	size := info.Size()
	switch {
	case entry.Items > 0 && !info.IsDir():
		return fmt.Errorf("inspect completed playlist: path is not a folder")
	case entry.Items > 0:
		size = entry.Size
	case !info.Mode().IsRegular():
		return fmt.Errorf("inspect completed file: path is not a regular file")
	}
	if size <= 0 {
		return fmt.Errorf("inspect completed file: file is empty")
	}

	entry.Name = filepath.Base(entry.Path)
	entry.Size = size
	if entry.CompletedAt.IsZero() {
		entry.CompletedAt = time.Now().UTC()
	}

	updated := make([]HistoryEntry, 0, len(entries)+1)
	updated = append(updated, entry)
	for _, previous := range entries {
		if previous.Path != entry.Path {
			updated = append(updated, previous)
		}
	}
	sort.SliceStable(updated, func(i, j int) bool {
		return updated[i].CompletedAt.After(updated[j].CompletedAt)
	})
	if len(updated) > maxHistoryEntries {
		updated = updated[:maxHistoryEntries]
	}

	return s.save(updated)
}

func (s HistoryStore) save(entries []HistoryEntry) error {
	payload, err := json.MarshalIndent(entries, "", "  ")
	if err != nil {
		return fmt.Errorf("encode history: %w", err)
	}
	return replace(s.Path, append(payload, '\n'))
}
