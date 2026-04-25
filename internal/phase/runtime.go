package phase

import (
	"bytes"
	"context"
	cryptorand "crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/mssoftjp/orxtr2/internal/config"
	"github.com/mssoftjp/orxtr2/internal/layout"
	"github.com/mssoftjp/orxtr2/internal/model"
	"github.com/mssoftjp/orxtr2/internal/provider"
	"github.com/mssoftjp/orxtr2/internal/request"
	"github.com/mssoftjp/orxtr2/internal/router"
	"github.com/mssoftjp/orxtr2/internal/runctx"
	"github.com/mssoftjp/orxtr2/internal/workspace"
	"github.com/mssoftjp/orxtr2/internal/worktree"
)

type FinalResult struct {
	TaskState        string            `json:"task_state"`
	Verdict          string            `json:"verdict,omitempty"`
	SummaryMD        string            `json:"summary_md"`
	NextAction       string            `json:"next_action"`
	Questions        []string          `json:"questions"`
	Warnings         []string          `json:"warnings"`
	Quality          *QualityGate      `json:"quality,omitempty"`
	Artifacts        map[string]string `json:"artifacts,omitempty"`
	VerifiedCriteria []CriterionCheck  `json:"verified_criteria,omitempty"`
	Issues           []ReviewIssue     `json:"issues,omitempty"`
	AddressedIssues  []IssueResolution `json:"addressed_issues,omitempty"`
}

type CriterionCheck struct {
	Criterion string `json:"criterion"`
	Met       bool   `json:"met"`
	Evidence  string `json:"evidence"`
}

type ReviewIssue struct {
	ID          string `json:"id"`
	Severity    string `json:"severity"`
	File        string `json:"file"`
	Line        int    `json:"line,omitempty"`
	Excerpt     string `json:"excerpt"`
	Description string `json:"description"`
}

type IssueResolution struct {
	ID          string `json:"id"`
	Resolution  string `json:"resolution"`
	Description string `json:"description"`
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
	Quality         *QualityGate   `json:"quality,omitempty"`
}

type QualityGate struct {
	Completion        string   `json:"completion"`
	VerificationLevel string   `json:"verification_level"`
	Confidence        string   `json:"confidence"`
	Reasons           []string `json:"reasons"`
	OpenItems         []string `json:"open_items,omitempty"`
	Risks             []string `json:"risks,omitempty"`
}

type InputsRecord struct {
	DetailJSON        string   `json:"detail_json"`
	Handoff           string   `json:"handoff"`
	LatestPhaseResult string   `json:"latest_phase_result"`
	Artifacts         []string `json:"artifacts"`
	RouterContext     string   `json:"router_context"`
}

type TraceEvent struct {
	Version           int            `json:"version"`
	Event             string         `json:"event"`
	At                string         `json:"at"`
	Phase             string         `json:"phase,omitempty"`
	TaskState         string         `json:"task_state,omitempty"`
	Verdict           string         `json:"verdict,omitempty"`
	Decision          string         `json:"decision,omitempty"`
	NextPhase         string         `json:"next_phase,omitempty"`
	Completion        string         `json:"completion,omitempty"`
	VerificationLevel string         `json:"verification_level,omitempty"`
	Confidence        string         `json:"confidence,omitempty"`
	Summary           string         `json:"summary,omitempty"`
	Detail            map[string]any `json:"detail,omitempty"`
}

type Runtime struct {
	Broker model.Broker
	Now    func() time.Time
}

type RunOptions struct {
	Request           string
	RequestSource     string
	Config            config.Config
	Workspace         workspace.Info
	Layout            layout.Layout
	ProviderHint      string
	WorktreeMode      string
	InputContext      *runctx.Context
	OutputContextPath string
}

type phaseExecution struct {
	Config             config.PhaseConfig
	Warnings           []string
	EnvironmentContext []string
}

type priorReviewContext struct {
	PhaseName string
	Result    FinalResult
}

type AIHandoff struct {
	Completed      []string `json:"completed"`
	Evidence       []string `json:"evidence"`
	ChangedFiles   []string `json:"changed_files"`
	OpenItems      []string `json:"open_items"`
	Risks          []string `json:"risks"`
	NextPhaseFocus string   `json:"next_phase_focus"`
	Confidence     string   `json:"confidence"`
}

type phaseRunError struct {
	PrimaryErr  error
	FallbackErr error
}

func (e *phaseRunError) Error() string {
	if e == nil {
		return ""
	}
	switch {
	case e.PrimaryErr == nil && e.FallbackErr == nil:
		return ""
	case e.PrimaryErr == nil:
		return e.FallbackErr.Error()
	case e.FallbackErr == nil:
		return e.PrimaryErr.Error()
	default:
		return fmt.Sprintf("%s; fallback also failed: %s", e.PrimaryErr, e.FallbackErr)
	}
}

func (e *phaseRunError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.PrimaryErr
}

