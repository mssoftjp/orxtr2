package app

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/mssoftjp/orxtr2/internal/config"
	"github.com/mssoftjp/orxtr2/internal/layout"
	"github.com/mssoftjp/orxtr2/internal/model"
	"github.com/mssoftjp/orxtr2/internal/phase"
	"github.com/mssoftjp/orxtr2/internal/provider"
	"github.com/mssoftjp/orxtr2/internal/router"
	"github.com/mssoftjp/orxtr2/internal/runctx"
	buildversion "github.com/mssoftjp/orxtr2/internal/version"
	"github.com/mssoftjp/orxtr2/internal/workspace"
)

type App struct {
	Broker model.Broker
}

func Run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	return New().Run(ctx, args, stdout, stderr)
}

func New() App {
	return App{Broker: provider.CLIBroker{}}
}

func (a App) Run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		writeln(stderr, usage())
		return 1
	}
	switch args[0] {
	case "init":
		return a.runInit(args[1:], stdout, stderr)
	case "doctor":
		return a.runDoctor(ctx, args[1:], stdout, stderr)
	case "run":
		return a.runRun(ctx, args[1:], stdout, stderr)
	case "show":
		return a.runShow(args[1:], stdout, stderr)
	case "version":
		return a.runVersion(args[1:], stdout, stderr)
	default:
		writeln(stderr, usage())
		return 1
	}
}

func (a App) runVersion(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("version", flag.ContinueOnError)
	fs.SetOutput(stderr)
	jsonOut := fs.Bool("json", false, "emit machine-readable JSON")
	if err := fs.Parse(args); err != nil {
		return 1
	}
	info := buildversion.Current()
	if *jsonOut {
		return writeJSON(stdout, stderr, info)
	}
	writef(stdout, "orxtr2 %s\n", info.Version)
	writef(stdout, "commit: %s\n", info.Commit)
	writef(stdout, "date: %s\n", info.Date)
	return 0
}

func (a App) runInit(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("init", flag.ContinueOnError)
	fs.SetOutput(stderr)
	force := fs.Bool("f", false, "overwrite existing config")
	if err := fs.Parse(args); err != nil {
		return 1
	}
	wd, _ := os.Getwd()
	ws, err := workspace.Resolve(context.Background(), wd)
	if err != nil {
		writeln(stderr, err)
		return 1
	}
	cfg, err := config.Init(ws.Root, *force)
	if err != nil {
		writeln(stderr, err)
		return 1
	}
	writef(stdout, "initialized workspace config %s with %d phases\n", config.Path(ws.Root), len(cfg.Phases))
	return 0
}

func (a App) runDoctor(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("doctor", flag.ContinueOnError)
	fs.SetOutput(stderr)
	jsonOut := fs.Bool("json", false, "emit machine-readable JSON")
	if err := fs.Parse(args); err != nil {
		return 1
	}
	wd, _ := os.Getwd()
	ws, err := workspace.Resolve(ctx, wd)
	if err != nil {
		writeln(stderr, err)
		return 1
	}
	cfg, source, cfgErr := config.LoadResolved(ws.Root)
	if cfgErr == nil {
		cfgErr = config.Validate(cfg)
	}
	if cfgErr != nil {
		cfg = config.Default(ws.Root)
	}
	phases := config.ResolvePhases(cfg)
	l := layout.New(ws.Root)
	status, _ := readStatus(l.StatusPath)
	wt, _ := readWorktree(l.WorktreePath)
	report := a.doctorReport(ctx, ws, cfg, source, cfgErr, phases, status, wt, l)
	if *jsonOut {
		if code := writeJSON(stdout, stderr, report); code != 0 {
			return code
		}
		if cfgErr != nil {
			return 1
		}
		return 0
	}
	if cfgErr != nil {
		writef(stderr, "config error (%s): %s\n", sourceLabel(source.Kind), cfgErr)
		return 1
	}
	writef(stdout, "workspace_root: %s\n", report.WorkspaceRoot)
	writef(stdout, "invocation_cwd: %s\n", report.InvocationCWD)
	writef(stdout, "execution_root: %s\n", firstOrNone(report.ExecutionRoot))
	writef(stdout, "git_repo: %v\n", report.GitRepo)
	writef(stdout, "config_source: %s (%s)\n", sourceLabel(report.ConfigSource.Kind), firstOrNone(report.ConfigSource.Path))
	writef(stdout, "config_sample: %s\n", report.ConfigSamplePath)
	for _, health := range report.ProviderHealth {
		writef(stdout, "provider[%s]: %s\n", health.Provider, provider.HumanStatus(health))
		if !health.OK && strings.TrimSpace(health.NextAction) != "" {
			writef(stdout, "provider[%s]_next_action: %s\n", health.Provider, health.NextAction)
		}
	}
	for _, phaseProvider := range report.PhaseProviders {
		line := fmt.Sprintf("phase[%s]: %s/%s/%s", phaseProvider.Phase, phaseProvider.Primary.Provider, phaseProvider.Primary.Model, phaseProvider.Primary.Effort)
		if phaseProvider.Fallback != nil {
			line += fmt.Sprintf(" fallback=%s/%s/%s", phaseProvider.Fallback.Provider, phaseProvider.Fallback.Model, phaseProvider.Fallback.Effort)
		}
		line += fmt.Sprintf(" selected=%s resolution=%s", firstOrNone(phaseProvider.SelectedProvider), phaseProvider.Resolution)
		if strings.TrimSpace(phaseProvider.DiagnosticSummary) != "" {
			line += " diagnostic=" + phaseProvider.DiagnosticSummary
		}
		writeln(stdout, line)
	}
	writef(stdout, "flow: %s\n", strings.Join(report.Flow, " -> "))
	if !report.CurrentRun.Present {
		writef(stdout, "current_run: none (%s)\n", report.CurrentRun.StatusPath)
	} else {
		writef(stdout, "current_run: %s phase=%s step=%d/%d task_state=%s\n", report.CurrentRun.RunState, report.CurrentRun.CurrentPhase, report.CurrentRun.PhaseIndex, report.CurrentRun.TotalPhases, firstOrNone(report.CurrentRun.TaskState))
	}
	writef(stdout, "worktree: %s\n", worktreeSummary(report.Worktree))
	writef(stdout, "backup: %s\n", report.Backup.Summary)
	writef(stdout, "backup_next: %s\n", report.Backup.NextPath)
	if len(report.Acceptance.Commands) == 0 {
		writeln(stdout, "acceptance: none")
	} else {
		writef(stdout, "acceptance: %s\n", strings.Join(report.Acceptance.Commands, " | "))
	}
	if strings.TrimSpace(report.Acceptance.Heuristic) != "" {
		writef(stdout, "acceptance_reason: %s\n", report.Acceptance.Heuristic)
	}
	return 0
}

