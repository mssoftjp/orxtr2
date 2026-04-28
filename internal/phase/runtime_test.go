package phase

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mssoftjp/orxtr2/internal/config"
	"github.com/mssoftjp/orxtr2/internal/layout"
	"github.com/mssoftjp/orxtr2/internal/model"
	"github.com/mssoftjp/orxtr2/internal/provider"
	"github.com/mssoftjp/orxtr2/internal/request"
	"github.com/mssoftjp/orxtr2/internal/router"
	"github.com/mssoftjp/orxtr2/internal/runctx"
	"github.com/mssoftjp/orxtr2/internal/workspace"
)

type fakeBroker struct {
	phaseCalls    int
	routerCalls   int
	compilerCalls int
	phaseRoots    []string
	routerRoots   []string
	compilerRoots []string
}

func (f *fakeBroker) Check(context.Context, string) error { return nil }

func isHandoffCall(call model.Call) bool {
	return strings.Contains(call.SchemaJSON, `"next_phase_focus"`)
}

func handoffRaw() json.RawMessage {
	return json.RawMessage(`{"completed":["phase summarized"],"evidence":["structured result"],"changed_files":[],"open_items":[],"risks":[],"next_phase_focus":"continue with the next phase","confidence":"medium"}`)
}

func (f *fakeBroker) Run(_ context.Context, call model.Call) (json.RawMessage, error) {
	if strings.Contains(call.SchemaJSON, `"done_when"`) {
		f.compilerCalls++
		f.compilerRoots = append(f.compilerRoots, call.WorkspaceRoot)
		return json.RawMessage(`{"goal":"fallback goal","tasks":["task"],"done_when":["tests pass"],"notes":[]}`), nil
	}
	if isHandoffCall(call) {
		return handoffRaw(), nil
	}
	if strings.Contains(call.SchemaJSON, `"decision"`) {
		f.routerCalls++
		f.routerRoots = append(f.routerRoots, call.WorkspaceRoot)
		switch f.routerCalls {
		case 1:
			return json.RawMessage(`{"decision":"continue","next_phase":"implement","reason":"next","questions":[]}`), nil
		case 2:
			return json.RawMessage(`{"decision":"continue","next_phase":"check","reason":"next","questions":[]}`), nil
		case 3:
			return json.RawMessage(`{"decision":"continue","next_phase":"inspect","reason":"next","questions":[]}`), nil
		case 4:
			return json.RawMessage(`{"decision":"continue","next_phase":"review","reason":"next","questions":[]}`), nil
		case 5:
			return json.RawMessage(`{"decision":"continue","next_phase":"fix","reason":"next","questions":[]}`), nil
		case 6:
			return json.RawMessage(`{"decision":"continue","next_phase":"acceptance","reason":"next","questions":[]}`), nil
		default:
			return json.RawMessage(`{"decision":"done","next_phase":"","reason":"complete","questions":[]}`), nil
		}
	}
	f.phaseCalls++
	f.phaseRoots = append(f.phaseRoots, call.WorkspaceRoot)
	switch f.phaseCalls {
	case 1:
		return json.RawMessage(`{"task_state":"done","verdict":"","summary_md":"plan done","next_action":"implement","questions":[],"warnings":[],"artifacts":{"plan.md":"# plan\n"}}`), nil
	case 2:
		return json.RawMessage(`{"task_state":"done","verdict":"","summary_md":"implement done","next_action":"check","questions":[],"warnings":[],"artifacts":{"implement.md":"# implement\n"}}`), nil
	case 3:
		return json.RawMessage(`{"task_state":"done","verdict":"clean","summary_md":"check done","next_action":"inspect","questions":[],"warnings":[],"verified_criteria":[{"criterion":"tests pass","met":true,"evidence":"verified in check"}],"artifacts":{"check.md":"# check\n"}}`), nil
	case 4:
		return json.RawMessage(`{"task_state":"done","verdict":"partial","summary_md":"inspect done","next_action":"review","questions":[],"warnings":[],"verified_criteria":[{"criterion":"tests pass","met":true,"evidence":"supplemented in inspect"}],"issues":[],"addressed_issues":[],"artifacts":{"inspect.md":"# inspect\n"}}`), nil
	case 5:
		return json.RawMessage(`{"task_state":"done","verdict":"clean","summary_md":"review done","next_action":"acceptance","questions":[],"warnings":[],"verified_criteria":[{"criterion":"tests pass","met":true,"evidence":"verified in review"}],"issues":[],"artifacts":{"review.md":"# review\n"}}`), nil
	case 6:
		return json.RawMessage(`{"task_state":"done","verdict":"","summary_md":"fix done","next_action":"acceptance","questions":[],"warnings":[],"addressed_issues":[],"artifacts":{"fix.md":"# fix\n"}}`), nil
	default:
		return json.RawMessage(`{"goal":"goal","tasks":["t"],"done_when":["d"],"notes":[]}`), nil
	}
}

type deletingOutputDirBroker struct{}

func (deletingOutputDirBroker) Check(context.Context, string) error { return nil }

func (deletingOutputDirBroker) Run(_ context.Context, call model.Call) (json.RawMessage, error) {
	if isHandoffCall(call) {
		return handoffRaw(), nil
	}
	if err := os.RemoveAll(call.OutputDir); err != nil {
		return nil, err
	}
	return json.RawMessage(`{"task_state":"done","verdict":"","summary_md":"implement done","next_action":"acceptance","questions":[],"warnings":[],"artifacts":{"implement.md":"# implement\n"}}`), nil
}

type handoffCaptureBroker struct {
	prompt string
}

func (h *handoffCaptureBroker) Check(context.Context, string) error { return nil }

func (h *handoffCaptureBroker) Run(_ context.Context, call model.Call) (json.RawMessage, error) {
	h.prompt = call.Prompt
	return json.RawMessage(`{"completed":["checked the implementation"],"evidence":["check.md summarized the weak evidence"],"changed_files":["main.go"],"open_items":["tests still need a stronger signal"],"risks":["verification is partial"],"next_phase_focus":"inspect the weak evidence","confidence":"low"}`), nil
}

type handoffFailBroker struct{}

func (handoffFailBroker) Check(context.Context, string) error { return nil }

func (handoffFailBroker) Run(context.Context, model.Call) (json.RawMessage, error) {
	return nil, errors.New("handoff compiler failed")
}

func TestRuntimeRunWritesCurrentLayout(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module example.com/test\n\ngo 1.26.0\n"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "main.go"), []byte("package main\nfunc main() {}\n"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "main_test.go"), []byte("package main\nimport \"testing\"\nfunc TestOK(t *testing.T){}\n"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	cfg := config.Default(root)
	broker := &fakeBroker{}
	rt := Runtime{Broker: broker}
	result, err := rt.Run(context.Background(), RunOptions{
		Request:       "## Goal\nImplement\n\n## Tasks\n- code\n\n## Done When\n- tests pass\n",
		RequestSource: "inline",
		Config:        cfg,
		Workspace: workspace.Info{
			Root:          root,
			InvocationCWD: root,
		},
		Layout:       layout.New(root),
		ProviderHint: "codex",
		WorktreeMode: "off",
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if result.TaskState != "done" {
		t.Fatalf("task state = %q", result.TaskState)
	}
	for _, path := range []string{
		filepath.Join(root, ".orxtr2", "current", "detail.json"),
		filepath.Join(root, ".orxtr2", "current", "trace.jsonl"),
		filepath.Join(root, ".orxtr2", "current", "lessons.md"),
		filepath.Join(root, ".orxtr2", "current", "phases", "01-plan", "plan.md"),
		filepath.Join(root, ".orxtr2", "current", "phases", "02-implement", "implement.md"),
		filepath.Join(root, ".orxtr2", "current", "phases", "04-inspect", "inspect.md"),
		filepath.Join(root, ".orxtr2", "current", "phases", "05-review", "review.md"),
		filepath.Join(root, ".orxtr2", "current", "phases", "06-acceptance", "acceptance.md"),
		filepath.Join(root, ".orxtr2", "current", "router", "latest.json"),
	} {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("missing %s: %v", path, err)
		}
	}
	for _, path := range []string{
		filepath.Join(root, ".orxtr2", "current", "request.md"),
		filepath.Join(root, ".orxtr2", "current", "detail.json"),
		filepath.Join(root, ".orxtr2", "current", "trace.jsonl"),
		filepath.Join(root, ".orxtr2", "current", "phases", "01-plan", "prompt.md"),
		filepath.Join(root, ".orxtr2", "current", "phases", "01-plan", "plan.md"),
		filepath.Join(root, ".orxtr2", "current", "context", "handoff.md"),
	} {
		assertFileMode(t, path, layout.RuntimeFileMode)
	}
	traceBody, err := os.ReadFile(filepath.Join(root, ".orxtr2", "current", "trace.jsonl"))
	if err != nil {
		t.Fatalf("ReadFile(trace): %v", err)
	}
	for _, want := range []string{`"event":"run_started"`, `"event":"phase_started"`, `"event":"prompt_prepared"`, `"event":"phase_completed"`, `"event":"router_decision"`, `"event":"lessons_written"`, `"event":"quality_gate"`} {
		if !strings.Contains(string(traceBody), want) {
			t.Fatalf("trace missing %q:\n%s", want, string(traceBody))
		}
	}
}

func TestRecordPromptMetricsWarnsWhenPromptExceedsSoftBudget(t *testing.T) {
	root := t.TempDir()
	paths := layout.New(root)
	if err := paths.EnsureRunDirs(); err != nil {
		t.Fatalf("EnsureRunDirs: %v", err)
	}
	status := Status{}
	rt := Runtime{}
	prompt := strings.Repeat("x", promptSoftBudgetBytes+1)
	rt.recordPromptMetrics(paths, &status, "implement", filepath.Join(paths.PhaseDir(1, "implement"), "prompt.md"), prompt)
	if len(status.Warnings) != 1 || !strings.Contains(status.Warnings[0], "prompt budget: phase implement") {
		t.Fatalf("warnings = %#v", status.Warnings)
	}
	traceBody, err := os.ReadFile(paths.TracePath)
	if err != nil {
		t.Fatalf("ReadFile(trace): %v", err)
	}
	for _, want := range []string{`"event":"prompt_prepared"`, `"prompt_bytes":32769`, `"soft_budget":32768`} {
		if !strings.Contains(string(traceBody), want) {
			t.Fatalf("trace missing %q:\n%s", want, string(traceBody))
		}
	}
}

func TestRuntimeRunWritesLivePhaseStatusBeforePhaseCompletes(t *testing.T) {
	root := t.TempDir()
	cfg := config.Default(root)
	cfg.Phases = cfg.Phases[:1]
	broker := &blockingPhaseBroker{phaseStarted: make(chan struct{}), releasePhase: make(chan struct{})}
	rt := Runtime{Broker: broker}
	errCh := make(chan error, 1)
	go func() {
		_, err := rt.Run(context.Background(), RunOptions{
			Request:       "## Goal\nImplement\n\n## Tasks\n- code\n\n## Done When\n- tests pass\n",
			RequestSource: "inline",
			Config:        cfg,
			Workspace: workspace.Info{
				Root:          root,
				InvocationCWD: root,
			},
			Layout:       layout.New(root),
			ProviderHint: "codex",
			WorktreeMode: "off",
		})
		errCh <- err
	}()
	<-broker.phaseStarted
	data, err := os.ReadFile(filepath.Join(root, ".orxtr2", "current", "status.json"))
	if err != nil {
		t.Fatalf("ReadFile(status): %v", err)
	}
	var status Status
	if err := json.Unmarshal(data, &status); err != nil {
		t.Fatalf("Unmarshal(status): %v", err)
	}
	if status.CurrentPhase != "plan" || status.PhaseIndex != 1 || status.TotalPhases != 1 {
		t.Fatalf("live status = %+v", status)
	}
	close(broker.releasePhase)
	if err := <-errCh; err != nil {
		t.Fatalf("Run: %v", err)
	}
}

func TestRuntimeRunRejectsConcurrentRunInSameWorkspace(t *testing.T) {
	root := t.TempDir()
	cfg := config.Default(root)
	cfg.Phases = cfg.Phases[:1]
	broker := &blockingPhaseBroker{phaseStarted: make(chan struct{}), releasePhase: make(chan struct{})}
	rt := Runtime{Broker: broker}
	errCh := make(chan error, 1)
	go func() {
		_, err := rt.Run(context.Background(), RunOptions{
			Request:       "## Goal\nImplement\n\n## Tasks\n- code\n\n## Done When\n- tests pass\n",
			RequestSource: "inline",
			Config:        cfg,
			Workspace: workspace.Info{
				Root:          root,
				InvocationCWD: root,
			},
			Layout:       layout.New(root),
			ProviderHint: "codex",
			WorktreeMode: "off",
		})
		errCh <- err
	}()
	<-broker.phaseStarted

	_, err := Runtime{Broker: &fakeBroker{}}.Run(context.Background(), RunOptions{
		Request:       "## Goal\nImplement\n\n## Tasks\n- code\n\n## Done When\n- tests pass\n",
		RequestSource: "inline",
		Config:        cfg,
		Workspace: workspace.Info{
			Root:          root,
			InvocationCWD: root,
		},
		Layout:       layout.New(root),
		ProviderHint: "codex",
		WorktreeMode: "off",
	})
	if err == nil {
		t.Fatal("expected concurrent run error")
	}
	got := err.Error()
	for _, want := range []string{
		"another run is active in this workspace",
		"phase=plan",
		"updated_at=",
		"execution_root=" + root,
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("concurrent run error missing %q: %s", want, got)
		}
	}

	close(broker.releasePhase)
	if err := <-errCh; err != nil {
		t.Fatalf("Run: %v", err)
	}
}

