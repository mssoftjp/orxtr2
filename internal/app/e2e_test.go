package app

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mssoftjp/orxtr2/internal/config"
)

func TestE2ECodexMiniFlow(t *testing.T) {
	if os.Getenv("ORXTR2_E2E_CODEX") != "1" {
		t.Skip("set ORXTR2_E2E_CODEX=1 to run codex mini smoke test")
	}
	if _, err := exec.LookPath("codex"); err != nil {
		t.Skip("codex CLI not available")
	}

	root := t.TempDir()
	writeTestFile(t, filepath.Join(root, "go.mod"), "module example.com/orxtr2e2e\n\ngo 1.26.0\n")
	writeTestFile(t, filepath.Join(root, "smoke_test.go"), "package smoke\nimport \"testing\"\nfunc TestSmoke(t *testing.T) {}\n")
	writeTestFile(t, filepath.Join(root, "pkg", "feature", "README.md"), "subdir smoke root\n")

	cfg := config.Default(root)
	cfg.Compiler.Model = "gpt-5.4-mini"
	cfg.Compiler.Effort = "medium"
	cfg.Router.Model = "gpt-5.4-mini"
	cfg.Router.Effort = "medium"
	cfg.Acceptance.Commands = []string{"go test ./...", "test -f IMPLEMENTED_BY_ORXTR2.txt"}
	for i := range cfg.Phases {
		if cfg.Phases[i].Kind != "agent" {
			continue
		}
		cfg.Phases[i].Model = "gpt-5.4-mini"
		cfg.Phases[i].Effort = "medium"
	}
	configPath := filepath.Join(root, ".orxtr2", "config.json")
	if err := os.MkdirAll(filepath.Dir(configPath), 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		t.Fatalf("MarshalIndent: %v", err)
	}
	if err := os.WriteFile(configPath, append(data, '\n'), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	initGitRepoForE2E(t, root)

	oldwd, _ := os.Getwd()
	t.Cleanup(func() { _ = os.Chdir(oldwd) })
	subdir := filepath.Join(root, "pkg", "feature")
	if err := os.Chdir(subdir); err != nil {
		t.Fatalf("Chdir: %v", err)
	}

	var stdout bytes.Buffer
	var stderr bytes.Buffer
	exit := Run(context.Background(), []string{"run", "--worktree", "off", "Create IMPLEMENTED_BY_ORXTR2.txt with a short sentence and keep the repo green."}, &stdout, &stderr)
	if exit != 0 {
		t.Fatalf("run exit = %d stdout=%s stderr=%s", exit, stdout.String(), stderr.String())
	}

	implementPath := currentPhaseArtifactPath(t, root, "implement", "implement.md")
	body, err := os.ReadFile(implementPath)
	if err != nil {
		t.Fatalf("ReadFile(%s): %v", implementPath, err)
	}
	if !strings.Contains(string(body), "implement") {
		t.Fatalf("implement artifact missing expected content:\n%s", string(body))
	}
	inspectPath := currentPhaseArtifactPath(t, root, "inspect", "inspect.md")
	inspectBody, err := os.ReadFile(inspectPath)
	if err != nil {
		t.Fatalf("ReadFile(%s): %v", inspectPath, err)
	}
	if !strings.Contains(string(inspectBody), "inspect") {
		t.Fatalf("inspect artifact missing expected content:\n%s", string(inspectBody))
	}
	inspectPromptPath := currentPhaseArtifactPath(t, root, "inspect", "prompt.md")
	inspectPrompt, err := os.ReadFile(inspectPromptPath)
	if err != nil {
		t.Fatalf("ReadFile(%s): %v", inspectPromptPath, err)
	}
	for _, want := range []string{"## Plan artifact", "## Prior phase output"} {
		if !strings.Contains(string(inspectPrompt), want) {
			t.Fatalf("inspect prompt missing %q:\n%s", want, string(inspectPrompt))
		}
	}
	statusPath := filepath.Join(root, ".orxtr2", "current", "status.json")
	statusBody, err := os.ReadFile(statusPath)
	if err != nil {
		t.Fatalf("ReadFile(%s): %v", statusPath, err)
	}
	var status struct {
		TaskState string `json:"task_state"`
	}
	if err := json.Unmarshal(statusBody, &status); err != nil {
		t.Fatalf("Unmarshal(status): %v", err)
	}
	if status.TaskState != "done" {
		t.Fatalf("status task_state = %q\nstdout=%s\nstderr=%s", status.TaskState, stdout.String(), stderr.String())
	}
	if matches, err := filepath.Glob(filepath.Join(root, ".orxtr2", "current", "phases", "*-inspect2")); err != nil {
		t.Fatalf("Glob(inspect2): %v", err)
	} else if len(matches) != 0 {
		t.Fatalf("inspect2 should be skipped on clean review, found %#v", matches)
	}
	acceptancePath := currentPhaseArtifactPath(t, root, "acceptance", "acceptance.md")
	acceptanceBody, err := os.ReadFile(acceptancePath)
	if err != nil {
		t.Fatalf("missing acceptance artifact: %v", err)
	}
	for _, want := range []string{"# Acceptance", "## Summary", "## Verification Results", "IMPLEMENTED_BY_ORXTR2.txt"} {
		if !strings.Contains(string(acceptanceBody), want) {
			t.Fatalf("acceptance artifact missing %q:\n%s", want, string(acceptanceBody))
		}
	}
	stdout.Reset()
	stderr.Reset()
	if exit := Run(context.Background(), []string{"show", "status", "--json"}, &stdout, &stderr); exit != 0 {
		t.Fatalf("show status exit = %d stdout=%s stderr=%s", exit, stdout.String(), stderr.String())
	}
	var statusReport struct {
		ExecutionRoot string `json:"execution_root"`
		CurrentRun    struct {
			Present        bool   `json:"present"`
			TaskState      string `json:"task_state"`
			ExecutionRoot  string `json:"execution_root"`
			LastResultPath string `json:"last_result_path"`
		} `json:"current_run"`
		Backup struct {
			NextPath string `json:"next_path"`
		} `json:"backup"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &statusReport); err != nil {
		t.Fatalf("Unmarshal(show status): %v\n%s", err, stdout.String())
	}
	if !statusReport.CurrentRun.Present || statusReport.CurrentRun.TaskState != "done" || statusReport.ExecutionRoot != root || statusReport.CurrentRun.ExecutionRoot != root || statusReport.CurrentRun.LastResultPath == "" || statusReport.Backup.NextPath == "" {
		t.Fatalf("show status json missing done current run:\n%s", stdout.String())
	}
	stdout.Reset()
	stderr.Reset()
	if exit := Run(context.Background(), []string{"show", "router", "--json"}, &stdout, &stderr); exit != 0 {
		t.Fatalf("show router exit = %d stdout=%s stderr=%s", exit, stdout.String(), stderr.String())
	}
	var routerReport struct {
		Router struct {
			Present    bool   `json:"present"`
			Decision   string `json:"decision"`
			ReasonCode string `json:"reason_code"`
			Policy     string `json:"policy"`
		} `json:"router"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &routerReport); err != nil {
		t.Fatalf("Unmarshal(show router): %v\n%s", err, stdout.String())
	}
	if !routerReport.Router.Present || routerReport.Router.Decision != "done" || routerReport.Router.ReasonCode == "" || routerReport.Router.Policy == "" {
		t.Fatalf("show router json missing done decision:\n%s", stdout.String())
	}
	if _, err := os.Stat(filepath.Join(root, "IMPLEMENTED_BY_ORXTR2.txt")); err != nil {
		t.Fatalf("expected file change: %v", err)
	}
}

func currentPhaseArtifactPath(t *testing.T, root, phaseName, artifactName string) string {
	t.Helper()
	matches, err := filepath.Glob(filepath.Join(root, ".orxtr2", "current", "phases", "*-"+phaseName))
	if err != nil {
		t.Fatalf("Glob(%s): %v", phaseName, err)
	}
	if len(matches) == 0 {
		t.Fatalf("no current phase directory for %s", phaseName)
	}
	phaseDir := matches[len(matches)-1]
	path := filepath.Join(phaseDir, artifactName)
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("missing %s artifact %s: %v", phaseName, path, err)
	}
	return path
}

func writeTestFile(t *testing.T, path string, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
}

func initGitRepoForE2E(t *testing.T, root string) {
	t.Helper()
	for _, args := range [][]string{
		{"init"},
		{"config", "user.email", "e2e@example.com"},
		{"config", "user.name", "orxtr2 e2e"},
		{"add", "."},
		{"commit", "-m", "init"},
	} {
		cmd := exec.Command("git", args...)
		cmd.Dir = root
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, string(out))
		}
	}
}