func (a App) runRun(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	fs.SetOutput(stderr)
	requestFile := fs.String("f", "", "read request from file")
	providerOverride := fs.String("provider", "", "override default provider")
	worktreeMode := fs.String("worktree", "auto", "auto, best_effort, or off")
	inputContextPath := fs.String("input-context", "", "load prior run context from file")
	outputContextPath := fs.String("output-context", "", "write run context to file")
	if err := fs.Parse(args); err != nil {
		return 1
	}
	requestText, source, err := loadRequest(fs.Args(), *requestFile)
	if err != nil {
		writeln(stderr, err)
		return 1
	}
	wd, _ := os.Getwd()
	ws, err := workspace.Resolve(ctx, wd)
	if err != nil {
		writeln(stderr, err)
		return 1
	}
	cfg, cfgSource, err := config.LoadResolved(ws.Root)
	if err != nil {
		writef(stderr, "config error (%s): %s\n", sourceLabel(cfgSource.Kind), err)
		return 1
	}
	if *providerOverride != "" {
		cfg = overrideProviderConfig(cfg, ws.Root, *providerOverride)
	}
	var inputContext *runctx.Context
	if strings.TrimSpace(*inputContextPath) != "" {
		loaded, err := runctx.Load(*inputContextPath)
		if err != nil {
			writef(stderr, "input context error: %s\n", err)
			return 1
		}
		inputContext = &loaded
	}
	rt := phase.Runtime{Broker: a.Broker}
	result, err := rt.Run(ctx, phase.RunOptions{
		Request:           requestText,
		RequestSource:     source,
		Config:            cfg,
		Workspace:         ws,
		Layout:            layout.New(ws.Root),
		ProviderHint:      cfg.DefaultProvider,
		WorktreeMode:      *worktreeMode,
		InputContext:      inputContext,
		OutputContextPath: *outputContextPath,
	})
	if err != nil {
		writef(stderr, "run failed: %s\n", err)
		writeln(stderr, "inspect the current state with: orxtr2 show status or orxtr2 show router --json")
		return 1
	}
	writef(stdout, "%s\n", result.SummaryMD)
	for _, warning := range result.Warnings {
		writef(stdout, "warning: %s\n", warning)
	}
	return exitCode(result.TaskState)
}

