package app

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// minimumSpace is what a disk needs to be of any use for a download.
const minimumSpace = 32 << 20

// freeSpace is how much a file in the folder can still take. The folder may not
// exist yet, so the nearest one that does is asked.
func freeSpace(folder string) (int64, error) {
	for {
		var disk syscall.Statfs_t
		err := syscall.Statfs(folder, &disk)
		if err == nil {
			return int64(disk.Bavail) * int64(disk.Bsize), nil
		}
		parent := filepath.Dir(folder)
		if err != syscall.ENOENT || parent == folder {
			return 0, err
		}
		folder = parent
	}
}

// expectedSize is the room the download takes while it runs, or zero when the site
// does not say. The parts are still there when the finished file is written.
func (a *App) expectedSize() int64 {
	if a.info.Playlist || a.options.Section != nil {
		return 0
	}
	var size int64
	for _, stream := range a.request().Streams {
		size += max(stream.FileSize, stream.ApproxFileSize)
	}
	return 2 * size
}

// abandoned is how old a temporary file has to be before it cannot belong to another
// caxxxd that is still running.
const abandoned = 24 * time.Hour

// sweep removes the temporary files a caxxxd that was killed has left in the folder.
func sweep(folder string) {
	entries, err := os.ReadDir(folder)
	if err != nil {
		return
	}
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasPrefix(name, ".caxxxd-subtitles-") && !strings.HasPrefix(name, ".caxxxd-cover-") &&
			!(strings.HasPrefix(name, ".") && strings.Contains(name, ".caxxxd-trim-")) {
			continue
		}
		if file, err := entry.Info(); err == nil && file.Mode()&fs.ModeSymlink == 0 && time.Since(file.ModTime()) > abandoned {
			// It stays when it cannot be removed. That harms nothing but the space.
			_ = os.RemoveAll(filepath.Join(folder, name))
		}
	}
}
