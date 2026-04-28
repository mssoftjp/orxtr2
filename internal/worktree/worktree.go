package worktree

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/mssoftjp/orxtr2/internal/config"
	"github.com/mssoftjp/orxtr2/internal/layout"
	"github.com/mssoftjp/orxtr2/internal/workspace"
)

type Info struct {
	Mode             string `json:"mode"`
	SourceRoot       string `json:"source_root"`
	ExecutionRoot    string `json:"execution_root"`
	RepoRoot         string `json:"repo_root"`
	GitCommonDir     string `json:"git_common_dir"`
	Branch           string `json:"branch"`
	Head             string `json:"head"`
	ManagedRoot      string `json:"managed_root"`
	CleanupOnNextRun bool   `json:"cleanup_on_next_run"`
	FallbackReason   string `json:"fallback_reason"`
	RetentionPolicy  string `json:"retention_policy"`
}

var errManagedWorktreeDirty = errors.New("cannot create managed worktree from a dirty source tree")

func Read(path string) (Info, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Info{}, err
	}
	var info Info
	if err := json.Unmarshal(data, &info); err != nil {
		return Info{}, err
	}
	return info, nil
}

func Prepare(ctx context.Context, ws workspace.Info, cfg config.WorktreeConfig, sourceLayout layout.Layout, mode string, prior *Info, runID string) (Info, []string, error) {
	info := Info{
		Mode:          "in_place",
		SourceRoot:    ws.Root,
		ExecutionRoot: ws.Root,
		RepoRoot:      ws.RepoRoot,
		GitCommonDir:  ws.GitCommonDir,
		Head:          ws.Head,
	}
	var warnings []string
	if err := cleanupPrior(ctx, prior, ws.RepoRoot); err != nil {
		warnings = append(warnings, err.Error())
	}
	if !ws.IsGitRepo {
		info.FallbackReason = "workspace is not a git repository"
		info.RetentionPolicy = "run in place; no managed worktree exists, so there is nothing to retain or clean up on the next run"
		return info, warnings, nil
	}
	if mode == "off" || !cfg.Enabled {
		info.FallbackReason = "worktree disabled"
		info.RetentionPolicy = "run in place; no managed worktree exists, so there is nothing to retain or clean up on the next run"
		return info, warnings, nil
	}
	bestEffort := strings.TrimSpace(mode) == "best_effort"
	if _, err := exec.LookPath("git"); err != nil {
		if !bestEffort {
			return Info{}, warnings, fmt.Errorf("managed worktree requires git: %w", err)
		}
		info.FallbackReason = "git executable not available"
		info.RetentionPolicy = "run in place; no managed worktree exists, so there is nothing to retain or clean up on the next run"
		return info, warnings, nil
	}
	dirtySummary, dirtyErr := gitDirtySummary(ctx, ws.Root)
	if dirtyErr != nil {
		if !bestEffort {
			return Info{}, warnings, fmt.Errorf("dirty check failed (fail-closed): %w", dirtyErr)
		}
		info.FallbackReason = "dirty check failed"
		info.RetentionPolicy = "run in place because source tree cleanliness could not be verified"
		warnings = append(warnings, "dirty check failed: "+dirtyErr.Error()+"; falling back to in-place execution in best-effort mode")
		return info, warnings, nil
	} else if dirtySummary != "" {
		return Info{}, warnings, fmt.Errorf("%w: %s", errManagedWorktreeDirty, dirtySummary)
	}
	managedRoot := cfg.Root
	if strings.TrimSpace(managedRoot) == "" {
		parent := filepath.Dir(ws.Root)
		repoID := stableRepoID(ws)
		managedRoot = filepath.Join(parent, ".orxtr2-worktrees", repoID)
		managedRoot = filepath.Join(managedRoot, "run-"+strings.TrimSpace(runID))
	} else {
		warnings = append(warnings, "worktree.root is explicitly set; run-scoped path isolation is disabled and stale cleanup depends on cleanupPrior success")
	}
	branch := cfg.BranchPrefix + strings.TrimSpace(runID)
	if err := os.MkdirAll(filepath.Dir(managedRoot), 0o755); err != nil {
		if !bestEffort {
			return Info{}, warnings, fmt.Errorf("cannot create worktree root %s: %w", filepath.Dir(managedRoot), err)
		}
		info.FallbackReason = "cannot create worktree root"
		info.RetentionPolicy = "run in place because the managed worktree root could not be prepared"
		warnings = append(warnings, err.Error())
		return info, warnings, nil
	}
	if err := gitRun(ctx, ws.Root, "worktree", "add", "-q", "-b", branch, managedRoot, ws.Head); err != nil {
		if !bestEffort {
			return Info{}, warnings, fmt.Errorf("git worktree add failed: %w", err)
		}
		info.FallbackReason = "git worktree add failed"
		info.RetentionPolicy = "run in place because git worktree add failed"
		warnings = append(warnings, err.Error())
		return info, warnings, nil
	}
	info.Mode = "worktree"
	info.ExecutionRoot = managedRoot
	info.ManagedRoot = managedRoot
	info.Branch = branch
	info.CleanupOnNextRun = true
	info.RetentionPolicy = "managed worktree is retained for inspection after the run, and prior retained worktrees are cleaned up best-effort on the next orxtr2 run"
	if mirrorWarnings := ensureMirror(ctx, managedRoot, sourceLayout); len(mirrorWarnings) > 0 {
		warnings = append(warnings, mirrorWarnings...)
	}
	return info, warnings, nil
}

