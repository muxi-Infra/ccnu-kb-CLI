package evalrun

import (
	"os"
	"path/filepath"
	"syscall"
)

// LockBatch opens a file with no sharing. The OS releases the handle even
// when a process is interrupted before defers can run.
func LockBatch(dir string) (*os.File, error) {
	path := filepath.Join(dir, ".lock")
	name, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	h, err := syscall.CreateFile(name, syscall.GENERIC_READ|syscall.GENERIC_WRITE, 0, nil, syscall.OPEN_ALWAYS, syscall.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(h), path), nil
}
