package app

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"

	"github.com/ballisarium/caxxxd/internal/domain"
	"github.com/ballisarium/caxxxd/internal/ytdlp"
)

// lockRange is F_OFD_SETLK of macOS, which Go does not name. Such a lock is on a range of
// bytes, and belongs to the opened file and not to the whole process.
const lockRange = 90

// reserve keeps other windows from saving the same files at the same time, and reports
// whether one of them does already. macOS gives them free when caxxxd ends, in whatever
// way. Without a place to note it the download goes on as well.
func (a *App) reserve(request ytdlp.DownloadRequest) (free bool) {
	if a.recording() || a.mode != domain.MediaModeVideo && a.mode != domain.MediaModeAudio {
		// These have names of their own every time.
		return true
	}
	path := filepath.Join(os.TempDir(), fmt.Sprintf("caxxxd-saving-%x", sha256.Sum256([]byte(request.Makes()))))
	for {
		file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
		if err != nil {
			return true
		}
		// Every item of a list has a byte, so that two windows can share the list.
		if len(request.Items) == 0 {
			err = lock(file, 0, 0)
		}
		for _, item := range request.Items {
			if err == nil {
				err = lock(file, int64(item), 1)
			}
		}
		if err != nil {
			file.Close()
			return !errors.Is(err, unix.EAGAIN) && !errors.Is(err, unix.EACCES)
		}
		// The window that had it may have removed the file in between.
		if there, err := os.Stat(path); err == nil {
			if mine, err := file.Stat(); err == nil && os.SameFile(there, mine) {
				a.reserved = file
				return true
			}
		}
		file.Close()
	}
}

// lock takes a range of the file, or all of it from the start on when the length is zero.
func lock(file *os.File, start, length int64) error {
	return unix.FcntlFlock(file.Fd(), lockRange, &unix.Flock_t{Type: unix.F_WRLCK, Start: start, Len: length})
}

// release lets other windows save the files. It comes before the result is shown, which
// can stay on the screen for hours.
func (a *App) release() {
	if a.reserved == nil {
		return
	}
	if lock(a.reserved, 0, 0) == nil {
		// Nobody else has a part of it.
		_ = os.Remove(a.reserved.Name())
	}
	_ = a.reserved.Close()
	a.reserved = nil
}
