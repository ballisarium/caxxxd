package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

// ErrDamaged says that a file was read and makes no sense.
var ErrDamaged = errors.New("the file is damaged")

// SetAside keeps a damaged file under another name, so that it can be looked at and
// does not stand in the way for ever. It returns that name.
func SetAside(path string) (string, error) {
	kept := path + ".broken"
	err := locked(path, func() error {
		// Another one may have been kept before.
		for number := 2; ; number++ {
			if _, err := os.Lstat(kept); err != nil {
				break
			}
			kept = fmt.Sprintf("%s.broken%d", path, number)
		}
		return os.Rename(path, kept)
	})
	return kept, err
}

// locked runs change while no other caxxxd can do the same with this file.
func locked(path string, change func() error) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("create settings directory: %w", err)
	}
	lock, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return fmt.Errorf("lock %s: %w", filepath.Base(path), err)
	}
	// Closing the file gives the lock back.
	defer lock.Close()
	for {
		err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX)
		if err != syscall.EINTR {
			break
		}
	}
	if err != nil {
		return fmt.Errorf("lock %s: %w", filepath.Base(path), err)
	}
	return change()
}

// replace writes a private file in one step: first under a name of its own, then over
// the real one. An interrupted write never leaves half a file.
func replace(path string, payload []byte) error {
	directory := filepath.Dir(path)
	if err := os.MkdirAll(directory, 0o700); err != nil {
		return fmt.Errorf("create settings directory: %w", err)
	}
	// It is created for its owner alone.
	temporary, err := os.CreateTemp(directory, ".caxxxd-*")
	if err != nil {
		return fmt.Errorf("create temporary file: %w", err)
	}
	defer os.Remove(temporary.Name())
	defer temporary.Close()

	if _, err := temporary.Write(payload); err != nil {
		return fmt.Errorf("write %s: %w", filepath.Base(path), err)
	}
	if err := temporary.Sync(); err != nil {
		return fmt.Errorf("sync %s: %w", filepath.Base(path), err)
	}
	if err := temporary.Close(); err != nil {
		return fmt.Errorf("close %s: %w", filepath.Base(path), err)
	}
	if err := os.Rename(temporary.Name(), path); err != nil {
		return fmt.Errorf("replace %s: %w", filepath.Base(path), err)
	}
	return nil
}