func (a App) runShow(args []string, stdout, stderr io.Writer) int {
	wd, _ := os.Getwd()
	ws, err := workspace.Resolve(context.Background(), wd)
	if err != nil {
		writeln(stderr, err)
		return 1
	}
	l := layout.New(ws.Root)
	view := "status"
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		view = args[0]
		args = args[1:]
	}
	fs := flag.NewFlagSet("show", flag.ContinueOnError)
	fs.SetOutput(stderr)
	jsonOut := fs.Bool("json", false, "emit machine-readable JSON")
	if err := fs.Parse(args); err != nil {
		return 1
	}
	cfg, source, cfgErr := config.LoadResolved(ws.Root)
	switch view {
	case "status":
		status, err := readStatus(l.StatusPath)
		if err != nil {
			writeln(stderr, err)
			return 1
		}
		wt, err := readWorktree(l.WorktreePath)
		if err != nil {
			writeln(stderr, err)
			return 1
		}
		report := a.statusReport(context.Background(), ws, cfg, source, cfgErr, l, status, wt)
		if *jsonOut {
			return writeJSON(stdout, stderr, report)
		}
		if !report.CurrentRun.Present {
			writef(stdout, "no current run (%s)\n", report.CurrentRun.StatusPath)
			return 0
		}
		writef(stdout, "workspace_root: %s\n", report.WorkspaceRoot)
		writef(stdout, "invocation_cwd: %s\n", report.InvocationCWD)
		writef(stdout, "execution_root: %s\n", firstOrNone(report.ExecutionRoot))
		writef(stdout, "config_source: %s (%s)\n", sourceLabel(report.ConfigSource.Kind), firstOrNone(report.ConfigSource.Path))
		if strings.TrimSpace(report.ConfigSource.Error) != "" {
			writef(stdout, "config_error: %s\n", report.ConfigSource.Error)
		}
		writef(stdout, "state: %s\n", report.CurrentRun.RunState)
		writef(stdout, "task_state: %s\n", firstOrNone(report.CurrentRun.TaskState))
		if report.CurrentRun.Quality != nil {
			writef(stdout, "quality: %s verification=%s confidence=%s\n", report.CurrentRun.Quality.Completion, report.CurrentRun.Quality.VerificationLevel, report.CurrentRun.Quality.Confidence)
		}
		writef(stdout, "phase: %s (%d/%d)\n", firstOrNone(report.CurrentRun.CurrentPhase), report.CurrentRun.PhaseIndex, report.CurrentRun.TotalPhases)
		if len(report.CurrentRun.PhaseRuns) > 0 {
			writef(stdout, "phase_runs: %s\n", formatPhaseRuns(report.CurrentRun.PhaseRuns))
		}
		writef(stdout, "worktree: %s\n", worktreeSummary(report.Worktree))
		writef(stdout, "backup: %s\n", report.Backup.Summary)
		writef(stdout, "backup_next: %s\n", report.Backup.NextPath)
		writef(stdout, "updated_at: %s\n", firstOrNone(report.CurrentRun.UpdatedAt))
		writef(stdout, "trace: %s\n", report.CurrentRun.TracePath)
		writef(stdout, "summary: %s\n", firstOrNone(report.CurrentRun.Summary))
		return 0
	case "detail":
		return printCurrentFile(stdout, stderr, l.DetailPath, "no current run detail")
	case "trace":
		if *jsonOut {
			events, err := readTraceEvents(l.TracePath)
			if err != nil {
				writeln(stderr, err)
				return 1
			}
			return writeJSON(stdout, stderr, events)
		}
		return printCurrentFile(stdout, stderr, l.TracePath, "no current run trace")
	case "lessons":
		return printCurrentFile(stdout, stderr, l.LessonsPath, "no current run lessons")
	case "config":
		if source.Kind == "default" {
			if cfgErr != nil {
				writeln(stderr, cfgErr)
				return 1
			}
			return writeJSON(stdout, stderr, cfg)
		}
		path := source.Path
		if strings.TrimSpace(path) == "" {
			path = config.Path(ws.Root)
		}
		return printFile(stdout, stderr, path)
	case "router":
		decision, err := readRouterDecision(l.LatestRouterPath)
		if err != nil {
			writeln(stderr, err)
			return 1
		}
		if decision == nil {
			if *jsonOut {
				return writeJSON(stdout, stderr, routerReport{Version: 1, Path: l.LatestRouterPath, Router: routerView{Present: false, Path: l.LatestRouterPath, Questions: []string{}}})
			}
			writeln(stdout, "no current router decision")
			return 0
		}
		if *jsonOut {
			return writeJSON(stdout, stderr, routerReport{Version: 1, Path: l.LatestRouterPath, Router: newRouterView(l.LatestRouterPath, decision)})
		}
		writef(stdout, "decision: %s\n", decision.Decision)
		writef(stdout, "next_phase: %s\n", firstOrNone(decision.NextPhase))
		writef(stdout, "source: %s\n", firstOrNone(decision.Source))
		writef(stdout, "policy: %s\n", firstOrNone(routerPolicy(*decision)))
		writef(stdout, "reason: %s\n", firstOrNone(decision.Reason))
		if len(decision.Questions) > 0 {
			writef(stdout, "questions: %s\n", strings.Join(decision.Questions, " | "))
		}
		writef(stdout, "path: %s\n", l.LatestRouterPath)
		return 0
	case "health":
		report := newHealthReport(l)
		if *jsonOut {
			return writeJSON(stdout, stderr, report)
		}
		writef(stdout, "status: %s\n", report.Status)
		for _, check := range report.Checks {
			line := fmt.Sprintf("%s: %s", check.Name, check.Status)
			if strings.TrimSpace(check.Path) != "" {
				line += " " + check.Path
			}
			if strings.TrimSpace(check.Error) != "" {
				line += " error=" + check.Error
			}
			writeln(stdout, line)
		}
		return 0
	case "phase":
		rest := fs.Args()
		if len(rest) < 1 {
			writeln(stderr, "show phase <name>")
			return 1
		}
		matches, _ := filepath.Glob(filepath.Join(l.PhasesDir, "*-"+rest[0]))
		if len(matches) == 0 {
			writef(stdout, "no current phase output for %s\n", rest[0])
			return 0
		}
		writef(stdout, "latest phase output for %s: %s\n", rest[0], matches[len(matches)-1])
		return 0
	default:
		writeln(stderr, "show [status|detail|trace|lessons|config|router|health|phase <name>] [--json]")
		return 1
	}
}