func TestRuntimeRunUsesWorkspaceRootForCompilerRouterAndPhase(t *testing.T) {
	root := t.TempDir()
	subdir := filepath.Join(root, "pkg", "feature")
	if err := os.MkdirAll(subdir, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	cfg := config.Default(root)
	broker := &fakeBroker{}
	rt := Runtime{Broker: broker}
	_, err := rt.Run(context.Background(), RunOptions{
		Request:       "Implement the requested change.",
		RequestSource: "inline",
		Config:        cfg,
		Workspace: workspace.Info{
			Root:          root,
			InvocationCWD: subdir,
			RelativeCWD:   "pkg/feature",
		},
		Layout:       layout.New(root),
		ProviderHint: "codex",
		WorktreeMode: "off",
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	want := root
	for _, got := range append(append([]string{}, broker.compilerRoots...), append(broker.phaseRoots, broker.routerRoots...)...) {
		if got != want {
			t.Fatalf("workspace root = %q, want %q", got, want)
		}
	}
	if broker.compilerCalls == 0 || broker.phaseCalls == 0 {
		t.Fatalf("expected compiler and phase calls, got compiler=%d router=%d phase=%d", broker.compilerCalls, broker.routerCalls, broker.phaseCalls)
	}
}

func TestRuntimeRunUsesDistinctManagedWorktreePathAcrossRuns(t *testing.T) {
	root := initGitRepo(t)
	cfg := config.Default(root)
	runCount := 0

	run := func() InfoResult {
		runCount++
		runCfg := cfg
		runCfg.Worktree.BranchPrefix = fmt.Sprintf("orxtr2-test-%d-", runCount)
		rt := Runtime{Broker: &fakeBroker{}}
		result, err := rt.Run(context.Background(), RunOptions{
			Request:       "## Goal\nImplement\n\n## Tasks\n- code\n\n## Done When\n- tests pass\n",
			RequestSource: "inline",
			Config:        runCfg,
			Workspace: workspace.Info{
				Root:          root,
				InvocationCWD: root,
				IsGitRepo:     true,
				RepoRoot:      root,
				GitCommonDir:  filepath.Join(root, ".git"),
				Head:          gitHead(t, root),
			},
			Layout:       layout.New(root),
			ProviderHint: "codex",
			WorktreeMode: "auto",
		})
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		if result.TaskState != "done" {
			t.Fatalf("task state = %q", result.TaskState)
		}
		var info struct {
			Mode           string `json:"mode"`
			ManagedRoot    string `json:"managed_root"`
			FallbackReason string `json:"fallback_reason"`
		}
		data, err := os.ReadFile(filepath.Join(root, ".orxtr2", "current", "worktree.json"))
		if err != nil {
			t.Fatalf("ReadFile: %v", err)
		}
		if err := json.Unmarshal(data, &info); err != nil {
			t.Fatalf("Unmarshal: %v", err)
		}
		return InfoResult{
			Mode:           info.Mode,
			ManagedRoot:    info.ManagedRoot,
			FallbackReason: info.FallbackReason,
		}
	}

	first := run()
	if first.Mode != "worktree" {
		t.Fatalf("first mode = %q, fallback=%q", first.Mode, first.FallbackReason)
	}
	second := run()
	if second.Mode != "worktree" {
		t.Fatalf("second mode = %q, fallback=%q", second.Mode, second.FallbackReason)
	}
	if first.ManagedRoot == second.ManagedRoot {
		t.Fatalf("managed root reused: %q", first.ManagedRoot)
	}
	if !strings.Contains(first.ManagedRoot, "run-") || !strings.Contains(second.ManagedRoot, "run-") {
		t.Fatalf("managed roots are not run-scoped: %q / %q", first.ManagedRoot, second.ManagedRoot)
	}
}

func TestRuntimeRunFromRetainedManagedWorktreeKeepsCanonicalStore(t *testing.T) {
	root := initGitRepo(t)
	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatalf("EvalSymlinks(root): %v", err)
	}
	cfg := config.Default(root)
	run := func(ws workspace.Info) InfoResult {
		rt := Runtime{Broker: &fakeBroker{}}
		result, err := rt.Run(context.Background(), RunOptions{
			Request:       "## Goal\nImplement\n\n## Tasks\n- code\n\n## Done When\n- tests pass\n",
			RequestSource: "inline",
			Config:        cfg,
			Workspace:     ws,
			Layout:        layout.New(ws.Root),
			ProviderHint:  "codex",
			WorktreeMode:  "auto",
		})
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		if result.TaskState != "done" {
			t.Fatalf("task state = %q", result.TaskState)
		}
		var info InfoResult
		data, err := os.ReadFile(filepath.Join(root, ".orxtr2", "current", "worktree.json"))
		if err != nil {
			t.Fatalf("ReadFile(worktree.json): %v", err)
		}
		if err := json.Unmarshal(data, &info); err != nil {
			t.Fatalf("Unmarshal(worktree.json): %v", err)
		}
		return info
	}

	first := run(workspace.Info{
		Root:          root,
		InvocationCWD: root,
		IsGitRepo:     true,
		RepoRoot:      root,
		GitCommonDir:  filepath.Join(root, ".git"),
		Head:          gitHead(t, root),
	})
	if first.ManagedRoot == "" {
		t.Fatalf("first managed root = %+v", first)
	}
	resolvedManagedRoot, err := filepath.EvalSymlinks(first.ManagedRoot)
	if err != nil {
		t.Fatalf("EvalSymlinks(managed root): %v", err)
	}
	managedInvocation := filepath.Join(first.ManagedRoot, "pkg")
	if err := os.MkdirAll(managedInvocation, 0o755); err != nil {
		t.Fatalf("MkdirAll(managedInvocation): %v", err)
	}
	ws, err := workspace.Resolve(context.Background(), managedInvocation)
	if err != nil {
		t.Fatalf("workspace.Resolve: %v", err)
	}
	if ws.Root != resolvedRoot {
		t.Fatalf("workspace root = %q, want canonical root %q", ws.Root, resolvedRoot)
	}
	if ws.RepoRoot != resolvedManagedRoot {
		t.Fatalf("repo root = %q, want managed root %q", ws.RepoRoot, resolvedManagedRoot)
	}
	second := run(ws)
	if second.ManagedRoot == first.ManagedRoot {
		t.Fatalf("managed root reused across rerun: %q", second.ManagedRoot)
	}
	currentTarget, err := os.Readlink(filepath.Join(root, ".orxtr2", "current"))
	if err != nil {
		t.Fatalf("Readlink(source current): %v", err)
	}
	if !strings.HasPrefix(currentTarget, "runs/run-") {
		t.Fatalf("source current target = %q", currentTarget)
	}
	mirrorTarget, err := os.Readlink(filepath.Join(first.ManagedRoot, ".orxtr2", "current"))
	if err != nil {
		t.Fatalf("Readlink(worktree current): %v", err)
	}
	if mirrorTarget != filepath.Join(root, ".orxtr2", "current") {
		t.Fatalf("managed worktree mirror target = %q, want source current path", mirrorTarget)
	}
}

func TestRuntimeRunRetainsPriorRunDirectoriesAndUpdatesCurrentSymlink(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "go.mod"), "module example.com/test\n\ngo 1.26.0\n")
	writeFile(t, filepath.Join(root, "main.go"), "package main\nfunc main() {}\n")
	writeFile(t, filepath.Join(root, "main_test.go"), "package main\nimport \"testing\"\nfunc TestOK(t *testing.T){}\n")
	runAt := func(at time.Time) {
		rt := Runtime{Broker: &fakeBroker{}, Now: func() time.Time { return at }}
		result, err := rt.Run(context.Background(), RunOptions{
			Request:       "## Goal\nImplement\n\n## Tasks\n- code\n\n## Done When\n- tests pass\n",
			RequestSource: "inline",
			Config:        config.Default(root),
			Workspace: workspace.Info{
				Root:          root,
				InvocationCWD: root,
			},
			Layout:       layout.New(root),
			ProviderHint: "codex",
			WorktreeMode: "off",
		})
		if err != nil {
			t.Fatalf("Run(%s): %v", at.Format(time.RFC3339), err)
		}
		if result.TaskState != "done" {
			t.Fatalf("task state at %s = %q", at.Format(time.RFC3339), result.TaskState)
		}
	}
	runAt(time.Date(2026, 4, 8, 12, 0, 0, 0, time.UTC))
	runAt(time.Date(2026, 4, 8, 12, 0, 1, 0, time.UTC))
	runs, err := filepath.Glob(filepath.Join(root, ".orxtr2", "runs", "run-*"))
	if err != nil {
		t.Fatalf("Glob(runs): %v", err)
	}
	if len(runs) != 2 {
		t.Fatalf("runs = %#v, want 2 entries", runs)
	}
	currentTarget, err := os.Readlink(filepath.Join(root, ".orxtr2", "current"))
	if err != nil {
		t.Fatalf("Readlink(current): %v", err)
	}
	if !strings.Contains(currentTarget, "run-20260408T120001-") {
		t.Fatalf("current target = %q", currentTarget)
	}
}

func TestRuntimeRunPreservesPriorCurrentWhenWorktreePrepareFails(t *testing.T) {
	root := initGitRepo(t)
	l := layout.New(root)
	if err := l.EnsureRunDirs(); err != nil {
		t.Fatalf("EnsureRunDirs: %v", err)
	}
	if err := os.WriteFile(l.StatusPath, []byte(`{"summary":"prior"}`), 0o644); err != nil {
		t.Fatalf("WriteFile(status): %v", err)
	}
	writeFile(t, filepath.Join(root, "dirty.txt"), "untracked\n")
	ws, err := workspace.Resolve(context.Background(), root)
	if err != nil {
		t.Fatalf("workspace.Resolve: %v", err)
	}

	rt := Runtime{Broker: &fakeBroker{}}
	_, err = rt.Run(context.Background(), RunOptions{
		Request:       "Please fix this repository.",
		RequestSource: "inline",
		Config:        config.Default(root),
		Workspace:     ws,
		Layout:        l,
		ProviderHint:  "codex",
		WorktreeMode:  "auto",
	})
	if err == nil {
		t.Fatal("expected run error")
	}
	data, readErr := os.ReadFile(l.StatusPath)
	if readErr != nil {
		t.Fatalf("ReadFile(status): %v", readErr)
	}
	if !strings.Contains(string(data), "prior") {
		t.Fatalf("prior current state was replaced:\n%s", string(data))
	}
}

func TestRuntimeRunPersistsFailureStateAfterPromote(t *testing.T) {
	root := t.TempDir()
	rt := Runtime{Broker: &phaseErrorBroker{}}
	_, err := rt.Run(context.Background(), RunOptions{
		Request:       "## Goal\nImplement\n\n## Tasks\n- code\n\n## Done When\n- tests pass\n",
		RequestSource: "inline",
		Config:        config.Default(root),
		Workspace: workspace.Info{
			Root:          root,
			InvocationCWD: root,
		},
		Layout:       layout.New(root),
		ProviderHint: "codex",
		WorktreeMode: "off",
	})
	if err == nil {
		t.Fatal("expected run error")
	}
	data, readErr := os.ReadFile(filepath.Join(root, ".orxtr2", "current", "status.json"))
	if readErr != nil {
		t.Fatalf("ReadFile(status): %v", readErr)
	}
	var status Status
	if err := json.Unmarshal(data, &status); err != nil {
		t.Fatalf("Unmarshal(status): %v", err)
	}
	if status.RunState != "finished" || status.TaskState != "retryable_error" {
		t.Fatalf("status = %+v", status)
	}
}

func TestRuntimeRunWritesPhaseDiagnosticForPrimaryProviderFailure(t *testing.T) {
	root := t.TempDir()
	cfg := config.Default(root)
	cfg.Phases = []config.PhaseConfig{{
		Name:         "plan",
		Kind:         "agent",
		Mode:         "inspect",
		Provider:     "codex",
		Model:        "gpt-5.4-mini",
		Effort:       "medium",
		Purpose:      "plan",
		Instructions: "plan",
		OutputFile:   "plan.md",
		MaxRuns:      1,
	}}
	rt := Runtime{Broker: &diagnosticPhaseBroker{
		phaseErr: &provider.DiagnosticError{
			Provider: "codex",
			Kind:     provider.DiagnosticInvocation,
			Summary:  "provider command failed",
			Detail:   "exit status 1",
		},
	}}
	_, err := rt.Run(context.Background(), RunOptions{
		Request:       "## Goal\nImplement\n\n## Tasks\n- code\n\n## Done When\n- tests pass\n",
		RequestSource: "inline",
		Config:        cfg,
		Workspace: workspace.Info{
			Root:          root,
			InvocationCWD: root,
		},
		Layout:       layout.New(root),
		ProviderHint: "codex",
		WorktreeMode: "off",
	})
	if err == nil {
		t.Fatal("expected run error")
	}
	diagnosticPath := filepath.Join(root, ".orxtr2", "current", "phases", "01-plan", "diagnostic.json")
	data, readErr := os.ReadFile(diagnosticPath)
	if readErr != nil {
		t.Fatalf("ReadFile(diagnostic): %v", readErr)
	}
	var diagnostic struct {
		Phase    string         `json:"phase"`
		Mode     string         `json:"mode"`
		Primary  map[string]any `json:"primary"`
		Fallback any            `json:"fallback"`
	}
	if err := json.Unmarshal(data, &diagnostic); err != nil {
		t.Fatalf("Unmarshal(diagnostic): %v", err)
	}
	if diagnostic.Phase != "plan" || diagnostic.Mode != "inspect" {
		t.Fatalf("diagnostic = %+v", diagnostic)
	}
	if diagnostic.Primary["provider"] != "codex" || diagnostic.Primary["kind"] != string(provider.DiagnosticInvocation) || diagnostic.Primary["detail"] != "exit status 1" {
		t.Fatalf("primary diagnostic = %#v", diagnostic.Primary)
	}
	if diagnostic.Fallback != nil {
		t.Fatalf("fallback = %#v, want nil", diagnostic.Fallback)
	}
	statusData, err := os.ReadFile(filepath.Join(root, ".orxtr2", "current", "status.json"))
	if err != nil {
		t.Fatalf("ReadFile(status): %v", err)
	}
	var status Status
	if err := json.Unmarshal(statusData, &status); err != nil {
		t.Fatalf("Unmarshal(status): %v", err)
	}
	found := false
	for _, warning := range status.Warnings {
		if strings.Contains(warning, ".orxtr2/current/phases/01-plan/diagnostic.json") {
			found = true
		}
	}
	if !found {
		t.Fatalf("warnings missing diagnostic path: %#v", status.Warnings)
	}
}

