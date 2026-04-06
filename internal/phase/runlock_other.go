//go:build !unix

package phase

import "os"

type noopRunLock struct {
	file *os.File
}

func acquireWorkspaceRunLock(path string) (workspaceRunLock, error) {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, err
	}
	return &noopRunLock{file: file}, nil
}

func (l *noopRunLock) Release() error {
	if l == nil || l.file == nil {
		return nil
	}
	return l.file.Close()
}
