package workspace

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

type Info struct {
	Root          string `json:"root"`
	InvocationCWD string `json:"invocation_cwd"`
	RelativeCWD   string `json:"relative_cwd"`
	IsGitRepo     bool   `json:"is_git_repo"`
	RepoRoot      string `json:"repo_root"`
	GitCommonDir  string `json:"git_common_dir"`
	Head          string `json:"head"`
}

func Resolve(ctx context.Context, invocationCWD string) (Info, error) {
	abs, err := filepath.Abs(invocationCWD)
	if err != nil {
		return Info{}, err
	}
	resolvedAbs := abs
	if evaluated, evalErr := filepath.EvalSymlinks(abs); evalErr == nil {
		resolvedAbs = evaluated
	}
	info := Info{
		Root:          abs,
		InvocationCWD: abs,
	}
	if _, err := exec.LookPath("git"); err != nil {
		return info, nil
	}
	repoRoot, err := gitOutput(ctx, resolvedAbs, "rev-parse", "--show-toplevel")
	if err != nil {
		return info, nil
	}
	gitCommonDir, _ := gitOutput(ctx, resolvedAbs, "rev-parse", "--path-format=absolute", "--git-common-dir")
	canonicalRoot := canonicalWorkspaceRoot(repoRoot, gitCommonDir)
	info.IsGitRepo = true
	info.Root = canonicalRoot
	info.RepoRoot = repoRoot
	info.RelativeCWD = relativePath(repoRoot, resolvedAbs)
	info.GitCommonDir = gitCommonDir
	info.Head, _ = gitOutput(ctx, resolvedAbs, "rev-parse", "HEAD")
	return info, nil
}

func canonicalWorkspaceRoot(repoRoot, gitCommonDir string) string {
	repoRoot = filepath.Clean(strings.TrimSpace(repoRoot))
	commonDir := filepath.Clean(strings.TrimSpace(gitCommonDir))
	if repoRoot == "" {
		return repoRoot
	}
	if commonDir == "" {
		return repoRoot
	}
	if filepath.Base(commonDir) == ".git" {
		return filepath.Dir(commonDir)
	}
	return repoRoot
}

func relativePath(root, cwd string) string {
	rel, err := filepath.Rel(root, cwd)
	if err != nil || rel == "." {
		return ""
	}
	return filepath.ToSlash(rel)
}

func gitOutput(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	var stdout bytes.Buffer
	var stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return "", err
	}
	return strings.TrimSpace(stdout.String()), nil
}

func WriteFile(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o644)
}
