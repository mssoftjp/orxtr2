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

	oldwd, _ := os.Getwd()
	t.Cleanup(func() { _ = os.Chdir(oldwd) })
	if err := os.Chdir(root); err != nil {
		t.Fatalf("Chdir: %v", err)
	}

	var stdout bytes.Buffer
	var stderr bytes.Buffer
	exit := Run(context.Background(), []string{"run", "--worktree", "off", "Create IMPLEMENTED_BY_ORXTR2.txt with a short sentence and keep the repo green."}, &stdout, &stderr)
	if exit != 0 {
		t.Fatalf("run exit = %d stdout=%s stderr=%s", exit, stdout.String(), stderr.String())
	}

	implementPath := filepath.Join(root, ".orxtr2", "current", "phases", "02-implement", "implement.md")
	body, err := os.ReadFile(implementPath)
	if err != nil {
		t.Fatalf("ReadFile(%s): %v", implementPath, err)
	}
	if !strings.Contains(string(body), "implement") {
		t.Fatalf("implement artifact missing expected content:\n%s", string(body))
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
	if _, err := os.Stat(filepath.Join(root, "IMPLEMENTED_BY_ORXTR2.txt")); err != nil {
		t.Fatalf("expected file change: %v", err)
	}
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
