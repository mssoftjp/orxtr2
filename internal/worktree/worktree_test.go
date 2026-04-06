package worktree

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mssoftjp/orxtr2/internal/config"
	"github.com/mssoftjp/orxtr2/internal/layout"
	"github.com/mssoftjp/orxtr2/internal/workspace"
)

func TestStableRepoIDUsesGitCommonDir(t *testing.T) {
	commonDir := filepath.Join("/repos", "project", ".git")
	first := stableRepoID(workspace.Info{
		Root:         filepath.Join("/repos", "project"),
		RepoRoot:     filepath.Join("/repos", "project"),
		GitCommonDir: commonDir,
	})
	second := stableRepoID(workspace.Info{
		Root:         filepath.Join("/tmp", "project-linked"),
		RepoRoot:     filepath.Join("/tmp", "project-linked"),
		GitCommonDir: commonDir,
	})
	if first != second {
		t.Fatalf("stableRepoID mismatch: %q != %q", first, second)
	}
}

func TestStableRepoIDFallsBackToRepoRoot(t *testing.T) {
	got := stableRepoID(workspace.Info{
		Root:     filepath.Join("/repos", "sample"),
		RepoRoot: filepath.Join("/repos", "sample"),
	})
	if got == "" || got == "workspace" {
		t.Fatalf("unexpected repo id %q", got)
	}
}

func TestPrepareInPlaceSetsRetentionPolicy(t *testing.T) {
	root := t.TempDir()
	info, warnings, err := Prepare(context.Background(), workspace.Info{Root: root, InvocationCWD: root}, config.WorktreeConfig{Enabled: false, BranchPrefix: "orxtr2/"}, layout.New(root), "off", nil)
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	if len(warnings) != 0 {
		t.Fatalf("warnings = %#v", warnings)
	}
	if info.Mode != "in_place" || info.RetentionPolicy == "" {
		t.Fatalf("info = %+v", info)
	}
	if !strings.Contains(info.RetentionPolicy, "nothing to retain") {
		t.Fatalf("retention policy = %q", info.RetentionPolicy)
	}
	if _, err := os.Stat(root); err != nil {
		t.Fatalf("root missing: %v", err)
	}
}
