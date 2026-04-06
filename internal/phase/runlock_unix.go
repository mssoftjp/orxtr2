//go:build unix

package phase

import (
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

type advisoryRunLock struct {
	file *os.File
}

func acquireWorkspaceRunLock(path string) (workspaceRunLock, error) {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, err
	}
	if err := unix.Flock(int(file.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		_ = file.Close()
		if errors.Is(err, unix.EWOULDBLOCK) || errors.Is(err, unix.EAGAIN) {
			return nil, errWorkspaceRunLocked
		}
		return nil, err
	}
	return &advisoryRunLock{file: file}, nil
}

func (l *advisoryRunLock) Release() error {
	if l == nil || l.file == nil {
		return nil
	}
	unlockErr := unix.Flock(int(l.file.Fd()), unix.LOCK_UN)
	closeErr := l.file.Close()
	if unlockErr != nil {
		return unlockErr
	}
	return closeErr
}