func loadRequest(args []string, requestFile string) (string, string, error) {
	if strings.TrimSpace(requestFile) != "" {
		data, err := os.ReadFile(requestFile)
		if err != nil {
			return "", "", err
		}
		return string(data), "file", nil
	}
	if len(args) == 0 {
		return "", "", errors.New("request text or -f is required")
	}
	return strings.Join(args, " "), "inline", nil
}

func overrideProviderConfig(cfg config.Config, workspaceRoot, providerName string) config.Config {
	providerName = strings.TrimSpace(providerName)
	if providerName == "" {
		return cfg
	}
	defaultCfg := config.Default(workspaceRoot)
	defaultPhases := make(map[string]config.PhaseConfig, len(defaultCfg.Phases))
	for _, phaseCfg := range config.ResolvePhases(defaultCfg) {
		defaultPhases[phaseCfg.Name] = phaseCfg
	}
	cfg.DefaultProvider = providerName
	cfg.Compiler = selectProviderModel(providerName, "inspect", cfg.Compiler, defaultCfg.Compiler)
	cfg.Router = selectProviderModel(providerName, "inspect", cfg.Router, defaultCfg.Router)
	for i := range cfg.Phases {
		if cfg.Phases[i].Kind != "agent" {
			continue
		}
		cfg.Phases[i] = overridePhaseProvider(cfg.Phases[i], defaultPhases[cfg.Phases[i].Name], providerName)
	}
	return cfg
}

func overridePhaseProvider(phaseCfg, defaults config.PhaseConfig, providerName string) config.PhaseConfig {
	selected := selectProviderModel(
		providerName,
		phaseCfg.Mode,
		config.ModelConfig{Provider: phaseCfg.Provider, Model: phaseCfg.Model, Effort: phaseCfg.Effort},
		derefModelConfig(phaseCfg.Fallback),
		config.ModelConfig{Provider: defaults.Provider, Model: defaults.Model, Effort: defaults.Effort},
		derefModelConfig(defaults.Fallback),
	)
	phaseCfg.Provider = selected.Provider
	phaseCfg.Model = selected.Model
	phaseCfg.Effort = selected.Effort
	phaseCfg.Fallback = nil
	return phaseCfg
}

func selectProviderModel(providerName, mode string, candidates ...config.ModelConfig) config.ModelConfig {
	providerName = strings.TrimSpace(providerName)
	if providerName == "" {
		return firstModelConfig(candidates...)
	}
	for _, candidate := range candidates {
		if !sameProvider(candidate.Provider, providerName) {
			continue
		}
		return config.ModelConfig{
			Provider: providerName,
			Model:    firstOrNonEmptyModel(candidate.Model, providerName, mode),
			Effort:   firstOrNonEmptyEffort(candidate.Effort, mode),
		}
	}
	baseline := providerBaseline(providerName, mode, firstEffort(candidates...))
	if strings.TrimSpace(baseline.Model) != "" {
		return baseline
	}
	return config.ModelConfig{
		Provider: providerName,
		Model:    firstModel(candidates...),
		Effort:   firstOrNonEmptyEffort(firstEffort(candidates...), mode),
	}
}

func providerBaseline(providerName, mode, effort string) config.ModelConfig {
	effort = firstOrNonEmptyEffort(effort, mode)
	switch strings.TrimSpace(providerName) {
	case "codex":
		return config.ModelConfig{Provider: "codex", Model: "gpt-5.4", Effort: effort}
	case "claude":
		return config.ModelConfig{Provider: "claude", Model: "claude-opus-4-6", Effort: effort}
	default:
		return config.ModelConfig{Provider: strings.TrimSpace(providerName), Effort: effort}
	}
}

func firstOrNonEmptyModel(model, providerName, mode string) string {
	if strings.TrimSpace(model) != "" {
		return model
	}
	return providerBaseline(providerName, mode, "").Model
}

func firstOrNonEmptyEffort(effort, mode string) string {
	if strings.TrimSpace(effort) != "" {
		return effort
	}
	if strings.TrimSpace(mode) == "mutate" {
		return "medium"
	}
	return "high"
}

func firstModelConfig(candidates ...config.ModelConfig) config.ModelConfig {
	for _, candidate := range candidates {
		if strings.TrimSpace(candidate.Provider) == "" && strings.TrimSpace(candidate.Model) == "" && strings.TrimSpace(candidate.Effort) == "" {
			continue
		}
		return candidate
	}
	return config.ModelConfig{}
}

func firstModel(candidates ...config.ModelConfig) string {
	for _, candidate := range candidates {
		if strings.TrimSpace(candidate.Model) != "" {
			return candidate.Model
		}
	}
	return ""
}

func firstEffort(candidates ...config.ModelConfig) string {
	for _, candidate := range candidates {
		if strings.TrimSpace(candidate.Effort) != "" {
			return candidate.Effort
		}
	}
	return ""
}