type diagnosticProvider interface {
	DiagnosticInfo() map[string]any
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
	priorWorktree, err := worktree.Read(opts.Layout.WorktreePath)
	if err != nil && !os.IsNotExist(err) {
		return FinalResult{}, err
	}
	resolvedPhases := config.ResolvePhases(opts.Config)
	runID := newRunID(now)
	runLayout := layout.NewRun(opts.Workspace.Root, runID)
	wt, warnings, err := worktree.Prepare(ctx, opts.Workspace, opts.Config.Worktree, runLayout, opts.WorktreeMode, optionalWorktree(priorWorktree), runID)
	if err != nil {
		return FinalResult{}, err
	}
	startingHead := wt.Head
	startingBranch := wt.Branch
	if err := runLayout.EnsureRunDirs(); err != nil {
		return FinalResult{}, err
	}
	if err := writeRuntimeFile(runLayout.RequestPath, []byte(strings.TrimSpace(opts.Request)+"\n")); err != nil {
		return FinalResult{}, err
	}
	if err := runLayout.WriteJSON(runLayout.WorktreePath, wt); err != nil {
		return FinalResult{}, err
	}
	executionRoot := wt.ExecutionRoot
	worktreeRoot := firstNonEmpty(wt.ManagedRoot, wt.ExecutionRoot)
	executionWorkspace := workspaceForExecutionRoot(opts.Workspace, executionRoot)
	var compiler request.Compiler
	if r.Broker != nil {
		compiler = request.BrokerCompiler{
			Broker:        r.Broker,
			Model:         opts.Config.Compiler,
			WorkspaceRoot: executionRoot,
		}
	}
	detail, _, err := request.Build(ctx, opts.Request, opts.RequestSource, executionWorkspace, resolvedPhases, nil, opts.ProviderHint, compiler)
	if err != nil {
		return FinalResult{}, err
	}
	if opts.InputContext != nil {
		detail.PriorRunContext = opts.InputContext
	}
	if err := runLayout.WriteJSON(runLayout.DetailPath, detail); err != nil {
		return FinalResult{}, err
	}
	if err := runLayout.WriteJSON(runLayout.PhaseCatalogPath, resolvedPhases); err != nil {
		return FinalResult{}, err
	}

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
	if err := runLayout.WriteJSON(runLayout.StatusPath, status); err != nil {
		return FinalResult{}, err
	}
	r.trace(runLayout, &status, TraceEvent{
		Event: "run_started",
		Detail: map[string]any{
			"execution_root": executionRoot,
			"worktree_mode":  wt.Mode,
			"worktree_root":  worktreeRoot,
			"provider_hint":  opts.ProviderHint,
		},
	})
	if err := runLayout.ActivateRun(); err != nil {
		return FinalResult{}, err
	}
	activeLayout := runLayout

	nextPhase := resolvedPhases[0].Name
	semanticRetried := map[string]bool{}
	outcomeSignatures := map[string]string{}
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
		r.trace(activeLayout, &status, TraceEvent{
			Event: "phase_started",
			Phase: phaseCfg.Name,
			Detail: map[string]any{
				"step":     step,
				"provider": phaseCfg.Provider,
				"model":    phaseCfg.Model,
				"mode":     phaseCfg.Mode,
			},
		})
		if err := activeLayout.WriteJSON(activeLayout.StatusPath, status); err != nil {
			return FinalResult{}, err
		}
		phaseDir := activeLayout.PhaseDir(step, phaseCfg.Name)
		if err := os.MkdirAll(phaseDir, layout.RuntimeDirMode); err != nil {
			return FinalResult{}, r.failRun(activeLayout, &status, "retryable_error", err)
		}
		if err := os.Chmod(phaseDir, layout.RuntimeDirMode); err != nil {
			return FinalResult{}, r.failRun(activeLayout, &status, "retryable_error", err)
		}
		workingTreeSummary := ""
		if len(status.CompletedPhases) > 0 {
			workingTreeSummary = gitWorkingTreeContext(ctx, executionRoot, phaseCfg.Mode == "inspect")
		}
		latestReview, err := latestReviewContext(activeLayout, status)
		if err != nil {
			return FinalResult{}, r.failRun(activeLayout, &status, "retryable_error", err)
		}
		prompt := buildPhasePrompt(detail, phaseCfg, status, activeLayout, workingTreeSummary, execution.EnvironmentContext, latestReview)
		promptPath := filepath.Join(phaseDir, "prompt.md")
		if err := writeRuntimeFile(promptPath, []byte(prompt)); err != nil {
			return FinalResult{}, r.failRun(activeLayout, &status, "retryable_error", err)
		}
		r.recordPromptMetrics(activeLayout, &status, phaseCfg.Name, promptPath, prompt)
		phaseCtx := ctx
		cancelPhase := func() {}
		if phaseCfg.TimeoutSeconds > 0 {
			phaseCtx, cancelPhase = context.WithTimeout(ctx, time.Duration(phaseCfg.TimeoutSeconds)*time.Second)
		}
		schemaJSON := finalSchemaForPhase(phaseCfg, len(detail.DoneWhen) > 0)
		result, artifactPaths, phaseRunWarnings, err := r.runPhase(phaseCtx, phaseCfg, executionRoot, phaseDir, prompt, schemaJSON, len(detail.DoneWhen) > 0, opts.Config)
		cancelPhase()
		if err != nil {
			if ctx.Err() != nil {
				return FinalResult{}, r.interruptRun(activeLayout, &status, err)
			}
			if phaseCtx.Err() == context.DeadlineExceeded && phaseCfg.TimeoutSeconds > 0 {
				return FinalResult{}, r.failRun(activeLayout, &status, "retryable_error", fmt.Errorf("phase %s timed out after %ds", phaseCfg.Name, phaseCfg.TimeoutSeconds))
			}
			if warning, diagErr := writePhaseDiagnostic(activeLayout, phaseDir, step, phaseCfg, err); diagErr != nil {
				status.Warnings = append(status.Warnings, fmt.Sprintf("phase %s diagnostic write failed: %v", phaseCfg.Name, diagErr))
			} else if strings.TrimSpace(warning) != "" {
				status.Warnings = append(status.Warnings, warning)
			}
			return FinalResult{}, r.failRun(activeLayout, &status, "retryable_error", err)
		}
		status.Warnings = append(status.Warnings, phaseRunWarnings...)
		validationWarnings, semanticRetry := validatePhaseResult(phaseCfg, detail, &result, latestReview)
		if len(validationWarnings) > 0 {
			status.Warnings = append(status.Warnings, validationWarnings...)
		}
		resultPath := filepath.Join(phaseDir, "result.json")
		if err := activeLayout.WriteJSON(resultPath, result); err != nil {
			return FinalResult{}, r.failRun(activeLayout, &status, "retryable_error", err)
		}
		loopSignature := phaseLoopSignature(phaseCfg, result, gitDiffStat(ctx, executionRoot))
		if previous := outcomeSignatures[phaseCfg.Name]; previous != "" && previous == loopSignature {
			warning := fmt.Sprintf("loop guard: phase %s repeated the same outcome without meaningful progress", phaseCfg.Name)
			status.Warnings = append(status.Warnings, warning)
			r.trace(activeLayout, &status, TraceEvent{
				Event:   "loop_guard",
				Phase:   phaseCfg.Name,
				Summary: warning,
			})
		}
		outcomeSignatures[phaseCfg.Name] = loopSignature
		if semanticRetry && !semanticRetried[phaseCfg.Name] && status.PhaseRuns[phaseCfg.Name] < phaseCfg.MaxRuns {
			semanticRetried[phaseCfg.Name] = true
			status.Warnings = append(status.Warnings, fmt.Sprintf("phase %s: semantic validation failed; retrying (%d/%d)", phaseCfg.Name, status.PhaseRuns[phaseCfg.Name], phaseCfg.MaxRuns))
			// Roll back the failed attempt: decrement PhaseRuns so
			// downstream routing still sees remaining review capacity,
			// and rewind step so step-based directory numbering stays
			// aligned with CompletedPhases indices.
			status.PhaseRuns[phaseCfg.Name]--
			step--
			continue
		}
		handoffTreeSummary := gitWorkingTreeContext(ctx, executionRoot, true)
		handoff, handoffErr := r.buildHandoff(ctx, opts.Config.Router, detail, phaseCfg, result, artifactPaths, handoffTreeSummary, executionRoot, shouldCompileAIHandoff(phaseCfg, result))
		if handoffErr != nil {
			status.Warnings = append(status.Warnings, fmt.Sprintf("ai handoff fallback after %s: %v", phaseCfg.Name, handoffErr))
		}
		if err := writeRuntimeFile(activeLayout.HandoffPath, []byte(handoff)); err != nil {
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
		r.trace(activeLayout, &status, TraceEvent{
			Event:     "phase_completed",
			Phase:     phaseCfg.Name,
			TaskState: result.TaskState,
			Verdict:   result.Verdict,
			Summary:   result.SummaryMD,
			Detail: map[string]any{
				"artifact_count": len(artifactPaths),
				"result_path":    resultPath,
			},
		})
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
		r.trace(activeLayout, &status, TraceEvent{
			Event:     "router_decision",
			Phase:     phaseCfg.Name,
			Decision:  decision.Decision,
			NextPhase: decision.NextPhase,
			Summary:   decision.Reason,
			Detail: map[string]any{
				"source":      decision.Source,
				"reason_code": decision.ReasonCode,
			},
		})
		if decision.Decision != "continue" {
			quality := evaluateQualityGate(detail, opts.Config, status, phaseCfg, result, handoff, decision)
			status.Quality = &quality
			status.Warnings = append(status.Warnings, qualityWarnings(quality)...)
			if err := writeLessons(activeLayout, detail, status, quality, result); err != nil {
				status.Warnings = append(status.Warnings, "lessons write failed: "+err.Error())
			} else {
				r.trace(activeLayout, &status, TraceEvent{Event: "lessons_written", Phase: phaseCfg.Name, Detail: map[string]any{"path": activeLayout.LessonsPath}})
			}
			r.trace(activeLayout, &status, TraceEvent{
				Event:             "quality_gate",
				Phase:             phaseCfg.Name,
				Completion:        quality.Completion,
				VerificationLevel: quality.VerificationLevel,
				Confidence:        quality.Confidence,
				Detail: map[string]any{
					"reasons":    quality.Reasons,
					"open_items": quality.OpenItems,
					"risks":      quality.Risks,
				},
			})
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
				Quality:    &quality,
			}
			if final.TaskState == "done" && phaseCfg.Name == "acceptance" && result.TaskState == "done" {
				final.Questions = nil
			}
			if err := r.exportRunContext(ctx, opts, activeLayout, status, detail, executionRoot, startingBranch, startingHead, final); err != nil {
				final.Warnings = append(final.Warnings, "failed to write output context: "+err.Error())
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
	final = FinalResult{TaskState: "blocked", SummaryMD: status.Summary, NextAction: "none", Warnings: status.Warnings}
	if err := r.exportRunContext(ctx, opts, activeLayout, status, detail, executionRoot, startingBranch, startingHead, final); err != nil {
		final.Warnings = append(final.Warnings, "failed to write output context: "+err.Error())
	}
	return final, nil
}

func (r Runtime) runPhase(ctx context.Context, phaseCfg config.PhaseConfig, executionRoot, phaseDir, prompt, schemaJSON string, hasDoneWhen bool, cfg config.Config) (FinalResult, []string, []string, error) {
	if phaseCfg.Kind == "command" {
		result, artifactPaths, err := runAcceptance(ctx, executionRoot, phaseDir, phaseCfg.OutputFile, cfg.Acceptance.Commands, cfg.Acceptance.Heuristic)
		return result, artifactPaths, nil, err
	}
	var runtimeWarnings []string
	raw, err := r.Broker.Run(ctx, model.Call{
		Provider:        phaseCfg.Provider,
		Model:           phaseCfg.Model,
		Effort:          phaseCfg.Effort,
		Mode:            phaseCfg.Mode,
		Prompt:          prompt,
		WorkspaceRoot:   executionRoot,
		OutputDir:       phaseDir,
		SchemaJSON:      schemaJSON,
		AllowOutsideGit: true,
	})
	if err != nil {
		if ctx.Err() != nil {
			return FinalResult{}, nil, nil, err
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
				SchemaJSON:      schemaJSON,
				AllowOutsideGit: true,
			})
			if fallbackErr == nil {
				raw = fallbackRaw
				runtimeWarnings = append(runtimeWarnings, fmt.Sprintf("phase %s fell back from %s to %s after provider failure", phaseCfg.Name, phaseCfg.Provider, phaseCfg.Fallback.Provider))
				err = nil
			} else {
				return FinalResult{}, nil, nil, &phaseRunError{PrimaryErr: err, FallbackErr: fallbackErr}
			}
		}
	}
	if err != nil {
		return FinalResult{}, nil, nil, &phaseRunError{PrimaryErr: err}
	}
	result, err := decodeAndValidatePhaseResult(raw, phaseCfg, hasDoneWhen)
	if err != nil {
		return FinalResult{}, nil, nil, err
	}
	artifactPaths, err := materializeArtifacts(phaseDir, phaseCfg.OutputFile, result.Artifacts)
	if err != nil {
		return FinalResult{}, nil, nil, err
	}
	return result, artifactPaths, runtimeWarnings, nil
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
		primaryStatus := provider.StatusFromError(err)
		if fallbackErr := r.Broker.Check(ctx, phaseCfg.Fallback.Provider); fallbackErr == nil {
			selected.Provider = phaseCfg.Fallback.Provider
			selected.Model = phaseCfg.Fallback.Model
			selected.Effort = phaseCfg.Fallback.Effort
			selected.Fallback = nil
			return phaseExecution{
				Config:             selected,
				Warnings:           []string{warning},
				EnvironmentContext: buildEnvironmentContext(phaseCfg, primaryStatus, phaseCfg.Fallback.Provider),
			}, nil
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
	engine := router.Engine{Broker: r.Broker, Model: routerModel, WorkspaceRoot: executionRoot}
	return engine.Decide(ctx, router.Input{
		DetailJSON:       string(detailJSON),
		StatusJSON:       string(statusJSON),
		PhaseCatalog:     phases,
		Handoff:          handoff,
		LatestResult:     compactLatestResultForPrompt(latestResult),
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
	if err := writeRuntimeFile(artifactPath, []byte(body+"\n")); err != nil {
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

const (
	maxPromptArtifactBytes = 4 * 1024
	promptSoftBudgetBytes  = 32 * 1024
)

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

func buildPhasePrompt(detail request.Detail, phaseCfg config.PhaseConfig, status Status, paths layout.Layout, workingTreeSummary string, environmentContext []string, latestReview *priorReviewContext) string {
	var sections []string
	sections = append(sections, "# orxtr2 phase")
	sections = append(sections, fmt.Sprintf("Current phase: %s", phaseCfg.Name))
	sections = append(sections, fmt.Sprintf("Purpose: %s", phaseCfg.Purpose))
	sections = append(sections, fmt.Sprintf("Instructions: %s", phaseCfg.Instructions))
	sections = append(sections, fmt.Sprintf("Required artifact: %s (return this exact filename via structured artifacts only)", phaseCfg.OutputFile))
	sections = append(sections, "Workspace hygiene: keep generated binaries and scratch files outside the repo root.")
	sections = append(sections, "", "## Capability policy")
	capLine := fmt.Sprintf("- write_files=`%t`; network=`%t`", phaseCfg.Capabilities.WriteFiles, phaseCfg.Capabilities.Network)
	if len(phaseCfg.Capabilities.Commands) == 0 {
		capLine += "; commands=not explicitly allowlisted"
	} else {
		capLine += "; commands=" + strings.Join(phaseCfg.Capabilities.Commands, " | ")
	}
	sections = append(sections, capLine)
	if profile := readWorkspaceProfile(paths); profile != "" {
		sections = append(sections, "", "## Workspace profile", profile)
	}
	if len(environmentContext) > 0 {
		sections = append(sections, "", "## Environment context")
		for _, line := range environmentContext {
			sections = append(sections, "- "+line)
		}
	}
	if detail.PriorRunContext != nil {
		sections = append(sections, "", "## Prior run context")
		sections = append(sections, "Prior goal: "+firstNonEmpty(strings.TrimSpace(detail.PriorRunContext.Request.Goal), "none"))
		if summary := strings.TrimSpace(detail.PriorRunContext.Outcome.SummaryMD); summary != "" {
			sections = append(sections, fmt.Sprintf("Prior outcome: %s (task_state=%s)", summary, detail.PriorRunContext.Outcome.TaskState))
		} else {
			sections = append(sections, "Prior outcome: "+firstNonEmpty(strings.TrimSpace(detail.PriorRunContext.Outcome.TaskState), "none"))
		}
		if verdict := strings.TrimSpace(detail.PriorRunContext.Outcome.Verdict); verdict != "" {
			sections = append(sections, "Prior verdict: "+verdict)
		}
		if latestPhase := strings.TrimSpace(detail.PriorRunContext.Carryover.LatestPhase); latestPhase != "" {
			sections = append(sections, "Latest phase completed: "+latestPhase)
		}
		if len(detail.PriorRunContext.Carryover.ChangedFiles) > 0 {
			sections = append(sections, "Changed files from prior run:")
			for _, file := range detail.PriorRunContext.Carryover.ChangedFiles {
				sections = append(sections, "- "+file)
			}
		}
		if len(detail.PriorRunContext.Carryover.OutstandingIssues) > 0 {
			sections = append(sections, "Outstanding issues from prior run:")
			for _, issue := range detail.PriorRunContext.Carryover.OutstandingIssues {
				sections = append(sections, fmt.Sprintf("- %s [%s]: %s", issue.ID, firstNonEmpty(strings.TrimSpace(issue.Severity), "unspecified"), issue.Description))
			}
		}
		if len(detail.PriorRunContext.Carryover.VerifiedCriteria) > 0 {
			sections = append(sections, "Verified criteria from prior run:")
			for _, criterion := range detail.PriorRunContext.Carryover.VerifiedCriteria {
				statusLabel := "not met"
				if criterion.Met {
					statusLabel = "met"
				}
				sections = append(sections, fmt.Sprintf("- %s (%s)", criterion.Criterion, statusLabel))
			}
		}
		if nextAction := strings.TrimSpace(detail.PriorRunContext.Outcome.NextAction); nextAction != "" && nextAction != "none" {
			sections = append(sections, "Recommended next action: "+nextAction)
		}
	}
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
	if shouldIncludeRawRequest(phaseCfg, detail) {
		sections = append(sections, "", "## Raw request", detail.RawRequest)
	}
	if phaseCfg.Name != "plan" {
		if handoff := readLatestHandoff(paths); handoff != "" {
			sections = append(sections, "", "## AI handoff from previous phase", compactHandoffForPhasePrompt(handoff))
		}
		planContent := readPriorArtifact(paths, status, "plan.md")
		if planContent != "" {
			sections = append(sections, "", "## Plan artifact", planContent)
		}
	}
	if strings.TrimSpace(workingTreeSummary) != "" {
		sections = append(sections, "", "## Working tree changes", "```text", workingTreeSummary, "```")
	}
	if isVerificationPhaseName(phaseCfg.Name) && len(detail.DoneWhen) > 0 {
		sections = append(sections, "", "## Verification contract",
			"- Cross-check the plan checklist IDs and the Done when criteria together.",
			"- Evaluate every Done when item individually.",
			"- Return verified_criteria in the same order and with the exact criterion text from Done when.",
			"- Each verified_criteria entry must include concrete evidence.",
			"- Use verdict clean only when every criterion is met and every evidence field is non-empty.",
			"- Use verdict partial when verification is inconclusive or evidence is insufficient.",
		)
		if isReviewPhaseName(phaseCfg.Name) {
			sections = append(sections, "- If you find actionable issues, return verdict issues_found and populate issues with stable ids and concise descriptions.")
		}
	}
	if isFixPhaseName(phaseCfg.Name) && latestReview != nil && len(latestReview.Result.Issues) > 0 {
		sections = append(sections, "", "## Structured review issues",
			fmt.Sprintf("Latest review phase: %s", latestReview.PhaseName),
			fmt.Sprintf("Latest review verdict: %s", firstNonEmpty(latestReview.Result.Verdict, "none")),
			"Address every issue id below and report the outcome in addressed_issues.",
			"```json",
			prettyJSON(latestReview.Result.Issues),
			"```",
		)
	}
	if isReviewPhaseName(phaseCfg.Name) {
		priorInspectName := lastCompletedInspectPhase(status)
		if priorInspectName != "" {
			outputFile := inspectOutputFileName(priorInspectName)
			if outputFile != "" {
				if inspectArtifact, err := readArtifactForPhase(paths, status, priorInspectName, outputFile); err == nil && inspectArtifact != "" {
					sections = append(sections, "", "## Prior inspect artifact", inspectArtifact)
				}
			}
			if inspectResult, err := readPhaseResult(paths, status, priorInspectName); err == nil {
				sections = append(sections, "", "## Prior inspect output",
					fmt.Sprintf("Phase: %s", priorInspectName),
					fmt.Sprintf("Summary: %s", firstNonEmpty(strings.TrimSpace(inspectResult.SummaryMD), "none")),
					fmt.Sprintf("Verdict: %s", firstNonEmpty(inspectResult.Verdict, "none")),
				)
				if len(inspectResult.VerifiedCriteria) > 0 {
					sections = append(sections, "", "### Inspect verified criteria",
						"```json",
						prettyJSON(inspectResult.VerifiedCriteria),
						"```",
					)
				}
				if len(inspectResult.Issues) > 0 {
					sections = append(sections, "", "### Inspect issues",
						"```json",
						prettyJSON(inspectResult.Issues),
						"```",
					)
				}
				if len(inspectResult.AddressedIssues) > 0 {
					sections = append(sections, "", "### Inspect addressed issues",
						"```json",
						prettyJSON(inspectResult.AddressedIssues),
						"```",
					)
				}
			}
		}
	}
	if isInspectPhaseName(phaseCfg.Name) {
		priorPhaseName := lastCompletedPhase(status)
		if priorPhaseName != "" {
			if priorResult, err := readPhaseResult(paths, status, priorPhaseName); err == nil {
				sections = append(sections, "", "## Prior phase output",
					fmt.Sprintf("Phase: %s", priorPhaseName),
					fmt.Sprintf("Verdict: %s", firstNonEmpty(priorResult.Verdict, "none")),
				)
				if len(priorResult.VerifiedCriteria) > 0 {
					sections = append(sections, "", "### Verified criteria so far",
						"```json",
						prettyJSON(priorResult.VerifiedCriteria),
						"```",
					)
				}
				if len(priorResult.Issues) > 0 {
					sections = append(sections, "", "### Outstanding issues",
						"```json",
						prettyJSON(priorResult.Issues),
						"```",
					)
				}
				if len(priorResult.AddressedIssues) > 0 {
					sections = append(sections, "", "### Addressed issues",
						"```json",
						prettyJSON(priorResult.AddressedIssues),
						"```",
					)
				}
			}
		}
	}
	sections = append(sections, "")
	sections = append(sections, fmt.Sprintf("Status path: %s", paths.StatusPath))
	if len(status.CompletedPhases) > 0 {
		sections = append(sections, fmt.Sprintf("Handoff path: %s", paths.HandoffPath))
	}
	return strings.TrimSpace(strings.Join(sections, "\n")) + "\n"
}

func shouldIncludeRawRequest(phaseCfg config.PhaseConfig, detail request.Detail) bool {
	raw := strings.TrimSpace(detail.RawRequest)
	if raw == "" {
		return false
	}
	if phaseCfg.Name == "plan" {
		return true
	}
	structured := strings.Join(append(append([]string{detail.Goal}, detail.Tasks...), detail.DoneWhen...), " ")
	return strings.TrimSpace(structured) == ""
}

func compactHandoffForPhasePrompt(handoff string) string {
	lines := strings.Split(strings.TrimSpace(handoff), "\n")
	out := make([]string, 0, len(lines))
	skip := false
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "## Goal" {
			skip = true
			continue
		}
		if skip && strings.HasPrefix(trimmed, "## ") {
			skip = false
		}
		if skip {
			continue
		}
		out = append(out, line)
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}

func (r Runtime) recordPromptMetrics(paths layout.Layout, status *Status, phaseName, promptPath, prompt string) {
	promptBytes := len([]byte(prompt))
	detail := map[string]any{
		"prompt_path":  promptPath,
		"prompt_bytes": promptBytes,
		"soft_budget":  promptSoftBudgetBytes,
	}
	var summary string
	if promptBytes > promptSoftBudgetBytes && status != nil {
		summary = fmt.Sprintf("prompt budget: phase %s prompt is %d bytes (soft budget %d bytes)", phaseName, promptBytes, promptSoftBudgetBytes)
		status.Warnings = append(status.Warnings, summary)
		detail["warning"] = summary
	}
	r.trace(paths, status, TraceEvent{
		Event:   "prompt_prepared",
		Phase:   phaseName,
		Summary: summary,
		Detail:  detail,
	})
}

func buildEnvironmentContext(phaseCfg config.PhaseConfig, status provider.Status, fallbackProvider string) []string {
	if status.OK {
		return nil
	}
	lines := []string{
		fmt.Sprintf("Preferred provider `%s` is unavailable for phase `%s`.", phaseCfg.Provider, phaseCfg.Name),
		fmt.Sprintf("Reason: %s", provider.HumanStatus(status)),
		fmt.Sprintf("Fallback provider `%s` will be used for this phase.", fallbackProvider),
	}
	switch status.Origin {
	case "network":
		lines = append(lines, "Implication: external provider calls from this environment may be unreliable; prefer local verification when possible.")
	case "sandbox":
		lines = append(lines, "Implication: this environment has local permission or sandbox restrictions; avoid assuming blocked commands will succeed without adjustment.")
	case "auth":
		lines = append(lines, "Implication: the preferred provider is not authenticated in this environment; continue with the fallback provider.")
	}
	return lines
}

func (r Runtime) buildHandoff(ctx context.Context, modelCfg config.ModelConfig, detail request.Detail, phaseCfg config.PhaseConfig, result FinalResult, artifacts []string, workingTreeSummary string, executionRoot string, compileAI bool) (string, error) {
	fallback := buildHandoff(detail, phaseCfg, result, artifacts)
	if r.Broker == nil || !compileAI {
		return fallback, nil
	}
	raw, err := r.Broker.Run(ctx, model.Call{
		Provider:      modelCfg.Provider,
		Model:         modelCfg.Model,
		Effort:        modelCfg.Effort,
		Mode:          "inspect",
		Prompt:        buildAIHandoffPrompt(detail, phaseCfg, result, artifacts, workingTreeSummary),
		WorkspaceRoot: executionRoot,
		SchemaJSON:    aiHandoffSchema,
	})
	if err != nil {
		return fallback, err
	}
	var handoff AIHandoff
	if err := json.Unmarshal(raw, &handoff); err != nil {
		return fallback, err
	}
	markdown := renderAIHandoff(detail, phaseCfg, result, artifacts, handoff)
	if strings.TrimSpace(markdown) == "" {
		return fallback, errors.New("ai handoff returned empty markdown")
	}
	return markdown, nil
}

func shouldCompileAIHandoff(phaseCfg config.PhaseConfig, result FinalResult) bool {
	return phaseCfg.Name != "acceptance" || result.TaskState != "done"
}

func buildAIHandoffPrompt(detail request.Detail, phaseCfg config.PhaseConfig, result FinalResult, artifacts []string, workingTreeSummary string) string {
	var sections []string
	sections = append(sections,
		"# orxtr2 handoff compiler",
		"Translate the completed phase into a concise handoff for the next phase.",
		"Do not continue the implementation. Do not edit files. Preserve uncertainty instead of inventing certainty.",
		"Focus on what the next phase needs to know, not on restating the whole transcript.",
		"",
		"## Request",
		"Goal: "+firstNonEmpty(detail.Goal, detail.RawRequest),
	)
	if len(detail.Tasks) > 0 {
		sections = append(sections, "", "Tasks:")
		for _, task := range detail.Tasks {
			sections = append(sections, "- "+task)
		}
	}
	if len(detail.DoneWhen) > 0 {
		sections = append(sections, "", "Done when:")
		for _, item := range detail.DoneWhen {
			sections = append(sections, "- "+item)
		}
	}
	sections = append(sections,
		"",
		"## Completed phase",
		"Phase: "+phaseCfg.Name,
		"Purpose: "+phaseCfg.Purpose,
		"",
		"## Structured result",
		"```json",
		prettyJSON(compactPromptResult(result)),
		"```",
	)
	if len(artifacts) > 0 {
		sections = append(sections, "", "## Materialized artifacts")
		for _, artifact := range artifacts {
			sections = append(sections, "- "+artifact)
		}
	}
	if strings.TrimSpace(workingTreeSummary) != "" {
		sections = append(sections, "", "## Working tree evidence", "```text", workingTreeSummary, "```")
	}
	sections = append(sections,
		"",
		"## Handoff requirements",
		"- completed: concrete work, checks, or decisions that are done.",
		"- evidence: file paths, artifacts, test output, or structured-result evidence that supports the completed items.",
		"- changed_files: repository files that matter to the next phase, if known.",
		"- open_items: remaining work, unanswered questions, or criteria not yet proven.",
		"- risks: uncertainty, possible regressions, or weak evidence.",
		"- next_phase_focus: one concise instruction for the next phase.",
		"- confidence: high, medium, or low.",
	)
	return strings.TrimSpace(strings.Join(sections, "\n")) + "\n"
}

func renderAIHandoff(detail request.Detail, phaseCfg config.PhaseConfig, result FinalResult, artifacts []string, handoff AIHandoff) string {
	confidence := strings.ToLower(strings.TrimSpace(handoff.Confidence))
	switch confidence {
	case "high", "medium", "low":
	default:
		confidence = "medium"
	}
	lines := []string{
		"# handoff",
		"",
		"## Goal",
		firstNonEmpty(detail.Goal, detail.RawRequest),
		"",
		"## Latest Phase",
		fmt.Sprintf("%s: %s", phaseCfg.Name, firstNonEmpty(result.SummaryMD, "no summary")),
		fmt.Sprintf("- confidence: `%s`", confidence),
	}
	if strings.TrimSpace(result.Verdict) != "" {
		lines = append(lines, fmt.Sprintf("- verdict: `%s`", result.Verdict))
	}
	appendHandoffList := func(title string, items []string, empty string) {
		lines = append(lines, "", "## "+title)
		items = trimNonEmpty(items)
		if len(items) == 0 {
			lines = append(lines, "- "+empty)
			return
		}
		for _, item := range items {
			lines = append(lines, "- "+item)
		}
	}
	appendHandoffList("Completed", handoff.Completed, "none stated")
	appendHandoffList("Evidence", handoff.Evidence, "none stated")
	appendHandoffList("Changed Files", handoff.ChangedFiles, "none stated")
	appendHandoffList("Open Items", handoff.OpenItems, "none")
	appendHandoffList("Risks", handoff.Risks, "none stated")
	lines = append(lines, "", "## Next Phase Focus", firstNonEmpty(strings.TrimSpace(handoff.NextPhaseFocus), result.NextAction, "continue with the next configured phase"))
	lines = append(lines, "", "## Generated Artifacts")
	if len(artifacts) == 0 {
		lines = append(lines, "- none")
	} else {
		for _, artifact := range artifacts {
			lines = append(lines, "- "+artifact)
		}
	}
	return strings.TrimSpace(strings.Join(lines, "\n")) + "\n"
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
	}
	if strings.TrimSpace(result.Verdict) != "" {
		lines = append(lines, fmt.Sprintf("- verdict: `%s`", result.Verdict))
	}
	if len(result.VerifiedCriteria) > 0 {
		lines = append(lines, "", "## Verified Criteria")
		for _, item := range result.VerifiedCriteria {
			lines = append(lines, fmt.Sprintf("- %s | met=%t | evidence=%s", item.Criterion, item.Met, firstNonEmpty(strings.TrimSpace(item.Evidence), "none")))
		}
	}
	if len(result.Issues) > 0 {
		lines = append(lines, "", "## Structured Issues")
		for _, issue := range result.Issues {
			location := strings.TrimSpace(issue.File)
			if issue.Line > 0 {
				location = fmt.Sprintf("%s:%d", firstNonEmpty(location, "?"), issue.Line)
			}
			lines = append(lines, fmt.Sprintf("- %s [%s] %s (%s)", issue.ID, firstNonEmpty(issue.Severity, "unspecified"), issue.Description, firstNonEmpty(location, "location unknown")))
		}
	}
	if len(result.AddressedIssues) > 0 {
		lines = append(lines, "", "## Addressed Issues")
		for _, issue := range result.AddressedIssues {
			lines = append(lines, fmt.Sprintf("- %s -> %s: %s", issue.ID, firstNonEmpty(issue.Resolution, "unspecified"), issue.Description))
		}
	}
	lines = append(lines, "", "## Generated Artifacts")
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

func compactPromptResult(result FinalResult) FinalResult {
	if len(result.Artifacts) == 0 {
		return result
	}
	compacted := result
	compacted.Artifacts = make(map[string]string, len(result.Artifacts))
	for name, body := range result.Artifacts {
		compacted.Artifacts[name] = fmt.Sprintf("content omitted (%d bytes)", len(body))
	}
	return compacted
}

func compactLatestResultForPrompt(path string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	var result FinalResult
	if err := json.Unmarshal(data, &result); err != nil {
		return string(data)
	}
	return prettyJSON(compactPromptResult(result))
}

func evaluateQualityGate(detail request.Detail, cfg config.Config, status Status, terminalPhase config.PhaseConfig, result FinalResult, handoff string, decision router.Decision) QualityGate {
	quality := QualityGate{
		Completion:        "not_done",
		VerificationLevel: "none",
		Confidence:        "low",
		Reasons:           []string{},
	}
	if decision.Decision != "done" {
		quality.Reasons = append(quality.Reasons, "run ended with task_state "+firstNonEmpty(decision.Decision, result.TaskState, "unknown"))
		return quality
	}

	hasDoneWhen := len(detail.DoneWhen) > 0
	hasAcceptanceCommands := len(cfg.Acceptance.Commands) > 0
	finishedAcceptance := terminalPhase.Name == "acceptance" && result.TaskState == "done"
	compilerFallback := detailHasCompilerFallback(detail)
	openItems := significantHandoffItems(handoffSectionItems(handoff, "Open Items"))
	risks := significantHandoffItems(handoffSectionItems(handoff, "Risks"))
	handoffConfidence := handoffConfidence(handoff)
	hasQualityWarnings := hasWarningsWithAnyPrefix(status.Warnings,
		"ai handoff fallback",
		"router fallback",
		"phase ",
		"quality gate:",
		"loop guard:",
		"prompt budget:",
	)

	switch {
	case finishedAcceptance && hasAcceptanceCommands && hasDoneWhen:
		quality.VerificationLevel = "strong"
		quality.Reasons = append(quality.Reasons, "done_when criteria were present and acceptance commands passed")
	case finishedAcceptance && hasAcceptanceCommands:
		quality.VerificationLevel = "medium"
		quality.Reasons = append(quality.Reasons, "acceptance commands passed, but done_when criteria were not provided")
	case hasDoneWhen:
		quality.VerificationLevel = "weak"
		quality.Reasons = append(quality.Reasons, "done_when criteria were present, but no automatic acceptance transcript proved the final state")
	default:
		quality.VerificationLevel = "none"
		quality.Reasons = append(quality.Reasons, "no done_when criteria were available for final verification")
	}
	if !finishedAcceptance {
		quality.Reasons = append(quality.Reasons, "run did not finish through the acceptance phase")
	}
	if !hasAcceptanceCommands {
		quality.Reasons = append(quality.Reasons, "acceptance commands were not configured")
	}
	if compilerFallback {
		quality.Reasons = append(quality.Reasons, "request compiler fallback was used")
	}
	if len(openItems) > 0 {
		quality.OpenItems = openItems
		quality.Reasons = append(quality.Reasons, "handoff still lists open items")
	}
	if len(risks) > 0 {
		quality.Risks = risks
		quality.Reasons = append(quality.Reasons, "handoff still lists risks")
	}
	if handoffConfidence == "low" {
		quality.Reasons = append(quality.Reasons, "latest handoff confidence is low")
	}
	if hasQualityWarnings {
		quality.Reasons = append(quality.Reasons, "runtime warnings may affect confidence")
	}

	switch {
	case quality.VerificationLevel == "strong" && !compilerFallback && len(openItems) == 0 && len(risks) == 0 && handoffConfidence != "low" && !hasQualityWarnings:
		quality.Completion = "done_verified"
		quality.Confidence = "high"
	case len(openItems) > 0 || len(risks) > 0 || handoffConfidence == "low" || hasQualityWarnings:
		quality.Completion = "done_with_risks"
		quality.Confidence = "low"
	default:
		quality.Completion = "done_unverified"
		quality.Confidence = "medium"
	}
	quality.Reasons = dedupe(quality.Reasons)
	return quality
}

func qualityWarnings(quality QualityGate) []string {
	if quality.Completion == "" || quality.Completion == "done_verified" {
		return nil
	}
	return []string{fmt.Sprintf("quality gate: completion=%s verification_level=%s confidence=%s", quality.Completion, quality.VerificationLevel, quality.Confidence)}
}

func detailHasCompilerFallback(detail request.Detail) bool {
	for _, note := range detail.Notes {
		if strings.HasPrefix(strings.TrimSpace(note), "compiler unavailable:") {
			return true
		}
	}
	return false
}

func handoffConfidence(handoff string) string {
	for _, line := range strings.Split(handoff, "\n") {
		line = strings.ToLower(strings.TrimSpace(line))
		if !strings.HasPrefix(line, "- confidence:") {
			continue
		}
		line = strings.TrimPrefix(line, "- confidence:")
		line = strings.Trim(strings.TrimSpace(line), "`")
		switch line {
		case "high", "medium", "low":
			return line
		}
	}
	return ""
}

func handoffSectionItems(handoff, title string) []string {
	lines := strings.Split(handoff, "\n")
	heading := "## " + title
	inSection := false
	var out []string
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "## ") {
			inSection = trimmed == heading
			continue
		}
		if !inSection {
			continue
		}
		if item, ok := handoffBulletItem(trimmed); ok {
			out = append(out, item)
		}
	}
	return trimNonEmpty(out)
}

func handoffBulletItem(line string) (string, bool) {
	trimmed := strings.TrimSpace(line)
	switch {
	case strings.HasPrefix(trimmed, "- "):
		return strings.TrimSpace(trimmed[2:]), true
	case strings.HasPrefix(trimmed, "* "):
		return strings.TrimSpace(trimmed[2:]), true
	default:
		return "", false
	}
}

func significantHandoffItems(items []string) []string {
	var out []string
	for _, item := range trimNonEmpty(items) {
		normalized := strings.ToLower(strings.Join(strings.Fields(item), " "))
		switch normalized {
		case "none", "none stated", "no risks", "no open items":
			continue
		default:
			out = append(out, item)
		}
	}
	return out
}

func hasWarningsWithAnyPrefix(warnings []string, prefixes ...string) bool {
	for _, warning := range warnings {
		warning = strings.TrimSpace(warning)
		for _, prefix := range prefixes {
			if strings.HasPrefix(warning, prefix) {
				return true
			}
		}
	}
	return false
}

func phaseLoopSignature(phaseCfg config.PhaseConfig, result FinalResult, gitSummary string) string {
	parts := []string{
		phaseCfg.Name,
		result.TaskState,
		result.Verdict,
		normalizeSignatureText(gitSummary),
	}
	for _, criterion := range result.VerifiedCriteria {
		parts = append(parts, normalizeSignatureText(criterion.Criterion), fmt.Sprintf("%t", criterion.Met), normalizeSignatureText(criterion.Evidence))
	}
	for _, issue := range result.Issues {
		parts = append(parts, normalizeSignatureText(issue.ID), normalizeSignatureText(issue.Severity), normalizeSignatureText(issue.File), normalizeSignatureText(issue.Description))
	}
	return strings.Join(parts, "|")
}

func normalizeSignatureText(value string) string {
	return strings.ToLower(strings.Join(strings.Fields(strings.TrimSpace(value)), " "))
}

func writeLessons(paths layout.Layout, detail request.Detail, status Status, quality QualityGate, result FinalResult) error {
	lines := []string{
		"# Lessons",
		"",
		"## Outcome",
		"- completion: `" + quality.Completion + "`",
		"- verification_level: `" + quality.VerificationLevel + "`",
		"- confidence: `" + quality.Confidence + "`",
		"- task_state: `" + firstNonEmpty(result.TaskState, status.TaskState, "unknown") + "`",
	}
	if strings.TrimSpace(detail.Goal) != "" {
		lines = append(lines, "- goal: "+detail.Goal)
	}
	if len(quality.Reasons) > 0 {
		lines = append(lines, "", "## Quality Reasons")
		for _, reason := range quality.Reasons {
			lines = append(lines, "- "+reason)
		}
	}
	if len(quality.OpenItems) > 0 {
		lines = append(lines, "", "## Carry Forward Open Items")
		for _, item := range quality.OpenItems {
			lines = append(lines, "- "+item)
		}
	}
	if len(quality.Risks) > 0 {
		lines = append(lines, "", "## Carry Forward Risks")
		for _, risk := range quality.Risks {
			lines = append(lines, "- "+risk)
		}
	}
	if len(status.Warnings) > 0 {
		lines = append(lines, "", "## Runtime Warnings")
		for _, warning := range dedupe(status.Warnings) {
			lines = append(lines, "- "+warning)
		}
	}
	lines = append(lines, "", "## Next Run Hints")
	switch quality.Completion {
	case "done_verified":
		lines = append(lines, "- Reuse the same acceptance shape when the request is similar.")
	case "done_with_risks":
		lines = append(lines, "- Start by checking the open items and risks above before making new changes.")
	default:
		lines = append(lines, "- Add explicit done_when criteria and acceptance commands when practical.")
	}
	return writeRuntimeFile(paths.LessonsPath, []byte(strings.TrimSpace(strings.Join(lines, "\n"))+"\n"))
}

func readLatestHandoff(paths layout.Layout) string {
	data, err := os.ReadFile(paths.HandoffPath)
	if err != nil {
		return ""
	}
	return truncatePromptArtifact(string(data))
}

func readWorkspaceProfile(paths layout.Layout) string {
	workspaceRoot := filepath.Dir(paths.StoreRoot)
	candidates := []struct {
		label string
		path  string
	}{
		{label: ".orxtr2/profile.md", path: filepath.Join(paths.StoreRoot, "profile.md")},
		{label: "AGENTS.md", path: filepath.Join(workspaceRoot, "AGENTS.md")},
	}
	var sections []string
	for _, candidate := range candidates {
		data, err := os.ReadFile(candidate.path)
		if err != nil {
			continue
		}
		body := strings.TrimSpace(truncatePromptArtifact(string(data)))
		if body == "" {
			continue
		}
		sections = append(sections, "### "+candidate.label+"\n"+body)
	}
	return strings.TrimSpace(strings.Join(sections, "\n\n"))
}

func trimNonEmpty(items []string) []string {
	var out []string
	for _, item := range items {
		item = strings.TrimSpace(item)
		if item != "" {
			out = append(out, item)
		}
	}
	return out
}

func prettyJSON(value any) string {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return "[]"
	}
	return string(data)
}

const aiHandoffSchema = `{"type":"object","additionalProperties":false,"properties":{"completed":{"type":"array","items":{"type":"string"}},"evidence":{"type":"array","items":{"type":"string"}},"changed_files":{"type":"array","items":{"type":"string"}},"open_items":{"type":"array","items":{"type":"string"}},"risks":{"type":"array","items":{"type":"string"}},"next_phase_focus":{"type":"string"},"confidence":{"type":"string","enum":["high","medium","low"]}},"required":["completed","evidence","changed_files","open_items","risks","next_phase_focus","confidence"]}`

func readPriorArtifact(paths layout.Layout, status Status, artifactName string) string {
	for i := len(status.CompletedPhases) - 1; i >= 0; i-- {
		phaseName := status.CompletedPhases[i]
		if body, err := readArtifactForPhase(paths, status, phaseName, artifactName); err == nil {
			return body
		}
	}
	return ""
}

func lastCompletedPhase(status Status) string {
	if len(status.CompletedPhases) == 0 {
		return ""
	}
	return status.CompletedPhases[len(status.CompletedPhases)-1]
}

func lastCompletedInspectPhase(status Status) string {
	name := lastCompletedPhase(status)
	if !isInspectPhaseName(name) {
		return ""
	}
	return name
}

func inspectOutputFileName(phaseName string) string {
	switch phaseName {
	case "inspect":
		return "inspect.md"
	case "inspect2":
		return "inspect2.md"
	default:
		return ""
	}
}

func readArtifactForPhase(paths layout.Layout, status Status, phaseName, artifactName string) (string, error) {
	for i := len(status.CompletedPhases) - 1; i >= 0; i-- {
		if status.CompletedPhases[i] != phaseName {
			continue
		}
		artifactPath := filepath.Join(paths.PhaseDir(i+1, phaseName), artifactName)
		data, err := os.ReadFile(artifactPath)
		if err != nil {
			return "", err
		}
		return truncatePromptArtifact(string(data)), nil
	}
	return "", fmt.Errorf("artifact %q not found for phase %q", artifactName, phaseName)
}

func readPhaseResult(paths layout.Layout, status Status, phaseName string) (FinalResult, error) {
	for i := len(status.CompletedPhases) - 1; i >= 0; i-- {
		if status.CompletedPhases[i] != phaseName {
			continue
		}
		resultPath := filepath.Join(paths.PhaseDir(i+1, phaseName), "result.json")
		data, err := os.ReadFile(resultPath)
		if err != nil {
			return FinalResult{}, err
		}
		var result FinalResult
		if err := json.Unmarshal(data, &result); err != nil {
			return FinalResult{}, err
		}
		return result, nil
	}
	return FinalResult{}, fmt.Errorf("phase result not found for %q", phaseName)
}

func truncatePromptArtifact(body string) string {
	if len(body) <= maxPromptArtifactBytes {
		return body
	}
	return body[:maxPromptArtifactBytes] + "\n...(truncated)"
}

func latestReviewContext(paths layout.Layout, status Status) (*priorReviewContext, error) {
	if len(status.CompletedPhases) == 0 {
		return nil, nil
	}
	i := len(status.CompletedPhases) - 1
	name := status.CompletedPhases[i]
	if !isReviewPhaseName(name) {
		return nil, nil
	}
	resultPath := filepath.Join(paths.PhaseDir(i+1, name), "result.json")
	data, err := os.ReadFile(resultPath)
	if err != nil {
		return nil, err
	}
	var result FinalResult
	if err := json.Unmarshal(data, &result); err != nil {
		return nil, err
	}
	return &priorReviewContext{PhaseName: name, Result: result}, nil
}

func materializeArtifacts(phaseDir, outputFile string, artifacts map[string]string) ([]string, error) {
	if err := os.MkdirAll(phaseDir, layout.RuntimeDirMode); err != nil {
		return nil, err
	}
	if err := os.Chmod(phaseDir, layout.RuntimeDirMode); err != nil {
		return nil, err
	}
	type artifactFile struct {
		name string
		body string
	}
	files := make([]artifactFile, 0, len(artifacts))
	seen := map[string]struct{}{}
	for name := range artifacts {
		cleanName, ok := cleanArtifactName(name)
		if !ok {
			return nil, fmt.Errorf("artifact name %q must be a plain file name", name)
		}
		if _, ok := seen[cleanName]; ok {
			return nil, fmt.Errorf("duplicate artifact file name %q", cleanName)
		}
		seen[cleanName] = struct{}{}
		files = append(files, artifactFile{name: cleanName, body: artifacts[name]})
	}
	if strings.TrimSpace(outputFile) != "" {
		required := strings.TrimSpace(outputFile)
		if _, ok := seen[required]; !ok {
			return nil, fmt.Errorf("phase output is missing required artifact %q", required)
		}
	}
	if len(files) == 0 {
		return nil, nil
	}
	sort.Slice(files, func(i, j int) bool { return files[i].name < files[j].name })
	paths := make([]string, 0, len(files))
	for _, file := range files {
		path := filepath.Join(phaseDir, file.name)
		if err := writeRuntimeFile(path, []byte(file.body)); err != nil {
			return nil, err
		}
		paths = append(paths, path)
	}
	return paths, nil
}

func writeRuntimeFile(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), layout.RuntimeDirMode); err != nil {
		return err
	}
	if err := os.Chmod(filepath.Dir(path), layout.RuntimeDirMode); err != nil {
		return err
	}
	if err := os.WriteFile(path, data, layout.RuntimeFileMode); err != nil {
		return err
	}
	return os.Chmod(path, layout.RuntimeFileMode)
}

