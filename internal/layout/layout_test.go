package layout

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPathsAndReset(t *testing.T) {
	root := t.TempDir()
	l := New(root)
	if got := filepath.Base(l.PhaseDir(1, "plan")); got != "01-plan" {
		t.Fatalf("phase dir = %q", got)
	}
	if got := filepath.Base(l.RouterDecisionPath(2)); got != "02.json" {
		t.Fatalf("router path = %q", got)
	}
	if err := l.EnsureRunDirs(); err != nil {
		t.Fatalf("EnsureRunDirs: %v", err)
	}
	if err := os.WriteFile(filepath.Join(l.CurrentRoot, "junk.txt"), []byte("x"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if err := l.ResetCurrent(); err != nil {
		t.Fatalf("ResetCurrent: %v", err)
	}
	if _, err := os.Stat(filepath.Join(l.CurrentRoot, "junk.txt")); !os.IsNotExist(err) {
		t.Fatalf("junk still exists: %v", err)
	}
}

func TestPrepareNextAndPromote(t *testing.T) {
	root := t.TempDir()
	l := New(root)
	if err := l.EnsureRunDirs(); err != nil {
		t.Fatalf("EnsureRunDirs: %v", err)
	}
	if err := os.WriteFile(filepath.Join(l.CurrentRoot, "status.json"), []byte("old"), 0o644); err != nil {
		t.Fatalf("WriteFile(old): %v", err)
	}
	next, err := l.PrepareNext()
	if err != nil {
		t.Fatalf("PrepareNext: %v", err)
	}
	if err := os.WriteFile(filepath.Join(next.CurrentRoot, "status.json"), []byte("new"), 0o644); err != nil {
		t.Fatalf("WriteFile(new): %v", err)
	}
	if err := l.Promote(next); err != nil {
		t.Fatalf("Promote: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(l.CurrentRoot, "status.json"))
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if string(data) != "new" {
		t.Fatalf("promoted status = %q", string(data))
	}
	backupData, err := os.ReadFile(filepath.Join(root, ".orxtr2", "current.bak", "status.json"))
	if err != nil {
		t.Fatalf("ReadFile(backup): %v", err)
	}
	if string(backupData) != "old" {
		t.Fatalf("backup status = %q", string(backupData))
	}
	backup := l.DescribeBackup()
	if !backup.Exists || backup.Path == "" {
		t.Fatalf("backup = %+v", backup)
	}
	if backup.Summary == "" || backup.ReplacementPolicy == "" || backup.NextPath == "" || !containsAll(backup.ReplacementPolicy, "current.next", "promotion") {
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
