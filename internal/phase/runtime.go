package phase

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/mssoftjp/orxtr2/internal/config"
	"github.com/mssoftjp/orxtr2/internal/layout"
	"github.com/mssoftjp/orxtr2/internal/model"
	"github.com/mssoftjp/orxtr2/internal/request"
	"github.com/mssoftjp/orxtr2/internal/router"
	"github.com/mssoftjp/orxtr2/internal/workspace"
	"github.com/mssoftjp/orxtr2/internal/worktree"
)

type FinalResult struct {
	TaskState  string            `json:"task_state"`
	Verdict    string            `json:"verdict,omitempty"`
	SummaryMD  string            `json:"summary_md"`
	NextAction string            `json:"next_action"`
	Questions  []string          `json:"questions"`
	Warnings   []string          `json:"warnings"`
	Artifacts  map[string]string `json:"artifacts,omitempty"`
}

type Status struct {
	Version         int            `json:"version"`
	RunState        string         `json:"run_state"`
	TaskState       string         `json:"task_state"`
	StartedAt       string         `json:"started_at"`
	UpdatedAt       string         `json:"updated_at"`
	FinishedAt      string         `json:"finished_at"`
	CurrentPhase    string         `json:"current_phase"`
	PhaseIndex      int            `json:"phase_index"`
	TotalPhases     int            `json:"total_phases"`
	ExecutionRoot   string         `json:"execution_root"`
	WorktreeMode    string         `json:"worktree_mode"`
	WorktreeRoot    string         `json:"worktree_root"`
	PhaseRuns       map[string]int `json:"phase_runs"`
	CompletedPhases []string       `json:"completed_phases"`
	LastPhaseDir    string         `json:"last_phase_dir"`
	LastResultPath  string         `json:"last_result_path"`
	LastRouterPath  string         `json:"last_router_path"`
	Summary         string         `json:"summary"`
	Warnings        []string       `json:"warnings"`
}

type InputsRecord struct {
	DetailJSON        string   `json:"detail_json"`
	Handoff           string   `json:"handoff"`
	LatestPhaseResult string   `json:"latest_phase_result"`
	Artifacts         []string `json:"artifacts"`
	RouterContext     string   `json:"router_context"`
}

type Runtime struct {
	Broker model.Broker
	Now    func() time.Time
}

type RunOptions struct {
	Request       string
	RequestSource string
	Config        config.Config
	Workspace     workspace.Info
	Layout        layout.Layout
	ProviderHint  string
	WorktreeMode  string
}

type phaseExecution struct {
	Config   config.PhaseConfig
	Warnings []string
}