func derefModelConfig(cfg *config.ModelConfig) config.ModelConfig {
	if cfg == nil {
		return config.ModelConfig{}
	}
	return *cfg
}

func sameProvider(left, right string) bool {
	return strings.TrimSpace(left) == strings.TrimSpace(right)
}

func writeln(w io.Writer, args ...any) {
	_, _ = fmt.Fprintln(w, args...)
}

func writef(w io.Writer, format string, args ...any) {
	_, _ = fmt.Fprintf(w, format, args...)
}

func printFile(stdout, stderr io.Writer, path string) int {
	data, err := os.ReadFile(path)
	if err != nil {
		writeln(stderr, err)
		return 1
	}
	_, _ = stdout.Write(data)
	return 0
}

func printCurrentFile(stdout, stderr io.Writer, path string, missingMessage string) int {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			writeln(stdout, missingMessage)
			return 0
		}
		writeln(stderr, err)
		return 1
	}
	_, _ = stdout.Write(data)
	return 0
}

func usage() string {
	return "usage: orxtr2 <init|doctor|run|show|version>"
}

func exitCode(taskState string) int {
	switch taskState {
	case "done":
		return 0
	case "needs_input":
		return 2
	case "blocked":
		return 3
	case "retryable_error":
		return 4
	default:
		return 1
	}
}

func additionalProviders(cfg config.Config, phases []config.PhaseConfig) []string {
	seen := map[string]struct{}{}
	var out []string
	for _, providerName := range []string{cfg.DefaultProvider, cfg.Compiler.Provider, cfg.Router.Provider} {
		seen[providerName] = struct{}{}
	}
	for _, phase := range phases {
		if phase.Kind != "agent" {
			continue
		}
		seen[phase.Provider] = struct{}{}
		if phase.Fallback != nil {
			seen[phase.Fallback.Provider] = struct{}{}
		}
	}
	for providerName := range seen {
		if providerName == cfg.DefaultProvider || strings.TrimSpace(providerName) == "" {
			continue
		}
		out = append(out, providerName)
	}
	sort.Strings(out)
	return out
}

func phaseNames(phases []config.PhaseConfig) []string {
	names := make([]string, 0, len(phases))
	for _, phase := range phases {
		names = append(names, phase.Name)
	}
	return names
}

func readStatus(path string) (*phase.Status, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var status phase.Status
	if err := json.Unmarshal(data, &status); err != nil {
		return nil, err
	}
	return &status, nil
}

func readWorktree(path string) (*phaseWorktreeInfo, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var info phaseWorktreeInfo
	if err := json.Unmarshal(data, &info); err != nil {
		return nil, err
	}
	return &info, nil
}

type phaseWorktreeInfo struct {
	Mode             string `json:"mode"`
	ExecutionRoot    string `json:"execution_root"`
	ManagedRoot      string `json:"managed_root"`
	FallbackReason   string `json:"fallback_reason"`
	CleanupOnNextRun bool   `json:"cleanup_on_next_run"`
	RetentionPolicy  string `json:"retention_policy"`
}

func firstOrNone(value string) string {
	if strings.TrimSpace(value) == "" {
		return "none"
	}
	return value
}

type configSourceView struct {
	Kind  string `json:"kind"`
	Path  string `json:"path"`
	Error string `json:"error"`
}

type currentRunView struct {
	Present         bool               `json:"present"`
	StatusPath      string             `json:"status_path"`
	TracePath       string             `json:"trace_path"`
	RunState        string             `json:"run_state"`
	TaskState       string             `json:"task_state"`
	Quality         *phase.QualityGate `json:"quality,omitempty"`
	CurrentPhase    string             `json:"current_phase"`
	PhaseIndex      int                `json:"phase_index"`
	TotalPhases     int                `json:"total_phases"`
	ExecutionRoot   string             `json:"execution_root"`
	StartedAt       string             `json:"started_at"`
	UpdatedAt       string             `json:"updated_at"`
	FinishedAt      string             `json:"finished_at"`
	LastPhaseDir    string             `json:"last_phase_dir"`
	LastResultPath  string             `json:"last_result_path"`
	LastRouterPath  string             `json:"last_router_path"`
	Summary         string             `json:"summary"`
	Warnings        []string           `json:"warnings"`
	PhaseRuns       map[string]int     `json:"phase_runs"`
	CompletedPhases []string           `json:"completed_phases"`
}

type routerView struct {
	Present    bool     `json:"present"`
	Path       string   `json:"path"`
	Decision   string   `json:"decision"`
	NextPhase  string   `json:"next_phase"`
	Reason     string   `json:"reason"`
	ReasonCode string   `json:"reason_code"`
	Questions  []string `json:"questions"`
	Source     string   `json:"source"`
	Policy     string   `json:"policy"`
}