func TestRuntimeRunWritesPhaseDiagnosticForPrimaryAndFallbackFailures(t *testing.T) {
	root := t.TempDir()
	cfg := config.Default(root)
	cfg.Phases = []config.PhaseConfig{{
		Name:         "plan",
		Kind:         "agent",
		Mode:         "inspect",
		Provider:     "codex",
		Model:        "gpt-5.4-mini",
		Effort:       "medium",
		Fallback:     &config.ModelConfig{Provider: "claude", Model: "claude-opus-4-6", Effort: "high"},
		Purpose:      "plan",
		Instructions: "plan",
		OutputFile:   "plan.md",
		MaxRuns:      1,
	}}
	rt := Runtime{Broker: &diagnosticPhaseBroker{
		phaseErr: &provider.DiagnosticError{
			Provider: "codex",
			Kind:     provider.DiagnosticInvocation,
			Summary:  "provider command failed",
			Detail:   "exit status 1",
		},
		fallbackErr: errors.New("fallback exploded"),
	}}
	_, err := rt.Run(context.Background(), RunOptions{
		Request:       "## Goal\nImplement\n\n## Tasks\n- code\n\n## Done When\n- tests pass\n",
		RequestSource: "inline",
		Config:        cfg,
		Workspace: workspace.Info{
			Root:          root,
			InvocationCWD: root,
		},
		Layout:       layout.New(root),
		ProviderHint: "codex",
		WorktreeMode: "off",
	})
	if err == nil {
		t.Fatal("expected run error")
	}
	data, readErr := os.ReadFile(filepath.Join(root, ".orxtr2", "current", "phases", "01-plan", "diagnostic.json"))
	if readErr != nil {
		t.Fatalf("ReadFile(diagnostic): %v", readErr)
	}
	var diagnostic struct {
		Primary  map[string]any `json:"primary"`
		Fallback map[string]any `json:"fallback"`
	}
	if err := json.Unmarshal(data, &diagnostic); err != nil {
		t.Fatalf("Unmarshal(diagnostic): %v", err)
	}
	if diagnostic.Primary["provider"] != "codex" {
		t.Fatalf("primary diagnostic = %#v", diagnostic.Primary)
	}
	if diagnostic.Fallback["provider"] != "claude" || diagnostic.Fallback["error"] != "fallback exploded" {
		t.Fatalf("fallback diagnostic = %#v", diagnostic.Fallback)
	}
}

func TestRuntimeRunFiltersInspectWarningsFromFinalOutput(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "go.mod"), "module example.com/test\n\ngo 1.26.0\n")
	writeFile(t, filepath.Join(root, "main.go"), "package main\nfunc main() {}\n")
	writeFile(t, filepath.Join(root, "main_test.go"), "package main\nimport \"testing\"\nfunc TestOK(t *testing.T){}\n")
	rt := Runtime{Broker: &warningBroker{}}
	result, err := rt.Run(context.Background(), RunOptions{
		Request:       "## Goal\nImplement\n\n## Tasks\n- code\n\n## Done When\n- tests pass\n",
		RequestSource: "inline",
		Config:        config.Default(root),
		Workspace: workspace.Info{
			Root:          root,
			InvocationCWD: root,
		},
		Layout:       layout.New(root),
		ProviderHint: "codex",
		WorktreeMode: "off",
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(result.Warnings) == 0 || !strings.Contains(strings.Join(result.Warnings, " "), "implement warning") {
		t.Fatalf("warnings = %#v", result.Warnings)
	}
}

func TestRuntimeRunRetriesFromImplementAfterAcceptanceFailure(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "go.mod"), "module example.com/test\n\ngo 1.26.0\n")
	writeFile(t, filepath.Join(root, "main.go"), "package main\nfunc main() {}\n")
	broker := &acceptanceRetryBroker{}
	cfg := config.Default(root)
	cfg.Acceptance.Commands = []string{"test -f fixed.txt"}
	rt := Runtime{Broker: broker}
	result, err := rt.Run(context.Background(), RunOptions{
		Request:       "## Goal\nImplement\n\n## Tasks\n- fix acceptance\n\n## Done When\n- acceptance passes\n",
		RequestSource: "inline",
		Config:        cfg,
		Workspace: workspace.Info{
			Root:          root,
			InvocationCWD: root,
		},
		Layout:       layout.New(root),
		ProviderHint: "codex",
		WorktreeMode: "off",
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if result.TaskState != "done" {
		t.Fatalf("task state = %q", result.TaskState)
	}
	if broker.implementCalls != 2 {
		t.Fatalf("implement calls = %d, want 2", broker.implementCalls)
	}
	if broker.routerCalls == 0 {
		t.Fatal("expected router call after acceptance failure")
	}
	data, err := os.ReadFile(filepath.Join(root, ".orxtr2", "current", "router", "06.json"))
	if err != nil {
		t.Fatalf("ReadFile(router): %v", err)
	}
	var decision struct {
		NextPhase string `json:"next_phase"`
		Source    string `json:"source"`
	}
	if err := json.Unmarshal(data, &decision); err != nil {
		t.Fatalf("Unmarshal(router): %v", err)
	}
	if decision.NextPhase != "implement" || decision.Source != "fallback" {
		t.Fatalf("router decision = %+v", decision)
	}
	statusData, err := os.ReadFile(filepath.Join(root, ".orxtr2", "current", "status.json"))
	if err != nil {
		t.Fatalf("ReadFile(status): %v", err)
	}
	var status struct {
		Warnings []string `json:"warnings"`
	}
	if err := json.Unmarshal(statusData, &status); err != nil {
		t.Fatalf("Unmarshal(status): %v", err)
	}
	if len(status.Warnings) == 0 || !strings.Contains(strings.Join(status.Warnings, " "), "acceptance artifact") {
		t.Fatalf("warnings = %#v", status.Warnings)
	}
}

func TestRuntimeRunReReviewsAfterFixBeforeAcceptance(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "go.mod"), "module example.com/test\n\ngo 1.26.0\n")
	writeFile(t, filepath.Join(root, "main.go"), "package main\nfunc main() {}\n")
	cfg := config.Default(root)
	cfg.Acceptance.Commands = []string{"test -f fixed.txt"}
	rt := Runtime{Broker: &reReviewBroker{}}
	result, err := rt.Run(context.Background(), RunOptions{
		Request:       "## Goal\nImplement\n\n## Tasks\n- fix review issues\n\n## Done When\n- fixed.txt exists\n",
		RequestSource: "inline",
		Config:        cfg,
		Workspace: workspace.Info{
			Root:          root,
			InvocationCWD: root,
		},
		Layout:       layout.New(root),
		ProviderHint: "codex",
		WorktreeMode: "off",
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if result.TaskState != "done" {
		t.Fatalf("task state = %q", result.TaskState)
	}
	for _, path := range []string{
		filepath.Join(root, ".orxtr2", "current", "phases", "05-review", "review.md"),
		filepath.Join(root, ".orxtr2", "current", "phases", "06-fix", "fix.md"),
		filepath.Join(root, ".orxtr2", "current", "phases", "07-review", "review.md"),
		filepath.Join(root, ".orxtr2", "current", "phases", "08-acceptance", "acceptance.md"),
	} {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("missing %s: %v", path, err)
		}
	}
	routerData, err := os.ReadFile(filepath.Join(root, ".orxtr2", "current", "router", "06.json"))
	if err != nil {
		t.Fatalf("ReadFile(router): %v", err)
	}
	var decision struct {
		NextPhase  string `json:"next_phase"`
		ReasonCode string `json:"reason_code"`
	}
	if err := json.Unmarshal(routerData, &decision); err != nil {
		t.Fatalf("Unmarshal(router): %v", err)
	}
	if decision.NextPhase != "review" || decision.ReasonCode != "fix_to_review" {
		t.Fatalf("router decision = %+v", decision)
	}
}