func (r Runtime) Run(ctx context.Context, opts RunOptions) (FinalResult, error) {
	now := r.now()
	if err := opts.Layout.EnsureStore(); err != nil {
		return FinalResult{}, err
	}
	runLock, err := acquireWorkspaceRunLock(filepath.Join(opts.Layout.StoreRoot, "run.lock"))
	if err != nil {
		if errors.Is(err, errWorkspaceRunLocked) {
			status, _ := readRuntimeStatus(opts.Layout.StatusPath)
			return FinalResult{}, newActiveRunError(status)
		}
		return FinalResult{}, err
	}
	defer func() {
		_ = runLock.Release()
	}()
	stagedLayout, err := opts.Layout.PrepareNext()
	if err != nil {
		return FinalResult{}, err
	}
	defer func() {
		_ = stagedLayout.Reset()
	}()
	priorWorktree, err := worktree.Read(opts.Layout.WorktreePath)
	if err != nil && !os.IsNotExist(err) {
		return FinalResult{}, err
	}
	resolvedPhases := config.ResolvePhases(opts.Config)
	sourceExecutionRoot := resolveExecutionDir(opts.Workspace.Root, opts.Workspace.RelativeCWD)
	if err := os.WriteFile(stagedLayout.RequestPath, []byte(strings.TrimSpace(opts.Request)+"\n"), 0o644); err != nil {
		return FinalResult{}, err
	}
	var compiler request.Compiler
	if r.Broker != nil {
		compiler = request.BrokerCompiler{
			Broker:        r.Broker,
			Model:         opts.Config.Compiler,
			WorkspaceRoot: sourceExecutionRoot,
		}
	}
	detail, _, err := request.Build(ctx, opts.Request, opts.RequestSource, opts.Workspace, resolvedPhases, nil, opts.ProviderHint, compiler)
	if err != nil {
		return FinalResult{}, err
	}
	if err := stagedLayout.WriteJSON(stagedLayout.DetailPath, detail); err != nil {
		return FinalResult{}, err
	}
	if err := stagedLayout.WriteJSON(stagedLayout.PhaseCatalogPath, resolvedPhases); err != nil {
		return FinalResult{}, err
	}
	wt, warnings, err := worktree.Prepare(ctx, opts.Workspace, opts.Config.Worktree, stagedLayout, opts.WorktreeMode, optionalWorktree(priorWorktree))
	if err != nil {
		return FinalResult{}, err
	}
	if err := stagedLayout.WriteJSON(stagedLayout.WorktreePath, wt); err != nil {
		return FinalResult{}, err
	}
	executionRoot := resolveExecutionDir(wt.ExecutionRoot, opts.Workspace.RelativeCWD)
	worktreeRoot := firstNonEmpty(wt.ManagedRoot, wt.ExecutionRoot)

	totalCap := 0
	for _, phaseCfg := range resolvedPhases {
		totalCap += phaseCfg.MaxRuns
	}
	status := Status{
		Version:       1,
		RunState:      "running",
		StartedAt:     now.Format(time.RFC3339),
		UpdatedAt:     now.Format(time.RFC3339),
		TotalPhases:   len(resolvedPhases),
		ExecutionRoot: executionRoot,
		WorktreeMode:  wt.Mode,
		WorktreeRoot:  worktreeRoot,
		PhaseRuns:     map[string]int{},
		Warnings:      warnings,
	}
	if err := stagedLayout.WriteJSON(stagedLayout.StatusPath, status); err != nil {
		return FinalResult{}, err
	}
	if err := opts.Layout.Promote(stagedLayout); err != nil {
		return FinalResult{}, err
	}
	activeLayout := opts.Layout

	nextPhase := resolvedPhases[0].Name
	var final FinalResult
	for step := 1; step <= totalCap; step++ {
		if ctx.Err() != nil {
			return FinalResult{}, r.interruptRun(activeLayout, &status, ctx.Err())
		}
		phaseCfg := mustPhase(resolvedPhases, nextPhase)
		execution := phaseExecution{Config: phaseCfg}
		if phaseCfg.Kind == "agent" {
			execution, err = r.resolvePhaseExecution(ctx, phaseCfg)
			if err != nil {
				return FinalResult{}, r.failRun(activeLayout, &status, "retryable_error", err)
			}
			phaseCfg = execution.Config
		}
		status.CurrentPhase = phaseCfg.Name
		status.PhaseIndex = phaseCatalogIndex(resolvedPhases, phaseCfg.Name)
		status.PhaseRuns[phaseCfg.Name]++
		status.Warnings = append(status.Warnings, execution.Warnings...)
		status.UpdatedAt = r.now().Format(time.RFC3339)
		if err := activeLayout.WriteJSON(activeLayout.StatusPath, status); err != nil {
			return FinalResult{}, err
		}
		phaseDir := activeLayout.PhaseDir(step, phaseCfg.Name)
		if err := os.MkdirAll(phaseDir, 0o755); err != nil {
			return FinalResult{}, r.failRun(activeLayout, &status, "retryable_error", err)
		}
		workingTreeSummary := ""
		if len(status.CompletedPhases) > 0 {
			workingTreeSummary = gitDiffStat(ctx, executionRoot)
		}
		prompt := buildPhasePrompt(detail, phaseCfg, status, activeLayout, workingTreeSummary)
		if err := os.WriteFile(filepath.Join(phaseDir, "prompt.md"), []byte(prompt), 0o644); err != nil {
			return FinalResult{}, r.failRun(activeLayout, &status, "retryable_error", err)
		}
		phaseCtx := ctx
		cancelPhase := func() {}
		if phaseCfg.TimeoutSeconds > 0 {
			phaseCtx, cancelPhase = context.WithTimeout(ctx, time.Duration(phaseCfg.TimeoutSeconds)*time.Second)
		}
		result, artifactPaths, err := r.runPhase(phaseCtx, phaseCfg, executionRoot, phaseDir, prompt, opts.Config)
		cancelPhase()
		if err != nil {
			if ctx.Err() != nil {
				return FinalResult{}, r.interruptRun(activeLayout, &status, err)
			}
			if phaseCtx.Err() == context.DeadlineExceeded && phaseCfg.TimeoutSeconds > 0 {
				return FinalResult{}, r.failRun(activeLayout, &status, "retryable_error", fmt.Errorf("phase %s timed out after %ds", phaseCfg.Name, phaseCfg.TimeoutSeconds))
			}
			return FinalResult{}, r.failRun(activeLayout, &status, "retryable_error", err)
		}
		resultPath := filepath.Join(phaseDir, "result.json")
		if err := activeLayout.WriteJSON(resultPath, result); err != nil {
			return FinalResult{}, r.failRun(activeLayout, &status, "retryable_error", err)
		}
		handoff := buildHandoff(detail, phaseCfg, result, artifactPaths)
		if err := os.WriteFile(activeLayout.HandoffPath, []byte(handoff), 0o644); err != nil {
			return FinalResult{}, r.failRun(activeLayout, &status, "retryable_error", err)
		}
		inputs := InputsRecord{
			DetailJSON:        activeLayout.DetailPath,
			Handoff:           activeLayout.HandoffPath,
			LatestPhaseResult: resultPath,
			Artifacts:         artifactPaths,
			RouterContext:     activeLayout.LatestRouterPath,
		}
		if err := activeLayout.WriteJSON(activeLayout.InputsPath, inputs); err != nil {
			return FinalResult{}, r.failRun(activeLayout, &status, "retryable_error", err)
		}
		status.CompletedPhases = append(status.CompletedPhases, phaseCfg.Name)
		status.LastPhaseDir = phaseDir
		status.LastResultPath = resultPath
		status.Summary = result.SummaryMD
		status.Warnings = append(status.Warnings, phaseWarnings(phaseCfg, result.Warnings)...)
		status.UpdatedAt = r.now().Format(time.RFC3339)
		if err := activeLayout.WriteJSON(activeLayout.StatusPath, status); err != nil {
			return FinalResult{}, r.failRun(activeLayout, &status, "retryable_error", err)
		}

		acceptanceFailed := phaseCfg.Name == "acceptance" && result.TaskState != "done"
		var decision router.Decision
		if !acceptanceFailed {
			if deterministic, ok := router.Deterministic(phaseCfg.Name, result.TaskState, result.Verdict, resolvedPhases, status.PhaseRuns); ok {
				deterministic.Source = "deterministic"
				decision = deterministic
			}
		}
		if decision.Decision == "" {
			routerGitSummary := gitDiffStat(ctx, executionRoot)
			decision, err = r.decideNext(ctx, opts.Config.Router, detail, status, resolvedPhases, handoff, resultPath, artifactPaths, phaseCfg.Name, result.TaskState, acceptanceFailed, executionRoot, routerGitSummary)
			if err != nil {
				decision = router.Fallback(phaseCfg.Name, result.TaskState, result.Verdict, resolvedPhases, status.PhaseRuns, acceptanceFailed)
				status.Warnings = append(status.Warnings, fmt.Sprintf("router fallback after %s: %s", phaseCfg.Name, err))
			} else {
				decision.Source = "router"
				if err := router.Validate(decision, resolvedPhases, status.PhaseRuns); err != nil {
					decision = router.Fallback(phaseCfg.Name, result.TaskState, result.Verdict, resolvedPhases, status.PhaseRuns, acceptanceFailed)
					status.Warnings = append(status.Warnings, fmt.Sprintf("router fallback after %s: %s", phaseCfg.Name, err))
				}
			}
		}
		if acceptanceFailed && decision.Decision == "continue" && decision.NextPhase == "implement" {
			status.Warnings = append(status.Warnings, "acceptance failed; inspect the latest acceptance artifact before the implement retry")
		}
		routePath := activeLayout.RouterDecisionPath(step)
		if err := activeLayout.WriteJSON(routePath, decision); err != nil {
			return FinalResult{}, r.failRun(activeLayout, &status, "retryable_error", err)
		}
		if err := activeLayout.WriteJSON(activeLayout.LatestRouterPath, decision); err != nil {
			return FinalResult{}, r.failRun(activeLayout, &status, "retryable_error", err)
		}
		status.LastRouterPath = routePath
		status.UpdatedAt = r.now().Format(time.RFC3339)
		if decision.Decision != "continue" {
			status.RunState = "finished"
			status.TaskState = decision.Decision
			status.FinishedAt = r.now().Format(time.RFC3339)
			status.Summary = firstNonEmpty(result.SummaryMD, decision.Reason)
			status.Warnings = dedupe(status.Warnings)
			if err := activeLayout.WriteJSON(activeLayout.StatusPath, status); err != nil {
				return FinalResult{}, err
			}
			final = FinalResult{
				TaskState:  decision.Decision,
				Verdict:    result.Verdict,
				SummaryMD:  firstNonEmpty(result.SummaryMD, decision.Reason),
				NextAction: result.NextAction,
				Questions:  questionsForFinal(decision, result),
				Warnings:   status.Warnings,
			}
			if final.TaskState == "done" && phaseCfg.Name == "acceptance" && result.TaskState == "done" {
				final.Questions = nil
			}
			return final, nil
		}
		nextPhase = decision.NextPhase
		status.Warnings = dedupe(status.Warnings)
		if err := activeLayout.WriteJSON(activeLayout.StatusPath, status); err != nil {
			return FinalResult{}, r.failRun(activeLayout, &status, "retryable_error", err)
		}
	}

	status.RunState = "finished"
	status.TaskState = "blocked"
	status.FinishedAt = r.now().Format(time.RFC3339)
	status.Summary = "phase iteration limit reached"
	status.Warnings = dedupe(status.Warnings)
	if err := activeLayout.WriteJSON(activeLayout.StatusPath, status); err != nil {
		return FinalResult{}, err
	}
	return FinalResult{TaskState: "blocked", SummaryMD: status.Summary, NextAction: "none", Warnings: status.Warnings}, nil
}

