package worktree

import (
	"path/filepath"
	"testing"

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