func cleanupPrior(ctx context.Context, prior *Info, activeRepoRoot string) error {
	if prior == nil {
		return nil
	}
	if !prior.CleanupOnNextRun || strings.TrimSpace(prior.ManagedRoot) == "" || prior.Mode != "worktree" {
		return nil
	}
	if samePath(prior.ManagedRoot, activeRepoRoot) {
		return nil
	}
	if err := gitRun(ctx, prior.SourceRoot, "worktree", "remove", "--force", prior.ManagedRoot); err != nil {
		return err
	}
	return os.RemoveAll(prior.ManagedRoot)
}

func ensureMirror(ctx context.Context, managedRoot string, sourceLayout layout.Layout) []string {
	mirrorRoot := filepath.Join(managedRoot, ".orxtr2")
	var warnings []string
	if err := excludeWorktreeMirror(ctx, managedRoot); err != nil {
		warnings = append(warnings, fmt.Sprintf("worktree mirror exclude setup failed at %s: %v", managedRoot, err))
	}
	if err := os.MkdirAll(mirrorRoot, 0o755); err != nil {
		return append(warnings, fmt.Sprintf("worktree mirror setup failed at %s: %v", mirrorRoot, err))
	}
	links := map[string]string{
		filepath.Join(mirrorRoot, "config.json"):        filepath.Join(sourceLayout.StoreRoot, "config.json"),
		filepath.Join(mirrorRoot, "config.sample.json"): filepath.Join(sourceLayout.StoreRoot, "config.sample.json"),
		filepath.Join(mirrorRoot, "runs"):               sourceLayout.RunsRoot,
		filepath.Join(mirrorRoot, "current"):            sourceLayout.CurrentPath,
		filepath.Join(mirrorRoot, "run.lock"):           filepath.Join(sourceLayout.StoreRoot, "run.lock"),
	}
	for linkPath, target := range links {
		if err := ensureMirrorLink(target, linkPath); err != nil {
			warnings = append(warnings, fmt.Sprintf("worktree mirror setup failed for %s -> %s: %v", linkPath, target, err))
		}
	}
	return warnings
}

func excludeWorktreeMirror(ctx context.Context, managedRoot string) error {
	excludePath, err := worktreeExcludePath(ctx, managedRoot)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(excludePath), 0o755); err != nil {
		return err
	}
	data, err := os.ReadFile(excludePath)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if strings.Contains(string(data), ".orxtr2/") {
		return nil
	}
	if len(data) > 0 && data[len(data)-1] != '\n' {
		data = append(data, '\n')
	}
	data = append(data, []byte(".orxtr2/\n")...)
	return os.WriteFile(excludePath, data, 0o644)
}

func worktreeExcludePath(ctx context.Context, managedRoot string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", "-C", managedRoot, "rev-parse", "--git-path", "info/exclude")
	out, err := cmd.Output()
	if err != nil {
		return "", err
	}
	excludePath := strings.TrimSpace(string(out))
	if filepath.IsAbs(excludePath) {
		return excludePath, nil
	}
	return filepath.Join(managedRoot, excludePath), nil
}

func ensureMirrorLink(target, linkPath string) error {
	if preserveExistingConfigFile(linkPath) {
		return nil
	}
	if err := os.RemoveAll(linkPath); err != nil && !os.IsNotExist(err) {
		return err
	}
	return os.Symlink(target, linkPath)
}

