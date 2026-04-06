package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mssoftjp/orxtr2/internal/config"
	"github.com/mssoftjp/orxtr2/internal/layout"
	"github.com/mssoftjp/orxtr2/internal/model"
	"github.com/mssoftjp/orxtr2/internal/phase"
)

type brokerStub struct {
	checkErr map[string]error
}

func (b brokerStub) Check(_ context.Context, provider string) error {
	return b.checkErr[provider]
}

func (brokerStub) Run(context.Context, model.Call) (json.RawMessage, error) {
	return nil, errors.New("unexpected run")
}

func TestDoctorPrefersPrimaryCodexProvider(t *testing.T) {
	root := t.TempDir()
	oldwd, _ := os.Getwd()
	t.Cleanup(func() { _ = os.Chdir(oldwd) })
	if err := os.Chdir(root); err != nil {
		t.Fatalf("Chdir: %v", err)
	}
	cfg := config.Default(root)
	cfg.Router.Provider = "claude"
	if err := config.Validate(cfg); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(root, ".orxtr2"), 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		t.Fatalf("MarshalIndent: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, ".orxtr2", "config.json"), append(data, '\n'), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	var stdout bytes.Buffer
	var stderr bytes.Buffer
	code := App{Broker: brokerStub{checkErr: map[string]error{"codex": nil}}}.runDoctor(context.Background(), &stdout, &stderr)
	if code != 0 {
		t.Fatalf("doctor exit = %d stderr=%s", code, stderr.String())
	}
	out := stdout.String()
	for _, want := range []string{
		"config: loaded (",
		"provider: codex (ok)",
		"providers_additional: claude",
		"flow: plan -> implement -> review -> acceptance",
		"current_run: none",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("doctor output missing %q:\n%s", want, out)
		}
	}
}

func TestDoctorFailsOnInvalidWorkspaceConfig(t *testing.T) {
	root := t.TempDir()
	oldwd, _ := os.Getwd()
	t.Cleanup(func() { _ = os.Chdir(oldwd) })
	if err := os.Chdir(root); err != nil {
		t.Fatalf("Chdir: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(root, ".orxtr2"), 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, ".orxtr2", "config.json"), []byte("{invalid\n"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	var stdout bytes.Buffer
	var stderr bytes.Buffer
	code := App{Broker: brokerStub{checkErr: map[string]error{"codex": nil}}}.runDoctor(context.Background(), &stdout, &stderr)
	if code == 0 {
		t.Fatalf("doctor unexpectedly succeeded: stdout=%s", stdout.String())
	}
	if stdout.Len() != 0 {
		t.Fatalf("doctor stdout = %q, want empty", stdout.String())
	}
	if got := stderr.String(); !strings.Contains(got, "config error:") {
		t.Fatalf("doctor stderr missing config error:\n%s", got)
	}
}

func TestShowHandlesMissingCurrentState(t *testing.T) {
	root := t.TempDir()
	oldwd, _ := os.Getwd()
	t.Cleanup(func() { _ = os.Chdir(oldwd) })
	if err := os.Chdir(root); err != nil {
		t.Fatalf("Chdir: %v", err)
	}
	app := App{}
	cases := []struct {
		args []string
		want string
	}{
		{args: []string{"status"}, want: "no current run ("},
		{args: []string{"detail"}, want: "no current run detail"},
		{args: []string{"router"}, want: "no current router decision"},
		{args: []string{"phase", "implement"}, want: "no current phase output for implement"},
	}
	for _, tc := range cases {
		var stdout bytes.Buffer
		var stderr bytes.Buffer
		if code := app.runShow(tc.args, &stdout, &stderr); code != 0 {
			t.Fatalf("show %v exit = %d stderr=%s", tc.args, code, stderr.String())
		}
		if got := strings.TrimSpace(stdout.String()); !strings.Contains(got, tc.want) {
			t.Fatalf("show %v = %q, want substring %q", tc.args, got, tc.want)
		}
	}
}

func TestShowStatusReadsCurrentRun(t *testing.T) {
	root := t.TempDir()
	oldwd, _ := os.Getwd()
	t.Cleanup(func() { _ = os.Chdir(oldwd) })
	if err := os.Chdir(root); err != nil {
		t.Fatalf("Chdir: %v", err)
	}
	l := layout.New(root)
	if err := l.EnsureRunDirs(); err != nil {
		t.Fatalf("EnsureRunDirs: %v", err)
	}
	status := phase.Status{RunState: "finished", TaskState: "done", CurrentPhase: "acceptance", Summary: "all green"}
	if err := l.WriteJSON(l.StatusPath, status); err != nil {
		t.Fatalf("WriteJSON: %v", err)
	}
	var stdout bytes.Buffer
	var stderr bytes.Buffer
	if code := (App{}).runShow([]string{"status"}, &stdout, &stderr); code != 0 {
		t.Fatalf("show status exit = %d stderr=%s", code, stderr.String())
	}
	out := stdout.String()
	for _, want := range []string{
		"state: finished",
		"task_state: done",
		"phase: acceptance (0/0)",
		"summary: all green",
		"config: ",
		filepath.ToSlash(filepath.Join(".orxtr2", "config.json")),
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("status output missing %q:\n%s", want, out)
		}
	}
}
