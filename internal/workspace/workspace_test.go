package workspace

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestResolveUsesRepoRootAndRelativeCWD(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	root := initGitRepo(t)
	subdir := filepath.Join(root, "pkg", "feature")
	if err := os.MkdirAll(subdir, 0o755); err != nil {
		t.Fatalf("MkdirAll(subdir): %v", err)
	}
	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatalf("EvalSymlinks(root): %v", err)
	}
	info, err := Resolve(context.Background(), subdir)
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if !info.IsGitRepo {
		t.Fatal("expected git repo")
	}
	if info.Root != resolvedRoot || info.RepoRoot != resolvedRoot {
		t.Fatalf("root info = %+v", info)
	}
	if info.InvocationCWD != subdir {
		t.Fatalf("invocation cwd = %q, want %q", info.InvocationCWD, subdir)
	}
	if info.RelativeCWD != "pkg/feature" {
		t.Fatalf("relative cwd = %q", info.RelativeCWD)
	}
	if info.GitCommonDir != filepath.Join(resolvedRoot, ".git") {
		t.Fatalf("git common dir = %q", info.GitCommonDir)
	}
	if strings.TrimSpace(info.Head) == "" {
		t.Fatalf("head = %q", info.Head)
	}
}

func TestResolveUsesCanonicalSourceRootForManagedWorktree(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	root := initGitRepo(t)
	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatalf("EvalSymlinks(root): %v", err)
	}
	worktreeRoot := filepath.Join(t.TempDir(), "managed")
	runGit(t, root, "worktree", "add", worktreeRoot, "HEAD")
	resolvedWorktreeRoot, err := filepath.EvalSymlinks(worktreeRoot)
	if err != nil {
		t.Fatalf("EvalSymlinks(worktreeRoot): %v", err)
	}
	subdir := filepath.Join(worktreeRoot, "pkg")
	if err := os.MkdirAll(subdir, 0o755); err != nil {
		t.Fatalf("MkdirAll(subdir): %v", err)
	}
	info, err := Resolve(context.Background(), subdir)
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if info.Root != resolvedRoot {
		t.Fatalf("canonical root = %q, want %q", info.Root, resolvedRoot)
	}
	if info.RepoRoot != resolvedWorktreeRoot {
		t.Fatalf("repo root = %q, want %q", info.RepoRoot, resolvedWorktreeRoot)
	}
	if info.RelativeCWD != "pkg" {
		t.Fatalf("relative cwd = %q", info.RelativeCWD)
	}
}

func TestResolveOutsideGitKeepsInvocationRoot(t *testing.T) {
	root := t.TempDir()
	subdir := filepath.Join(root, "plain", "dir")
	if err := os.MkdirAll(subdir, 0o755); err != nil {
		t.Fatalf("MkdirAll(subdir): %v", err)
	}

	info, err := Resolve(context.Background(), subdir)
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if info.IsGitRepo {
		t.Fatalf("unexpected git repo info: %+v", info)
	}
	if info.Root != subdir || info.InvocationCWD != subdir {
		t.Fatalf("info = %+v", info)
	}
	if info.RelativeCWD != "" || info.RepoRoot != "" || info.GitCommonDir != "" || info.Head != "" {
		t.Fatalf("unexpected git fields in %+v", info)
	}
}

func TestWriteFileCreatesParentDirectories(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "nested", "dir", "file.txt")
	if err := WriteFile(path, []byte("hello\n")); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if string(body) != "hello\n" {
		t.Fatalf("body = %q", string(body))
	}
}

func initGitRepo(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	runGit(t, root, "init")
	runGit(t, root, "config", "user.email", "test@example.com")
	runGit(t, root, "config", "user.name", "Test User")
	if err := os.WriteFile(filepath.Join(root, "README.md"), []byte("hello\n"), 0o644); err != nil {
		t.Fatalf("WriteFile(README.md): %v", err)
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