type doctorReport struct {
	Version          int                     `json:"version"`
	WorkspaceRoot    string                  `json:"workspace_root"`
	InvocationCWD    string                  `json:"invocation_cwd"`
	ExecutionRoot    string                  `json:"execution_root"`
	ConfigSource     configSourceView        `json:"config_source"`
	ConfigSamplePath string                  `json:"config_sample_path"`
	GitRepo          bool                    `json:"git_repo"`
	Flow             []string                `json:"flow"`
	ProviderHealth   []provider.Status       `json:"provider_health"`
	PhaseProviders   []phaseProviderView     `json:"phase_providers"`
	CurrentRun       currentRunView          `json:"current_run"`
	Worktree         phaseWorktreeInfo       `json:"worktree"`
	Backup           layout.BackupState      `json:"backup"`
	Acceptance       config.AcceptanceConfig `json:"acceptance"`
}

type statusReport struct {
	Version       int                `json:"version"`
	WorkspaceRoot string             `json:"workspace_root"`
	InvocationCWD string             `json:"invocation_cwd"`
	ExecutionRoot string             `json:"execution_root"`
	ConfigSource  configSourceView   `json:"config_source"`
	Flow          []string           `json:"flow"`
	CurrentRun    currentRunView     `json:"current_run"`
	Worktree      phaseWorktreeInfo  `json:"worktree"`
	Backup        layout.BackupState `json:"backup"`
}

type healthReport struct {
	Version int           `json:"version"`
	Status  string        `json:"status"`
	Checks  []healthCheck `json:"checks"`
}

type healthCheck struct {
	Name   string `json:"name"`
	Status string `json:"status"`
	Path   string `json:"path,omitempty"`
	Error  string `json:"error,omitempty"`
}

type phaseProviderView struct {
	Phase             string              `json:"phase"`
	Kind              string              `json:"kind"`
	Primary           config.ModelConfig  `json:"primary"`
	Fallback          *config.ModelConfig `json:"fallback,omitempty"`
	SelectedProvider  string              `json:"selected_provider"`
	Resolution        string              `json:"resolution"`
	DiagnosticSummary string              `json:"diagnostic_summary,omitempty"`
}

type routerReport struct {
	Version int        `json:"version"`
	Path    string     `json:"path"`
	Router  routerView `json:"router"`
}

func (a App) doctorReport(ctx context.Context, ws workspace.Info, cfg config.Config, source config.Source, cfgErr error, phases []config.PhaseConfig, status *phase.Status, wt *phaseWorktreeInfo, l layout.Layout) doctorReport {
	statuses := a.providerStatuses(ctx, cfg, phases)
	statusByProvider := make(map[string]provider.Status, len(statuses))
	for _, status := range statuses {
		statusByProvider[status.Provider] = status
	}
	return doctorReport{
		Version:          1,
		WorkspaceRoot:    ws.Root,
		InvocationCWD:    ws.InvocationCWD,
		ExecutionRoot:    executionRootFrom(status, wt, ws),
		ConfigSource:     configSourceView{Kind: source.Kind, Path: source.Path, Error: errString(cfgErr)},
		ConfigSamplePath: config.SamplePath(ws.Root),
		GitRepo:          ws.IsGitRepo,
		Flow:             phaseNames(phases),
		ProviderHealth:   statuses,
		PhaseProviders:   a.phaseProviderViews(phases, statusByProvider),
		CurrentRun:       newCurrentRunView(l.StatusPath, status),
		Worktree:         worktreeView(wt, ws, cfg),
		Backup:           l.DescribeBackup(),
		Acceptance:       cfg.Acceptance,
	}
}

func (a App) statusReport(ctx context.Context, ws workspace.Info, cfg config.Config, source config.Source, cfgErr error, l layout.Layout, status *phase.Status, wt *phaseWorktreeInfo) statusReport {
	if cfgErr != nil {
		cfg = config.Default(ws.Root)
	}
	return statusReport{
		Version:       1,
		WorkspaceRoot: ws.Root,
		InvocationCWD: ws.InvocationCWD,
		ExecutionRoot: executionRootFrom(status, wt, ws),
		ConfigSource:  configSourceView{Kind: source.Kind, Path: source.Path, Error: errString(cfgErr)},
		Flow:          phaseNames(config.ResolvePhases(cfg)),
		CurrentRun:    newCurrentRunView(l.StatusPath, status),
		Worktree:      worktreeView(wt, ws, cfg),
		Backup:        l.DescribeBackup(),
	}
}

func (a App) providerStatuses(ctx context.Context, cfg config.Config, phases []config.PhaseConfig) []provider.Status {
	names := append([]string{cfg.DefaultProvider}, additionalProviders(cfg, phases)...)
	statuses := make([]provider.Status, 0, len(names))
	for _, name := range names {
		err := a.Broker.Check(ctx, name)
		status := provider.StatusFromError(err)
		status.Provider = name
		status.Detail = compactDiagnosticDetail(status.Detail)
		statuses = append(statuses, status)
	}
	return statuses
}

const maxDoctorDiagnosticDetailBytes = 1200

func compactDiagnosticDetail(detail string) string {
	detail = strings.TrimSpace(detail)
	if len(detail) <= maxDoctorDiagnosticDetailBytes {
		return detail
	}
	return detail[:maxDoctorDiagnosticDetailBytes] + "\n...(diagnostic detail truncated)"
}

