package layout

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNewRunAndActivateRun(t *testing.T) {
	root := t.TempDir()
	l := NewRun(root, "20260408T143022-a3f1")
	if got := filepath.Base(l.PhaseDir(1, "plan")); got != "01-plan" {
		t.Fatalf("phase dir = %q", got)
	}
	if got := filepath.Base(l.RouterDecisionPath(2)); got != "02.json" {
		t.Fatalf("router path = %q", got)
	}
	if !strings.HasSuffix(l.CurrentRoot, filepath.Join(".orxtr2", "runs", "run-20260408T143022-a3f1")) {
		t.Fatalf("current root = %q", l.CurrentRoot)
	}
	if err := l.EnsureRunDirs(); err != nil {
		t.Fatalf("EnsureRunDirs: %v", err)
	}
	for _, dir := range []string{l.StoreRoot, l.RunsRoot, l.CurrentRoot, l.ContextDir, l.PhasesDir, l.RouterDir} {
		assertMode(t, dir, RuntimeDirMode)
	}
	if err := os.WriteFile(filepath.Join(l.CurrentRoot, "status.json"), []byte("new"), 0o644); err != nil {
		t.Fatalf("WriteFile(status): %v", err)
	}
	if err := l.ActivateRun(); err != nil {
		t.Fatalf("ActivateRun: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(root, ".orxtr2", "current", "status.json"))
	if err != nil {
		t.Fatalf("ReadFile(current/status): %v", err)
	}
	if string(data) != "new" {
		t.Fatalf("current status = %q", string(data))
	}
	target, err := os.Readlink(filepath.Join(root, ".orxtr2", "current"))
	if err != nil {
		t.Fatalf("Readlink(current): %v", err)
	}
	if target != filepath.Join("runs", "run-20260408T143022-a3f1") {
		t.Fatalf("current target = %q", target)
	}
}

func TestWriteJSONUsesPrivateRuntimePermissions(t *testing.T) {
	root := t.TempDir()
	l := NewRun(root, "20260408T143022-a3f1")
	if err := l.WriteJSON(l.StatusPath, map[string]string{"status": "ok"}); err != nil {
		t.Fatalf("WriteJSON: %v", err)
	}
	assertMode(t, filepath.Dir(l.StatusPath), RuntimeDirMode)
	assertMode(t, l.StatusPath, RuntimeFileMode)
}

func TestNewResolvesCurrentSymlink(t *testing.T) {
	root := t.TempDir()
	run := NewRun(root, "20260408T120015-b2c7")
	if err := run.EnsureRunDirs(); err != nil {
		t.Fatalf("EnsureRunDirs: %v", err)
	}
	if err := os.WriteFile(run.StatusPath, []byte("ok"), 0o644); err != nil {
		t.Fatalf("WriteFile(status): %v", err)
	}
	if err := run.ActivateRun(); err != nil {
		t.Fatalf("ActivateRun: %v", err)
	}
	current := New(root)
	if !samePath(current.CurrentRoot, run.CurrentRoot) {
		t.Fatalf("current root = %q, want %q", current.CurrentRoot, run.CurrentRoot)
	}
	data, err := os.ReadFile(current.StatusPath)
	if err != nil {
		t.Fatalf("ReadFile(status): %v", err)
	}
	if string(data) != "ok" {
		t.Fatalf("status = %q", string(data))
	}
}

func TestActivateRunMigratesLegacyCurrentDirectory(t *testing.T) {
	root := t.TempDir()
	legacyCurrent := filepath.Join(root, ".orxtr2", "current")
	if err := os.MkdirAll(legacyCurrent, 0o755); err != nil {
		t.Fatalf("MkdirAll(current): %v", err)
	}
	if err := os.WriteFile(filepath.Join(legacyCurrent, "status.json"), []byte("legacy"), 0o644); err != nil {
		t.Fatalf("WriteFile(legacy): %v", err)
	}
	run := NewRun(root, "20260408T143022-a3f1")
	if err := run.EnsureRunDirs(); err != nil {
		t.Fatalf("EnsureRunDirs: %v", err)
	}
	if err := os.WriteFile(run.StatusPath, []byte("new"), 0o644); err != nil {
		t.Fatalf("WriteFile(new): %v", err)
	}
	if err := run.ActivateRun(); err != nil {
		t.Fatalf("ActivateRun: %v", err)
	}
	legacyData, err := os.ReadFile(filepath.Join(root, ".orxtr2", "current.legacy", "status.json"))
	if err != nil {
		t.Fatalf("ReadFile(current.legacy/status): %v", err)
	}
	if string(legacyData) != "legacy" {
		t.Fatalf("legacy status = %q", string(legacyData))
	}
	if _, err := os.Readlink(filepath.Join(root, ".orxtr2", "current")); err != nil {
		t.Fatalf("current should be symlink: %v", err)
	}
}

func TestActivateRunPreservesExistingLegacyDirectory(t *testing.T) {
	root := t.TempDir()
	storeRoot := filepath.Join(root, ".orxtr2")
	legacyCurrent := filepath.Join(storeRoot, "current")
	if err := os.MkdirAll(filepath.Join(storeRoot, "current.legacy"), 0o755); err != nil {
		t.Fatalf("MkdirAll(current.legacy): %v", err)
	}
	if err := os.MkdirAll(legacyCurrent, 0o755); err != nil {
		t.Fatalf("MkdirAll(current): %v", err)
	}
	run := NewRun(root, "20260408T143022-a3f1")
	if err := run.EnsureRunDirs(); err != nil {
		t.Fatalf("EnsureRunDirs: %v", err)
	}
	if err := run.ActivateRun(); err != nil {
		t.Fatalf("ActivateRun: %v", err)
	}
	if _, err := os.Stat(filepath.Join(storeRoot, "current.legacy")); err != nil {
		t.Fatalf("current.legacy missing: %v", err)
	}
	if _, err := os.Readlink(filepath.Join(storeRoot, "current")); err != nil {
		t.Fatalf("current should be symlink: %v", err)
	}
}

func TestDescribeBackupUsesPreviousRun(t *testing.T) {
	root := t.TempDir()
	first := NewRun(root, "20260408T120015-b2c7")
	second := NewRun(root, "20260408T143022-a3f1")
	for _, run := range []Layout{first, second} {
		if err := run.EnsureRunDirs(); err != nil {
			t.Fatalf("EnsureRunDirs(%s): %v", run.CurrentRoot, err)
		}
	}
	if err := second.ActivateRun(); err != nil {
		t.Fatalf("ActivateRun: %v", err)
	}
	backup := New(root).DescribeBackup()
	if !backup.Exists {
		t.Fatalf("backup = %+v", backup)
	}
	if !samePath(backup.Path, first.CurrentRoot) {
		t.Fatalf("backup path = %q, want %q", backup.Path, first.CurrentRoot)
	}
	if backup.NextPath != filepath.Join(root, ".orxtr2", "current") {
		t.Fatalf("backup next path = %q", backup.NextPath)
	}
	if !containsAll(backup.Summary, "previous", "runs") {
		t.Fatalf("backup summary = %q", backup.Summary)
	}
}

func containsAll(value string, parts ...string) bool {
	for _, part := range parts {
		if !strings.Contains(value, part) {
			return false
		}
	}
	return true
}

func assertMode(t *testing.T, path string, want os.FileMode) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("Stat(%s): %v", path, err)
	}
	if got := info.Mode().Perm(); got != want {
		t.Fatalf("mode(%s) = %v, want %v", path, got, want)
	}
}