func (r Runtime) runPhase(ctx context.Context, phaseCfg config.PhaseConfig, executionRoot, phaseDir, prompt string, cfg config.Config) (FinalResult, []string, error) {
	if phaseCfg.Kind == "command" {
		return runAcceptance(ctx, executionRoot, phaseDir, phaseCfg.OutputFile, cfg.Acceptance.Commands, cfg.Acceptance.Heuristic)
	}
	raw, err := r.Broker.Run(ctx, model.Call{
		Provider:        phaseCfg.Provider,
		Model:           phaseCfg.Model,
		Effort:          phaseCfg.Effort,
		Mode:            phaseCfg.Mode,
		Prompt:          prompt,
		WorkspaceRoot:   executionRoot,
		OutputDir:       phaseDir,
		SchemaJSON:      finalSchema,
		AllowOutsideGit: true,
	})
	if err != nil {
		if ctx.Err() != nil {
			return FinalResult{}, nil, err
		}
		if phaseCfg.Fallback != nil {
			fallbackRaw, fallbackErr := r.Broker.Run(ctx, model.Call{
				Provider:        phaseCfg.Fallback.Provider,
				Model:           phaseCfg.Fallback.Model,
				Effort:          phaseCfg.Fallback.Effort,
				Mode:            phaseCfg.Mode,
				Prompt:          prompt,
				WorkspaceRoot:   executionRoot,
				OutputDir:       phaseDir,
				SchemaJSON:      finalSchema,
				AllowOutsideGit: true,
			})
			if fallbackErr == nil {
				raw = fallbackRaw
				err = nil
			} else {
				return FinalResult{}, nil, fmt.Errorf("phase %s provider %s failed: %w; fallback %s also failed: %v", phaseCfg.Name, phaseCfg.Provider, err, phaseCfg.Fallback.Provider, fallbackErr)
			}
		}
	}
	if err != nil {
		return FinalResult{}, nil, err
	}
	var result FinalResult
	if err := json.Unmarshal(raw, &result); err != nil {
		return FinalResult{}, nil, err
	}
	artifactPaths, err := materializeArtifacts(phaseDir, phaseCfg.OutputFile, result.SummaryMD, result.Artifacts)
	if err != nil {
		return FinalResult{}, nil, err
	}
	return result, artifactPaths, nil
}