func (a App) phaseProviderViews(phases []config.PhaseConfig, statuses map[string]provider.Status) []phaseProviderView {
	views := make([]phaseProviderView, 0, len(phases))
	for _, phaseCfg := range phases {
		if phaseCfg.Kind != "agent" {
			continue
		}
		view := phaseProviderView{
			Phase: phaseCfg.Name,
			Kind:  phaseCfg.Kind,
			Primary: config.ModelConfig{
				Provider: phaseCfg.Provider,
				Model:    phaseCfg.Model,
				Effort:   phaseCfg.Effort,
			},
			Fallback: phaseCfg.Fallback,
		}
		primaryStatus := statuses[phaseCfg.Provider]
		if primaryStatus.OK {
			view.SelectedProvider = phaseCfg.Provider
			view.Resolution = "preferred_ready"
		} else if phaseCfg.Fallback != nil {
			view.DiagnosticSummary = providerReferenceSummary(primaryStatus)
			fallbackStatus := statuses[phaseCfg.Fallback.Provider]
			if fallbackStatus.OK {
				view.SelectedProvider = phaseCfg.Fallback.Provider
				view.Resolution = "fallback_ready"
			} else {
				view.SelectedProvider = phaseCfg.Provider
				view.Resolution = "unavailable"
				if view.DiagnosticSummary == "" {
					view.DiagnosticSummary = providerReferenceSummary(fallbackStatus)
				} else {
					view.DiagnosticSummary += "; fallback " + phaseCfg.Fallback.Provider + ": " + providerReferenceSummary(fallbackStatus)
				}
			}
		} else {
			view.SelectedProvider = phaseCfg.Provider
			view.Resolution = "unavailable"
			view.DiagnosticSummary = providerReferenceSummary(primaryStatus)
		}
		views = append(views, view)
	}
	return views
}

func providerReferenceSummary(status provider.Status) string {
	if status.OK {
		return "ready"
	}
	providerName := firstOrNone(status.Provider)
	summary := strings.TrimSpace(status.Summary)
	if summary == "" {
		summary = provider.HumanStatus(status)
	}
	return fmt.Sprintf("%s: %s; see provider_health[%s]", providerName, summary, providerName)
}

func sourceLabel(kind string) string {
	switch kind {
	case "workspace_config":
		return "workspace config"
	case "sample":
		return "sample"
	case "":
		return "default"
	default:
		return kind
	}
}

func executionRootFrom(status *phase.Status, wt *phaseWorktreeInfo, ws workspace.Info) string {
	if status != nil && strings.TrimSpace(status.ExecutionRoot) != "" {
		return status.ExecutionRoot
	}
	if wt != nil && strings.TrimSpace(wt.ExecutionRoot) != "" {
		return wt.ExecutionRoot
	}
	return ws.Root
}

func worktreeView(wt *phaseWorktreeInfo, ws workspace.Info, cfg config.Config) phaseWorktreeInfo {
	if wt != nil {
		return *wt
	}
	info := phaseWorktreeInfo{Mode: "in_place", ExecutionRoot: ws.Root}
	if ws.IsGitRepo && cfg.Worktree.Enabled {
		info.Mode = "auto"
		info.RetentionPolicy = "managed worktree will be created when a run starts and retained until the next run starts; run fails if isolated execution cannot be prepared unless best-effort mode is requested explicitly"
	} else {
		info.RetentionPolicy = "run in place; no managed worktree exists, so there is nothing to retain or clean up on the next run"
	}
	return info
}

func worktreeSummary(info phaseWorktreeInfo) string {
	switch {
	case strings.TrimSpace(info.ManagedRoot) != "":
		return fmt.Sprintf("%s execution_root=%s managed_root=%s cleanup_on_next_run=%t", firstOrNone(info.Mode), firstOrNone(info.ExecutionRoot), info.ManagedRoot, info.CleanupOnNextRun)
	case strings.TrimSpace(info.FallbackReason) != "":
		return fmt.Sprintf("%s execution_root=%s fallback=%s", firstOrNone(info.Mode), firstOrNone(info.ExecutionRoot), info.FallbackReason)
	default:
		return fmt.Sprintf("%s execution_root=%s", firstOrNone(info.Mode), firstOrNone(info.ExecutionRoot))
	}
}

func newCurrentRunView(path string, status *phase.Status) currentRunView {
	view := currentRunView{Present: status != nil, StatusPath: path, TracePath: filepath.Join(filepath.Dir(path), "trace.jsonl"), Warnings: []string{}, PhaseRuns: map[string]int{}, CompletedPhases: []string{}}
	if status == nil {
		return view
	}
	view.RunState = status.RunState
	view.TaskState = status.TaskState
	view.Quality = status.Quality
	view.CurrentPhase = status.CurrentPhase
	view.PhaseIndex = status.PhaseIndex
	view.TotalPhases = status.TotalPhases
	view.ExecutionRoot = status.ExecutionRoot
	view.StartedAt = status.StartedAt
	view.UpdatedAt = status.UpdatedAt
	view.FinishedAt = status.FinishedAt
	view.LastPhaseDir = status.LastPhaseDir
	view.LastResultPath = status.LastResultPath
	view.LastRouterPath = status.LastRouterPath
	view.Summary = status.Summary
	view.Warnings = append(view.Warnings, status.Warnings...)
	for name, runs := range status.PhaseRuns {
		view.PhaseRuns[name] = runs
	}
	view.CompletedPhases = append(view.CompletedPhases, status.CompletedPhases...)
	return view
}

