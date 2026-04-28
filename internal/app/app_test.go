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

type blockingRunBroker struct {
	phaseStarted chan struct{}
	releasePhase chan struct{}
}

func (*blockingRunBroker) Check(context.Context, string) error { return nil }

func (b *blockingRunBroker) Run(_ context.Context, call model.Call) (json.RawMessage, error) {
	if strings.Contains(call.SchemaJSON, `"done_when"`) {
		return json.RawMessage(`{"goal":"goal","tasks":["task"],"done_when":["done"],"notes":[]}`), nil
	}
	if strings.Contains(call.SchemaJSON, `"next_phase_focus"`) {
		return json.RawMessage(`{"completed":["phase summarized"],"evidence":["structured result"],"changed_files":[],"open_items":[],"risks":[],"next_phase_focus":"continue","confidence":"medium"}`), nil
	}
	if strings.Contains(call.SchemaJSON, `"decision"`) {
		return json.RawMessage(`{"decision":"done","next_phase":"","reason":"complete","questions":[]}`), nil
	}
	close(b.phaseStarted)
	<-b.releasePhase
	return json.RawMessage(`{"task_state":"done","verdict":"","summary_md":"plan done","next_action":"none","questions":[],"warnings":[],"artifacts":{"plan.md":"# plan\n"}}`), nil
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
	cfg.Router.Model = config.DefaultClaudeModel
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
	wantPlanProvider := "phase[plan]: codex/" + config.DefaultCodexModel + "/high selected=codex resolution=preferred_ready"
	for _, want := range []string{
		"config_source: workspace config (",
		"config_sample:",
		"provider[codex]: ready",
		"provider[claude]:",
		wantPlanProvider,
		"flow: plan -> implement -> check -> inspect -> review -> fix -> inspect2 -> acceptance",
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
	if broker.counts["codex"] != 1 || broker.counts["claude"] != 0 {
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
	if overridden.Compiler.Provider != config.ClaudeProviderName || overridden.Compiler.Model != config.DefaultClaudeModel || overridden.Compiler.Effort != "high" {
		t.Fatalf("compiler = %+v", overridden.Compiler)
	}
	if overridden.Router.Provider != config.ClaudeProviderName || overridden.Router.Model != config.DefaultClaudeModel || overridden.Router.Effort != "high" {
		t.Fatalf("router = %+v", overridden.Router)
	}
	for _, phaseCfg := range overridden.Phases {
		if phaseCfg.Kind != "agent" {
			continue
		}
		if phaseCfg.Provider != config.ClaudeProviderName {
			t.Fatalf("phase %s provider = %q", phaseCfg.Name, phaseCfg.Provider)
		}
		if strings.HasPrefix(phaseCfg.Model, "gpt-") {
			t.Fatalf("phase %s still uses codex model %q", phaseCfg.Name, phaseCfg.Model)
		}
		if phaseCfg.Fallback != nil {
			t.Fatalf("phase %s fallback should be cleared: %+v", phaseCfg.Name, phaseCfg.Fallback)
		}
	}
	if overridden.Phases[1].Effort != "medium" {
		t.Fatalf("implement effort = %q", overridden.Phases[1].Effort)
	}
}

func TestOverrideProviderConfigPromotesFallbackProfiles(t *testing.T) {
	root := t.TempDir()
	cfg := config.Default(root)
	overridden := overrideProviderConfig(cfg, root, "codex")
	for _, phaseName := range []string{"plan", "review"} {
		var got config.PhaseConfig
		for _, phaseCfg := range overridden.Phases {
			if phaseCfg.Name == phaseName {
				got = phaseCfg
				break
			}
		}
		if got.Provider != config.DefaultProviderName || got.Model != config.DefaultCodexModel || got.Fallback != nil {
			t.Fatalf("%s override = %+v", phaseName, got)
		}
	}
	if overridden.Phases[2].Model != config.DefaultCodexModel || overridden.Phases[2].Effort != "low" {
		t.Fatalf("check = %+v", overridden.Phases[2])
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
		{args: []string{"trace"}, want: "no current run trace"},
		{args: []string{"lessons"}, want: "no current run lessons"},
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

func TestShowTraceAndLessons(t *testing.T) {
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
	if err := os.WriteFile(l.TracePath, []byte(`{"version":1,"event":"run_started","at":"2026-04-25T00:00:00Z"}`+"\n"), 0o644); err != nil {
		t.Fatalf("WriteFile(trace): %v", err)
	}
	if err := os.WriteFile(l.LessonsPath, []byte("# Lessons\n\n- keep it small\n"), 0o644); err != nil {
		t.Fatalf("WriteFile(lessons): %v", err)
	}

	var traceOut bytes.Buffer
	var traceErr bytes.Buffer
	if code := (App{}).runShow([]string{"trace", "--json"}, &traceOut, &traceErr); code != 0 {
		t.Fatalf("show trace --json exit = %d stderr=%s", code, traceErr.String())
	}
	var events []phase.TraceEvent
	if err := json.Unmarshal(traceOut.Bytes(), &events); err != nil {
		t.Fatalf("Unmarshal(trace): %v\n%s", err, traceOut.String())
	}
	if len(events) != 1 || events[0].Event != "run_started" {
		t.Fatalf("events = %+v", events)
	}

	var lessonsOut bytes.Buffer
	var lessonsErr bytes.Buffer
	if code := (App{}).runShow([]string{"lessons"}, &lessonsOut, &lessonsErr); code != 0 {
		t.Fatalf("show lessons exit = %d stderr=%s", code, lessonsErr.String())
	}
	if !strings.Contains(lessonsOut.String(), "keep it small") {
		t.Fatalf("lessons = %q", lessonsOut.String())
	}
}

func TestShowConfigPrintsEffectiveDefaultConfigWhenNoFileExists(t *testing.T) {
	root := t.TempDir()
	oldwd, _ := os.Getwd()
	t.Cleanup(func() { _ = os.Chdir(oldwd) })
	if err := os.Chdir(root); err != nil {
		t.Fatalf("Chdir: %v", err)
	}
	var stdout bytes.Buffer
	var stderr bytes.Buffer
	if code := (App{}).runShow([]string{"config"}, &stdout, &stderr); code != 0 {
		t.Fatalf("show config exit = %d stderr=%s", code, stderr.String())
	}
	var cfg config.Config
	if err := json.Unmarshal(stdout.Bytes(), &cfg); err != nil {
		t.Fatalf("Unmarshal(config): %v\n%s", err, stdout.String())
	}
	if cfg.DefaultProvider != config.Default(root).DefaultProvider {
		t.Fatalf("config = %+v", cfg)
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
	status := phase.Status{RunState: "finished", TaskState: "done", CurrentPhase: "acceptance", Summary: "all green", PhaseIndex: 6, TotalPhases: 6, PhaseRuns: map[string]int{"acceptance": 1, "plan": 1}}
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
		"phase: acceptance (6/6)",
		"phase_runs: acceptance=1, plan=1",
		"summary: all green",
		"backup: no backup snapshot present",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("status output missing %q:\n%s", want, out)
		}
	}
}

func TestRunReportsActiveWorkspaceRun(t *testing.T) {
	root := t.TempDir()
	oldwd, _ := os.Getwd()
	t.Cleanup(func() { _ = os.Chdir(oldwd) })
	if err := os.Chdir(root); err != nil {
		t.Fatalf("Chdir: %v", err)
	}

	cfg := config.Default(root)
	cfg.Phases = cfg.Phases[:1]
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

	broker := &blockingRunBroker{phaseStarted: make(chan struct{}), releasePhase: make(chan struct{})}
	firstExit := make(chan int, 1)
	firstStdout := &bytes.Buffer{}
	firstStderr := &bytes.Buffer{}
	go func() {
		firstExit <- (App{Broker: broker}).runRun(context.Background(), []string{"--worktree", "off", "Implement the requested change."}, firstStdout, firstStderr)
	}()
	<-broker.phaseStarted

	var stdout bytes.Buffer
	var stderr bytes.Buffer
	code := (App{}).runRun(context.Background(), []string{"--worktree", "off", "Implement the requested change."}, &stdout, &stderr)
	if code == 0 {
		t.Fatal("run unexpectedly succeeded")
	}
	if stdout.Len() != 0 {
		t.Fatalf("run stdout = %q, want empty", stdout.String())
	}
	got := stderr.String()
	for _, want := range []string{
		"run failed: another run is active in this workspace",
		"separate workspace or separate clone",
		"inspect the current state with: orxtr2 show status or orxtr2 show router --json",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("run stderr missing %q:\n%s", want, got)
		}
	}

	close(broker.releasePhase)
	if code := <-firstExit; code != 0 {
		t.Fatalf("first run exit = %d stdout=%s stderr=%s", code, firstStdout.String(), firstStderr.String())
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
	if len(report.PhaseProviders) == 0 || report.PhaseProviders[0].Phase != "plan" {
		t.Fatalf("phase providers = %+v", report.PhaseProviders)
	}
}

func TestDoctorCompactsLongProviderDiagnostics(t *testing.T) {
	root := t.TempDir()
	oldwd, _ := os.Getwd()
	t.Cleanup(func() { _ = os.Chdir(oldwd) })
	if err := os.Chdir(root); err != nil {
		t.Fatalf("Chdir: %v", err)
	}
	longDetail := strings.Repeat("sandbox denied\n", 200)
	var stdout bytes.Buffer
	var stderr bytes.Buffer
	code := App{Broker: brokerStub{checkErr: map[string]error{"codex": errors.New(longDetail), "claude": errors.New(longDetail)}}}.runDoctor(context.Background(), []string{"--json"}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("doctor exit = %d stderr=%s", code, stderr.String())
	}
	var report struct {
		ProviderHealth []struct {
			Detail string `json:"detail"`
		} `json:"provider_health"`
		PhaseProviders []struct {
			DiagnosticSummary string `json:"diagnostic_summary"`
		} `json:"phase_providers"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &report); err != nil {
		t.Fatalf("Unmarshal: %v\n%s", err, stdout.String())
	}
	maxWithMarker := maxDoctorDiagnosticDetailBytes + len("\n...(diagnostic detail truncated)")
	if len(report.ProviderHealth) == 0 || len(report.ProviderHealth[0].Detail) > maxWithMarker {
		t.Fatalf("provider detail was not compacted: %d bytes", len(report.ProviderHealth[0].Detail))
	}
	if !strings.Contains(report.ProviderHealth[0].Detail, "diagnostic detail truncated") {
		t.Fatalf("provider detail missing truncation marker: %q", report.ProviderHealth[0].Detail)
	}
	if len(report.PhaseProviders) == 0 || len(report.PhaseProviders[0].DiagnosticSummary) > 160 {
		t.Fatalf("phase diagnostic summary too long: %d bytes", len(report.PhaseProviders[0].DiagnosticSummary))
	}
	if !strings.Contains(report.PhaseProviders[0].DiagnosticSummary, "see provider_health[") {
		t.Fatalf("phase diagnostic summary should point to provider health: %q", report.PhaseProviders[0].DiagnosticSummary)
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
		{RunState: "running", TaskState: "", CurrentPhase: "implement", PhaseIndex: 2, TotalPhases: 6, StartedAt: "2026-04-06T09:00:00Z", UpdatedAt: "2026-04-06T09:01:00Z", PhaseRuns: map[string]int{"implement": 1}},
		{RunState: "interrupted", TaskState: "retryable_error", CurrentPhase: "review", PhaseIndex: 4, TotalPhases: 6, StartedAt: "2026-04-06T09:00:00Z", UpdatedAt: "2026-04-06T09:01:30Z", FinishedAt: "2026-04-06T09:01:30Z", CompletedPhases: []string{"plan", "implement", "check"}},
		{RunState: "finished", TaskState: "retryable_error", CurrentPhase: "acceptance", PhaseIndex: 6, TotalPhases: 6, StartedAt: "2026-04-06T09:00:00Z", UpdatedAt: "2026-04-06T09:02:00Z", FinishedAt: "2026-04-06T09:02:00Z", CompletedPhases: []string{"plan", "implement", "check", "review", "fix"}},
		{RunState: "finished", TaskState: "done", CurrentPhase: "acceptance", PhaseIndex: 6, TotalPhases: 6, StartedAt: "2026-04-06T09:00:00Z", UpdatedAt: "2026-04-06T09:03:00Z", FinishedAt: "2026-04-06T09:03:00Z", CompletedPhases: []string{"plan", "implement", "check", "review", "fix", "acceptance"}},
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

func TestLoadRequestSupportsFileAndInline(t *testing.T) {
	root := t.TempDir()
	requestPath := filepath.Join(root, "request.md")
	if err := os.WriteFile(requestPath, []byte("from file\n"), 0o644); err != nil {
		t.Fatalf("WriteFile(request.md): %v", err)
	}
	body, source, err := loadRequest(nil, requestPath)
	if err != nil {
		t.Fatalf("loadRequest(file): %v", err)
	}
	if body != "from file\n" || source != "file" {
		t.Fatalf("file request = %q, %q", body, source)
	}
	body, source, err = loadRequest([]string{"hello", "world"}, "")
	if err != nil {
		t.Fatalf("loadRequest(inline): %v", err)
	}
	if body != "hello world" || source != "inline" {
		t.Fatalf("inline request = %q, %q", body, source)
	}
	if _, _, err := loadRequest(nil, ""); err == nil {
		t.Fatal("expected missing request error")
	}
}

func TestPrintHelpersAndExitCode(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "detail.md")
	if err := os.WriteFile(path, []byte("hello\n"), 0o644); err != nil {
		t.Fatalf("WriteFile(detail.md): %v", err)
	}
	var stdout bytes.Buffer
	var stderr bytes.Buffer
	if code := printFile(&stdout, &stderr, path); code != 0 {
		t.Fatalf("printFile code = %d stderr=%s", code, stderr.String())
	}
	if stdout.String() != "hello\n" {
		t.Fatalf("printFile stdout = %q", stdout.String())
	}
	stdout.Reset()
	stderr.Reset()
	if code := printCurrentFile(&stdout, &stderr, filepath.Join(root, "missing.md"), "missing"); code != 0 {
		t.Fatalf("printCurrentFile missing code = %d stderr=%s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "missing") {
		t.Fatalf("printCurrentFile missing stdout = %q", stdout.String())
	}
	for state, want := range map[string]int{"done": 0, "needs_input": 2, "blocked": 3, "retryable_error": 4, "other": 1} {
		if got := exitCode(state); got != want {
			t.Fatalf("exitCode(%q) = %d, want %d", state, got, want)
		}
	}
	if usage() != "usage: orxtr2 <init|doctor|run|show|version>" {
		t.Fatalf("usage = %q", usage())
	}
}

func TestVersionCommand(t *testing.T) {
	var stdout bytes.Buffer
	var stderr bytes.Buffer
	if code := Run(context.Background(), []string{"version"}, &stdout, &stderr); code != 0 {
		t.Fatalf("version code = %d stderr=%s", code, stderr.String())
	}
	out := stdout.String()
	for _, want := range []string{"orxtr2 ", "commit:", "date:"} {
		if !strings.Contains(out, want) {
			t.Fatalf("version output missing %q:\n%s", want, out)
		}
	}

	stdout.Reset()
	stderr.Reset()
	if code := Run(context.Background(), []string{"version", "--json"}, &stdout, &stderr); code != 0 {
		t.Fatalf("version --json code = %d stderr=%s", code, stderr.String())
	}
	var info struct {
		Version string `json:"version"`
		Commit  string `json:"commit"`
		Date    string `json:"date"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &info); err != nil {
		t.Fatalf("Unmarshal(version): %v\n%s", err, stdout.String())
	}
	if info.Version == "" || info.Commit == "" || info.Date == "" {
		t.Fatalf("version info has empty field: %+v", info)
	}
}

func TestRunInputContextWithMissingFile(t *testing.T) {
	var stdout, stderr bytes.Buffer
	a := App{Broker: brokerStub{}}
	code := a.Run(context.Background(), []string{"run", "--input-context", "/nonexistent/ctx.json", "do stuff"}, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("exit code = %d, want 1", code)
	}
	if !strings.Contains(stderr.String(), "input context error") {
		t.Fatalf("stderr = %q, want input context error", stderr.String())
	}
}

func TestAppRunDispatchesUsageAndUnknownCommand(t *testing.T) {
	var stdout bytes.Buffer
	var stderr bytes.Buffer
	if code := Run(context.Background(), nil, &stdout, &stderr); code != 1 {
		t.Fatalf("Run(nil) code = %d", code)
	}
	if !strings.Contains(stderr.String(), "usage: orxtr2") {
		t.Fatalf("Run(nil) stderr = %q", stderr.String())
	}
	stdout.Reset()
	stderr.Reset()
	if code := (App{}).Run(context.Background(), []string{"unknown"}, &stdout, &stderr); code != 1 {
		t.Fatalf("Run(unknown) code = %d", code)
	}
	if !strings.Contains(stderr.String(), "usage: orxtr2") {
		t.Fatalf("Run(unknown) stderr = %q", stderr.String())
	}
}
