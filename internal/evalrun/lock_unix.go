//go:build !windows

package evalrun

import (
	"os"
	"path/filepath"
	"syscall"
)

// LockBatch holds an advisory lock until the file is closed or the process exits.
func LockBatch(dir string) (*os.File, error) {
	f, err := os.OpenFile(filepath.Join(dir, ".lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}
