package app

import (
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"github.com/ballisarium/caxxxd/internal/domain"
	"github.com/ballisarium/caxxxd/internal/ytdlp"
)

// begunFile is one yt-dlp has announced and not reported as finished.
type begunFile struct {
	// name is what it is downloaded as. A conversion only changes the extension.
	name string
	// before are the files of that name that were there when it was announced.
	before map[string]os.FileInfo
}

func stem(path string) string { return strings.TrimSuffix(path, filepath.Ext(path)) }

// siblings are the files that differ from this one by extension alone. The disk is asked
// for each of them, because some give the letters of a name back in another form.
func siblings(path string) map[string]os.FileInfo {
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		return nil
	}
	found := map[string]os.FileInfo{}
	tried := map[string]bool{}
	for _, entry := range entries {
		other := stem(path) + strings.ToLower(filepath.Ext(entry.Name()))
		if tried[other] {
			continue
		}
		tried[other] = true
		if file, err := os.Lstat(other); err == nil && file.Mode().IsRegular() {
			found[other] = file
		}
	}
	return found
}

func (a *App) fileBegun(event ytdlp.Event) {
	a.begun = append(a.begun, begunFile{event.FilePath, siblings(event.FilePath)})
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

// touched reports whether a file has come or changed since the download was announced.
// Whatever has not belongs to an earlier download, to another window, or to the owner.
func (b begunFile) touched(path string, file os.FileInfo, began time.Time) bool {
	old, there := b.before[path]
	switch {
	case !there:
		return true
	case pictureFiles[filepath.Ext(path)]:
		// The cover comes before the file is announced.
		return !olderThan(file, began)
	default:
		return old.Size() != file.Size() || !old.ModTime().Equal(file.ModTime())
	}
}

// settleUnfinished puts in order what a run has left of the items it did not finish. A
// file that has the name of a result must be one: yt-dlp and caxxxd both take it for
// that the next time. What yt-dlp can go on from stays. Another window can be saving the
// same item in another container, so only what this request makes is looked at.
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
			extension := filepath.Ext(path)
			switch {
			case sameName(path, item.name) && !request.ResultIn(extension):
				a.kept = true
				markSource(path)
			case !item.touched(path, file, began):
			case pictureFiles[extension], request.ResultIn(extension) && !sameName(path, item.name) && downloaded:
				// A cover without its file, or something that was being made out of the
				// other one.
				_ = os.Remove(path)
			case request.ResultIn(extension):
				if moved, err := moveWithoutReplacing(path, withNote(path, "no tags")); err == nil {
					a.untagged = moved
				}
			}
		}
		a.removeHalfWritten(item, request, began)
	}
	a.begun = nil
}

// removeHalfWritten takes away the copy yt-dlp was writing to replace a file with.
func (a *App) removeHalfWritten(item begunFile, request ytdlp.DownloadRequest, began time.Time) {
	for path, file := range siblings(stem(item.name) + ".temp.x") {
		extension := filepath.Ext(path)
		if (request.ResultIn(extension) || strings.EqualFold(extension, filepath.Ext(item.name))) && !olderThan(file, began) {
			_ = os.Remove(path)
		}
	}
}

// sameName compares names that come from one stem, where the extension is all that can
// differ.
func sameName(path, other string) bool {
	return strings.EqualFold(filepath.Ext(path), filepath.Ext(other))
}

// sourceMark is on a file that was downloaded to make the result out of. yt-dlp goes on
// from it the next time. One without the mark may be the owner's.
const sourceMark = "caxxxd.source"

func markSource(path string) { _ = unix.Setxattr(path, sourceMark, []byte("1"), 0) }

func isSource(path string) bool {
	size, err := unix.Getxattr(path, sourceMark, nil)
	return err == nil && size > 0
}

var pictureFiles = map[string]bool{".jpg": true, ".jpeg": true, ".png": true, ".webp": true, ".image": true, ".avif": true, ".gif": true}