func TestRunAcceptanceUsesExecutionRoot(t *testing.T) {
	root := t.TempDir()
	subdir := filepath.Join(root, "pkg", "feature")
	if err := os.MkdirAll(subdir, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	phaseDir := filepath.Join(root, "phase")
	if err := os.MkdirAll(phaseDir, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	result, artifactPaths, err := runAcceptance(context.Background(), subdir, phaseDir, "acceptance.md", []string{"pwd"}, "run pwd in the execution root")
	if err != nil {
		t.Fatalf("runAcceptance: %v", err)
	}
	if !strings.Contains(result.SummaryMD, "Acceptance passed in "+subdir) {
		t.Fatalf("summary = %q", result.SummaryMD)
	}
	if len(artifactPaths) != 1 || filepath.Base(artifactPaths[0]) != "acceptance.md" {
		t.Fatalf("artifact paths = %#v", artifactPaths)
	}
	body, err := os.ReadFile(artifactPaths[0])
	if err != nil {
		t.Fatalf("ReadFile(artifact): %v", err)
	}
	artifact := string(body)
	for _, want := range []string{
		"# Acceptance",
		"## Summary",
		"## Verification Results",
		"execution_root: `" + subdir + "`",
		"heuristic: run pwd in the execution root",
		"command_count: `1`",
		"`pwd`",
		"status: `pass`",
	} {
		if !strings.Contains(artifact, want) {
			t.Fatalf("artifact missing %q:\n%s", want, artifact)
		}
	}
}

func TestRunAcceptanceExplainsFailures(t *testing.T) {
	root := t.TempDir()
	phaseDir := filepath.Join(root, "phase")
	if err := os.MkdirAll(phaseDir, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	result, artifactPaths, err := runAcceptance(context.Background(), root, phaseDir, "acceptance.md", []string{"echo ok", "printf 'broken\\n'; exit 2"}, "run the configured smoke commands")
	if err != nil {
		t.Fatalf("runAcceptance: %v", err)
	}
	if result.TaskState != "retryable_error" || !strings.Contains(result.SummaryMD, "Acceptance failed") {
		t.Fatalf("result = %+v", result)
	}
	body, err := os.ReadFile(artifactPaths[0])
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	artifact := string(body)
	for _, want := range []string{"status: `fail`", "exit_code: `2`", "broken", "Residual Constraints"} {
		if !strings.Contains(artifact, want) {
			t.Fatalf("artifact missing %q:\n%s", want, artifact)
		}
	}
}

func TestRunPhaseFailsWhenRequiredOutputFileIsMissing(t *testing.T) {
	root := t.TempDir()
	phaseDir := filepath.Join(root, "phase")
	if err := os.MkdirAll(phaseDir, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	rt := Runtime{Broker: &requiredArtifactBroker{}}
	cfg := config.Default(root)
	_, _, _, err := rt.runPhase(context.Background(), config.PhaseConfig{
		Name:       "review",
		Kind:       "agent",
		Mode:       "inspect",
		Provider:   "codex",
		Model:      "gpt-5.4",
		Effort:     "medium",
		OutputFile: "review.md",
	}, root, phaseDir, "prompt", finalSchemaForPhase(config.PhaseConfig{Name: "review"}, false), false, cfg)
	if err == nil {
		t.Fatal("expected missing required artifact error")
	}
	if !strings.Contains(err.Error(), `missing required artifact "review.md"`) {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestBuildPhasePromptSkipsHandoffOnFirstPhase(t *testing.T) {
	prompt := buildPhasePrompt(request.Detail{RawRequest: "ship it"}, config.PhaseConfig{
		Name:         "plan",
		Purpose:      "Shape the approach",
		Instructions: "Plan the work",
		OutputFile:   "plan.md",
	}, Status{}, layout.New("/repo"), "", nil, nil)
	if strings.Contains(prompt, "Handoff path:") {
		t.Fatalf("prompt should not mention handoff on first phase:\n%s", prompt)
	}
	for _, want := range []string{"## Raw request", "ship it"} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("plan prompt missing %q:\n%s", want, prompt)
		}
	}
}

func TestBuildPhasePromptIncludesWorkspaceProfileAndCapabilities(t *testing.T) {
	root := t.TempDir()
	paths := layout.New(root)
	if err := paths.EnsureRunDirs(); err != nil {
		t.Fatalf("EnsureRunDirs: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "AGENTS.md"), []byte("Use the local test style.\n"), 0o644); err != nil {
		t.Fatalf("WriteFile(AGENTS): %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, ".orxtr2", "profile.md"), []byte("Prefer temporary build outputs.\n"), 0o644); err != nil {
		t.Fatalf("WriteFile(profile): %v", err)
	}
	prompt := buildPhasePrompt(request.Detail{RawRequest: "ship it"}, config.PhaseConfig{
		Name:         "implement",
		Purpose:      "Implement",
		Instructions: "Do it",
		OutputFile:   "implement.md",
		Capabilities: config.CapabilityPolicy{WriteFiles: true, Network: false, Commands: []string{"go test ./..."}},
	}, Status{}, paths, "", nil, nil)
	for _, want := range []string{"## Capability policy", "write_files=`true`", "network=`false`", "go test ./...", "## Workspace profile", "Prefer temporary build outputs.", "Use the local test style."} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("prompt missing %q:\n%s", want, prompt)
		}
	}
}

func TestBuildPhasePromptIncludesStructuredDetailAndDiff(t *testing.T) {
	root := t.TempDir()
	paths := layout.New(root)
	if err := paths.EnsureRunDirs(); err != nil {
		t.Fatalf("EnsureRunDirs: %v", err)
	}
	if err := os.WriteFile(paths.HandoffPath, []byte("# handoff\n\n## Next Phase Focus\nReview the translated handoff.\n"), 0o644); err != nil {
		t.Fatalf("WriteFile(handoff): %v", err)
	}
	planDir := paths.PhaseDir(1, "plan")
	if err := os.MkdirAll(planDir, 0o755); err != nil {
		t.Fatalf("MkdirAll(planDir): %v", err)
	}
	if err := os.WriteFile(filepath.Join(planDir, "plan.md"), []byte("# Plan\n\n## Checklist\n- P-1 tests pass\n"), 0o644); err != nil {
		t.Fatalf("WriteFile(plan.md): %v", err)
	}
	prompt := buildPhasePrompt(request.Detail{
		Goal:        "Ship the fix",
		Tasks:       []string{"update code", "add tests"},
		DoneWhen:    []string{"tests pass"},
		RawRequest:  "please fix it",
		Constraints: request.ConstraintSet{Forbidden: []string{"do not add dependencies"}},
	}, config.PhaseConfig{
		Name:         "review",
		Purpose:      "Review the result",
		Instructions: "Review the change",
		OutputFile:   "review.md",
	}, Status{CompletedPhases: []string{"plan"}}, paths, "main.go | 2 ++", nil, nil)
	for _, want := range []string{
		"## Goal",
		"Ship the fix",
		"Required artifact: review.md (return this exact filename via structured artifacts only)",
		"Workspace hygiene: keep generated binaries and scratch files outside the repo root.",
		"## Tasks",
		"- update code",
		"## Done when",
		"- tests pass",
		"## Forbidden",
		"- do not add dependencies",
		"## AI handoff from previous phase",
		"Review the translated handoff.",
		"## Plan artifact",
		"P-1 tests pass",
		"## Working tree changes",
		"main.go | 2 ++",
		"## Verification contract",
		"Cross-check the plan checklist IDs",
		"Return verified_criteria in the same order",
		"Handoff path:",
	} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("prompt missing %q:\n%s", want, prompt)
		}
	}
	for _, unwanted := range []string{"## Raw request", "please fix it"} {
		if strings.Contains(prompt, unwanted) {
			t.Fatalf("prompt unexpectedly contains %q:\n%s", unwanted, prompt)
		}
	}
}

func TestCompactHandoffForPhasePromptDropsDuplicatedGoal(t *testing.T) {
	handoff := "# handoff\n\n## Goal\nShip it\n\n## Latest Phase\nplan: done\n\n## Next Phase Focus\nimplement"
	got := compactHandoffForPhasePrompt(handoff)
	for _, unwanted := range []string{"## Goal", "Ship it"} {
		if strings.Contains(got, unwanted) {
			t.Fatalf("handoff prompt context should drop %q:\n%s", unwanted, got)
		}
	}
	for _, want := range []string{"# handoff", "## Latest Phase", "plan: done", "## Next Phase Focus", "implement"} {
		if !strings.Contains(got, want) {
			t.Fatalf("handoff prompt context missing %q:\n%s", want, got)
		}
	}
}

func TestBuildAIHandoffUsesBrokerTranslation(t *testing.T) {
	broker := &handoffCaptureBroker{}
	rt := Runtime{Broker: broker}
	body, err := rt.buildHandoff(context.Background(), config.ModelConfig{Provider: "codex", Model: "gpt-5.4", Effort: "high"}, request.Detail{
		Goal:     "Ship it",
		Tasks:    []string{"implement"},
		DoneWhen: []string{"tests pass"},
	}, config.PhaseConfig{Name: "check", Purpose: "Verify", OutputFile: "check.md"}, FinalResult{
		TaskState: "done",
		Verdict:   "partial",
		SummaryMD: "check found weak evidence",
		Artifacts: map[string]string{
			"check.md": "small artifact",
			"large.md": strings.Repeat("x", 9000),
		},
	}, []string{"/repo/.orxtr2/current/phases/03-check/check.md"}, "main.go | 2 ++", "/repo", true)
	if err != nil {
		t.Fatalf("buildHandoff: %v", err)
	}
	for _, want := range []string{
		"## Completed",
		"checked the implementation",
		"## Open Items",
		"tests still need a stronger signal",
		"## Next Phase Focus",
		"inspect the weak evidence",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("handoff missing %q:\n%s", want, body)
		}
	}
	for _, want := range []string{"# orxtr2 handoff compiler", "## Structured result", "check found weak evidence", "main.go | 2 ++"} {
		if !strings.Contains(broker.prompt, want) {
			t.Fatalf("handoff prompt missing %q:\n%s", want, broker.prompt)
		}
	}
	for _, want := range []string{"large.md", "content omitted (9000 bytes)"} {
		if !strings.Contains(broker.prompt, want) {
			t.Fatalf("handoff prompt missing compact artifact marker %q:\n%s", want, broker.prompt)
		}
	}
	if strings.Contains(broker.prompt, strings.Repeat("x", 9000)) {
		t.Fatalf("handoff prompt should not include full artifact body")
	}
}

func TestBuildAIHandoffFallsBackWhenBrokerFails(t *testing.T) {
	rt := Runtime{Broker: handoffFailBroker{}}
	body, err := rt.buildHandoff(context.Background(), config.ModelConfig{Provider: "codex"}, request.Detail{Goal: "Ship it"}, config.PhaseConfig{Name: "plan"}, FinalResult{
		SummaryMD:  "plan done",
		NextAction: "implement",
	}, nil, "", "/repo", true)
	if err == nil {
		t.Fatal("expected handoff broker error")
	}
	if !strings.Contains(body, "## Latest Phase") || !strings.Contains(body, "plan done") {
		t.Fatalf("fallback handoff = %s", body)
	}
}

func TestCompactLatestResultForPromptOmitsArtifactBodies(t *testing.T) {
	path := filepath.Join(t.TempDir(), "result.json")
	result := FinalResult{
		TaskState: "done",
		SummaryMD: "implementation completed",
		Artifacts: map[string]string{
			"large.md": strings.Repeat("x", 9000),
		},
	}
	data, err := json.Marshal(result)
	if err != nil {
		t.Fatalf("Marshal(result): %v", err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatalf("WriteFile(result): %v", err)
	}
	promptResult := compactLatestResultForPrompt(path)
	for _, want := range []string{"large.md", "content omitted (9000 bytes)"} {
		if !strings.Contains(promptResult, want) {
			t.Fatalf("compact result missing %q:\n%s", want, promptResult)
		}
	}
	if strings.Contains(promptResult, strings.Repeat("x", 9000)) {
		t.Fatalf("compact result should not include full artifact body")
	}
}

func TestBuildAIHandoffSkipsCompileWhenDisabled(t *testing.T) {
	broker := &handoffCaptureBroker{}
	rt := Runtime{Broker: broker}
	body, err := rt.buildHandoff(context.Background(), config.ModelConfig{Provider: "codex"}, request.Detail{Goal: "Ship it"}, config.PhaseConfig{Name: "acceptance"}, FinalResult{
		TaskState: "done",
		SummaryMD: "acceptance done",
	}, nil, "main.go | 2 ++", "/repo", false)
	if err != nil {
		t.Fatalf("buildHandoff: %v", err)
	}
	if broker.prompt != "" {
		t.Fatalf("handoff compiler should not have been called, prompt=%q", broker.prompt)
	}
	if !strings.Contains(body, "acceptance done") {
		t.Fatalf("fallback handoff = %s", body)
	}
}

func TestEvaluateQualityGateMarksVerifiedCompletion(t *testing.T) {
	cfg := config.Default("/repo")
	cfg.Acceptance.Commands = []string{"go test ./..."}
	quality := evaluateQualityGate(
		request.Detail{Goal: "ship", DoneWhen: []string{"tests pass"}},
		cfg,
		Status{},
		config.PhaseConfig{Name: "acceptance"},
		FinalResult{TaskState: "done", SummaryMD: "Acceptance passed"},
		"# handoff\n\n## Latest Phase\nacceptance: passed\n- confidence: `high`\n\n## Open Items\n- none\n\n## Risks\n- none stated\n",
		router.Decision{Decision: "done"},
	)
	if quality.Completion != "done_verified" || quality.VerificationLevel != "strong" || quality.Confidence != "high" {
		t.Fatalf("quality = %+v", quality)
	}
	if warnings := qualityWarnings(quality); len(warnings) != 0 {
		t.Fatalf("warnings = %#v", warnings)
	}
}

func TestEvaluateQualityGateMarksUnverifiedCompilerFallback(t *testing.T) {
	cfg := config.Default("/repo")
	cfg.Acceptance.Commands = nil
	quality := evaluateQualityGate(
		request.Detail{Goal: "ship", Notes: []string{"compiler unavailable: codex failed"}},
		cfg,
		Status{},
		config.PhaseConfig{Name: "acceptance"},
		FinalResult{TaskState: "done", SummaryMD: "Acceptance skipped"},
		"# handoff\n\n## Latest Phase\nacceptance: skipped\n- confidence: `medium`\n\n## Open Items\n- none\n\n## Risks\n- none stated\n",
		router.Decision{Decision: "done"},
	)
	if quality.Completion != "done_unverified" || quality.VerificationLevel != "none" || quality.Confidence != "medium" {
		t.Fatalf("quality = %+v", quality)
	}
	if len(qualityWarnings(quality)) != 1 {
		t.Fatalf("expected quality warning for %+v", quality)
	}
}

func TestEvaluateQualityGateMarksRiskyCompletion(t *testing.T) {
	cfg := config.Default("/repo")
	cfg.Acceptance.Commands = []string{"go test ./..."}
	quality := evaluateQualityGate(
		request.Detail{Goal: "ship", DoneWhen: []string{"tests pass"}},
		cfg,
		Status{Warnings: []string{"router fallback after review: provider failed"}},
		config.PhaseConfig{Name: "acceptance"},
		FinalResult{TaskState: "done", SummaryMD: "Acceptance passed"},
		"# handoff\n\n## Latest Phase\nacceptance: passed\n- confidence: `low`\n\n## Open Items\n- release note needs review\n\n## Risks\n- manual smoke not run\n",
		router.Decision{Decision: "done"},
	)
	if quality.Completion != "done_with_risks" || quality.VerificationLevel != "strong" || quality.Confidence != "low" {
		t.Fatalf("quality = %+v", quality)
	}
	if len(quality.OpenItems) != 1 || len(quality.Risks) != 1 {
		t.Fatalf("quality = %+v", quality)
	}
}

func TestBuildPhasePromptIncludesPlanArtifactForNonPlanPhases(t *testing.T) {
	root := t.TempDir()
	paths := layout.New(root)
	if err := paths.EnsureRunDirs(); err != nil {
		t.Fatalf("EnsureRunDirs: %v", err)
	}
	planDir := paths.PhaseDir(1, "plan")
	if err := os.MkdirAll(planDir, 0o755); err != nil {
		t.Fatalf("MkdirAll(planDir): %v", err)
	}
	if err := os.WriteFile(filepath.Join(planDir, "plan.md"), []byte("## Checklist\n- P-1 ship it\n\n## Risks\n- edge case\n"), 0o644); err != nil {
		t.Fatalf("WriteFile(plan.md): %v", err)
	}
	prompt := buildPhasePrompt(request.Detail{RawRequest: "ship it"}, config.PhaseConfig{
		Name:         "review",
		Purpose:      "Review the result",
		Instructions: "Review the plan",
		OutputFile:   "review.md",
	}, Status{CompletedPhases: []string{"plan"}}, paths, "", nil, nil)
	for _, want := range []string{"## Plan artifact", "P-1 ship it", "edge case"} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("prompt missing %q:\n%s", want, prompt)
		}
	}
}

func TestBuildPhasePromptIncludesPriorPhaseOutputForInspect(t *testing.T) {
	root := t.TempDir()
	paths := layout.New(root)
	if err := paths.EnsureRunDirs(); err != nil {
		t.Fatalf("EnsureRunDirs: %v", err)
	}
	planDir := paths.PhaseDir(1, "plan")
	if err := os.MkdirAll(planDir, 0o755); err != nil {
		t.Fatalf("MkdirAll(planDir): %v", err)
	}
	if err := os.WriteFile(filepath.Join(planDir, "plan.md"), []byte("## Checklist\n- P-1 verify\n"), 0o644); err != nil {
		t.Fatalf("WriteFile(plan.md): %v", err)
	}
	checkDir := paths.PhaseDir(2, "check")
	if err := os.MkdirAll(checkDir, 0o755); err != nil {
		t.Fatalf("MkdirAll(checkDir): %v", err)
	}
	result := FinalResult{
		TaskState: "done",
		Verdict:   "issues_found",
		VerifiedCriteria: []CriterionCheck{{
			Criterion: "tests pass",
			Met:       false,
			Evidence:  "build failed",
		}},
		Issues: []ReviewIssue{{
			ID:          "R1",
			Severity:    "must_fix",
			File:        "main.go",
			Excerpt:     "broken",
			Description: "fix it",
		}},
	}
	if err := paths.WriteJSON(filepath.Join(checkDir, "result.json"), result); err != nil {
		t.Fatalf("WriteJSON(result): %v", err)
	}
	prompt := buildPhasePrompt(request.Detail{RawRequest: "ship it"}, config.PhaseConfig{
		Name:         "inspect",
		Purpose:      "Supplement gaps",
		Instructions: "Inspect the result",
		OutputFile:   "inspect.md",
	}, Status{CompletedPhases: []string{"plan", "check"}}, paths, "", nil, nil)
	for _, want := range []string{
		"## Prior phase output",
		"Phase: check",
		"Verdict: issues_found",
		"### Verified criteria so far",
		"### Outstanding issues",
		`"id": "R1"`,
	} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("prompt missing %q:\n%s", want, prompt)
		}
	}
}

