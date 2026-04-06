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
	code := App{Broker: brokerStub{checkErr: map[string]error{"codex": nil, "claude": errors.New("unsupported")}}}.runDoctor(context.Background(), nil, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("doctor exit = %d stderr=%s", code, stderr.String())
	}
	out := stdout.String()
	for _, want := range []string{
		"config_source: workspace config (",
		"config_sample:",
		"provider[codex]: ready",
		"provider[claude]:",
		"flow: plan -> implement -> review -> acceptance",
		"current_run: none (",
		"backup: no backup snapshot present",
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
	code := App{Broker: brokerStub{checkErr: map[string]error{"codex": nil}}}.runDoctor(context.Background(), nil, &stdout, &stderr)
	if code == 0 {
		t.Fatalf("doctor unexpectedly succeeded: stdout=%s", stdout.String())
	}
	if stdout.Len() != 0 {
		t.Fatalf("doctor stdout = %q, want empty", stdout.String())
	}
	if got := stderr.String(); !strings.Contains(got, "config error (workspace config):") {
		t.Fatalf("doctor stderr missing config error:\n%s", got)
	}
}

func TestDoctorJSONHandlesInvalidWorkspaceConfig(t *testing.T) {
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
	code := App{Broker: brokerStub{checkErr: map[string]error{"codex": nil}}}.runDoctor(context.Background(), []string{"--json"}, &stdout, &stderr)
	if code == 0 {
		t.Fatalf("doctor --json unexpectedly succeeded")
	}
	if stderr.Len() != 0 {
		t.Fatalf("doctor --json stderr = %q, want empty", stderr.String())
	}
	var report struct {
		Version      int `json:"version"`
		ConfigSource struct {
			Kind  string `json:"kind"`
			Path  string `json:"path"`
			Error string `json:"error"`
		} `json:"config_source"`
		CurrentRun struct {
			Present bool `json:"present"`
		} `json:"current_run"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &report); err != nil {
		t.Fatalf("Unmarshal: %v\n%s", err, stdout.String())
	}
	if report.Version != 1 {
		t.Fatalf("version = %d, want 1", report.Version)
	}
	if report.ConfigSource.Kind != "workspace_config" || report.ConfigSource.Path == "" || report.ConfigSource.Error == "" {
		t.Fatalf("config source = %+v", report.ConfigSource)
	}
	if report.CurrentRun.Present {
		t.Fatalf("current run should be absent: %+v", report.CurrentRun)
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
	status := phase.Status{RunState: "finished", TaskState: "done", CurrentPhase: "acceptance", Summary: "all green", PhaseIndex: 4, TotalPhases: 4}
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
		"workspace_root: ",
		"config_source: default (",
		"state: finished",
		"task_state: done",
		"phase: acceptance (4/4)",
		"summary: all green",
		"backup: no backup snapshot present",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("status output missing %q:\n%s", want, out)
		}
	}
}

func TestDoctorJSONIncludesProviderHealthAndConfigSource(t *testing.T) {
	root := t.TempDir()
	oldwd, _ := os.Getwd()
	t.Cleanup(func() { _ = os.Chdir(oldwd) })
	if err := os.Chdir(root); err != nil {
		t.Fatalf("Chdir: %v", err)
	}
	cfg := config.Default(root)
	if err := os.MkdirAll(filepath.Join(root, ".orxtr2"), 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		t.Fatalf("MarshalIndent: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, ".orxtr2", "config.sample.json"), append(data, '\n'), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	var stdout bytes.Buffer
	var stderr bytes.Buffer
	code := App{Broker: brokerStub{checkErr: map[string]error{"codex": nil}}}.runDoctor(context.Background(), []string{"--json"}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("doctor exit = %d stderr=%s", code, stderr.String())
	}
	var report struct {
		Version      int `json:"version"`
		ConfigSource struct {
			Kind string `json:"kind"`
		} `json:"config_source"`
		CurrentRun struct {
			Present    bool   `json:"present"`
			StatusPath string `json:"status_path"`
		} `json:"current_run"`
		ProviderHealth []struct {
			Provider string `json:"provider"`
			OK       bool   `json:"ok"`
		} `json:"provider_health"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &report); err != nil {
		t.Fatalf("Unmarshal: %v\n%s", err, stdout.String())
	}
	if report.ConfigSource.Kind != "sample" {
		t.Fatalf("config source = %+v", report.ConfigSource)
	}
	if report.Version != 1 || report.CurrentRun.Present || report.CurrentRun.StatusPath == "" {
		t.Fatalf("current run = %+v version=%d", report.CurrentRun, report.Version)
	}
	if len(report.ProviderHealth) == 0 || report.ProviderHealth[0].Provider != "codex" || !report.ProviderHealth[0].OK {
		t.Fatalf("provider health = %+v", report.ProviderHealth)
	}
}