func newHealthReport(l layout.Layout) healthReport {
	checks := []healthCheck{
		checkJSONFile("status", l.StatusPath, &phase.Status{}),
		checkJSONFile("detail", l.DetailPath, &struct{}{}),
		checkJSONFile("phase_catalog", l.PhaseCatalogPath, &[]config.PhaseConfig{}),
		checkOptionalJSONFile("router_latest", l.LatestRouterPath, &router.Decision{}),
		checkTextFile("handoff", l.HandoffPath),
		checkTraceFile(l.TracePath),
		checkOptionalTextFile("lessons", l.LessonsPath),
	}
	status := "ok"
	for _, check := range checks {
		if check.Status == "error" {
			status = "error"
			break
		}
		if check.Status == "missing" && status == "ok" {
			status = "degraded"
		}
	}
	return healthReport{Version: 1, Status: status, Checks: checks}
}

func checkJSONFile(name, path string, target any) healthCheck {
	check := healthCheck{Name: name, Path: path}
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			check.Status = "missing"
		} else {
			check.Status = "error"
			check.Error = err.Error()
		}
		return check
	}
	if err := json.Unmarshal(data, target); err != nil {
		check.Status = "error"
		check.Error = err.Error()
		return check
	}
	check.Status = "ok"
	return check
}

func checkOptionalJSONFile(name, path string, target any) healthCheck {
	check := checkJSONFile(name, path, target)
	if check.Status == "missing" {
		check.Status = "optional_missing"
	}
	return check
}

func checkTextFile(name, path string) healthCheck {
	check := healthCheck{Name: name, Path: path}
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			check.Status = "missing"
		} else {
			check.Status = "error"
			check.Error = err.Error()
		}
		return check
	}
	if strings.TrimSpace(string(data)) == "" {
		check.Status = "empty"
		return check
	}
	check.Status = "ok"
	return check
}

func checkOptionalTextFile(name, path string) healthCheck {
	check := checkTextFile(name, path)
	if check.Status == "missing" {
		check.Status = "optional_missing"
	}
	return check
}

func checkTraceFile(path string) healthCheck {
	check := healthCheck{Name: "trace", Path: path}
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			check.Status = "missing"
		} else {
			check.Status = "error"
			check.Error = err.Error()
		}
		return check
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(lines) == 0 || strings.TrimSpace(lines[0]) == "" {
		check.Status = "empty"
		return check
	}
	for _, line := range lines {
		var event phase.TraceEvent
		if err := json.Unmarshal([]byte(line), &event); err != nil {
			check.Status = "error"
			check.Error = err.Error()
			return check
		}
		if strings.TrimSpace(event.Event) == "" {
			check.Status = "error"
			check.Error = "trace event is missing event"
			return check
		}
	}
	check.Status = "ok"
	return check
}

func readTraceEvents(path string) ([]phase.TraceEvent, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return []phase.TraceEvent{}, nil
		}
		return nil, err
	}
	var events []phase.TraceEvent
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var event phase.TraceEvent
		if err := json.Unmarshal([]byte(line), &event); err != nil {
			return nil, err
		}
		events = append(events, event)
	}
	return events, nil
}

func formatPhaseRuns(runs map[string]int) string {
	if len(runs) == 0 {
		return "none"
	}
	names := make([]string, 0, len(runs))
	for name := range runs {
		names = append(names, name)
	}
	sort.Strings(names)
	parts := make([]string, 0, len(names))
	for _, name := range names {
		parts = append(parts, fmt.Sprintf("%s=%d", name, runs[name]))
	}
	return strings.Join(parts, ", ")
}

func newRouterView(path string, decision *router.Decision) routerView {
	view := routerView{Present: decision != nil, Path: path, Questions: []string{}}
	if decision == nil {
		return view
	}
	view.Decision = decision.Decision
	view.NextPhase = decision.NextPhase
	view.Reason = decision.Reason
	view.ReasonCode = decision.ReasonCode
	view.Questions = append(view.Questions, decision.Questions...)
	view.Source = decision.Source
	view.Policy = routerPolicy(*decision)
	return view
}

func routerPolicy(decision router.Decision) string {
	switch {
	case decision.Source == "deterministic":
		return "deterministic"
	case decision.Source == "router":
		return "model_exception"
	case strings.HasPrefix(decision.ReasonCode, "acceptance_"):
		return "acceptance_exception"
	case decision.Source == "fallback":
		return "fallback_exception"
	default:
		return firstOrNone(decision.Source)
	}
}

func errString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func readRouterDecision(path string) (*router.Decision, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var decision router.Decision
	if err := json.Unmarshal(data, &decision); err != nil {
		return nil, err
	}
	return &decision, nil
}

func writeJSON(stdout, stderr io.Writer, value any) int {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		writeln(stderr, err)
		return 1
	}
	data = append(data, '\n')
	_, _ = stdout.Write(data)
	return 0
}
