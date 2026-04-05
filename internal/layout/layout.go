package layout

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"
)

type Layout struct {
	StoreRoot  string
	CurrentRoot string
	ContextDir string
	PhasesDir  string
	RouterDir  string
}

func New(workspaceRoot string) Layout {
	storeRoot := filepath.Join(workspaceRoot, ".orxtr2")
	currentRoot := filepath.Join(storeRoot, "current")
	return Layout{
		StoreRoot:   storeRoot,
		CurrentRoot: currentRoot,
		ContextDir:  filepath.Join(currentRoot, "context"),
		PhasesDir:   filepath.Join(currentRoot, "phases"),
		RouterDir:   filepath.Join(currentRoot, "router"),
	}
}

func (l Layout) EnsureStore() error {
	return os.MkdirAll(l.StoreRoot, 0o755)
}

func (l Layout) ResetCurrent() error {
	if err := os.RemoveAll(l.CurrentRoot); err != nil {
		return err
	}
	return os.MkdirAll(l.ContextDir, 0o755)
}

func (l Layout) EnsureRunDirs() error {
	for _, dir := range []string{l.CurrentRoot, l.ContextDir, l.PhasesDir, l.RouterDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	return nil
}

func (l Layout) PhaseDir(step int, name string) string {
	return filepath.Join(l.PhasesDir, phaseDirName(step, name))
}

func (l Layout) RouterDecisionPath(step int) string {
	return filepath.Join(l.RouterDir, phaseDirName(step, "decision")+".json")
}

func phaseDirName(step int, name string) string {
	return time.Now().Format("20060102")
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
