package worktree

import (
	"context"
	"os"
	"os/exec"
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
	info, warnings, err := Prepare(context.Background(), workspace.Info{Root: root, InvocationCWD: root}, config.WorktreeConfig{Enabled: false, BranchPrefix: "orxtr2/"}, layout.New(root), "off", nil, "20260408T143022-a3f1")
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

func TestPrepareUsesRunScopedManagedRootAndMirror(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	root := initGitRepo(t)
	sourceLayout := layout.NewRun(root, "20260408T143022-a3f1")
	if err := sourceLayout.EnsureRunDirs(); err != nil {
		t.Fatalf("EnsureRunDirs: %v", err)
	}
	if err := os.WriteFile(filepath.Join(sourceLayout.StoreRoot, "config.json"), []byte("{}\n"), 0o644); err != nil {
		t.Fatalf("WriteFile(config.json): %v", err)
	}
	if err := os.WriteFile(filepath.Join(sourceLayout.StoreRoot, "config.sample.json"), []byte("{}\n"), 0o644); err != nil {
		t.Fatalf("WriteFile(config.sample.json): %v", err)
	}
	runGit(t, root, "add", ".orxtr2/config.json", ".orxtr2/config.sample.json")
	runGit(t, root, "commit", "-m", "add config files")
	info, warnings, err := Prepare(context.Background(), workspace.Info{
		Root:          root,
		InvocationCWD: root,
		IsGitRepo:     true,
		RepoRoot:      root,
		GitCommonDir:  filepath.Join(root, ".git"),
		Head:          gitHead(t, root),
	}, config.WorktreeConfig{Enabled: true, BranchPrefix: "orxtr2/"}, sourceLayout, "auto", nil, "20260408T143022-a3f1")
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	if len(warnings) != 0 {
		t.Fatalf("warnings = %#v", warnings)
	}
	if info.Mode != "worktree" {
		t.Fatalf("mode = %q", info.Mode)
	}
	if !strings.HasSuffix(info.ManagedRoot, filepath.Join("run-20260408T143022-a3f1")) {
		t.Fatalf("managed root = %q", info.ManagedRoot)
	}
	if info.Branch != "orxtr2/20260408T143022-a3f1" {
		t.Fatalf("branch = %q", info.Branch)
	}
	for name, target := range map[string]string{
		"runs":     sourceLayout.RunsRoot,
		"current":  sourceLayout.CurrentPath,
		"run.lock": filepath.Join(sourceLayout.StoreRoot, "run.lock"),
	} {
		linkPath := filepath.Join(info.ManagedRoot, ".orxtr2", name)
		got, err := os.Readlink(linkPath)
		if err != nil {
			t.Fatalf("Readlink(%s): %v", linkPath, err)
		}
		if got != target {
			t.Fatalf("symlink target for %s = %q, want %q", name, got, target)
		}
	}
	for _, name := range []string{"config.json", "config.sample.json"} {
		path := filepath.Join(info.ManagedRoot, ".orxtr2", name)
		fileInfo, err := os.Lstat(path)
		if err != nil {
			t.Fatalf("Lstat(%s): %v", path, err)
		}
		if fileInfo.Mode()&os.ModeSymlink != 0 {
			t.Fatalf("%s should stay as a regular file when tracked", path)
		}
	}
	cmd := exec.Command("git", "-C", info.ManagedRoot, "status", "--short")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git status --short: %v\n%s", err, out)
	}
	if strings.Contains(string(out), ".orxtr2") {
		t.Fatalf("managed worktree status should ignore .orxtr2 mirror:\n%s", out)
	}
}