func (r Runtime) resolvePhaseExecution(ctx context.Context, phaseCfg config.PhaseConfig) (phaseExecution, error) {
	selected := phaseCfg
	if phaseCfg.Fallback == nil || r.Broker == nil {
		return phaseExecution{Config: selected}, nil
	}
	if err := r.Broker.Check(ctx, phaseCfg.Provider); err == nil {
		return phaseExecution{Config: selected}, nil
	} else {
		warning := fmt.Sprintf("phase %s preferred provider %s unavailable; trying fallback %s: %s", phaseCfg.Name, phaseCfg.Provider, phaseCfg.Fallback.Provider, err)
		if fallbackErr := r.Broker.Check(ctx, phaseCfg.Fallback.Provider); fallbackErr == nil {
			selected.Provider = phaseCfg.Fallback.Provider
			selected.Model = phaseCfg.Fallback.Model
			selected.Effort = phaseCfg.Fallback.Effort
			selected.Fallback = nil
			return phaseExecution{Config: selected, Warnings: []string{warning}}, nil
		} else {
			return phaseExecution{}, fmt.Errorf("%s; fallback %s is also unavailable: %w", warning, phaseCfg.Fallback.Provider, fallbackErr)
		}
	}
}

func (r Runtime) decideNext(ctx context.Context, routerModel config.ModelConfig, detail request.Detail, status Status, phases []config.PhaseConfig, handoff, latestResult string, artifacts []string, lastPhase, lastTaskState string, acceptanceFailed bool, executionRoot, gitSummary string) (router.Decision, error) {
	if r.Broker == nil {
		return router.Decision{}, fmt.Errorf("no broker configured")
	}
	detailJSON, _ := json.Marshal(detail)
	statusJSON, _ := json.Marshal(status)
	resultBytes, _ := os.ReadFile(latestResult)
	engine := router.Engine{Broker: r.Broker, Model: routerModel, WorkspaceRoot: executionRoot}
	return engine.Decide(ctx, router.Input{
		DetailJSON:       string(detailJSON),
		StatusJSON:       string(statusJSON),
		PhaseCatalog:     phases,
		Handoff:          handoff,
		LatestResult:     string(resultBytes),
		ArtifactPaths:    artifacts,
		GitSummary:       gitSummary,
		LastPhase:        lastPhase,
		LastTaskState:    lastTaskState,
		AcceptanceFailed: acceptanceFailed,
	})
}

