package app

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"syscall"

	"github.com/ballisarium/caxxxd/internal/domain"
	"github.com/ballisarium/caxxxd/internal/ytdlp"
)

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
		if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
			file.Close()
			return err != syscall.EWOULDBLOCK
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

// release lets other windows save the files. It comes before the result is shown, which
// can stay on the screen for hours.
func (a *App) release() {
	if a.reserved != nil {
		_ = os.Remove(a.reserved.Name())
		_ = a.reserved.Close()
		a.reserved = nil
	}
}
