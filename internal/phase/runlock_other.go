//go:build !unix

package phase

import (
	"errors"
	"os"
)

type noopRunLock struct {
	file *os.File
}

func acquireWorkspaceRunLock(path string) (workspaceRunLock, error) {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	_ = file.Close()
	return nil, errors.New("orxtr2 run is currently supported only on Unix-like platforms")
}

func (l *noopRunLock) Release() error {
	if l == nil || l.file == nil {
		return nil
	}
	return l.file.Close()
}