func TestBuildPhasePromptIncludesStructuredReviewIssuesForFix(t *testing.T) {
	prompt := buildPhasePrompt(request.Detail{
		Goal:       "Ship the fix",
		DoneWhen:   []string{"tests pass"},
		RawRequest: "please fix it",
	}, config.PhaseConfig{
		Name:         "fix",
		Purpose:      "Address review findings",
		Instructions: "Fix the change",
		OutputFile:   "fix.md",
	}, Status{CompletedPhases: []string{"plan", "review"}}, layout.New("/repo"), "main.go | 2 ++", nil, &priorReviewContext{
		PhaseName: "review",
		Result: FinalResult{
			Verdict: "issues_found",
			Issues: []ReviewIssue{{
				ID:          "R1",
				Severity:    "must_fix",
				File:        "main.go",
				Line:        12,
				Excerpt:     "bad branch",
				Description: "Handle the failing branch.",
			}},
		},
	})
	for _, want := range []string{
		"## Structured review issues",
		"Latest review phase: review",
		"Address every issue id below",
		`"id": "R1"`,
	} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("prompt missing %q:\n%s", want, prompt)
		}
	}
}

func TestBuildPhasePromptIncludesPriorInspectContextForReview(t *testing.T) {
	root := t.TempDir()
	paths := layout.New(root)
	if err := paths.EnsureRunDirs(); err != nil {
		t.Fatalf("EnsureRunDirs: %v", err)
	}
	planDir := paths.PhaseDir(1, "plan")
	if err := os.MkdirAll(planDir, 0o755); err != nil {
		t.Fatalf("MkdirAll(planDir): %v", err)
	}
	if err := os.WriteFile(filepath.Join(planDir, "plan.md"), []byte("## Checklist\n- P-1 verify\n"), 0o644); err != nil {
		t.Fatalf("WriteFile(plan.md): %v", err)
	}
	inspectDir := paths.PhaseDir(2, "inspect")
	if err := os.MkdirAll(inspectDir, 0o755); err != nil {
		t.Fatalf("MkdirAll(inspectDir): %v", err)
	}
	if err := os.WriteFile(filepath.Join(inspectDir, "inspect.md"), []byte("# Inspect\n\nSupplemented P-1.\n"), 0o644); err != nil {
		t.Fatalf("WriteFile(inspect.md): %v", err)
	}
	result := FinalResult{
		TaskState: "done",
		Verdict:   "clean",
		SummaryMD: "Supplemented missing checklist coverage.",
		AddressedIssues: []IssueResolution{{
			ID:          "R1",
			Resolution:  "fixed",
			Description: "covered the missing path",
		}},
	}
	if err := paths.WriteJSON(filepath.Join(inspectDir, "result.json"), result); err != nil {
		t.Fatalf("WriteJSON(result): %v", err)
	}
	prompt := buildPhasePrompt(request.Detail{
		DoneWhen:   []string{"tests pass"},
		RawRequest: "please review it",
	}, config.PhaseConfig{
		Name:         "review",
		Purpose:      "Review the result",
		Instructions: "Review the change",
		OutputFile:   "review.md",
	}, Status{CompletedPhases: []string{"plan", "inspect"}}, paths, "", nil, nil)
	for _, want := range []string{
		"## Prior inspect artifact",
		"Supplemented P-1",
		"## Prior inspect output",
		"Phase: inspect",
		"Summary: Supplemented missing checklist coverage.",
		"### Inspect addressed issues",
	} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("prompt missing %q:\n%s", want, prompt)
		}
	}
}

func TestBuildPhasePromptIncludesEnvironmentContext(t *testing.T) {
	prompt := buildPhasePrompt(request.Detail{RawRequest: "ship it"}, config.PhaseConfig{
		Name:         "implement",
		Purpose:      "Implement the change",
		Instructions: "Implement the work",
		OutputFile:   "implement.md",
	}, Status{}, layout.New("/repo"), "", []string{
		"Preferred provider `claude` is unavailable for phase `plan`.",
		"Fallback provider `codex` will be used for this phase.",
	}, nil)
	for _, want := range []string{
		"## Environment context",
		"Preferred provider `claude` is unavailable",
		"Fallback provider `codex` will be used",
	} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("prompt missing %q:\n%s", want, prompt)
		}
	}
}

func TestBuildPhasePromptWithPriorRunContext(t *testing.T) {
	prompt := buildPhasePrompt(request.Detail{
		RawRequest: "ship it",
		PriorRunContext: &runctx.Context{
			Request: runctx.RequestSummary{
				Goal: "Prior goal",
			},
			Outcome: runctx.Outcome{
				TaskState:  "blocked",
				SummaryMD:  "verification incomplete",
				Verdict:    "partial",
				NextAction: "finish verification",
			},
			Carryover: runctx.Carryover{
				LatestPhase:  "review",
				ChangedFiles: []string{"main.go", "go.mod"},
				OutstandingIssues: []runctx.OutstandingIssue{{
					ID:          "R1",
					Severity:    "must_fix",
					Description: "handle the failing branch",
				}},
				VerifiedCriteria: []runctx.VerifiedCriterion{{
					Criterion: "tests pass",
					Met:       true,
				}, {
					Criterion: "docs updated",
					Met:       false,
				}},
			},
		},
	}, config.PhaseConfig{
		Name:         "implement",
		Purpose:      "Implement the change",
		Instructions: "Implement the work",
		OutputFile:   "implement.md",
	}, Status{}, layout.New("/repo"), "", nil, nil)
	for _, want := range []string{
		"## Prior run context",
		"Prior goal: Prior goal",
		"Prior outcome: verification incomplete (task_state=blocked)",
		"Prior verdict: partial",
		"Latest phase completed: review",
		"Changed files from prior run:",
		"- main.go",
		"Outstanding issues from prior run:",
		"- R1 [must_fix]: handle the failing branch",
		"Verified criteria from prior run:",
		"- tests pass (met)",
		"- docs updated (not met)",
		"Recommended next action: finish verification",
	} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("prompt missing %q:\n%s", want, prompt)
		}
	}
}

func TestBuildPhasePromptWithoutPriorRunContext(t *testing.T) {
	prompt := buildPhasePrompt(request.Detail{
		RawRequest: "ship it",
	}, config.PhaseConfig{
		Name:         "implement",
		Purpose:      "Implement the change",
		Instructions: "Implement the work",
		OutputFile:   "implement.md",
	}, Status{}, layout.New("/repo"), "", nil, nil)
	for _, unwanted := range []string{
		"## Prior run context",
		"Prior goal:",
		"Outstanding issues from prior run:",
		"Recommended next action:",
	} {
		if strings.Contains(prompt, unwanted) {
			t.Fatalf("prompt unexpectedly contains %q:\n%s", unwanted, prompt)
		}
	}
}

func TestRunIDFromDir(t *testing.T) {
	tests := []struct {
		dir  string
		want string
	}{
		{"/repo/.orxtr2/runs/run-20260411T010203-abcd", "20260411T010203-abcd"},
		{"/repo/.orxtr2/runs/run-abc", "abc"},
		{"/repo/.orxtr2/current", "current"},
		{"run-x", "x"},
	}
	for _, tc := range tests {
		if got := runIDFromDir(tc.dir); got != tc.want {
			t.Errorf("runIDFromDir(%q) = %q, want %q", tc.dir, got, tc.want)
		}
	}
}

func TestRequestConstraints(t *testing.T) {
	detail := request.Detail{
		Constraints: request.ConstraintSet{
			Required:  []string{"must be safe", ""},
			Forbidden: []string{"no hacks", ""},
		},
	}
	got := requestConstraints(detail)
	want := []string{"must be safe", "forbidden: no hacks"}
	if len(got) != len(want) {
		t.Fatalf("requestConstraints = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("requestConstraints[%d] = %q, want %q", i, got[i], want[i])
		}
	}
}

