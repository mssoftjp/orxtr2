package worktree

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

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

func Prepare(ctx context.Context, ws workspace.Info, cfg config.WorktreeConfig, _ layout.Layout, mode string, prior *Info) (Info, []string, error) {
	info := Info{
		Mode:          "in_place",
		SourceRoot:    ws.Root,
		ExecutionRoot: ws.Root,
		RepoRoot:      ws.RepoRoot,
		GitCommonDir:  ws.GitCommonDir,
		Head:          ws.Head,
	}
	var warnings []string
	if err := cleanupPrior(ctx, prior); err != nil {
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
	if _, err := exec.LookPath("git"); err != nil {
		info.FallbackReason = "git executable not available"
		info.RetentionPolicy = "run in place; no managed worktree exists, so there is nothing to retain or clean up on the next run"
		return info, warnings, nil
	}
	managedRoot := cfg.Root
	if strings.TrimSpace(managedRoot) == "" {
		parent := filepath.Dir(ws.Root)
		repoID := stableRepoID(ws)
		managedRoot = filepath.Join(parent, ".orxtr2-worktrees", repoID, "current")
	}
	branch := cfg.BranchPrefix + time.Now().UTC().Format("20060102T150405")
	if err := os.MkdirAll(filepath.Dir(managedRoot), 0o755); err != nil {
		info.FallbackReason = "cannot create worktree root"
		info.RetentionPolicy = "run in place because the managed worktree root could not be prepared"
		warnings = append(warnings, err.Error())
		return info, warnings, nil
	}
	if err := gitRun(ctx, ws.Root, "worktree", "add", "-q", "-b", branch, managedRoot, ws.Head); err != nil {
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
	info.RetentionPolicy = "managed worktree is retained for inspection after the run, then removed at the start of the next orxtr2 run before reuse"
	return info, warnings, nil
}

func cleanupPrior(ctx context.Context, prior *Info) error {
	if prior == nil {
		return nil
	}
	if !prior.CleanupOnNextRun || strings.TrimSpace(prior.ManagedRoot) == "" || prior.Mode != "worktree" {
		return nil
	}
	if err := gitRun(ctx, prior.SourceRoot, "worktree", "remove", "--force", prior.ManagedRoot); err != nil {
		return err
	}
	return os.RemoveAll(prior.ManagedRoot)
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
