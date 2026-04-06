package layout

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

type BackupState struct {
	Exists            bool   `json:"exists"`
	Path              string `json:"path"`
	NextPath          string `json:"next_path"`
	ReplacementPolicy string `json:"replacement_policy"`
	Summary           string `json:"summary"`
}

type Layout struct {
	StoreRoot        string
	CurrentRoot      string
	CurrentName      string
	ContextDir       string
	PhasesDir        string
	RouterDir        string
	RequestPath      string
	DetailPath       string
	StatusPath       string
	WorktreePath     string
	PhaseCatalogPath string
	HandoffPath      string
	InputsPath       string
	LatestRouterPath string
}

func New(workspaceRoot string) Layout {
	storeRoot := filepath.Join(workspaceRoot, ".orxtr2")
	return newLayout(storeRoot, "current")
}

func newLayout(storeRoot, currentName string) Layout {
	currentRoot := filepath.Join(storeRoot, currentName)
	contextDir := filepath.Join(currentRoot, "context")
	routerDir := filepath.Join(currentRoot, "router")
	return Layout{
		StoreRoot:        storeRoot,
		CurrentRoot:      currentRoot,
		CurrentName:      currentName,
		ContextDir:       contextDir,
		PhasesDir:        filepath.Join(currentRoot, "phases"),
		RouterDir:        routerDir,
		RequestPath:      filepath.Join(currentRoot, "request.md"),
		DetailPath:       filepath.Join(currentRoot, "detail.json"),
		StatusPath:       filepath.Join(currentRoot, "status.json"),
		WorktreePath:     filepath.Join(currentRoot, "worktree.json"),
		PhaseCatalogPath: filepath.Join(currentRoot, "phase-catalog.json"),
		HandoffPath:      filepath.Join(contextDir, "handoff.md"),
		InputsPath:       filepath.Join(contextDir, "inputs.json"),
		LatestRouterPath: filepath.Join(routerDir, "latest.json"),
	}
}

func (l Layout) EnsureStore() error {
	return os.MkdirAll(l.StoreRoot, 0o755)
}

func (l Layout) Next() Layout {
	return newLayout(l.StoreRoot, "current.next")
}

func (l Layout) Backup() Layout {
	return newLayout(l.StoreRoot, "current.bak")
}

func (l Layout) DescribeBackup() BackupState {
	backup := l.Backup()
	if _, err := os.Stat(backup.CurrentRoot); err == nil {
		return BackupState{
			Exists:            true,
			Path:              backup.CurrentRoot,
			NextPath:          l.Next().CurrentRoot,
			ReplacementPolicy: "current.next stages the next run and replaces current.bak on the next successful promotion",
			Summary:           "previous promoted run snapshot retained until the next successful promotion",
		}
	}
	return BackupState{
		Exists:            false,
		Path:              backup.CurrentRoot,
		NextPath:          l.Next().CurrentRoot,
		ReplacementPolicy: "current.next stages the next run and creates current.bak during the next successful promotion",
		Summary:           "no backup snapshot present",
	}
}

func (l Layout) ResetCurrent() error {
	if err := os.RemoveAll(l.CurrentRoot); err != nil {
		return err
	}
	return l.EnsureRunDirs()
}

func (l Layout) Reset() error {
	if err := os.RemoveAll(l.CurrentRoot); err != nil {
		return err
	}
	return nil
}

func (l Layout) EnsureRunDirs() error {
	for _, dir := range []string{l.CurrentRoot, l.ContextDir, l.PhasesDir, l.RouterDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	return nil
}

func (l Layout) PrepareNext() (Layout, error) {
	next := l.Next()
	if err := next.Reset(); err != nil {
		return Layout{}, err
	}
	if err := next.EnsureRunDirs(); err != nil {
		return Layout{}, err
	}
	return next, nil
}

func (l Layout) Promote(next Layout) error {
	backup := l.Backup()
	if err := backup.Reset(); err != nil {
		return err
	}
	if _, err := os.Stat(l.CurrentRoot); err == nil {
		if err := os.Rename(l.CurrentRoot, backup.CurrentRoot); err != nil {
			return err
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	if err := os.Rename(next.CurrentRoot, l.CurrentRoot); err != nil {
		if _, restoreErr := os.Stat(backup.CurrentRoot); restoreErr == nil {
			_ = os.Rename(backup.CurrentRoot, l.CurrentRoot)
		}
		return err
	}
	return nil
}

func (l Layout) PhaseDir(step int, name string) string {
	return filepath.Join(l.PhasesDir, phaseDirName(step, name))
}

func (l Layout) RouterDecisionPath(step int) string {
	return filepath.Join(l.RouterDir, fmt.Sprintf("%02d.json", step))
}

func phaseDirName(step int, name string) string {
	return fmt.Sprintf("%02d-%s", step, name)
}

func (l Layout) WriteJSON(path string, value any) error {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o644)
}