func runAcceptance(ctx context.Context, executionRoot, phaseDir, outputFile string, commands []string, heuristic string) (FinalResult, []string, error) {
	results := make([]acceptanceCommandResult, 0, len(commands))
	taskState := "done"
	for _, command := range commands {
		cmd := exec.CommandContext(ctx, "sh", "-lc", command)
		cmd.Dir = executionRoot
		out, err := cmd.CombinedOutput()
		result := acceptanceCommandResult{
			Command:  command,
			Output:   strings.TrimSpace(string(out)),
			Passed:   err == nil,
			ExitCode: exitCodeFromError(err),
		}
		results = append(results, result)
		if err != nil {
			if ctx.Err() != nil {
				return FinalResult{}, nil, ctx.Err()
			}
			taskState = "retryable_error"
		}
	}
	summary := acceptanceSummary(taskState, executionRoot, results)
	body := acceptanceArtifactBody(taskState, executionRoot, heuristic, results)
	artifactPath := filepath.Join(phaseDir, filepath.Base(outputFile))
	if err := os.WriteFile(artifactPath, []byte(body+"\n"), 0o644); err != nil {
		return FinalResult{}, nil, err
	}
	return FinalResult{
		TaskState:  taskState,
		SummaryMD:  summary,
		NextAction: "none",
		Warnings:   nil,
	}, []string{artifactPath}, nil
}

type acceptanceCommandResult struct {
	Command  string
	Output   string
	Passed   bool
	ExitCode int
}

func acceptanceSummary(taskState, executionRoot string, results []acceptanceCommandResult) string {
	if len(results) == 0 {
		return fmt.Sprintf("Acceptance was not run automatically because no acceptance commands were configured for %s.", executionRoot)
	}
	passed := 0
	for _, result := range results {
		if result.Passed {
			passed++
		}
	}
	if taskState == "done" {
		return fmt.Sprintf("Acceptance passed in %s: %d/%d verification commands succeeded.", executionRoot, passed, len(results))
	}
	return fmt.Sprintf("Acceptance failed in %s: %d/%d verification commands succeeded.", executionRoot, passed, len(results))
}