func TestExportRunContextWarnsOnFailure(t *testing.T) {
	root := initGitRepo(t)
	cfg := config.Default(root)
	rt := Runtime{Broker: &fakeBroker{}}
	result, err := rt.Run(context.Background(), RunOptions{
		Request:           "## Goal\nDo something\n\n## Tasks\n- code\n\n## Done When\n- tests pass\n",
		RequestSource:     "inline",
		Config:            cfg,
		Workspace:         workspace.Info{Root: root, InvocationCWD: root, IsGitRepo: true},
		Layout:            layout.New(root),
		ProviderHint:      "codex",
		WorktreeMode:      "off",
		OutputContextPath: filepath.Join(root, "nonexistent", "\x00", "ctx.json"),
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	found := false
	for _, w := range result.Warnings {
		if strings.Contains(w, "failed to write output context") {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected output context warning, got warnings: %v", result.Warnings)
	}
}

func TestExportRunContextProducesValidFile(t *testing.T) {
	root := initGitRepo(t)
	cfg := config.Default(root)
	outputPath := filepath.Join(t.TempDir(), "ctx.json")
	rt := Runtime{Broker: &fakeBroker{}}
	_, err := rt.Run(context.Background(), RunOptions{
		Request:           "## Goal\nRefactor handlers\n\n## Tasks\n- extract helpers\n\n## Done When\n- tests pass\n",
		RequestSource:     "inline",
		Config:            cfg,
		Workspace:         workspace.Info{Root: root, InvocationCWD: root, IsGitRepo: true},
		Layout:            layout.New(root),
		ProviderHint:      "codex",
		WorktreeMode:      "off",
		OutputContextPath: outputPath,
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	exported, err := runctx.Load(outputPath)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if exported.Version != 1 {
		t.Errorf("version = %d, want 1", exported.Version)
	}
	if exported.Kind != "orxtr2/run-context" {
		t.Errorf("kind = %q", exported.Kind)
	}
	if exported.SourceRun.RunID == "" {
		t.Error("source_run.run_id is empty")
	}
	if exported.Outcome.TaskState == "" {
		t.Error("outcome.task_state is empty")
	}
	if exported.Request.Goal == "" {
		t.Error("request.goal is empty")
	}
}

func TestFinalSchemaForPhaseAddsStructuredVerificationFields(t *testing.T) {
	checkSchema := finalSchemaForPhase(config.PhaseConfig{Name: "check"}, true)
	for _, want := range []string{
		`"verified_criteria"`,
		`"required":["task_state","verdict","summary_md","next_action","questions","warnings","verified_criteria"]`,
		`"verdict":{"enum":["","clean","issues_found","partial"],"type":"string"}`,
	} {
		if !strings.Contains(checkSchema, want) {
			t.Fatalf("check schema missing %q: %s", want, checkSchema)
		}
	}
	reviewSchema := finalSchemaForPhase(config.PhaseConfig{Name: "review"}, true)
	if !strings.Contains(reviewSchema, `"issues"`) {
		t.Fatalf("review schema missing issues: %s", reviewSchema)
	}
	fixSchema := finalSchemaForPhase(config.PhaseConfig{Name: "fix"}, false)
	if !strings.Contains(fixSchema, `"addressed_issues"`) {
		t.Fatalf("fix schema missing addressed_issues: %s", fixSchema)
	}
}

func TestFinalSchemaForInspectPhase(t *testing.T) {
	inspectSchema := finalSchemaForPhase(config.PhaseConfig{Name: "inspect"}, false)
	for _, want := range []string{
		`"verified_criteria"`,
		`"issues"`,
		`"addressed_issues"`,
		`"required":["id","severity","file","line","excerpt","description"]`,
	} {
		if !strings.Contains(inspectSchema, want) {
			t.Fatalf("inspect schema missing %q: %s", want, inspectSchema)
		}
	}
}

func TestMaterializeArtifactsRecreatesPhaseDir(t *testing.T) {
	root := t.TempDir()
	phaseDir := filepath.Join(root, "missing", "phase")
	paths, err := materializeArtifacts(phaseDir, "implement.md", map[string]string{"implement.md": "summary\n"})
	if err != nil {
		t.Fatalf("materializeArtifacts: %v", err)
	}
	if len(paths) != 1 {
		t.Fatalf("paths = %#v", paths)
	}
	body, err := os.ReadFile(filepath.Join(phaseDir, "implement.md"))
	if err != nil {
		t.Fatalf("ReadFile(implement.md): %v", err)
	}
	if string(body) != "summary\n" {
		t.Fatalf("artifact body = %q", string(body))
	}
}

func TestMaterializeArtifactsRejectsUnsafeNames(t *testing.T) {
	for _, name := range []string{"../implement.md", "nested/implement.md", `nested\implement.md`, ".."} {
		t.Run(name, func(t *testing.T) {
			_, err := materializeArtifacts(t.TempDir(), "implement.md", map[string]string{name: "summary\n"})
			if err == nil {
				t.Fatal("expected unsafe artifact name error")
			}
		})
	}
}

func TestMaterializeArtifactsRejectsTrimmedNameCollisions(t *testing.T) {
	_, err := materializeArtifacts(t.TempDir(), "implement.md", map[string]string{
		"implement.md":  "summary\n",
		" implement.md": "other\n",
	})
	if err == nil {
		t.Fatal("expected duplicate artifact name error")
	}
}

func TestRunPhaseRecreatesOutputDirBeforeMaterializingArtifacts(t *testing.T) {
	root := t.TempDir()
	phaseDir := filepath.Join(root, ".orxtr2", "current", "phases", "02-implement")
	if err := os.MkdirAll(phaseDir, 0o755); err != nil {
		t.Fatalf("MkdirAll(phaseDir): %v", err)
	}
	rt := Runtime{Broker: deletingOutputDirBroker{}}
	result, artifactPaths, warnings, err := rt.runPhase(context.Background(), config.PhaseConfig{
		Name:       "implement",
		Kind:       "agent",
		Mode:       "mutate",
		Provider:   "codex",
		Model:      "gpt-5.4-mini",
		Effort:     "medium",
		OutputFile: "implement.md",
	}, root, phaseDir, "prompt", `{"type":"object"}`, false, config.Config{})
	if err != nil {
		t.Fatalf("runPhase: %v", err)
	}
	if len(warnings) != 0 {
		t.Fatalf("warnings = %#v", warnings)
	}
	if result.TaskState != "done" {
		t.Fatalf("task state = %q", result.TaskState)
	}
	want := filepath.Join(phaseDir, "implement.md")
	if len(artifactPaths) != 1 || artifactPaths[0] != want {
		t.Fatalf("artifactPaths = %#v, want [%q]", artifactPaths, want)
	}
	body, err := os.ReadFile(want)
	if err != nil {
		t.Fatalf("ReadFile(implement.md): %v", err)
	}
	if string(body) != "# implement\n" {
		t.Fatalf("artifact body = %q", string(body))
	}
}

func TestGitDiffStatReturnsWorkingTreeSummary(t *testing.T) {
	root := initGitRepo(t)
	writeFile(t, filepath.Join(root, "main.go"), "package main\nfunc main() { println(\"changed\") }\n")
	diff := gitDiffStat(context.Background(), root)
	if diff == "" || !strings.Contains(diff, "main.go") {
		t.Fatalf("diff = %q", diff)
	}
}

func TestGitDiffStatIncludesStagedAndUntrackedChanges(t *testing.T) {
	root := initGitRepo(t)
	writeFile(t, filepath.Join(root, "main.go"), "package main\nfunc main() { println(\"staged\") }\n")
	runGit(t, root, "add", "main.go")
	writeFile(t, filepath.Join(root, "extra.txt"), "untracked\n")
	diff := gitDiffStat(context.Background(), root)
	for _, want := range []string{"staged diff --stat", "main.go", "untracked files", "extra.txt"} {
		if !strings.Contains(diff, want) {
			t.Fatalf("diff missing %q:\n%s", want, diff)
		}
	}
}

func TestGitBoundedDiffPreservesFileBoundariesAndListsOmittedFiles(t *testing.T) {
	root := initGitRepo(t)
	writeFile(t, filepath.Join(root, "main.go"), "package main\n\nfunc main() {\n\tprintln(\"changed\")\n\tprintln(\"again\")\n}\n")
	writeFile(t, filepath.Join(root, "main_test.go"), "package main\n\nimport \"testing\"\n\nfunc TestOK(t *testing.T) {\n\tt.Log(\"changed\")\n\tt.Log(\"again\")\n}\n")
	diff := gitBoundedDiff(context.Background(), root, 4096)
	if !strings.Contains(diff, "diff --git a/main.go b/main.go") {
		t.Fatalf("diff missing first file:\n%s", diff)
	}
	if !strings.Contains(diff, "diff --git a/main_test.go b/main_test.go") {
		t.Fatalf("diff missing second file:\n%s", diff)
	}
	small := gitBoundedDiff(context.Background(), root, 220)
	if !strings.Contains(small, "diff --git a/main.go b/main.go") {
		t.Fatalf("small budget diff missing first file:\n%s", small)
	}
	if !strings.Contains(small, "omitted files:") || !strings.Contains(small, "main_test.go") {
		t.Fatalf("small budget diff missing omitted note:\n%s", small)
	}
}

func TestGitBoundedDiffTruncatesSingleLargeFile(t *testing.T) {
	root := initGitRepo(t)
	writeFile(t, filepath.Join(root, "main.go"), "package main\n\nfunc main() {\n\tprintln(\"changed\")\n\tprintln(\"again\")\n}\n")
	diff := gitBoundedDiff(context.Background(), root, 50)
	if strings.Contains(diff, "... (truncated)") {
		t.Fatalf("diff should preserve file boundaries:\n%s", diff)
	}
	if !strings.Contains(diff, "omitted files: main.go") {
		t.Fatalf("expected omitted file note:\n%s", diff)
	}
}

func TestGitBoundedDiffIncludesUntrackedSnippets(t *testing.T) {
	root := initGitRepo(t)
	writeFile(t, filepath.Join(root, "notes.txt"), "hello from untracked file\n")
	diff := gitBoundedDiff(context.Background(), root, 4096)
	for _, want := range []string{"untracked notes.txt", "hello from untracked file"} {
		if !strings.Contains(diff, want) {
			t.Fatalf("diff missing %q:\n%s", want, diff)
		}
	}
}

func TestGitContextSkipsRuntimeArtifacts(t *testing.T) {
	root := initGitRepo(t)
	if err := os.MkdirAll(filepath.Join(root, ".orxtr2", "current", "phases", "01-plan"), 0o755); err != nil {
		t.Fatalf("MkdirAll(.orxtr2): %v", err)
	}
	if err := os.MkdirAll(filepath.Join(root, ".orxtr", "current"), 0o755); err != nil {
		t.Fatalf("MkdirAll(.orxtr): %v", err)
	}
	writeFile(t, filepath.Join(root, ".orxtr2", "current", "phases", "01-plan", "large.md"), strings.Repeat("x", 9000))
	writeFile(t, filepath.Join(root, ".orxtr", "current", "legacy.md"), "legacy runtime artifact\n")
	diff := gitBoundedDiff(context.Background(), root, 4096)
	stat := gitDiffStat(context.Background(), root)
	for _, text := range []string{diff, stat} {
		if strings.Contains(text, ".orxtr") || strings.Contains(text, strings.Repeat("x", 100)) {
			t.Fatalf("runtime artifacts should be excluded from git context:\n%s", text)
		}
	}
}

func TestGitBoundedDiffSummarizesBinaryUntrackedFiles(t *testing.T) {
	root := initGitRepo(t)
	if err := os.WriteFile(filepath.Join(root, "notes.bin"), []byte{'a', 0, 'b'}, 0o644); err != nil {
		t.Fatalf("WriteFile(notes.bin): %v", err)
	}
	diff := gitBoundedDiff(context.Background(), root, 4096)
	for _, want := range []string{"untracked notes.bin", "(binary file, 3 bytes)"} {
		if !strings.Contains(diff, want) {
			t.Fatalf("diff missing %q:\n%s", want, diff)
		}
	}
}

func TestLatestReviewContextOnlyUsesImmediatelyPreviousReview(t *testing.T) {
	root := t.TempDir()
	paths := layout.New(root)
	if err := paths.EnsureRunDirs(); err != nil {
		t.Fatalf("EnsureRunDirs: %v", err)
	}
	reviewDir := paths.PhaseDir(2, "review")
	if err := os.MkdirAll(reviewDir, 0o755); err != nil {
		t.Fatalf("MkdirAll(reviewDir): %v", err)
	}
	if err := paths.WriteJSON(filepath.Join(reviewDir, "result.json"), FinalResult{
		TaskState: "done",
		Verdict:   "issues_found",
		Issues: []ReviewIssue{{
			ID:          "R1",
			Severity:    "must_fix",
			File:        "main.go",
			Excerpt:     "bad code",
			Description: "fix it",
		}},
	}); err != nil {
		t.Fatalf("WriteJSON(result): %v", err)
	}
	ctx, err := latestReviewContext(paths, Status{CompletedPhases: []string{"plan", "review", "check"}})
	if err != nil {
		t.Fatalf("latestReviewContext: %v", err)
	}
	if ctx != nil {
		t.Fatalf("latestReviewContext = %+v, want nil when previous phase is not review", ctx)
	}
}

func TestRuntimeRunMarksInterruptedOnContextCancel(t *testing.T) {
	root := t.TempDir()
	cfg := config.Default(root)
	cfg.Phases = cfg.Phases[:1]
	broker := &contextAwareBlockingBroker{phaseStarted: make(chan struct{})}
	rt := Runtime{Broker: broker}
	ctx, cancel := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() {
		_, err := rt.Run(ctx, RunOptions{
			Request:       "## Goal\nImplement\n\n## Tasks\n- code\n\n## Done When\n- tests pass\n",
			RequestSource: "inline",
			Config:        cfg,
			Workspace: workspace.Info{
				Root:          root,
				InvocationCWD: root,
			},
			Layout:       layout.New(root),
			ProviderHint: "codex",
			WorktreeMode: "off",
		})
		errCh <- err
	}()
	<-broker.phaseStarted
	cancel()
	if err := <-errCh; err == nil {
		t.Fatal("expected interruption error")
	}
	data, err := os.ReadFile(filepath.Join(root, ".orxtr2", "current", "status.json"))
	if err != nil {
		t.Fatalf("ReadFile(status): %v", err)
	}
	var status Status
	if err := json.Unmarshal(data, &status); err != nil {
		t.Fatalf("Unmarshal(status): %v", err)
	}
	if status.RunState != "interrupted" || status.TaskState != "retryable_error" || !strings.Contains(status.Summary, "run interrupted:") {
		t.Fatalf("status = %+v", status)
	}
}

func TestRuntimeRunMarksTimedOutPhaseAsRetryableError(t *testing.T) {
	root := t.TempDir()
	cfg := config.Default(root)
	cfg.Phases = cfg.Phases[:1]
	cfg.Phases[0].TimeoutSeconds = 1
	broker := &contextAwareBlockingBroker{phaseStarted: make(chan struct{})}
	rt := Runtime{Broker: broker}
	_, err := rt.Run(context.Background(), RunOptions{
		Request:       "## Goal\nImplement\n\n## Tasks\n- code\n\n## Done When\n- tests pass\n",
		RequestSource: "inline",
		Config:        cfg,
		Workspace: workspace.Info{
			Root:          root,
			InvocationCWD: root,
		},
		Layout:       layout.New(root),
		ProviderHint: "codex",
		WorktreeMode: "off",
	})
	if err == nil {
		t.Fatal("expected timeout error")
	}
	data, readErr := os.ReadFile(filepath.Join(root, ".orxtr2", "current", "status.json"))
	if readErr != nil {
		t.Fatalf("ReadFile(status): %v", readErr)
	}
	var status Status
	if err := json.Unmarshal(data, &status); err != nil {
		t.Fatalf("Unmarshal(status): %v", err)
	}
	if status.RunState != "finished" || status.TaskState != "retryable_error" || !strings.Contains(status.Summary, "timed out after 1s") {
		t.Fatalf("status = %+v", status)
	}
}

func TestRunAcceptanceHonorsContextTimeout(t *testing.T) {
	root := t.TempDir()
	phaseDir := filepath.Join(root, "phase")
	if err := os.MkdirAll(phaseDir, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	result, _, err := runAcceptance(ctx, root, phaseDir, "acceptance.md", []string{"sleep 1"}, "timed command")
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("runAcceptance error = %v", err)
	}
	if result.TaskState != "" || result.SummaryMD != "" || result.NextAction != "" || len(result.Questions) != 0 || len(result.Warnings) != 0 || len(result.Artifacts) != 0 || result.Verdict != "" {
		t.Fatalf("result = %+v, want zero value", result)
	}
}

func TestValidatePhaseResultDowngradesCleanWithoutEvidence(t *testing.T) {
	result := FinalResult{
		TaskState: "done",
		Verdict:   "clean",
		VerifiedCriteria: []CriterionCheck{{
			Criterion: "tests pass",
			Met:       true,
		}},
	}
	warnings, _ := validatePhaseResult(config.PhaseConfig{Name: "review"}, request.Detail{
		DoneWhen: []string{"tests pass"},
	}, &result, nil)
	if len(warnings) == 0 {
		t.Fatal("expected warnings")
	}
	if result.Verdict != "partial" {
		t.Fatalf("verdict = %q, want partial", result.Verdict)
	}
	found := false
	for _, w := range warnings {
		if strings.Contains(w, "cannot return clean without evidence") {
			found = true
		}
	}
	if !found {
		t.Fatalf("warnings missing evidence complaint: %v", warnings)
	}
}

func TestValidatePhaseResultDowngradesCleanOnCriterionMismatch(t *testing.T) {
	result := FinalResult{
		TaskState: "done",
		Verdict:   "clean",
		VerifiedCriteria: []CriterionCheck{{
			Criterion: "wrong criterion",
			Met:       true,
			Evidence:  "looked okay",
		}},
	}
	warnings, _ := validatePhaseResult(config.PhaseConfig{Name: "review"}, request.Detail{
		DoneWhen: []string{"tests pass"},
	}, &result, nil)
	if result.Verdict != "partial" {
		t.Fatalf("verdict = %q, want partial", result.Verdict)
	}
	found := false
	for _, w := range warnings {
		if strings.Contains(w, "text mismatch") {
			found = true
		}
	}
	if !found {
		t.Fatalf("warnings missing mismatch complaint: %v", warnings)
	}
}

func TestValidatePhaseResultToleratesBacktickDifferences(t *testing.T) {
	result := FinalResult{
		TaskState: "done",
		Verdict:   "clean",
		VerifiedCriteria: []CriterionCheck{{
			Criterion: "focuspulse --top N prints only the N longest sessions.",
			Met:       true,
			Evidence:  "confirmed by test output",
		}},
	}
	warnings, _ := validatePhaseResult(config.PhaseConfig{Name: "check"}, request.Detail{
		DoneWhen: []string{"`focuspulse --top N` prints only the N longest sessions."},
	}, &result, nil)
	if result.Verdict != "clean" {
		t.Fatalf("verdict = %q, want clean (backtick difference should be tolerated)", result.Verdict)
	}
	for _, w := range warnings {
		if strings.Contains(w, "text mismatch") {
			t.Fatalf("unexpected text mismatch warning: %s", w)
		}
	}
}

func TestNormalizeCriterionText(t *testing.T) {
	tests := []struct {
		a, b string
	}{
		{"`focuspulse --top N` prints only the top sessions.", "focuspulse --top N prints only the top sessions."},
		{"**bold** and *italic* text", "bold and italic text"},
		{"uses  _underscored_  word", "uses underscored word"},
		{"  extra   spaces  ", "extra spaces"},
	}
	for _, tt := range tests {
		if normalizeCriterionText(tt.a) != normalizeCriterionText(tt.b) {
			t.Errorf("normalizeCriterionText(%q) != normalizeCriterionText(%q)", tt.a, tt.b)
		}
	}
}

func TestValidatePhaseResultWarnsIssuesFoundWithoutStructuredIssues(t *testing.T) {
	result := FinalResult{
		TaskState: "done",
		Verdict:   "issues_found",
		VerifiedCriteria: []CriterionCheck{{
			Criterion: "tests pass",
			Met:       false,
			Evidence:  "missing regression test",
		}},
	}
	warnings, retry := validatePhaseResult(config.PhaseConfig{Name: "review"}, request.Detail{
		DoneWhen: []string{"tests pass"},
	}, &result, nil)
	if len(warnings) == 0 {
		t.Fatal("expected warnings")
	}
	if !retry {
		t.Fatal("expected retry=true for issues_found with no structured issues")
	}
	found := false
	for _, w := range warnings {
		if strings.Contains(w, "no structured issues") {
			found = true
		}
	}
	if !found {
		t.Fatalf("warnings missing structured issues complaint: %v", warnings)
	}
}

func TestValidatePhaseResultWarnsFixWithoutAddressingAllReviewIssues(t *testing.T) {
	result := FinalResult{
		TaskState: "done",
		AddressedIssues: []IssueResolution{{
			ID:          "R1",
			Resolution:  "fixed",
			Description: "handled it",
		}},
	}
	warnings, _ := validatePhaseResult(config.PhaseConfig{Name: "fix"}, request.Detail{}, &result, &priorReviewContext{
		PhaseName: "review",
		Result: FinalResult{
			Issues: []ReviewIssue{
				{ID: "R1", Severity: "must_fix", Description: "first", File: "a.go", Excerpt: "first"},
				{ID: "R2", Severity: "must_fix", Description: "second", File: "b.go", Excerpt: "second"},
			},
		},
	})
	if len(warnings) == 0 {
		t.Fatal("expected warnings")
	}
	found := false
	for _, w := range warnings {
		if strings.Contains(w, `did not address upstream review issue "R2"`) {
			found = true
		}
	}
	if !found {
		t.Fatalf("warnings missing unaddressed issue complaint: %v", warnings)
	}
}

func TestValidatePhaseResultAcceptsStructuredCleanReview(t *testing.T) {
	result := FinalResult{
		TaskState: "done",
		Verdict:   "clean",
		VerifiedCriteria: []CriterionCheck{{
			Criterion: "tests pass",
			Met:       true,
			Evidence:  "go test ./... passed",
		}},
	}
	warnings, retry := validatePhaseResult(config.PhaseConfig{Name: "review"}, request.Detail{
		DoneWhen: []string{"tests pass"},
	}, &result, nil)
	if len(warnings) != 0 {
		t.Fatalf("unexpected warnings: %v", warnings)
	}
	if retry {
		t.Fatal("unexpected retry for clean review")
	}
	if result.Verdict != "clean" {
		t.Fatalf("verdict = %q, want clean", result.Verdict)
	}
}

func TestRuntimeRunMarksTimedOutAcceptancePhaseAsRetryableError(t *testing.T) {
	root := t.TempDir()
	cfg := config.Default(root)
	cfg.Phases = []config.PhaseConfig{{
		Name:           "acceptance",
		Kind:           "command",
		Mode:           "command",
		Purpose:        "Run acceptance commands",
		Instructions:   "Run acceptance commands in the execution root.",
		OutputFile:     "acceptance.md",
		MaxRuns:        1,
		TimeoutSeconds: 1,
	}}
	cfg.Acceptance.Commands = []string{"sleep 2"}
	cfg.Acceptance.Heuristic = "command timeout test"
	rt := Runtime{}
	_, err := rt.Run(context.Background(), RunOptions{
		Request:       "Goal: verify timeout",
		RequestSource: "inline",
		Config:        cfg,
		Workspace: workspace.Info{
			Root:          root,
			InvocationCWD: root,
		},
		Layout:       layout.New(root),
		ProviderHint: "codex",
		WorktreeMode: "off",
	})
	if err == nil {
		t.Fatal("expected timeout error")
	}
	data, readErr := os.ReadFile(filepath.Join(root, ".orxtr2", "current", "status.json"))
	if readErr != nil {
		t.Fatalf("ReadFile(status): %v", readErr)
	}
	var status Status
	if err := json.Unmarshal(data, &status); err != nil {
		t.Fatalf("Unmarshal(status): %v", err)
	}
	if status.RunState != "finished" || status.TaskState != "retryable_error" || !strings.Contains(status.Summary, "timed out after 1s") {
		t.Fatalf("status = %+v", status)
	}
}

func TestRuntimeRunMarksInterruptedAcceptancePhaseOnContextCancel(t *testing.T) {
	root := t.TempDir()
	cfg := config.Default(root)
	cfg.Phases = []config.PhaseConfig{{
		Name:         "acceptance",
		Kind:         "command",
		Mode:         "command",
		Purpose:      "Run acceptance commands",
		Instructions: "Run acceptance commands in the execution root.",
		OutputFile:   "acceptance.md",
		MaxRuns:      1,
	}}
	cfg.Acceptance.Commands = []string{"sleep 30"}
	cfg.Acceptance.Heuristic = "command interrupt test"
	rt := Runtime{}
	ctx, cancel := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() {
		_, err := rt.Run(ctx, RunOptions{
			Request:       "Goal: verify interrupt",
			RequestSource: "inline",
			Config:        cfg,
			Workspace: workspace.Info{
				Root:          root,
				InvocationCWD: root,
			},
			Layout:       layout.New(root),
			ProviderHint: "codex",
			WorktreeMode: "off",
		})
		errCh <- err
	}()
	time.Sleep(100 * time.Millisecond)
	cancel()
	if err := <-errCh; err == nil {
		t.Fatal("expected interruption error")
	}
	data, readErr := os.ReadFile(filepath.Join(root, ".orxtr2", "current", "status.json"))
	if readErr != nil {
		t.Fatalf("ReadFile(status): %v", readErr)
	}
	var status Status
	if err := json.Unmarshal(data, &status); err != nil {
		t.Fatalf("Unmarshal(status): %v", err)
	}
	if status.RunState != "interrupted" || status.TaskState != "retryable_error" || !strings.Contains(status.Summary, "run interrupted:") {
		t.Fatalf("status = %+v", status)
	}
}

type requiredArtifactBroker struct{}

func (r *requiredArtifactBroker) Check(context.Context, string) error { return nil }

func (r *requiredArtifactBroker) Run(context.Context, model.Call) (json.RawMessage, error) {
	return json.RawMessage(`{"task_state":"done","verdict":"clean","summary_md":"review summary","next_action":"none","questions":[],"warnings":[],"issues":[],"artifacts":{}}`), nil
}

type InfoResult struct {
	Mode           string `json:"mode"`
	ManagedRoot    string `json:"managed_root"`
	FallbackReason string `json:"fallback_reason"`
}

func initGitRepo(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "go.mod"), "module example.com/test\n\ngo 1.26.0\n")
	writeFile(t, filepath.Join(root, "main.go"), "package main\nfunc main() {}\n")
	writeFile(t, filepath.Join(root, "main_test.go"), "package main\nimport \"testing\"\nfunc TestOK(t *testing.T){}\n")
	runGit(t, root, "init")
	runGit(t, root, "config", "user.email", "test@example.com")
	runGit(t, root, "config", "user.name", "Test User")
	runGit(t, root, "add", ".")
	runGit(t, root, "commit", "-m", "init")
	return root
}

func gitHead(t *testing.T, dir string) string {
	t.Helper()
	cmd := exec.Command("git", "rev-parse", "HEAD")
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git rev-parse HEAD: %v", err)
	}
	return strings.TrimSpace(string(out))
}

func runGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, strings.TrimSpace(string(out)))
	}
}

func writeFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatalf("WriteFile %s: %v", path, err)
	}
}

func assertFileMode(t *testing.T, path string, want os.FileMode) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("Stat(%s): %v", path, err)
	}
	if got := info.Mode().Perm(); got != want {
		t.Fatalf("mode(%s) = %v, want %v", path, got, want)
	}
}

type blockingPhaseBroker struct {
	phaseStarted chan struct{}
	releasePhase chan struct{}
	routerCalls  int
}

func (b *blockingPhaseBroker) Check(context.Context, string) error { return nil }

func (b *blockingPhaseBroker) Run(_ context.Context, call model.Call) (json.RawMessage, error) {
	if isHandoffCall(call) {
		return handoffRaw(), nil
	}
	if strings.Contains(call.SchemaJSON, `"decision"`) {
		b.routerCalls++
		if b.routerCalls == 1 {
			return json.RawMessage(`{"decision":"done","next_phase":"","reason":"complete","questions":[]}`), nil
		}
		return json.RawMessage(`{"decision":"done","next_phase":"","reason":"complete","questions":[]}`), nil
	}
	close(b.phaseStarted)
	<-b.releasePhase
	return json.RawMessage(`{"task_state":"done","verdict":"","summary_md":"plan done","next_action":"none","questions":[],"warnings":[],"artifacts":{"plan.md":"# plan\n"}}`), nil
}

type contextAwareBlockingBroker struct {
	phaseStarted chan struct{}
}

func (b *contextAwareBlockingBroker) Check(context.Context, string) error { return nil }

func (b *contextAwareBlockingBroker) Run(ctx context.Context, call model.Call) (json.RawMessage, error) {
	if strings.Contains(call.SchemaJSON, `"done_when"`) {
		return json.RawMessage(`{"goal":"goal","tasks":["task"],"done_when":["done"],"notes":[]}`), nil
	}
	if isHandoffCall(call) {
		return handoffRaw(), nil
	}
	if strings.Contains(call.SchemaJSON, `"decision"`) {
		return json.RawMessage(`{"decision":"done","next_phase":"","reason":"complete","questions":[]}`), nil
	}
	close(b.phaseStarted)
	<-ctx.Done()
	return nil, ctx.Err()
}

type phaseErrorBroker struct{}

func (p *phaseErrorBroker) Check(context.Context, string) error { return nil }

func (p *phaseErrorBroker) Run(_ context.Context, call model.Call) (json.RawMessage, error) {
	if isHandoffCall(call) {
		return handoffRaw(), nil
	}
	if strings.Contains(call.SchemaJSON, `"decision"`) {
		return json.RawMessage(`{"decision":"done","next_phase":"","reason":"complete","questions":[]}`), nil
	}
	if strings.Contains(call.SchemaJSON, `"done_when"`) {
		return json.RawMessage(`{"goal":"goal","tasks":["task"],"done_when":["done"],"notes":[]}`), nil
	}
	return nil, errors.New("phase failed")
}

type diagnosticPhaseBroker struct {
	phaseErr    error
	fallbackErr error
}

func (d *diagnosticPhaseBroker) Check(context.Context, string) error { return nil }

func (d *diagnosticPhaseBroker) Run(_ context.Context, call model.Call) (json.RawMessage, error) {
	if strings.Contains(call.SchemaJSON, `"done_when"`) {
		return json.RawMessage(`{"goal":"goal","tasks":["task"],"done_when":["tests pass"],"notes":[]}`), nil
	}
	if isHandoffCall(call) {
		return handoffRaw(), nil
	}
	if strings.Contains(call.SchemaJSON, `"decision"`) {
		return json.RawMessage(`{"decision":"done","next_phase":"","reason":"complete","questions":[]}`), nil
	}
	if call.Provider == "claude" {
		return nil, d.fallbackErr
	}
	return nil, d.phaseErr
}

type warningBroker struct {
	phaseCalls  int
	routerCalls int
}

func (w *warningBroker) Check(context.Context, string) error { return nil }

