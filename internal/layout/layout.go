package layout

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

const (
	RuntimeDirMode  os.FileMode = 0o700
	RuntimeFileMode os.FileMode = 0o600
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
	RunsRoot         string
	CurrentPath      string
	CurrentRoot      string
	ContextDir       string
	PhasesDir        string
	RouterDir        string
	RequestPath      string
	DetailPath       string
	StatusPath       string
	WorktreePath     string
	PhaseCatalogPath string
	TracePath        string
	LessonsPath      string
	HandoffPath      string
	InputsPath       string
	LatestRouterPath string
}

func New(workspaceRoot string) Layout {
	storeRoot := filepath.Join(workspaceRoot, ".orxtr2")
	currentPath := filepath.Join(storeRoot, "current")
	currentRoot := resolveCurrentRoot(currentPath)
	return buildLayout(storeRoot, currentPath, currentRoot)
}

func NewRun(workspaceRoot, runID string) Layout {
	storeRoot := filepath.Join(workspaceRoot, ".orxtr2")
	currentPath := filepath.Join(storeRoot, "current")
	currentRoot := filepath.Join(storeRoot, "runs", "run-"+strings.TrimSpace(runID))
	return buildLayout(storeRoot, currentPath, currentRoot)
}

func buildLayout(storeRoot, currentPath, currentRoot string) Layout {
	runsRoot := filepath.Join(storeRoot, "runs")
	contextDir := filepath.Join(currentRoot, "context")
	routerDir := filepath.Join(currentRoot, "router")
	return Layout{
		StoreRoot:        storeRoot,
		RunsRoot:         runsRoot,
		CurrentPath:      currentPath,
		CurrentRoot:      currentRoot,
		ContextDir:       contextDir,
		PhasesDir:        filepath.Join(currentRoot, "phases"),
		RouterDir:        routerDir,
		RequestPath:      filepath.Join(currentRoot, "request.md"),
		DetailPath:       filepath.Join(currentRoot, "detail.json"),
		StatusPath:       filepath.Join(currentRoot, "status.json"),
		WorktreePath:     filepath.Join(currentRoot, "worktree.json"),
		PhaseCatalogPath: filepath.Join(currentRoot, "phase-catalog.json"),
		TracePath:        filepath.Join(currentRoot, "trace.jsonl"),
		LessonsPath:      filepath.Join(currentRoot, "lessons.md"),
		HandoffPath:      filepath.Join(contextDir, "handoff.md"),
		InputsPath:       filepath.Join(contextDir, "inputs.json"),
		LatestRouterPath: filepath.Join(routerDir, "latest.json"),
	}
}

func resolveCurrentRoot(currentPath string) string {
	info, err := os.Lstat(currentPath)
	if err != nil {
		return currentPath
	}
	if info.Mode()&os.ModeSymlink != 0 {
		if resolved := canonicalPath(currentPath); resolved != "" {
			return resolved
		}
	}
	return currentPath
}

func canonicalPath(path string) string {
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return ""
	}
	return filepath.Clean(resolved)
}

func (l Layout) EnsureStore() error {
	for _, dir := range []string{l.StoreRoot, l.RunsRoot} {
		if err := os.MkdirAll(dir, RuntimeDirMode); err != nil {
			return err
		}
		if err := os.Chmod(dir, RuntimeDirMode); err != nil {
			return err
		}
	}
	return nil
}

func (l Layout) EnsureRunDirs() error {
	if err := l.EnsureStore(); err != nil {
		return err
	}
	for _, dir := range []string{l.CurrentRoot, l.ContextDir, l.PhasesDir, l.RouterDir} {
		if err := os.MkdirAll(dir, RuntimeDirMode); err != nil {
			return err
		}
		if err := os.Chmod(dir, RuntimeDirMode); err != nil {
			return err
		}
	}
	return nil
}

func (l Layout) ActivateRun() error {
	if err := l.EnsureStore(); err != nil {
		return err
	}
	if err := l.EnsureRunDirs(); err != nil {
		return err
	}
	if err := prepareCurrentPath(l.CurrentPath); err != nil {
		return err
	}
	target, err := filepath.Rel(l.StoreRoot, l.CurrentRoot)
	if err != nil {
		return err
	}
	tempPath := l.CurrentPath + ".tmp"
	_ = os.Remove(tempPath)
	if err := os.Symlink(target, tempPath); err != nil {
		return err
	}
	if err := os.Rename(tempPath, l.CurrentPath); err != nil {
		_ = os.Remove(tempPath)
		return err
	}
	return nil
}

func prepareCurrentPath(currentPath string) error {
	info, err := os.Lstat(currentPath)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return os.Remove(currentPath)
	}
	if !info.IsDir() {
		return os.Remove(currentPath)
	}
	legacyPath := currentPath + ".legacy"
	if _, err := os.Stat(legacyPath); os.IsNotExist(err) {
		return os.Rename(currentPath, legacyPath)
	} else if err != nil && !os.IsNotExist(err) {
		return err
	}
	return os.RemoveAll(currentPath)
}

func (l Layout) DescribeBackup() BackupState {
	runs := listRuns(l.RunsRoot)
	currentRoot := filepath.Clean(resolveCurrentRoot(l.CurrentPath))
	var previous string
	for _, runRoot := range runs {
		if samePath(runRoot, currentRoot) {
			continue
		}
		previous = runRoot
		break
	}
	if previous == "" {
		return BackupState{
			Exists:            false,
			Path:              l.RunsRoot,
			NextPath:          l.CurrentPath,
			ReplacementPolicy: "current is a symlink to the latest run under runs/, and older run snapshots remain in runs/ until manually pruned",
			Summary:           "no backup snapshot present",
		}
	}
	return BackupState{
		Exists:            true,
		Path:              previous,
		NextPath:          l.CurrentPath,
		ReplacementPolicy: "current is a symlink to the latest run under runs/, and older run snapshots remain in runs/ until manually pruned",
		Summary:           "previous run snapshot retained under runs/",
	}
}

func samePath(left, right string) bool {
	left = filepath.Clean(left)
	right = filepath.Clean(right)
	if left == right {
		return true
	}
	leftResolved := canonicalPath(left)
	rightResolved := canonicalPath(right)
	return leftResolved != "" && rightResolved != "" && leftResolved == rightResolved
}

func listRuns(runsRoot string) []string {
	entries, err := os.ReadDir(runsRoot)
	if err != nil {
		return nil
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		name := entry.Name()
		if strings.HasPrefix(name, "run-") {
			names = append(names, name)
		}
	}
	sort.Sort(sort.Reverse(sort.StringSlice(names)))
	paths := make([]string, 0, len(names))
	for _, name := range names {
		paths = append(paths, filepath.Join(runsRoot, name))
	}
	return paths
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
	if err := os.MkdirAll(filepath.Dir(path), RuntimeDirMode); err != nil {
		return err
	}
	if err := os.Chmod(filepath.Dir(path), RuntimeDirMode); err != nil {
		return err
	}
	if err := os.WriteFile(path, data, RuntimeFileMode); err != nil {
		return err
	}
	return os.Chmod(path, RuntimeFileMode)
}
