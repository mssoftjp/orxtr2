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

type countingBrokerStub struct {
	checkErr map[string]error
	counts   map[string]int
}

func (b *countingBrokerStub) Check(_ context.Context, provider string) error {
	if b.counts == nil {
		b.counts = map[string]int{}
	}
	b.counts[provider]++
	return b.checkErr[provider]
}

func (*countingBrokerStub) Run(context.Context, model.Call) (json.RawMessage, error) {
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
		"phase[plan1]: claude/claude-opus-4-6/high fallback=codex/gpt-5.4/high selected=codex resolution=fallback_ready",
		"flow: plan1 -> plan2 -> implement -> check -> review -> fix -> review2 -> fix2 -> acceptance",
		"current_run: none (",
		"backup: no backup snapshot present",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("doctor output missing %q:\n%s", want, out)
		}
	}
}

func TestDoctorChecksEachProviderOnceAcrossViews(t *testing.T) {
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
	if err := os.WriteFile(filepath.Join(root, ".orxtr2", "config.json"), append(data, '\n'), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	broker := &countingBrokerStub{checkErr: map[string]error{"codex": nil, "claude": errors.New("unavailable")}}
	var stdout bytes.Buffer
	var stderr bytes.Buffer
	code := App{Broker: broker}.runDoctor(context.Background(), nil, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("doctor exit = %d stderr=%s", code, stderr.String())
	}
	if broker.counts["codex"] != 1 || broker.counts["claude"] != 1 {
		t.Fatalf("provider checks = %#v", broker.counts)
	}
}

func TestOverrideProviderConfigUsesCompatibleProfiles(t *testing.T) {
	root := t.TempDir()
	cfg := config.Default(root)
	overridden := overrideProviderConfig(cfg, root, "claude")
	if overridden.DefaultProvider != "claude" {
		t.Fatalf("default provider = %q", overridden.DefaultProvider)
	}
	if overridden.Compiler.Provider != "claude" || overridden.Compiler.Model != "claude-opus-4-6" || overridden.Compiler.Effort != "high" {
		t.Fatalf("compiler = %+v", overridden.Compiler)
	}
	if overridden.Router.Provider != "claude" || overridden.Router.Model != "claude-opus-4-6" || overridden.Router.Effort != "high" {
		t.Fatalf("router = %+v", overridden.Router)
	}
	for _, phaseCfg := range overridden.Phases {
		if phaseCfg.Kind != "agent" {
			continue
		}
		if phaseCfg.Provider != "claude" {
			t.Fatalf("phase %s provider = %q", phaseCfg.Name, phaseCfg.Provider)
		}
		if strings.HasPrefix(phaseCfg.Model, "gpt-") {
			t.Fatalf("phase %s still uses codex model %q", phaseCfg.Name, phaseCfg.Model)
		}
		if phaseCfg.Fallback != nil {
			t.Fatalf("phase %s fallback should be cleared: %+v", phaseCfg.Name, phaseCfg.Fallback)
		}
	}
	if overridden.Phases[2].Effort != "medium" {
		t.Fatalf("implement effort = %q", overridden.Phases[2].Effort)
	}
}

func TestOverrideProviderConfigPromotesFallbackProfiles(t *testing.T) {
	root := t.TempDir()
	cfg := config.Default(root)
	overridden := overrideProviderConfig(cfg, root, "codex")
	for _, phaseName := range []string{"plan1", "review", "review2"} {
		var got config.PhaseConfig
		for _, phaseCfg := range overridden.Phases {
			if phaseCfg.Name == phaseName {
				got = phaseCfg
				break
			}
		}
		if got.Provider != "codex" || got.Model != "gpt-5.4" || got.Effort != "high" || got.Fallback != nil {
			t.Fatalf("%s override = %+v", phaseName, got)
		}
	}
	if overridden.Phases[3].Model != "gpt-5.4-mini" {
		t.Fatalf("check model = %q", overridden.Phases[3].Model)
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
	status := phase.Status{RunState: "finished", TaskState: "done", CurrentPhase: "acceptance", Summary: "all green", PhaseIndex: 9, TotalPhases: 9, PhaseRuns: map[string]int{"acceptance": 1, "plan1": 1}}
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
		"phase: acceptance (9/9)",
		"phase_runs: acceptance=1, plan1=1",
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
		PhaseProviders []struct {
			Phase            string `json:"phase"`
			SelectedProvider string `json:"selected_provider"`
			Resolution       string `json:"resolution"`
		} `json:"phase_providers"`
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
	if len(report.PhaseProviders) == 0 || report.PhaseProviders[0].Phase != "plan1" {
		t.Fatalf("phase providers = %+v", report.PhaseProviders)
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
		"decision":    "continue",
		"next_phase":  "implement",
		"reason":      "standard phase progression",
		"reason_code": "catalog_next_phase",
		"source":      "deterministic",
		"questions":   []string{},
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
			Present    bool   `json:"present"`
			Decision   string `json:"decision"`
			NextPhase  string `json:"next_phase"`
			ReasonCode string `json:"reason_code"`
			Source     string `json:"source"`
			Policy     string `json:"policy"`
			Path       string `json:"path"`
		} `json:"router"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &report); err != nil {
		t.Fatalf("Unmarshal: %v\n%s", err, stdout.String())
	}
	if report.Version != 1 || report.Path == "" || !report.Router.Present || report.Router.Path == "" || report.Router.Decision != "continue" || report.Router.NextPhase != "implement" || report.Router.Source != "deterministic" || report.Router.Policy != "deterministic" || report.Router.ReasonCode != "catalog_next_phase" {
		t.Fatalf("router = %+v", report.Router)
	}
}

func TestShowStatusJSONKeepsStableCurrentRunShapeAcrossStates(t *testing.T) {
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
	cases := []phase.Status{
		{RunState: "running", TaskState: "", CurrentPhase: "implement", PhaseIndex: 3, TotalPhases: 9, StartedAt: "2026-04-06T09:00:00Z", UpdatedAt: "2026-04-06T09:01:00Z", PhaseRuns: map[string]int{"implement": 1}},
		{RunState: "finished", TaskState: "retryable_error", CurrentPhase: "acceptance", PhaseIndex: 9, TotalPhases: 9, StartedAt: "2026-04-06T09:00:00Z", UpdatedAt: "2026-04-06T09:02:00Z", FinishedAt: "2026-04-06T09:02:00Z", CompletedPhases: []string{"plan1", "plan2", "implement", "check", "review", "fix", "review2", "fix2"}},
		{RunState: "finished", TaskState: "done", CurrentPhase: "acceptance", PhaseIndex: 9, TotalPhases: 9, StartedAt: "2026-04-06T09:00:00Z", UpdatedAt: "2026-04-06T09:03:00Z", FinishedAt: "2026-04-06T09:03:00Z", CompletedPhases: []string{"plan1", "plan2", "implement", "check", "review", "fix", "review2", "fix2", "acceptance"}},
	}
	for _, status := range cases {
		if err := l.WriteJSON(l.StatusPath, status); err != nil {
			t.Fatalf("WriteJSON: %v", err)
		}
		var stdout bytes.Buffer
		var stderr bytes.Buffer
		if code := (App{}).runShow([]string{"status", "--json"}, &stdout, &stderr); code != 0 {
			t.Fatalf("show status exit = %d stderr=%s", code, stderr.String())
		}
		var report struct {
			CurrentRun struct {
				Present         bool           `json:"present"`
				RunState        string         `json:"run_state"`
				TaskState       string         `json:"task_state"`
				StartedAt       string         `json:"started_at"`
				UpdatedAt       string         `json:"updated_at"`
				FinishedAt      string         `json:"finished_at"`
				LastPhaseDir    string         `json:"last_phase_dir"`
				LastResultPath  string         `json:"last_result_path"`
				LastRouterPath  string         `json:"last_router_path"`
				PhaseRuns       map[string]int `json:"phase_runs"`
				CompletedPhases []string       `json:"completed_phases"`
				Warnings        []string       `json:"warnings"`
			} `json:"current_run"`
			Backup struct {
				Path              string `json:"path"`
				NextPath          string `json:"next_path"`
				ReplacementPolicy string `json:"replacement_policy"`
			} `json:"backup"`
		}
		if err := json.Unmarshal(stdout.Bytes(), &report); err != nil {
			t.Fatalf("Unmarshal: %v\n%s", err, stdout.String())
		}
		if !report.CurrentRun.Present || report.CurrentRun.RunState != status.RunState || report.CurrentRun.StartedAt == "" || report.CurrentRun.UpdatedAt == "" || report.CurrentRun.PhaseRuns == nil || report.CurrentRun.CompletedPhases == nil || report.CurrentRun.Warnings == nil {
			t.Fatalf("current run = %+v", report.CurrentRun)
		}
		if report.Backup.Path == "" || report.Backup.NextPath == "" || report.Backup.ReplacementPolicy == "" {
			t.Fatalf("backup = %+v", report.Backup)
		}
	}
}