func preserveExistingConfigFile(linkPath string) bool {
	base := filepath.Base(linkPath)
	if base != "config.json" && base != "config.sample.json" {
		return false
	}
	info, err := os.Lstat(linkPath)
	if err != nil {
		return false
	}
	return info.Mode()&os.ModeSymlink == 0 && !info.IsDir()
}

func gitRun(ctx context.Context, dir string, args ...string) error {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if stderr.Len() == 0 {
			return err
		}
		return fmt.Errorf("%w: %s", err, strings.TrimSpace(stderr.String()))
	}
	return nil
}

func sanitize(name string) string {
	name = strings.ToLower(strings.TrimSpace(name))
	name = strings.ReplaceAll(name, " ", "-")
	name = strings.ReplaceAll(name, "/", "-")
	if name == "" {
		return "workspace"
	}
	return name
}

func stableRepoID(ws workspace.Info) string {
	basePath := ws.RepoRoot
	if normalized := normalizeCommonDir(ws); normalized != "" {
		basePath = normalized
	}
	baseName := repoBaseName(basePath)
	sum := sha1.Sum([]byte(filepath.Clean(basePath)))
	return sanitize(baseName) + "-" + hex.EncodeToString(sum[:4])
}

func normalizeCommonDir(ws workspace.Info) string {
	commonDir := strings.TrimSpace(ws.GitCommonDir)
	if commonDir == "" {
		return ""
	}
	if filepath.IsAbs(commonDir) {
		return filepath.Clean(commonDir)
	}
	if strings.TrimSpace(ws.RepoRoot) != "" {
		return filepath.Clean(filepath.Join(ws.RepoRoot, commonDir))
	}
	return filepath.Clean(filepath.Join(ws.Root, commonDir))
}

func repoBaseName(path string) string {
	trimmed := filepath.Clean(path)
	if filepath.Base(trimmed) == ".git" {
		trimmed = filepath.Dir(trimmed)
	}
	return filepath.Base(trimmed)
}

func samePath(left, right string) bool {
	left = filepath.Clean(strings.TrimSpace(left))
	right = filepath.Clean(strings.TrimSpace(right))
	if left == "" || right == "" {
		return false
	}
	if left == right {
		return true
	}
	leftResolved, leftErr := filepath.EvalSymlinks(left)
	rightResolved, rightErr := filepath.EvalSymlinks(right)
	if leftErr == nil && rightErr == nil {
		return filepath.Clean(leftResolved) == filepath.Clean(rightResolved)
	}
	return false
}

func gitDirtySummary(ctx context.Context, root string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", "status", "--porcelain=v1", "--untracked-files=all")
	cmd.Dir = root
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("git status failed: %w", err)
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	if len(lines) == 1 && strings.TrimSpace(lines[0]) == "" {
		return "", nil
	}
	hasStaged := false
	hasUnstaged := false
	hasUntracked := false
	for _, line := range lines {
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			continue
		}
		if runtimeManagedStatusPath(line) {
			continue
		}
		switch {
		case strings.HasPrefix(line, "??"):
			hasUntracked = true
		default:
			if len(line) >= 1 && line[0] != ' ' {
				hasStaged = true
			}
			if len(line) >= 2 && line[1] != ' ' {
				hasUnstaged = true
			}
		}
	}
	var states []string
	if hasStaged {
		states = append(states, "staged changes")
	}
	if hasUnstaged {
		states = append(states, "unstaged changes")
	}
	if hasUntracked {
		states = append(states, "untracked files")
	}
	if len(states) == 0 {
		return "", nil
	}
	return "source tree has " + strings.Join(states, ", "), nil
}

func runtimeManagedStatusPath(line string) bool {
	path := strings.TrimSpace(line)
	if strings.HasPrefix(path, "?? ") {
		path = strings.TrimSpace(strings.TrimPrefix(path, "?? "))
	} else if len(path) > 3 {
		path = strings.TrimSpace(path[3:])
	}
	if strings.Contains(path, " -> ") {
		parts := strings.Split(path, " -> ")
		path = strings.TrimSpace(parts[len(parts)-1])
	}
	path = filepath.ToSlash(path)
	switch {
	case path == ".orxtr2/run.lock":
		return true
	case path == ".orxtr2/current":
		return true
	case path == ".orxtr2/current.tmp":
		return true
	case path == ".orxtr2/current.legacy":
		return true
	case strings.HasPrefix(path, ".orxtr2/current/"):
		return true
	case strings.HasPrefix(path, ".orxtr2/current.legacy/"):
		return true
	case strings.HasPrefix(path, ".orxtr2/runs/"):
		return true
	default:
		return false
	}
}
