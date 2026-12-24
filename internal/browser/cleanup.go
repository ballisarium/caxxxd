package browser

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
)

// Every capture has a private folder for the browser profile and the files a
// download is prepared in. ownerFile in it names the process that made it.
const (
	folderPrefix = "caxxxd-browser-"
	ownerFile    = "caxxxd.pid"
)

// open is every capture that has a folder to remove.
var open = struct {
	sync.Mutex
	sessions map[*Session]bool
	stopping bool
}{sessions: make(map[*Session]bool)}

// CloseAll ends every capture, with its browser and its private folder, and
// lets no new one begin. It is for a program that is about to exit: a signal
// handler may call it from its own goroutine, at any moment and more than once.
// It returns when nothing is left to remove.
func CloseAll() {
	open.Lock()
	open.stopping = true
	sessions := make([]*Session, 0, len(open.sessions))
	for s := range open.sessions {
		sessions = append(sessions, s)
	}
	open.Unlock()

	var closing sync.WaitGroup
	for _, s := range sessions {
		closing.Go(func() { _ = s.Close() })
	}
	closing.Wait()
}

func forget(s *Session) {
	open.Lock()
	defer open.Unlock()
	delete(open.sessions, s)
}

// newSession makes the private folder of a capture. The lock is held meanwhile,
// so CloseAll either finds the session or keeps it from being made.
func (l Launcher) newSession(borrowed bool) (*Session, error) {
	parent := l.TempDir
	if parent == "" {
		parent = os.TempDir()
	}
	removeAbandoned(parent)

	open.Lock()
	defer open.Unlock()
	if open.stopping {
		return nil, errClosed
	}
	directory, err := os.MkdirTemp(parent, folderPrefix+"*")
	if err != nil {
		return nil, errors.New("could not create a private folder for the capture")
	}
	if err := os.WriteFile(filepath.Join(directory, ownerFile), []byte(strconv.Itoa(os.Getpid())), 0o600); err != nil {
		_ = os.RemoveAll(directory)
		return nil, errors.New("could not create a private folder for the capture")
	}
	s := &Session{directory: directory, borrowed: borrowed, done: make(chan struct{}), ready: make(chan attached, 32), requests: make(map[string]request)}
	open.sessions[s] = true
	return s, nil
}

// removeAbandoned removes the folders of captures that were killed before they
// could do it themselves. One that does not say whose it is stays, as does one
// whose process is still there.
func removeAbandoned(parent string) {
	entries, err := os.ReadDir(parent)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if !entry.IsDir() || !strings.HasPrefix(entry.Name(), folderPrefix) {
			continue
		}
		folder := filepath.Join(parent, entry.Name())
		info, err := entry.Info()
		if err != nil || !mine(info) {
			continue
		}
		if pid, ok := owner(folder); ok && errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) {
			_ = os.RemoveAll(folder)
		}
	}
}

func mine(info fs.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && int(stat.Uid) == os.Getuid()
}

func owner(folder string) (int, bool) {
	path := filepath.Join(folder, ownerFile)
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 16 {
		return 0, false
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return 0, false
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	return pid, err == nil && pid > 1
}