func cleanArtifactName(name string) (string, bool) {
	name = strings.TrimSpace(name)
	if name == "" || name == "." || name == ".." {
		return "", false
	}
	if strings.ContainsAny(name, `/\`) {
		return "", false
	}
	if filepath.Base(name) != name {
		return "", false
	}
	return name, true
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

func (r Runtime) trace(paths layout.Layout, status *Status, event TraceEvent) {
	if err := r.appendTrace(paths, event); err != nil && status != nil {
		status.Warnings = append(status.Warnings, "trace write failed: "+err.Error())
	}
}

func (r Runtime) appendTrace(paths layout.Layout, event TraceEvent) error {
	event.Event = strings.TrimSpace(event.Event)
	if event.Event == "" {
		return nil
	}
	event.Version = 1
	if strings.TrimSpace(event.At) == "" {
		event.At = r.now().Format(time.RFC3339)
	}
	if err := os.MkdirAll(filepath.Dir(paths.TracePath), layout.RuntimeDirMode); err != nil {
		return err
	}
	if err := os.Chmod(filepath.Dir(paths.TracePath), layout.RuntimeDirMode); err != nil {
		return err
	}
	data, err := json.Marshal(event)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(paths.TracePath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, layout.RuntimeFileMode)
	if err != nil {
		return err
	}
	defer func() {
		_ = f.Close()
	}()
	if err := f.Chmod(layout.RuntimeFileMode); err != nil {
		return err
	}
	if _, err := f.Write(append(data, '\n')); err != nil {
		return err
	}
	return nil
}

func newRunID(now time.Time) string {
	var suffix [2]byte
	if _, err := cryptorand.Read(suffix[:]); err == nil {
		return fmt.Sprintf("%s-%02x%02x", now.UTC().Format("20060102T150405"), suffix[0], suffix[1])
	}
	return fmt.Sprintf("%s-%04x", now.UTC().Format("20060102T150405"), uint16(now.UTC().UnixNano()))
}

func writePhaseDiagnostic(paths layout.Layout, phaseDir string, step int, phaseCfg config.PhaseConfig, runErr error) (string, error) {
	var phaseErr *phaseRunError
	if !errors.As(runErr, &phaseErr) || phaseErr == nil {
		return "", nil
	}
	diagnosticPath := filepath.Join(phaseDir, "diagnostic.json")
	payload := map[string]any{
		"phase":    phaseCfg.Name,
		"mode":     phaseCfg.Mode,
		"error":    runErr.Error(),
		"primary":  phaseAttemptDiagnostic(config.ModelConfig{Provider: phaseCfg.Provider, Model: phaseCfg.Model, Effort: phaseCfg.Effort}, phaseErr.PrimaryErr),
		"fallback": nil,
	}
	if phaseCfg.Fallback != nil && phaseErr.FallbackErr != nil {
		payload["fallback"] = phaseAttemptDiagnostic(*phaseCfg.Fallback, phaseErr.FallbackErr)
	}
	if err := paths.WriteJSON(diagnosticPath, payload); err != nil {
		return "", err
	}
	relativePath := filepath.Join(".orxtr2", "current", "phases", fmt.Sprintf("%02d-%s", step, phaseCfg.Name), "diagnostic.json")
	return fmt.Sprintf("phase %s provider failed; see %s", phaseCfg.Name, relativePath), nil
}

func phaseAttemptDiagnostic(modelCfg config.ModelConfig, runErr error) map[string]any {
	info := map[string]any{
		"provider": modelCfg.Provider,
		"model":    modelCfg.Model,
		"effort":   modelCfg.Effort,
	}
	if runErr == nil {
		return info
	}
	var structured diagnosticProvider
	if errors.As(runErr, &structured) {
		for key, value := range structured.DiagnosticInfo() {
			if strings.TrimSpace(key) == "" || value == nil {
				continue
			}
			info[key] = value
		}
		return info
	}
	info["error"] = runErr.Error()
	return info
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

func (r Runtime) exportRunContext(ctx context.Context, opts RunOptions, paths layout.Layout, status Status, detail request.Detail, executionRoot, branch, head string, result FinalResult) error {
	if strings.TrimSpace(opts.OutputContextPath) == "" {
		return nil
	}
	runContext, err := r.buildRunContext(ctx, paths, status, detail, opts.Workspace.Root, executionRoot, branch, head, result)
	if err != nil {
		return err
	}
	return runctx.Save(opts.OutputContextPath, runContext)
}

func (r Runtime) buildRunContext(ctx context.Context, paths layout.Layout, status Status, detail request.Detail, workspaceRoot, executionRoot, branch, head string, result FinalResult) (runctx.Context, error) {
	latestResult, err := loadLatestPhaseResult(status)
	if err != nil {
		return runctx.Context{}, err
	}
	inputs, err := loadInputsRecord(paths.InputsPath)
	if err != nil {
		return runctx.Context{}, err
	}
	handoffMD, err := readOptionalFile(paths.HandoffPath)
	if err != nil {
		return runctx.Context{}, err
	}
	return runctx.Context{
		Version: 1,
		Kind:    "orxtr2/run-context",
		SourceRun: runctx.SourceRun{
			RunID:         runIDFromDir(paths.CurrentRoot),
			RunDir:        paths.CurrentRoot,
			WorkspaceRoot: workspaceRoot,
			ExecutionRoot: executionRoot,
			Branch:        branch,
			Head:          head,
		},
		Request: runctx.RequestSummary{
			Goal:        detail.Goal,
			Tasks:       append([]string(nil), detail.Tasks...),
			DoneWhen:    append([]string(nil), detail.DoneWhen...),
			Constraints: requestConstraints(detail),
		},
		Outcome: runctx.Outcome{
			TaskState:  result.TaskState,
			Verdict:    result.Verdict,
			SummaryMD:  result.SummaryMD,
			NextAction: result.NextAction,
			Questions:  append([]string(nil), result.Questions...),
			Warnings:   append([]string(nil), result.Warnings...),
			Quality:    qualityForContext(status.Quality),
		},
		Carryover: runctx.Carryover{
			HandoffMD:         strings.TrimSpace(handoffMD),
			LatestPhase:       lastCompletedPhase(status),
			ChangedFiles:      gitChangedFiles(ctx, executionRoot),
			GitDiffStat:       gitDiffStat(ctx, executionRoot),
			ArtifactRefs:      inputs.Artifacts,
			OutstandingIssues: outstandingIssuesForContext(latestResult.Issues),
			AddressedIssues:   addressedIssuesForContext(latestResult.AddressedIssues),
			VerifiedCriteria:  verifiedCriteriaForContext(latestResult.VerifiedCriteria),
		},
	}, nil
}

func qualityForContext(quality *QualityGate) *runctx.Quality {
	if quality == nil {
		return nil
	}
	return &runctx.Quality{
		Completion:        quality.Completion,
		VerificationLevel: quality.VerificationLevel,
		Confidence:        quality.Confidence,
		Reasons:           append([]string(nil), quality.Reasons...),
		OpenItems:         append([]string(nil), quality.OpenItems...),
		Risks:             append([]string(nil), quality.Risks...),
	}
}

func requestConstraints(detail request.Detail) []string {
	constraints := make([]string, 0, len(detail.Constraints.Required)+len(detail.Constraints.Forbidden))
	for _, item := range detail.Constraints.Required {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		constraints = append(constraints, item)
	}
	for _, item := range detail.Constraints.Forbidden {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		constraints = append(constraints, "forbidden: "+item)
	}
	return constraints
}

func runIDFromDir(runDir string) string {
	name := filepath.Base(filepath.Clean(runDir))
	if strings.HasPrefix(name, "run-") {
		return strings.TrimPrefix(name, "run-")
	}
	return name
}

func gitChangedFiles(ctx context.Context, executionRoot string) []string {
	commands := [][]string{
		{"diff", "--name-only", "--no-ext-diff", "--minimal"},
		{"diff", "--name-only", "--cached", "--no-ext-diff", "--minimal"},
		{"ls-files", "--others", "--exclude-standard"},
	}
	seen := map[string]struct{}{}
	var files []string
	for _, args := range commands {
		out := gitCommandOutput(ctx, executionRoot, args...)
		if out == "" {
			continue
		}
		for _, line := range strings.Split(out, "\n") {
			line = strings.TrimSpace(line)
			if line == "" {
				continue
			}
			if _, ok := seen[line]; ok {
				continue
			}
			if strings.HasPrefix(line, ".orxtr2/") || strings.HasPrefix(line, ".orxtr2\\") {
				continue
			}
			seen[line] = struct{}{}
			files = append(files, line)
		}
	}
	sort.Strings(files)
	return files
}

func loadLatestPhaseResult(status Status) (FinalResult, error) {
	if strings.TrimSpace(status.LastResultPath) == "" {
		return FinalResult{}, nil
	}
	data, err := os.ReadFile(status.LastResultPath)
	if err != nil {
		if os.IsNotExist(err) {
			return FinalResult{}, nil
		}
		return FinalResult{}, err
	}
	var result FinalResult
	if err := json.Unmarshal(data, &result); err != nil {
		return FinalResult{}, err
	}
	return result, nil
}

func loadInputsRecord(path string) (InputsRecord, error) {
	if strings.TrimSpace(path) == "" {
		return InputsRecord{}, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return InputsRecord{}, nil
		}
		return InputsRecord{}, err
	}
	var record InputsRecord
	if err := json.Unmarshal(data, &record); err != nil {
		return InputsRecord{}, err
	}
	return record, nil
}

func readOptionalFile(path string) (string, error) {
	if strings.TrimSpace(path) == "" {
		return "", nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return "", nil
		}
		return "", err
	}
	return string(data), nil
}

func outstandingIssuesForContext(issues []ReviewIssue) []runctx.OutstandingIssue {
	if len(issues) == 0 {
		return nil
	}
	out := make([]runctx.OutstandingIssue, 0, len(issues))
	for _, issue := range issues {
		out = append(out, runctx.OutstandingIssue{
			ID:          issue.ID,
			Severity:    issue.Severity,
			Description: issue.Description,
		})
	}
	return out
}

func addressedIssuesForContext(issues []IssueResolution) []runctx.AddressedIssue {
	if len(issues) == 0 {
		return nil
	}
	out := make([]runctx.AddressedIssue, 0, len(issues))
	for _, issue := range issues {
		out = append(out, runctx.AddressedIssue{
			ID:          issue.ID,
			Resolution:  issue.Resolution,
			Description: issue.Description,
		})
	}
	return out
}

func verifiedCriteriaForContext(items []CriterionCheck) []runctx.VerifiedCriterion {
	if len(items) == 0 {
		return nil
	}
	out := make([]runctx.VerifiedCriterion, 0, len(items))
	for _, item := range items {
		out = append(out, runctx.VerifiedCriterion{
			Criterion: item.Criterion,
			Met:       item.Met,
			Evidence:  item.Evidence,
		})
	}
	return out
}

func gitDiffStat(ctx context.Context, executionRoot string) string {
	var parts []string
	if unstaged := gitCommandOutput(ctx, executionRoot, "diff", "--stat", "--no-ext-diff", "--minimal"); unstaged != "" {
		parts = append(parts, "== unstaged diff --stat ==\n"+unstaged)
	}
	if staged := gitCommandOutput(ctx, executionRoot, "diff", "--cached", "--stat", "--no-ext-diff", "--minimal"); staged != "" {
		parts = append(parts, "== staged diff --stat ==\n"+staged)
	}
	if untracked := gitUntrackedFiles(ctx, executionRoot); len(untracked) > 0 {
		parts = append(parts, "== untracked files ==\n"+strings.Join(untracked, "\n"))
	}
	return strings.TrimSpace(strings.Join(parts, "\n\n"))
}

const inspectDiffBudgetBytes = 24 * 1024

func gitWorkingTreeContext(ctx context.Context, executionRoot string, includeDiff bool) string {
	stat := gitDiffStat(ctx, executionRoot)
	if !includeDiff {
		return stat
	}
	diff := gitBoundedDiff(ctx, executionRoot, inspectDiffBudgetBytes)
	switch {
	case strings.TrimSpace(stat) == "" && strings.TrimSpace(diff) == "":
		return ""
	case strings.TrimSpace(stat) == "":
		return diff
	case strings.TrimSpace(diff) == "":
		return stat
	default:
		return strings.TrimSpace("== diff --stat ==\n" + stat + "\n\n== bounded diff ==\n" + diff)
	}
}

func gitBoundedDiff(ctx context.Context, executionRoot string, budget int) string {
	chunks := gitDiffChunks(ctx, executionRoot)
	if len(chunks) == 0 || budget <= 0 {
		return ""
	}
	var included []string
	var omitted []string
	used := 0
	for _, chunkInfo := range chunks {
		chunk := strings.TrimSpace(chunkInfo.Body)
		if chunk == "" {
			continue
		}
		chunkSize := len(chunk)
		if chunkSize <= budget-used {
			included = append(included, chunk)
			used += chunkSize
		} else {
			omitted = append(omitted, chunkInfo.Name)
		}
	}
	if len(included) == 0 && len(omitted) == 0 {
		return ""
	}
	var parts []string
	if len(included) > 0 {
		parts = append(parts, strings.Join(included, "\n\n"))
	}
	if len(omitted) > 0 {
		parts = append(parts, "omitted files: "+strings.Join(omitted, ", "))
	}
	return strings.TrimSpace(strings.Join(parts, "\n\n"))
}

type gitDiffChunk struct {
	Name string
	Body string
}

func gitDiffChunks(ctx context.Context, executionRoot string) []gitDiffChunk {
	var chunks []gitDiffChunk
	for _, file := range gitTrackedFiles(ctx, executionRoot, false) {
		if diff := strings.TrimSpace(gitDiffForFile(ctx, executionRoot, file, false)); diff != "" {
			chunks = append(chunks, gitDiffChunk{Name: file + " (unstaged)", Body: "== unstaged " + file + " ==\n" + diff})
		}
	}
	for _, file := range gitTrackedFiles(ctx, executionRoot, true) {
		if diff := strings.TrimSpace(gitDiffForFile(ctx, executionRoot, file, true)); diff != "" {
			chunks = append(chunks, gitDiffChunk{Name: file + " (staged)", Body: "== staged " + file + " ==\n" + diff})
		}
	}
	for _, file := range gitUntrackedFiles(ctx, executionRoot) {
		if snippet := strings.TrimSpace(untrackedFileSnippet(executionRoot, file)); snippet != "" {
			chunks = append(chunks, gitDiffChunk{Name: file + " (untracked)", Body: "== untracked " + file + " ==\n" + snippet})
		}
	}
	return chunks
}

func gitTrackedFiles(ctx context.Context, executionRoot string, cached bool) []string {
	args := []string{"diff", "--name-only", "--no-ext-diff", "--minimal"}
	if cached {
		args = append(args, "--cached")
	}
	return filterRuntimeGitPaths(gitLines(ctx, executionRoot, args...))
}

func gitUntrackedFiles(ctx context.Context, executionRoot string) []string {
	return filterRuntimeGitPaths(gitLines(ctx, executionRoot, "ls-files", "--others", "--exclude-standard"))
}

func filterRuntimeGitPaths(files []string) []string {
	if len(files) == 0 {
		return nil
	}
	out := make([]string, 0, len(files))
	for _, file := range files {
		slashPath := strings.Trim(strings.TrimSpace(filepath.ToSlash(file)), "/")
		if slashPath == ".orxtr" || slashPath == ".orxtr2" || strings.HasPrefix(slashPath, ".orxtr/") || strings.HasPrefix(slashPath, ".orxtr2/") {
			continue
		}
		out = append(out, file)
	}
	return out
}

func gitLines(ctx context.Context, executionRoot string, args ...string) []string {
	out := gitCommandOutput(ctx, executionRoot, args...)
	if out == "" {
		return nil
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	var files []string
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		files = append(files, line)
	}
	return files
}

func gitCommandOutput(ctx context.Context, executionRoot string, args ...string) string {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = executionRoot
	out, err := cmd.CombinedOutput()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func gitDiffForFile(ctx context.Context, executionRoot, file string, cached bool) string {
	args := []string{"diff", "--no-ext-diff", "--minimal"}
	if cached {
		args = append(args, "--cached")
	}
	args = append(args, "--", file)
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = executionRoot
	out, err := cmd.CombinedOutput()
	if err != nil {
		return ""
	}
	return string(out)
}

const maxUntrackedSnippetBytes = 1024

func untrackedFileSnippet(executionRoot, file string) string {
	path := filepath.Join(executionRoot, filepath.FromSlash(file))
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer func() {
		_ = f.Close()
	}()
	// Read only the bytes we need plus one extra to detect truncation.
	buf := make([]byte, maxUntrackedSnippetBytes+1)
	n, err := io.ReadFull(f, buf)
	if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
		return ""
	}
	data := buf[:n]
	if bytes.IndexByte(data, 0) >= 0 {
		// Binary file — report size from stat instead of reading everything.
		fi, serr := f.Stat()
		if serr != nil {
			return "(binary file)"
		}
		return fmt.Sprintf("(binary file, %d bytes)", fi.Size())
	}
	if n > maxUntrackedSnippetBytes {
		data = append(data[:maxUntrackedSnippetBytes], []byte("\n...(truncated)")...)
	}
	return string(data)
}

type phaseResultContract struct {
	Required         []string
	Allowed          map[string]struct{}
	ArrayFields      map[string]map[string]struct{}
	ArrayRequired    map[string][]string
	RequiredArtifact string
	ValidTaskState   map[string]struct{}
	ValidVerdict     map[string]struct{}
}

func decodeAndValidatePhaseResult(raw []byte, phaseCfg config.PhaseConfig, hasDoneWhen bool) (FinalResult, error) {
	contract := phaseResultContractFor(phaseCfg, hasDoneWhen)
	var top map[string]json.RawMessage
	if err := json.Unmarshal(raw, &top); err != nil {
		return FinalResult{}, err
	}
	for key := range top {
		if _, ok := contract.Allowed[key]; !ok {
			return FinalResult{}, fmt.Errorf("phase %s returned unexpected field %q", phaseCfg.Name, key)
		}
	}
	for _, key := range contract.Required {
		if _, ok := top[key]; !ok {
			return FinalResult{}, fmt.Errorf("phase %s is missing required field %q", phaseCfg.Name, key)
		}
	}
	if contract.RequiredArtifact != "" {
		rawArtifacts, ok := top["artifacts"]
		if !ok {
			return FinalResult{}, fmt.Errorf("phase %s is missing required artifact %q in artifacts", phaseCfg.Name, contract.RequiredArtifact)
		}
		var artifacts map[string]string
		if err := json.Unmarshal(rawArtifacts, &artifacts); err != nil {
			return FinalResult{}, fmt.Errorf("phase %s artifacts field is invalid: %w", phaseCfg.Name, err)
		}
		found := false
		for name := range artifacts {
			if filepath.Base(name) == contract.RequiredArtifact {
				found = true
				break
			}
		}
		if !found {
			return FinalResult{}, fmt.Errorf("phase %s is missing required artifact %q in artifacts", phaseCfg.Name, contract.RequiredArtifact)
		}
	}
	for field, allowed := range contract.ArrayFields {
		rawField, ok := top[field]
		if !ok {
			continue
		}
		var items []map[string]json.RawMessage
		if err := json.Unmarshal(rawField, &items); err != nil {
			return FinalResult{}, fmt.Errorf("phase %s field %q is invalid: %w", phaseCfg.Name, field, err)
		}
		for i, item := range items {
			for key := range item {
				if _, ok := allowed[key]; !ok {
					return FinalResult{}, fmt.Errorf("phase %s field %q item %d returned unexpected key %q", phaseCfg.Name, field, i, key)
				}
			}
			for _, key := range contract.ArrayRequired[field] {
				if _, ok := item[key]; !ok {
					return FinalResult{}, fmt.Errorf("phase %s field %q item %d is missing required key %q", phaseCfg.Name, field, i, key)
				}
			}
		}
	}
	var result FinalResult
	if err := json.Unmarshal(raw, &result); err != nil {
		return FinalResult{}, err
	}
	if _, ok := contract.ValidTaskState[result.TaskState]; !ok {
		return FinalResult{}, fmt.Errorf("phase %s returned invalid task_state %q", phaseCfg.Name, result.TaskState)
	}
	if _, ok := contract.ValidVerdict[result.Verdict]; !ok {
		return FinalResult{}, fmt.Errorf("phase %s returned invalid verdict %q", phaseCfg.Name, result.Verdict)
	}
	return result, nil
}

func phaseResultContractFor(phaseCfg config.PhaseConfig, hasDoneWhen bool) phaseResultContract {
	allowed := map[string]struct{}{
		"task_state":  {},
		"verdict":     {},
		"summary_md":  {},
		"next_action": {},
		"questions":   {},
		"warnings":    {},
		"artifacts":   {},
	}
	required := []string{"task_state", "verdict", "summary_md", "next_action", "questions", "warnings"}
	arrayFields := map[string]map[string]struct{}{}
	arrayRequired := map[string][]string{}
	requiredArtifact := strings.TrimSpace(filepath.Base(phaseCfg.OutputFile))
	if (isVerificationPhaseName(phaseCfg.Name) && hasDoneWhen) || isInspectPhaseName(phaseCfg.Name) {
		allowed["verified_criteria"] = struct{}{}
		required = append(required, "verified_criteria")
		arrayFields["verified_criteria"] = map[string]struct{}{"criterion": {}, "met": {}, "evidence": {}}
		arrayRequired["verified_criteria"] = []string{"criterion", "met", "evidence"}
	}
	if isReviewPhaseName(phaseCfg.Name) || isInspectPhaseName(phaseCfg.Name) {
		allowed["issues"] = struct{}{}
		required = append(required, "issues")
		arrayFields["issues"] = map[string]struct{}{"id": {}, "severity": {}, "file": {}, "line": {}, "excerpt": {}, "description": {}}
		arrayRequired["issues"] = []string{"id", "severity", "file", "line", "excerpt", "description"}
	}
	if isFixPhaseName(phaseCfg.Name) || isInspectPhaseName(phaseCfg.Name) {
		allowed["addressed_issues"] = struct{}{}
		required = append(required, "addressed_issues")
		arrayFields["addressed_issues"] = map[string]struct{}{"id": {}, "resolution": {}, "description": {}}
		arrayRequired["addressed_issues"] = []string{"id", "resolution", "description"}
	}
	return phaseResultContract{
		Required:         required,
		Allowed:          allowed,
		ArrayFields:      arrayFields,
		ArrayRequired:    arrayRequired,
		RequiredArtifact: requiredArtifact,
		ValidTaskState:   map[string]struct{}{"done": {}, "needs_input": {}, "blocked": {}, "retryable_error": {}},
		ValidVerdict:     map[string]struct{}{"": {}, "clean": {}, "issues_found": {}, "partial": {}},
	}
}

func validatePhaseResult(phaseCfg config.PhaseConfig, detail request.Detail, result *FinalResult, latestReview *priorReviewContext) ([]string, bool) {
	if result.TaskState != "done" {
		return nil, false
	}
	var warnings []string
	shouldRetry := false
	downgradeToPartial := func(msg string) {
		warnings = append(warnings, msg)
		if strings.TrimSpace(result.Verdict) == "clean" {
			result.Verdict = "partial"
			warnings = append(warnings, fmt.Sprintf("phase %s verdict downgraded from clean to partial", phaseCfg.Name))
		}
	}
	if isVerificationPhaseName(phaseCfg.Name) && len(detail.DoneWhen) > 0 {
		if len(result.VerifiedCriteria) != len(detail.DoneWhen) {
			downgradeToPartial(fmt.Sprintf("phase %s returned %d verified_criteria but %d done_when items exist", phaseCfg.Name, len(result.VerifiedCriteria), len(detail.DoneWhen)))
		} else {
			for i, criterion := range detail.DoneWhen {
				item := result.VerifiedCriteria[i]
				if normalizeCriterionText(item.Criterion) != normalizeCriterionText(criterion) {
					downgradeToPartial(fmt.Sprintf("phase %s verified_criteria[%d] text mismatch: got %q, want %q", phaseCfg.Name, i, strings.TrimSpace(item.Criterion), strings.TrimSpace(criterion)))
				}
				if strings.TrimSpace(result.Verdict) == "clean" {
					if !item.Met {
						downgradeToPartial(fmt.Sprintf("phase %s cannot return clean when criterion %q is unmet", phaseCfg.Name, item.Criterion))
					}
					if strings.TrimSpace(item.Evidence) == "" {
						downgradeToPartial(fmt.Sprintf("phase %s cannot return clean without evidence for criterion %q", phaseCfg.Name, item.Criterion))
					}
				}
			}
		}
	}
	if isReviewPhaseName(phaseCfg.Name) && strings.TrimSpace(result.Verdict) == "issues_found" {
		if len(result.Issues) == 0 {
			warnings = append(warnings, fmt.Sprintf("phase %s returned issues_found but no structured issues; recommending retry", phaseCfg.Name))
			shouldRetry = true
		} else {
			seen := map[string]struct{}{}
			for _, issue := range result.Issues {
				if strings.TrimSpace(issue.ID) == "" || strings.TrimSpace(issue.Description) == "" || strings.TrimSpace(issue.Severity) == "" {
					warnings = append(warnings, fmt.Sprintf("phase %s returned an incomplete structured issue", phaseCfg.Name))
				}
				if _, ok := seen[issue.ID]; ok {
					warnings = append(warnings, fmt.Sprintf("phase %s returned duplicate issue id %q", phaseCfg.Name, issue.ID))
				}
				seen[issue.ID] = struct{}{}
			}
		}
	}
	if isFixPhaseName(phaseCfg.Name) && latestReview != nil && len(latestReview.Result.Issues) > 0 {
		addressed := map[string]IssueResolution{}
		for _, issue := range result.AddressedIssues {
			addressed[issue.ID] = issue
		}
		for _, issue := range latestReview.Result.Issues {
			if _, ok := addressed[issue.ID]; !ok {
				warnings = append(warnings, fmt.Sprintf("phase %s did not address upstream review issue %q", phaseCfg.Name, issue.ID))
			}
		}
	}
	return warnings, shouldRetry
}

// normalizeCriterionText strips inline Markdown decoration (backticks, bold,
// italic markers) and collapses whitespace so that cosmetic differences
// between the original done-when text and the agent's re-statement of it
// don't trigger a verdict downgrade.
func normalizeCriterionText(s string) string {
	s = strings.TrimSpace(s)
	// Strip backticks, bold (**) and italic (*/_) markers.
	s = strings.ReplaceAll(s, "`", "")
	s = strings.ReplaceAll(s, "**", "")
	s = strings.ReplaceAll(s, "*", "")
	s = strings.ReplaceAll(s, "_", "")
	// Collapse runs of whitespace to a single space.
	fields := strings.Fields(s)
	return strings.Join(fields, " ")
}

func isVerificationPhaseName(name string) bool {
	return name == "check" || isReviewPhaseName(name)
}

func isInspectPhaseName(name string) bool {
	return strings.HasPrefix(name, "inspect")
}

func isReviewPhaseName(name string) bool {
	return strings.HasPrefix(name, "review")
}

func isFixPhaseName(name string) bool {
	return strings.HasPrefix(name, "fix")
}

func optionalWorktree(info worktree.Info) *worktree.Info {
	if info == (worktree.Info{}) {
		return nil
	}
	return &info
}

func workspaceForExecutionRoot(ws workspace.Info, executionRoot string) workspace.Info {
	if strings.TrimSpace(executionRoot) == "" {
		return ws
	}
	execution := ws
	execution.Root = executionRoot
	execution.RepoRoot = executionRoot
	if strings.TrimSpace(ws.RelativeCWD) == "" {
		execution.InvocationCWD = executionRoot
		return execution
	}
	execution.InvocationCWD = filepath.Join(executionRoot, filepath.FromSlash(ws.RelativeCWD))
	return execution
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

func finalSchemaForPhase(phaseCfg config.PhaseConfig, hasDoneWhen bool) string {
	properties := map[string]any{
		"task_state":  map[string]any{"type": "string", "enum": []string{"done", "needs_input", "blocked", "retryable_error"}},
		"verdict":     map[string]any{"type": "string", "enum": []string{"", "clean", "issues_found", "partial"}},
		"summary_md":  map[string]any{"type": "string"},
		"next_action": map[string]any{"type": "string"},
		"questions":   map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
		"warnings":    map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
		"artifacts":   map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "string"}},
	}
	required := []string{"task_state", "verdict", "summary_md", "next_action", "questions", "warnings"}
	if (isVerificationPhaseName(phaseCfg.Name) && hasDoneWhen) || isInspectPhaseName(phaseCfg.Name) {
		properties["verified_criteria"] = map[string]any{
			"type": "array",
			"items": map[string]any{
				"type":                 "object",
				"additionalProperties": false,
				"properties": map[string]any{
					"criterion": map[string]any{"type": "string"},
					"met":       map[string]any{"type": "boolean"},
					"evidence":  map[string]any{"type": "string"},
				},
				"required": []string{"criterion", "met", "evidence"},
			},
		}
		required = append(required, "verified_criteria")
	}
	if isReviewPhaseName(phaseCfg.Name) || isInspectPhaseName(phaseCfg.Name) {
		properties["issues"] = map[string]any{
			"type": "array",
			"items": map[string]any{
				"type":                 "object",
				"additionalProperties": false,
				"properties": map[string]any{
					"id":          map[string]any{"type": "string"},
					"severity":    map[string]any{"type": "string"},
					"file":        map[string]any{"type": "string"},
					"line":        map[string]any{"type": "integer"},
					"excerpt":     map[string]any{"type": "string"},
					"description": map[string]any{"type": "string"},
				},
				"required": []string{"id", "severity", "file", "line", "excerpt", "description"},
			},
		}
		required = append(required, "issues")
	}
	if isFixPhaseName(phaseCfg.Name) || isInspectPhaseName(phaseCfg.Name) {
		properties["addressed_issues"] = map[string]any{
			"type": "array",
			"items": map[string]any{
				"type":                 "object",
				"additionalProperties": false,
				"properties": map[string]any{
					"id":          map[string]any{"type": "string"},
					"resolution":  map[string]any{"type": "string"},
					"description": map[string]any{"type": "string"},
				},
				"required": []string{"id", "resolution", "description"},
			},
		}
		required = append(required, "addressed_issues")
	}
	schema := map[string]any{
		"type":                 "object",
		"additionalProperties": false,
		"properties":           properties,
		"required":             required,
	}
	data, err := json.Marshal(schema)
	if err != nil {
		panic(err)
	}
	return string(data)
}