func TestPrepareUsesConfiguredRootWithoutRunScopedSuffix(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	root := initGitRepo(t)
	sourceLayout := layout.NewRun(root, "20260408T143022-a3f1")
	if err := sourceLayout.EnsureRunDirs(); err != nil {
		t.Fatalf("EnsureRunDirs: %v", err)
	}
	configuredRoot := filepath.Join(t.TempDir(), "custom-managed-root")
	info, warnings, err := Prepare(context.Background(), workspace.Info{
		Root:          root,
		InvocationCWD: root,
		IsGitRepo:     true,
		RepoRoot:      root,
		GitCommonDir:  filepath.Join(root, ".git"),
		Head:          gitHead(t, root),
	}, config.WorktreeConfig{Enabled: true, Root: configuredRoot, BranchPrefix: "orxtr2/"}, sourceLayout, "auto", nil, "20260408T143022-a3f1")
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	if len(warnings) == 0 {
		t.Fatal("expected explicit-root warning")
	}
	if info.ManagedRoot != configuredRoot {
		t.Fatalf("managed root = %q, want %q", info.ManagedRoot, configuredRoot)
	}
	found := false
	for _, warning := range warnings {
		if strings.Contains(warning, "run-scoped path isolation is disabled") {
			found = true
		}
	}
	if !found {
		t.Fatalf("warnings = %#v", warnings)
	}
}

func TestReadParsesJSONAndRejectsInvalidInput(t *testing.T) {
	root := t.TempDir()
	validPath := filepath.Join(root, "worktree.json")
	if err := os.WriteFile(validPath, []byte(`{"mode":"worktree","managed_root":"/tmp/run"}`), 0o644); err != nil {
		t.Fatalf("WriteFile(validPath): %v", err)
	}
	info, err := Read(validPath)
	if err != nil {
		t.Fatalf("Read(valid): %v", err)
	}
	if info.Mode != "worktree" || info.ManagedRoot != "/tmp/run" {
		t.Fatalf("info = %+v", info)
	}
	invalidPath := filepath.Join(root, "invalid.json")
	if err := os.WriteFile(invalidPath, []byte("{invalid"), 0o644); err != nil {
		t.Fatalf("WriteFile(invalidPath): %v", err)
	}
	if _, err := Read(invalidPath); err == nil {
		t.Fatal("expected invalid json error")
	}
}

func TestPrepareFailsClosedWhenWorktreeAddFails(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	root := initGitRepo(t)
	sourceLayout := layout.NewRun(root, "20260408T143022-a3f1")
	if err := sourceLayout.EnsureRunDirs(); err != nil {
		t.Fatalf("EnsureRunDirs: %v", err)
	}
	info, warnings, err := Prepare(context.Background(), workspace.Info{
		Root:          root,
		InvocationCWD: root,
		IsGitRepo:     true,
		RepoRoot:      root,
		GitCommonDir:  filepath.Join(root, ".git"),
		Head:          "deadbeef",
	}, config.WorktreeConfig{Enabled: true, BranchPrefix: "orxtr2/"}, sourceLayout, "auto", nil, "20260408T143022-a3f1")
	if err == nil {
		t.Fatal("expected worktree add failure")
	}
	if info != (Info{}) {
		t.Fatalf("info = %+v, want zero value on hard failure", info)
	}
	if len(warnings) != 0 {
		t.Fatalf("warnings = %#v", warnings)
	}
}

func TestPrepareBestEffortFallsBackWhenWorktreeAddFails(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	root := initGitRepo(t)
	sourceLayout := layout.NewRun(root, "20260408T143022-a3f1")
	if err := sourceLayout.EnsureRunDirs(); err != nil {
		t.Fatalf("EnsureRunDirs: %v", err)
	}
	info, warnings, err := Prepare(context.Background(), workspace.Info{
		Root:          root,
		InvocationCWD: root,
		IsGitRepo:     true,
		RepoRoot:      root,
		GitCommonDir:  filepath.Join(root, ".git"),
		Head:          "deadbeef",
	}, config.WorktreeConfig{Enabled: true, BranchPrefix: "orxtr2/"}, sourceLayout, "best_effort", nil, "20260408T143022-a3f1")
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	if info.Mode != "in_place" || info.ExecutionRoot != root || info.FallbackReason != "git worktree add failed" {
		t.Fatalf("info = %+v", info)
	}
	if len(warnings) == 0 {
		t.Fatal("expected warning from failed git worktree add")
	}
}