func TestShowStatusJSONUsesStableSchemaWithoutCurrentRun(t *testing.T) {
	root := t.TempDir()
	oldwd, _ := os.Getwd()
	t.Cleanup(func() { _ = os.Chdir(oldwd) })
	if err := os.Chdir(root); err != nil {
		t.Fatalf("Chdir: %v", err)
	}
	var stdout bytes.Buffer
	var stderr bytes.Buffer
	if code := (App{}).runShow([]string{"status", "--json"}, &stdout, &stderr); code != 0 {
		t.Fatalf("show status exit = %d stderr=%s", code, stderr.String())
	}
	var report struct {
		Version    int `json:"version"`
		CurrentRun struct {
			Present    bool   `json:"present"`
			StatusPath string `json:"status_path"`
		} `json:"current_run"`
		ConfigSource struct {
			Kind string `json:"kind"`
		} `json:"config_source"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &report); err != nil {
		t.Fatalf("Unmarshal: %v\n%s", err, stdout.String())
	}
	if report.Version != 1 || report.CurrentRun.Present || report.CurrentRun.StatusPath == "" || report.ConfigSource.Kind != "default" {
		t.Fatalf("report = %+v", report)
	}
}

func TestShowStatusJSONMarksInvalidConfigSource(t *testing.T) {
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
	if err := os.MkdirAll(filepath.Join(root, ".orxtr2"), 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, ".orxtr2", "config.json"), []byte("{invalid\n"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if err := l.WriteJSON(l.StatusPath, phase.Status{RunState: "running", CurrentPhase: "implement"}); err != nil {
		t.Fatalf("WriteJSON: %v", err)
	}
	var stdout bytes.Buffer
	var stderr bytes.Buffer
	if code := (App{}).runShow([]string{"status", "--json"}, &stdout, &stderr); code != 0 {
		t.Fatalf("show status exit = %d stderr=%s", code, stderr.String())
	}
	var report struct {
		ConfigSource struct {
			Kind  string `json:"kind"`
			Error string `json:"error"`
		} `json:"config_source"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &report); err != nil {
		t.Fatalf("Unmarshal: %v\n%s", err, stdout.String())
	}
	if report.ConfigSource.Kind != "workspace_config" || report.ConfigSource.Error == "" {
		t.Fatalf("config source = %+v", report.ConfigSource)
	}
}

func TestShowRouterJSONReadsLatestDecision(t *testing.T) {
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
	if err := l.WriteJSON(l.LatestRouterPath, map[string]any{
		"decision":   "continue",
		"next_phase": "implement",
		"reason":     "standard phase progression",
		"source":     "deterministic",
		"questions":  []string{},
	}); err != nil {
		t.Fatalf("WriteJSON: %v", err)
	}
	var stdout bytes.Buffer
	var stderr bytes.Buffer
	if code := (App{}).runShow([]string{"router", "--json"}, &stdout, &stderr); code != 0 {
		t.Fatalf("show router exit = %d stderr=%s", code, stderr.String())
	}
	var report struct {
		Version int    `json:"version"`
		Path    string `json:"path"`
		Router  struct {
			Present   bool   `json:"present"`
			Decision  string `json:"decision"`
			NextPhase string `json:"next_phase"`
			Source    string `json:"source"`
			Path      string `json:"path"`
		} `json:"router"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &report); err != nil {
		t.Fatalf("Unmarshal: %v\n%s", err, stdout.String())
	}
	if report.Version != 1 || report.Path == "" || !report.Router.Present || report.Router.Path == "" || report.Router.Decision != "continue" || report.Router.NextPhase != "implement" || report.Router.Source != "deterministic" {
		t.Fatalf("router = %+v", report.Router)
	}
}