func acceptanceArtifactBody(taskState, executionRoot, heuristic string, results []acceptanceCommandResult) string {
	var lines []string
	lines = append(lines, "# Acceptance", "", "## Summary", acceptanceSummary(taskState, executionRoot, results), "", "## Verification Scope", fmt.Sprintf("- execution_root: `%s`", executionRoot))
	if strings.TrimSpace(heuristic) != "" {
		lines = append(lines, fmt.Sprintf("- heuristic: %s", heuristic))
	}
	lines = append(lines, fmt.Sprintf("- command_count: `%d`", len(results)))
	if len(results) == 0 {
		lines = append(lines, "", "## Residual Constraints", "- No acceptance commands were configured, so this run has no automatic verification transcript.")
		return strings.TrimSpace(strings.Join(lines, "\n"))
	}
	lines = append(lines, fmt.Sprintf("- overall_status: `%s`", taskState), "", "## Verification Results")
	for i, result := range results {
		lines = append(lines,
			fmt.Sprintf("%d. `%s`", i+1, result.Command),
			fmt.Sprintf("   - status: `%s`", chooseAcceptance(result.Passed, "pass", "fail")),
			fmt.Sprintf("   - exit_code: `%d`", result.ExitCode),
		)
		if strings.TrimSpace(result.Output) == "" {
			lines = append(lines, "   - output: command produced no output")
			continue
		}
		lines = append(lines, "   - output:", "", "```text", result.Output, "```")
	}
	lines = append(lines, "", "## Residual Constraints")
	if taskState == "done" {
		lines = append(lines, "- No additional acceptance constraints were left unresolved by the configured commands.")
	} else {
		lines = append(lines, "- At least one acceptance command failed. Inspect the failing command output above before promoting the run.")
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}

func exitCodeFromError(err error) int {
	if err == nil {
		return 0
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return exitErr.ExitCode()
	}
	return -1
}

func chooseAcceptance(cond bool, yes, no string) string {
	if cond {
		return yes
	}
	return no
}

func buildPhasePrompt(detail request.Detail, phaseCfg config.PhaseConfig, status Status, paths layout.Layout, workingTreeSummary string) string {
	var sections []string
	sections = append(sections, "# orxtr2 phase")
	sections = append(sections, fmt.Sprintf("Current phase: %s", phaseCfg.Name))
	sections = append(sections, fmt.Sprintf("Purpose: %s", phaseCfg.Purpose))
	sections = append(sections, fmt.Sprintf("Instructions: %s", phaseCfg.Instructions))
	sections = append(sections, fmt.Sprintf("Required artifact: %s (return it in artifacts with this exact filename)", phaseCfg.OutputFile))
	sections = append(sections, "", "## Goal", firstNonEmpty(detail.Goal, detail.RawRequest))
	if len(detail.Tasks) > 0 {
		sections = append(sections, "", "## Tasks")
		for _, task := range detail.Tasks {
			sections = append(sections, "- "+task)
		}
	}
	if len(detail.DoneWhen) > 0 {
		sections = append(sections, "", "## Done when")
		for _, item := range detail.DoneWhen {
			sections = append(sections, "- "+item)
		}
	}
	if len(detail.Constraints.Forbidden) > 0 {
		sections = append(sections, "", "## Forbidden")
		for _, item := range detail.Constraints.Forbidden {
			sections = append(sections, "- "+item)
		}
	}
	sections = append(sections, "", "## Raw request", detail.RawRequest)
	if strings.TrimSpace(workingTreeSummary) != "" {
		sections = append(sections, "", "## Working tree changes", "```text", workingTreeSummary, "```")
	}
	sections = append(sections, "")
	sections = append(sections, fmt.Sprintf("Status path: %s", paths.StatusPath))
	if len(status.CompletedPhases) > 0 {
		sections = append(sections, fmt.Sprintf("Handoff path: %s", paths.HandoffPath))
	}
	return strings.TrimSpace(strings.Join(sections, "\n")) + "\n"
}

func buildHandoff(detail request.Detail, phaseCfg config.PhaseConfig, result FinalResult, artifacts []string) string {
	lines := []string{
		"# handoff",
		"",
		"## Goal",
		detail.Goal,
		"",
		"## Latest Phase",
		fmt.Sprintf("%s: %s", phaseCfg.Name, result.SummaryMD),
		"",
		"## Generated Artifacts",
	}
	if len(artifacts) == 0 {
		lines = append(lines, "- none")
	} else {
		for _, artifact := range artifacts {
			lines = append(lines, "- "+artifact)
		}
	}
	lines = append(lines, "", "## Next expectation", result.NextAction)
	return strings.Join(lines, "\n") + "\n"
}

func materializeArtifacts(phaseDir, outputFile, fallbackBody string, artifacts map[string]string) ([]string, error) {
	keys := make([]string, 0, len(artifacts))
	for name := range artifacts {
		keys = append(keys, name)
	}
	if strings.TrimSpace(outputFile) != "" {
		required := filepath.Base(outputFile)
		found := false
		for _, name := range keys {
			if filepath.Base(name) == required {
				found = true
				break
			}
		}
		if !found {
			if artifacts == nil {
				artifacts = map[string]string{}
			}
			artifacts[required] = strings.TrimSpace(fallbackBody) + "\n"
			keys = append(keys, required)
		}
	}
	if len(keys) == 0 {
		return nil, nil
	}
	sort.Strings(keys)
	paths := make([]string, 0, len(keys))
	for _, name := range keys {
		path := filepath.Join(phaseDir, filepath.Base(name))
		if err := os.WriteFile(path, []byte(artifacts[name]), 0o644); err != nil {
			return nil, err
		}
		paths = append(paths, path)
	}
	return paths, nil
}

func mustPhase(phases []config.PhaseConfig, name string) config.PhaseConfig {
	for _, phase := range phases {
		if phase.Name == name {
			return phase
		}
	}
	panic("unknown phase: " + name)
}

func phaseCatalogIndex(phases []config.PhaseConfig, name string) int {
	for i, phase := range phases {
		if phase.Name == name {
			return i + 1
		}
	}
	return 0
}

func (r Runtime) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now().UTC()
}

