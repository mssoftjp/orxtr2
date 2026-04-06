package phase

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
)

var errWorkspaceRunLocked = errors.New("workspace run lock held")

type workspaceRunLock interface {
	Release() error
}

func readRuntimeStatus(path string) (*Status, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var status Status
	if err := json.Unmarshal(data, &status); err != nil {
		return nil, err
	}
	return &status, nil
}

func newActiveRunError(status *Status) error {
	const base = "another run is active in this workspace; use a separate workspace or separate clone, or wait for it to finish"
	if status == nil {
		return errors.New(base)
	}
	if strings.TrimSpace(status.RunState) != "running" {
		return errors.New(base)
	}
	details := []string{}
	if strings.TrimSpace(status.CurrentPhase) != "" {
		details = append(details, "phase="+status.CurrentPhase)
	}
	if strings.TrimSpace(status.UpdatedAt) != "" {
		details = append(details, "updated_at="+status.UpdatedAt)
	} else if strings.TrimSpace(status.StartedAt) != "" {
		details = append(details, "started_at="+status.StartedAt)
	}
	if strings.TrimSpace(status.ExecutionRoot) != "" {
		details = append(details, "execution_root="+status.ExecutionRoot)
	}
	if len(details) == 0 {
		return errors.New(base)
	}
	return fmt.Errorf("%s (%s)", base, strings.Join(details, ", "))
}
