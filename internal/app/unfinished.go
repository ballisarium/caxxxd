package app

import (
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ballisarium/caxxxd/internal/domain"
	"github.com/ballisarium/caxxxd/internal/ytdlp"
)

// begunFile is one yt-dlp has announced and not reported as finished.
type begunFile struct {
	// name is what it is downloaded as. A conversion only changes the extension.
	name string
	// before are the files of that name that are older than this run.
	before map[string]bool
}

func stem(path string) string { return strings.TrimSuffix(path, filepath.Ext(path)) }

// siblings are the files that differ from this one by extension alone.
func siblings(path string) map[string]os.FileInfo {
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		return nil
	}
	found := map[string]os.FileInfo{}
	for _, entry := range entries {
		other := filepath.Join(filepath.Dir(path), entry.Name())
		if stem(other) != stem(path) {
			continue
		}
		if file, err := entry.Info(); err == nil && file.Mode().IsRegular() {
			found[other] = file
		}
	}
	return found
}

func (a *App) fileBegun(event ytdlp.Event, began time.Time) {
	before := map[string]bool{}
	for path, file := range siblings(event.FilePath) {
		before[path] = olderThan(file, began)
	}
	a.begun = append(a.begun, begunFile{event.FilePath, before})
}

// fileFinished takes the last file off the list of those that are under way.
func (a *App) fileFinished() {
	if len(a.begun) > 0 {
		a.begun = a.begun[:len(a.begun)-1]
	}
}

// olderThan allows for disks that keep the time in whole seconds.
func olderThan(file os.FileInfo, began time.Time) bool {
	return file.ModTime().Before(began.Truncate(2 * time.Second))
}

// settleUnfinished puts in order what a run has left of the items it did not finish. A
// file that has the name of a result must be one: yt-dlp and caxxxd both take it for
// that the next time. What yt-dlp can go on from stays.
func (a *App) settleUnfinished(began time.Time) {
	a.untagged, a.kept = "", false
	if a.mode != domain.MediaModeVideo && a.mode != domain.MediaModeAudio {
		return
	}
	request := a.request()
	for _, item := range a.begun {
		parts := ytdlp.UnfinishedFiles(item.name)
		if a.options.Section != nil {
			// ffmpeg cannot go on with a part of an item.
			for _, part := range parts {
				_ = os.Remove(part)
			}
			parts = nil
		}
		a.kept = a.kept || len(parts) > 0
		downloaded := fileDelivered(item.name)
		for path, file := range siblings(item.name) {
			extension := strings.ToLower(filepath.Ext(path))
			switch {
			case item.before[path] || olderThan(file, began):
			case pictureFiles[extension], path != item.name && downloaded:
				// A cover without its file, or something that was being made out of the
				// other one.
				_ = os.Remove(path)
			case path == item.name && !request.ResultIn(extension):
				a.kept = true
			default:
				if moved, err := moveWithoutReplacing(path, withNote(path, "no tags")); err == nil {
					a.untagged = moved
				}
			}
		}
		for path, file := range siblings(stem(item.name) + ".temp.x") {
			if !olderThan(file, began) {
				_ = os.Remove(path)
			}
		}
	}
	a.begun = nil
}

var pictureFiles = map[string]bool{".jpg": true, ".jpeg": true, ".png": true, ".webp": true, ".image": true, ".avif": true, ".gif": true}