func (r Runtime) failRun(paths layout.Layout, status *Status, taskState string, runErr error) error {
	if status != nil {
		now := r.now().Format(time.RFC3339)
		status.RunState = "finished"
		status.TaskState = taskState
		status.Summary = runErr.Error()
		status.FinishedAt = now
		status.UpdatedAt = now
		status.Warnings = dedupe(status.Warnings)
		_ = paths.WriteJSON(paths.StatusPath, status)
	}
	return runErr
}

func (r Runtime) interruptRun(paths layout.Layout, status *Status, runErr error) error {
	if status != nil {
		now := r.now().Format(time.RFC3339)
		status.RunState = "interrupted"
		status.TaskState = "retryable_error"
		status.Summary = "run interrupted: " + runErr.Error()
		status.FinishedAt = now
		status.UpdatedAt = now
		status.Warnings = dedupe(status.Warnings)
		_ = paths.WriteJSON(paths.StatusPath, status)
	}
	return runErr
}

func phaseWarnings(phaseCfg config.PhaseConfig, warnings []string) []string {
	if phaseCfg.Mode == "inspect" {
		return nil
	}
	return warnings
}

func dedupe(items []string) []string {
	seen := map[string]struct{}{}
	var out []string
	for _, item := range items {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		if _, ok := seen[item]; ok {
			continue
		}
		seen[item] = struct{}{}
		out = append(out, item)
	}
	return out
}

func gitDiffStat(ctx context.Context, executionRoot string) string {
	cmd := exec.CommandContext(ctx, "git", "diff", "--stat")
	cmd.Dir = executionRoot
	out, err := cmd.CombinedOutput()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func resolveExecutionDir(root, relative string) string {
	if strings.TrimSpace(relative) == "" {
		return root
	}
	return filepath.Join(root, filepath.FromSlash(relative))
}

func optionalWorktree(info worktree.Info) *worktree.Info {
	if info == (worktree.Info{}) {
		return nil
	}
	return &info
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

func questionsForFinal(decision router.Decision, result FinalResult) []string {
	if len(decision.Questions) > 0 {
		return append([]string{}, decision.Questions...)
	}
	if result.TaskState == "needs_input" && len(result.Questions) > 0 {
		return append([]string{}, result.Questions...)
	}
	return nil
}

const finalSchema = `{"type":"object","additionalProperties":false,"properties":{"task_state":{"type":"string","enum":["done","needs_input","blocked","retryable_error"]},"verdict":{"type":"string","enum":["","clean","issues_found","partial"]},"summary_md":{"type":"string"},"next_action":{"type":"string"},"questions":{"type":"array","items":{"type":"string"}},"warnings":{"type":"array","items":{"type":"string"}},"artifacts":{"type":"object","additionalProperties":{"type":"string"}}},"required":["task_state","verdict","summary_md","next_action","questions","warnings"]}`