func (w *warningBroker) Run(_ context.Context, call model.Call) (json.RawMessage, error) {
	if isHandoffCall(call) {
		return handoffRaw(), nil
	}
	if strings.Contains(call.SchemaJSON, `"decision"`) {
		w.routerCalls++
		return json.RawMessage(`{"decision":"done","next_phase":"","reason":"complete","questions":[]}`), nil
	}
	w.phaseCalls++
	switch w.phaseCalls {
	case 1:
		return json.RawMessage(`{"task_state":"done","verdict":"","summary_md":"plan","next_action":"implement","questions":[],"warnings":["plan warning"],"artifacts":{"plan.md":"# plan\n"}}`), nil
	case 2:
		return json.RawMessage(`{"task_state":"done","verdict":"","summary_md":"implement","next_action":"check","questions":[],"warnings":["implement warning"],"artifacts":{"implement.md":"# implement\n"}}`), nil
	case 3:
		return json.RawMessage(`{"task_state":"done","verdict":"clean","summary_md":"check","next_action":"inspect","questions":[],"warnings":["check warning"],"verified_criteria":[{"criterion":"tests pass","met":true,"evidence":"verified in check"}],"artifacts":{"check.md":"# check\n"}}`), nil
	case 4:
		return json.RawMessage(`{"task_state":"done","verdict":"partial","summary_md":"inspect","next_action":"review","questions":[],"warnings":["inspect warning"],"verified_criteria":[{"criterion":"tests pass","met":true,"evidence":"inspect coverage"}],"issues":[],"addressed_issues":[],"artifacts":{"inspect.md":"# inspect\n"}}`), nil
	case 5:
		return json.RawMessage(`{"task_state":"done","verdict":"clean","summary_md":"review","next_action":"acceptance","questions":[],"warnings":["review warning"],"verified_criteria":[{"criterion":"tests pass","met":true,"evidence":"verified in review"}],"issues":[],"artifacts":{"review.md":"# review\n"}}`), nil
	default:
		return nil, errors.New("unexpected phase call")
	}
}

type acceptanceRetryBroker struct {
	implementCalls int
	routerCalls    int
}

func (a *acceptanceRetryBroker) Check(context.Context, string) error { return nil }

func (a *acceptanceRetryBroker) Run(_ context.Context, call model.Call) (json.RawMessage, error) {
	if isHandoffCall(call) {
		return handoffRaw(), nil
	}
	if strings.Contains(call.SchemaJSON, `"decision"`) {
		a.routerCalls++
		return nil, errors.New("router unavailable")
	}
	if strings.Contains(call.SchemaJSON, `"done_when"`) {
		return json.RawMessage(`{"goal":"goal","tasks":["task"],"done_when":["done"],"notes":[]}`), nil
	}
	switch {
	case strings.Contains(call.Prompt, "Current phase: implement"):
		a.implementCalls++
		if a.implementCalls == 2 {
			if err := os.WriteFile(filepath.Join(call.WorkspaceRoot, "fixed.txt"), []byte("ok\n"), 0o644); err != nil {
				return nil, err
			}
		}
		return json.RawMessage(`{"task_state":"done","verdict":"","summary_md":"implement done","next_action":"review","questions":[],"warnings":[],"artifacts":{"implement.md":"# implement\n"}}`), nil
	case strings.Contains(call.Prompt, "Current phase: check"):
		return json.RawMessage(`{"task_state":"done","verdict":"clean","summary_md":"check done","next_action":"inspect","questions":[],"warnings":[],"verified_criteria":[{"criterion":"acceptance passes","met":true,"evidence":"check reviewed current changes"}],"artifacts":{"check.md":"# check\n"}}`), nil
	case strings.Contains(call.Prompt, "Current phase: inspect"):
		return json.RawMessage(`{"task_state":"done","verdict":"partial","summary_md":"inspect done","next_action":"review","questions":[],"warnings":[],"verified_criteria":[{"criterion":"acceptance passes","met":true,"evidence":"inspect reviewed the retry context"}],"issues":[],"addressed_issues":[],"artifacts":{"inspect.md":"# inspect\n"}}`), nil
	case strings.Contains(call.Prompt, "Current phase: review"):
		return json.RawMessage(`{"task_state":"done","verdict":"clean","summary_md":"review done","next_action":"acceptance","questions":[],"warnings":[],"verified_criteria":[{"criterion":"acceptance passes","met":true,"evidence":"review found no blockers"}],"issues":[],"artifacts":{"review.md":"# review\n"}}`), nil
	case strings.Contains(call.Prompt, "Current phase: plan"):
		return json.RawMessage(`{"task_state":"done","verdict":"","summary_md":"plan done","next_action":"next","questions":[],"warnings":[],"artifacts":{"plan.md":"# plan\n"}}`), nil
	case strings.Contains(call.Prompt, "Current phase: fix"):
		return json.RawMessage(`{"task_state":"done","verdict":"","summary_md":"fix done","next_action":"next","questions":[],"warnings":[],"addressed_issues":[],"artifacts":{"fix.md":"# fix\n"}}`), nil
	default:
		return nil, errors.New("unexpected phase prompt")
	}
}

type reReviewBroker struct {
	reviewCalls int
}

func (r *reReviewBroker) Check(context.Context, string) error { return nil }

func (r *reReviewBroker) Run(_ context.Context, call model.Call) (json.RawMessage, error) {
	if strings.Contains(call.SchemaJSON, `"done_when"`) {
		return json.RawMessage(`{"goal":"goal","tasks":["task"],"done_when":["fixed.txt exists"],"notes":[]}`), nil
	}
	if isHandoffCall(call) {
		return handoffRaw(), nil
	}
	if strings.Contains(call.SchemaJSON, `"decision"`) {
		return nil, errors.New("router should not be needed")
	}
	switch {
	case strings.Contains(call.Prompt, "Current phase: plan"):
		return json.RawMessage(`{"task_state":"done","verdict":"","summary_md":"plan done","next_action":"implement","questions":[],"warnings":[],"artifacts":{"plan.md":"# plan\n"}}`), nil
	case strings.Contains(call.Prompt, "Current phase: implement"):
		return json.RawMessage(`{"task_state":"done","verdict":"","summary_md":"implement done","next_action":"check","questions":[],"warnings":[],"artifacts":{"implement.md":"# implement\n"}}`), nil
	case strings.Contains(call.Prompt, "Current phase: check"):
		return json.RawMessage(`{"task_state":"done","verdict":"clean","summary_md":"check done","next_action":"inspect","questions":[],"warnings":[],"verified_criteria":[{"criterion":"fixed.txt exists","met":true,"evidence":"lightweight check"}],"artifacts":{"check.md":"# check\n"}}`), nil
	case strings.Contains(call.Prompt, "Current phase: inspect"):
		return json.RawMessage(`{"task_state":"done","verdict":"partial","summary_md":"inspect done","next_action":"review","questions":[],"warnings":[],"verified_criteria":[{"criterion":"fixed.txt exists","met":false,"evidence":"inspect preserved the open issue for review"}],"issues":[],"addressed_issues":[],"artifacts":{"inspect.md":"# inspect\n"}}`), nil
	case strings.Contains(call.Prompt, "Current phase: review"):
		r.reviewCalls++
		if r.reviewCalls == 1 {
			return json.RawMessage(`{"task_state":"done","verdict":"issues_found","summary_md":"review found issues","next_action":"fix","questions":[],"warnings":[],"verified_criteria":[{"criterion":"fixed.txt exists","met":false,"evidence":"file missing"}],"issues":[{"id":"R1","severity":"must_fix","file":"main.go","line":1,"excerpt":"func main() {}","description":"create fixed.txt before acceptance"}],"artifacts":{"review.md":"# review\n"}}`), nil
		}
		return json.RawMessage(`{"task_state":"done","verdict":"clean","summary_md":"review clean","next_action":"acceptance","questions":[],"warnings":[],"verified_criteria":[{"criterion":"fixed.txt exists","met":true,"evidence":"fixed.txt now exists"}],"issues":[],"artifacts":{"review.md":"# review\n"}}`), nil
	case strings.Contains(call.Prompt, "Current phase: fix"):
		if err := os.WriteFile(filepath.Join(call.WorkspaceRoot, "fixed.txt"), []byte("ok\n"), 0o644); err != nil {
			return nil, err
		}
		return json.RawMessage(`{"task_state":"done","verdict":"","summary_md":"fix done","next_action":"review","questions":[],"warnings":[],"addressed_issues":[{"id":"R1","resolution":"fixed","description":"created fixed.txt"}],"artifacts":{"fix.md":"# fix\n"}}`), nil
	default:
		return nil, errors.New("unexpected phase prompt")
	}
}

// semanticRetryBroker returns issues_found with empty issues on the first
// review call, triggering the semantic retry. The second call returns a
// proper issues_found response with structured issues.
type semanticRetryBroker struct {
	reviewCalls int
}

func (s *semanticRetryBroker) Check(context.Context, string) error { return nil }

func (s *semanticRetryBroker) Run(_ context.Context, call model.Call) (json.RawMessage, error) {
	if strings.Contains(call.SchemaJSON, `"done_when"`) {
		return json.RawMessage(`{"goal":"goal","tasks":["task"],"done_when":["fixed.txt exists"],"notes":[]}`), nil
	}
	if isHandoffCall(call) {
		return handoffRaw(), nil
	}
	if strings.Contains(call.SchemaJSON, `"decision"`) {
		return nil, errors.New("router should not be needed")
	}
	switch {
	case strings.Contains(call.Prompt, "Current phase: plan"):
		return json.RawMessage(`{"task_state":"done","verdict":"","summary_md":"plan done","next_action":"implement","questions":[],"warnings":[],"artifacts":{"plan.md":"# plan\n"}}`), nil
	case strings.Contains(call.Prompt, "Current phase: implement"):
		return json.RawMessage(`{"task_state":"done","verdict":"","summary_md":"implement done","next_action":"check","questions":[],"warnings":[],"artifacts":{"implement.md":"# implement\n"}}`), nil
	case strings.Contains(call.Prompt, "Current phase: check"):
		return json.RawMessage(`{"task_state":"done","verdict":"clean","summary_md":"check done","next_action":"inspect","questions":[],"warnings":[],"verified_criteria":[{"criterion":"fixed.txt exists","met":true,"evidence":"ok"}],"artifacts":{"check.md":"# check\n"}}`), nil
	case strings.Contains(call.Prompt, "Current phase: inspect"):
		return json.RawMessage(`{"task_state":"done","verdict":"partial","summary_md":"inspect done","next_action":"review","questions":[],"warnings":[],"verified_criteria":[{"criterion":"fixed.txt exists","met":false,"evidence":"deferred to review"}],"issues":[],"addressed_issues":[],"artifacts":{"inspect.md":"# inspect\n"}}`), nil
	case strings.Contains(call.Prompt, "Current phase: review"):
		s.reviewCalls++
		if s.reviewCalls == 1 {
			// First call: issues_found but empty issues array → triggers semantic retry
			return json.RawMessage(`{"task_state":"done","verdict":"issues_found","summary_md":"found issues","next_action":"fix","questions":[],"warnings":[],"verified_criteria":[{"criterion":"fixed.txt exists","met":false,"evidence":"not checked"}],"issues":[],"artifacts":{"review.md":"# review attempt 1\n"}}`), nil
		}
		if s.reviewCalls == 2 {
			// Second call (retry): proper response with structured issues
			return json.RawMessage(`{"task_state":"done","verdict":"issues_found","summary_md":"found issues","next_action":"fix","questions":[],"warnings":[],"verified_criteria":[{"criterion":"fixed.txt exists","met":false,"evidence":"missing"}],"issues":[{"id":"R1","severity":"must_fix","file":"main.go","line":1,"excerpt":"func main() {}","description":"create fixed.txt"}],"artifacts":{"review.md":"# review attempt 2\n"}}`), nil
		}
		// Third call (post-fix re-review): clean
		return json.RawMessage(`{"task_state":"done","verdict":"clean","summary_md":"review clean","next_action":"acceptance","questions":[],"warnings":[],"verified_criteria":[{"criterion":"fixed.txt exists","met":true,"evidence":"fixed.txt now exists"}],"issues":[],"artifacts":{"review.md":"# review clean\n"}}`), nil
	case strings.Contains(call.Prompt, "Current phase: fix"):
		if err := os.WriteFile(filepath.Join(call.WorkspaceRoot, "fixed.txt"), []byte("ok\n"), 0o644); err != nil {
			return nil, err
		}
		return json.RawMessage(`{"task_state":"done","verdict":"","summary_md":"fix done","next_action":"review","questions":[],"warnings":[],"addressed_issues":[{"id":"R1","resolution":"fixed","description":"created fixed.txt"}],"artifacts":{"fix.md":"# fix\n"}}`), nil
	default:
		return nil, errors.New("unexpected phase prompt")
	}
}

func TestRuntimeRunRetriesReviewOnEmptyIssues(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "go.mod"), "module example.com/test\n\ngo 1.26.0\n")
	writeFile(t, filepath.Join(root, "main.go"), "package main\nfunc main() {}\n")
	cfg := config.Default(root)
	cfg.Acceptance.Commands = []string{"test -f fixed.txt"}
	broker := &semanticRetryBroker{}
	rt := Runtime{Broker: broker}
	result, err := rt.Run(context.Background(), RunOptions{
		Request:       "## Goal\nImplement\n\n## Tasks\n- create fixed.txt\n\n## Done When\n- fixed.txt exists\n",
		RequestSource: "inline",
		Config:        cfg,
		Workspace:     workspace.Info{Root: root, InvocationCWD: root},
		Layout:        layout.New(root),
		ProviderHint:  "codex",
		WorktreeMode:  "off",
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if result.TaskState != "done" {
		t.Fatalf("task state = %q", result.TaskState)
	}
	if broker.reviewCalls != 3 {
		t.Fatalf("review calls = %d, want 3 (1:empty issues→retry, 2:issues_found→fix, 3:post-fix clean)", broker.reviewCalls)
	}
	statusBody, err := os.ReadFile(filepath.Join(root, ".orxtr2", "current", "status.json"))
	if err != nil {
		t.Fatalf("ReadFile(status): %v", err)
	}
	if !strings.Contains(string(statusBody), "semantic validation failed") {
		t.Fatalf("status missing semantic retry warning:\n%s", string(statusBody))
	}
}