func TestPrepareRejectsDirtySourceTree(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	root := initGitRepo(t)
	sourceLayout := layout.NewRun(root, "20260408T143022-a3f1")
	if err := os.WriteFile(filepath.Join(root, "local.txt"), []byte("dirty\n"), 0o644); err != nil {
		t.Fatalf("WriteFile(local.txt): %v", err)
	}
	_, _, err := Prepare(context.Background(), workspace.Info{
		Root:          root,
		InvocationCWD: root,
		IsGitRepo:     true,
		RepoRoot:      root,
		GitCommonDir:  filepath.Join(root, ".git"),
		Head:          gitHead(t, root),
	}, config.WorktreeConfig{Enabled: true, BranchPrefix: "orxtr2/"}, sourceLayout, "auto", nil, "20260408T143022-a3f1")
	if err == nil {
		t.Fatal("expected dirty source tree error")
	}
	if !strings.Contains(err.Error(), "dirty source tree") && !strings.Contains(err.Error(), "staged changes") && !strings.Contains(err.Error(), "untracked files") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestPrepareFailsClosedWhenDirtyCheckFails(t *testing.T) {
	root := filepath.Join(t.TempDir(), "missing-root")
	sourceLayout := layout.NewRun(t.TempDir(), "20260408T143022-a3f1")
	_, _, err := Prepare(context.Background(), workspace.Info{
		Root:          root,
		InvocationCWD: root,
		IsGitRepo:     true,
		RepoRoot:      root,
		GitCommonDir:  filepath.Join(root, ".git"),
		Head:          "deadbeef",
	}, config.WorktreeConfig{Enabled: true, BranchPrefix: "orxtr2/"}, sourceLayout, "auto", nil, "20260408T143022-a3f1")
	if err == nil {
		t.Fatal("expected dirty check failure")
	}
	if !strings.Contains(err.Error(), "dirty check failed") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestPrepareBestEffortFallsBackWhenDirtyCheckFails(t *testing.T) {
	root := filepath.Join(t.TempDir(), "missing-root")
	sourceLayout := layout.NewRun(t.TempDir(), "20260408T143022-a3f1")
	info, warnings, err := Prepare(context.Background(), workspace.Info{
		Root:          root,
		InvocationCWD: root,
		IsGitRepo:     true,
		RepoRoot:      root,
		GitCommonDir:  filepath.Join(root, ".git"),
		Head:          "deadbeef",
	}, config.WorktreeConfig{Enabled: true, BranchPrefix: "orxtr2/"}, sourceLayout, "best_effort", nil, "20260408T143022-a3f1")
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	if info.Mode != "in_place" || info.ExecutionRoot != root || info.FallbackReason != "dirty check failed" {
		t.Fatalf("info = %+v", info)
	}
	if len(warnings) == 0 || !strings.Contains(warnings[0], "dirty check failed") {
		t.Fatalf("warnings = %#v", warnings)
	}
}

func TestCleanupPriorSkipsNonWorktreeEntries(t *testing.T) {
	if err := cleanupPrior(context.Background(), &Info{Mode: "in_place", ManagedRoot: "/tmp/ignored", CleanupOnNextRun: true}, ""); err != nil {
		t.Fatalf("cleanupPrior(in_place): %v", err)
	}
	if err := cleanupPrior(context.Background(), &Info{Mode: "worktree", ManagedRoot: "", CleanupOnNextRun: true}, ""); err != nil {
		t.Fatalf("cleanupPrior(empty root): %v", err)
	}
	if err := cleanupPrior(context.Background(), nil, ""); err != nil {
		t.Fatalf("cleanupPrior(nil): %v", err)
	}
}

func TestRuntimeManagedStatusPathIgnoresCurrentTempSymlink(t *testing.T) {
	if !runtimeManagedStatusPath("?? .orxtr2/current.tmp") {
		t.Fatal("expected .orxtr2/current.tmp to be treated as runtime-managed")
	}
}

func initGitRepo(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	runGit(t, root, "init")
	runGit(t, root, "config", "user.email", "test@example.com")
	runGit(t, root, "config", "user.name", "Test User")
	if err := os.WriteFile(filepath.Join(root, "README.md"), []byte("hello\n"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	runGit(t, root, "add", "README.md")
	runGit(t, root, "commit", "-m", "init")
	return root
}

func runGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
}

func gitHead(t *testing.T, dir string) string {
	t.Helper()
	cmd := exec.Command("git", "rev-parse", "HEAD")
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git rev-parse HEAD: %v\n%s", err, out)
	}
	return strings.TrimSpace(string(out))
}
