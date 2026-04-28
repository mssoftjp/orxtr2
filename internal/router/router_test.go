package router

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/mssoftjp/orxtr2/internal/config"
	"github.com/mssoftjp/orxtr2/internal/model"
)

type brokerStub struct {
	raw json.RawMessage
	err error
}

func (b brokerStub) Check(context.Context, string) error { return nil }

func (b brokerStub) Run(context.Context, model.Call) (json.RawMessage, error) {
	return b.raw, b.err
}

func TestDeterministicFollowsEightPhaseCatalog(t *testing.T) {
	phases := config.Default("/repo").Phases
	runs := map[string]int{}
	cases := map[string]string{
		"plan":      "implement",
		"implement": "check",
		"check":     "inspect",
		"inspect":   "review",
		"review":    "fix",
		"fix":       "review",
		"inspect2":  "acceptance",
	}
	for last, want := range cases {
		decision, ok := Deterministic(last, "done", "", phases, runs)
		if !ok || decision.Decision != "continue" || decision.NextPhase != want {
			t.Fatalf("%s decision = %+v ok=%v", last, decision, ok)
		}
	}
	decision, ok := Deterministic("acceptance", "done", "", phases, runs)
	if !ok || decision.Decision != "done" {
		t.Fatalf("acceptance decision = %+v ok=%v", decision, ok)
	}
}

func TestDeterministicRoutesVerificationFailuresToFixes(t *testing.T) {
	phases := config.Default("/repo").Phases
	runs := map[string]int{}
	cases := []struct {
		last string
		want string
	}{
		{last: "check", want: "fix"},
		{last: "review", want: "fix"},
	}
	for _, tc := range cases {
		decision, ok := Deterministic(tc.last, "retryable_error", "", phases, runs)
		if !ok || decision.Decision != "continue" || decision.NextPhase != tc.want {
			t.Fatalf("%s retryable_error = %+v ok=%v", tc.last, decision, ok)
		}
	}
}

func TestDeterministicRoutesCustomReviewRoundsToNearestLaterFixPhase(t *testing.T) {
	phases := append([]config.PhaseConfig{}, config.Default("/repo").Phases[:5]...)
	phases = append(phases,
		config.PhaseConfig{Name: "review2", Kind: "agent", Mode: "inspect", MaxRuns: 2},
		config.PhaseConfig{Name: "fix2", Kind: "agent", Mode: "mutate", MaxRuns: 2},
		config.Default("/repo").Phases[7],
	)

	decision, ok := Deterministic("review2", "retryable_error", "", phases, map[string]int{})
	if !ok || decision.Decision != "continue" || decision.NextPhase != "fix2" {
		t.Fatalf("review2 retryable_error = %+v ok=%v", decision, ok)
	}
}

func TestFallbackHandlesAcceptanceRetry(t *testing.T) {
	phases := config.Default("/repo").Phases
	fallback := Fallback("acceptance", "retryable_error", "", phases, map[string]int{"implement": 0}, true)
	if fallback.Decision != "continue" || fallback.NextPhase != "implement" || fallback.ReasonCode != "acceptance_retry" {
		t.Fatalf("acceptance fallback = %+v", fallback)
	}
	fallback = Fallback("acceptance", "retryable_error", "", phases, map[string]int{"implement": 3}, true)
	if fallback.Decision != "blocked" || fallback.ReasonCode != "acceptance_retry_exhausted" {
		t.Fatalf("acceptance exhausted fallback = %+v", fallback)
	}
}

func TestDeterministicReviewVerdictControlsFixRouting(t *testing.T) {
	phases := config.Default("/repo").Phases
	runs := map[string]int{}

	clean, ok := Deterministic("review", "done", "clean", phases, runs)
	if !ok || clean.Decision != "continue" || clean.NextPhase != "acceptance" || clean.ReasonCode != "review_clean_skip_fix" {
		t.Fatalf("review clean = %+v ok=%v", clean, ok)
	}

	issues, ok := Deterministic("review", "done", "issues_found", phases, runs)
	if !ok || issues.Decision != "continue" || issues.NextPhase != "fix" || issues.ReasonCode != "review_to_fix" {
		t.Fatalf("review issues = %+v ok=%v", issues, ok)
	}
}

func TestDeterministicReviewIssuesBlockOnFinalAllowedPass(t *testing.T) {
	phases := config.Default("/repo").Phases
	decision, ok := Deterministic("review", "done", "issues_found", phases, map[string]int{"review": 2})
	if !ok || decision.Decision != "blocked" || decision.ReasonCode != "review_final_pass_blocked" {
		t.Fatalf("final review issues = %+v ok=%v", decision, ok)
	}
}

func TestDeterministicReviewPartialRoutesToFix(t *testing.T) {
	phases := config.Default("/repo").Phases
	decision, ok := Deterministic("review", "done", "partial", phases, map[string]int{"review": 1})
	if !ok || decision.Decision != "continue" || decision.NextPhase != "fix" || decision.ReasonCode != "review_partial_to_fix" {
		t.Fatalf("review partial = %+v ok=%v", decision, ok)
	}
}

func TestDeterministicReviewPartialBlocksOnFinalAllowedPass(t *testing.T) {
	phases := config.Default("/repo").Phases
	decision, ok := Deterministic("review", "done", "partial", phases, map[string]int{"review": 2})
	if !ok || decision.Decision != "blocked" || decision.ReasonCode != "review_partial_blocked" {
		t.Fatalf("final review partial = %+v ok=%v", decision, ok)
	}
}

func TestDeterministicCheckVerdictDoesNotChangeCatalogFlow(t *testing.T) {
	phases := config.Default("/repo").Phases
	for _, verdict := range []string{"clean", "issues_found", "partial", ""} {
		decision, ok := Deterministic("check", "done", verdict, phases, map[string]int{})
		if !ok || decision.Decision != "continue" || decision.NextPhase != "inspect" {
			t.Fatalf("check verdict %q = %+v ok=%v", verdict, decision, ok)
		}
	}
}

func TestDeterministicReviewIssuesBlocksWithoutLaterFix(t *testing.T) {
	phases := []config.PhaseConfig{
		{Name: "plan", Kind: "agent", Mode: "inspect", MaxRuns: 1},
		{Name: "review", Kind: "agent", Mode: "inspect", MaxRuns: 2},
		{Name: "acceptance", Kind: "command", Mode: "command", MaxRuns: 1},
	}
	decision, ok := Deterministic("review", "done", "issues_found", phases, map[string]int{"review": 1})
	if !ok || decision.Decision != "blocked" || decision.ReasonCode != "review_fix_missing" {
		t.Fatalf("review without fix = %+v ok=%v", decision, ok)
	}
}

func TestDeterministicFixReturnsToReviewWhenBudgetRemains(t *testing.T) {
	phases := config.Default("/repo").Phases
	decision, ok := Deterministic("fix", "done", "", phases, map[string]int{"review": 1, "fix": 1})
	if !ok || decision.Decision != "continue" || decision.NextPhase != "review" || decision.ReasonCode != "fix_to_review" {
		t.Fatalf("fix decision = %+v ok=%v", decision, ok)
	}
}

func TestDeterministicFixContinuesToInspect2WhenReviewBudgetIsExhausted(t *testing.T) {
	phases := config.Default("/repo").Phases
	decision, ok := Deterministic("fix", "done", "", phases, map[string]int{"review": 2, "fix": 1})
	if !ok || decision.Decision != "continue" || decision.NextPhase != "inspect2" || decision.ReasonCode != "catalog_next_phase" {
		t.Fatalf("fix exhausted review decision = %+v ok=%v", decision, ok)
	}
}

func TestDeterministicFixDoesNotJumpToOlderReviewWhenNearestReviewIsExhausted(t *testing.T) {
	phases := []config.PhaseConfig{
		{Name: "plan", Kind: "agent", Mode: "inspect", MaxRuns: 1},
		{Name: "review", Kind: "agent", Mode: "inspect", MaxRuns: 2},
		{Name: "fix", Kind: "agent", Mode: "mutate", MaxRuns: 2},
		{Name: "review2", Kind: "agent", Mode: "inspect", MaxRuns: 2},
		{Name: "fix2", Kind: "agent", Mode: "mutate", MaxRuns: 2},
		{Name: "inspect2", Kind: "agent", Mode: "mutate", MaxRuns: 1},
		{Name: "acceptance", Kind: "command", Mode: "command", MaxRuns: 1},
	}
	decision, ok := Deterministic("fix2", "done", "", phases, map[string]int{"review": 1, "review2": 2, "fix2": 1})
	if !ok || decision.Decision != "continue" || decision.NextPhase != "inspect2" || decision.ReasonCode != "catalog_next_phase" {
		t.Fatalf("fix2 decision = %+v ok=%v", decision, ok)
	}
}

func TestDeterministicInspectRetryableErrorDoesNotRouteToFix(t *testing.T) {
	phases := config.Default("/repo").Phases
	decision, ok := Deterministic("inspect", "retryable_error", "", phases, map[string]int{})
	if !ok || decision.Decision != "retryable_error" || decision.ReasonCode != "terminal_retryable_error" {
		t.Fatalf("inspect retryable_error = %+v ok=%v", decision, ok)
	}
}

func TestValidateUsesRunBudgets(t *testing.T) {
	phases := config.Default("/repo").Phases
	runs := map[string]int{"fix": 2}
	if err := Validate(Decision{Decision: "continue", NextPhase: "implement"}, phases, map[string]int{}); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if err := Validate(Decision{Decision: "continue", NextPhase: "fix"}, phases, runs); err == nil {
		t.Fatal("expected exhausted phase error")
	}
}

func TestEngineDecideParsesStructuredDecision(t *testing.T) {
	engine := Engine{
		Broker:        brokerStub{raw: json.RawMessage(`{"decision":"continue","next_phase":"review","reason":"next","questions":[]}`)},
		Model:         config.ModelConfig{Provider: "codex", Model: "gpt-5.4-mini", Effort: "medium"},
		WorkspaceRoot: "/repo",
	}
	decision, err := engine.Decide(context.Background(), Input{LastPhase: "inspect", LastTaskState: "done", PhaseCatalog: config.Default("/repo").Phases})
	if err != nil {
		t.Fatalf("Decide: %v", err)
	}
	if decision.Decision != "continue" || decision.NextPhase != "review" {
		t.Fatalf("decision = %+v", decision)
	}
}

func TestValidateTerminalDecisionConstraints(t *testing.T) {
	phases := config.Default("/repo").Phases
	if err := Validate(Decision{Decision: "done", NextPhase: "acceptance"}, phases, map[string]int{}); err == nil {
		t.Fatal("expected terminal next_phase validation error")
	}
	if err := Validate(Decision{Decision: "needs_input"}, phases, map[string]int{}); err == nil {
		t.Fatal("expected missing reason/questions validation error")
	}
	if err := Validate(Decision{Decision: "blocked", Questions: []string{"Which path?"}}, phases, map[string]int{}); err != nil {
		t.Fatalf("Validate(blocked with questions): %v", err)
	}
}

func TestFallbackBlocksWhenDeterministicCannotContinue(t *testing.T) {
	phases := []config.PhaseConfig{{Name: "plan", Kind: "agent", Mode: "inspect", MaxRuns: 1}}
	decision := Fallback("plan", "done", "", phases, map[string]int{"plan": 1}, false)
	if decision.Decision != "blocked" || decision.ReasonCode != "fallback_undetermined" || decision.Source != "fallback" {
		t.Fatalf("fallback = %+v", decision)
	}
}

func TestNextRunnableNonFixPhaseAfterSkipsOnlyFix(t *testing.T) {
	phases := config.Default("/repo").Phases
	next, ok := nextRunnableNonFixPhaseAfter("review", phases, map[string]int{})
	if !ok || next != "inspect2" {
		t.Fatalf("nextRunnableNonFixPhaseAfter = %q ok=%v", next, ok)
	}
}

func TestNextRunnablePhaseAfterCleanReviewSkipsFixAndInspect(t *testing.T) {
	phases := config.Default("/repo").Phases
	next, ok := nextRunnablePhaseAfterCleanReview("review", phases, map[string]int{})
	if !ok || next != "acceptance" {
		t.Fatalf("nextRunnablePhaseAfterCleanReview = %q ok=%v", next, ok)
	}
}

func TestBuildPromptIncludesCatalogAndBudgetSummary(t *testing.T) {
	prompt := buildPrompt(Input{
		DetailJSON:    `{"goal":"ship it"}`,
		StatusJSON:    `{"task_state":"done"}`,
		PhaseCatalog:  config.Default("/repo").Phases[:3],
		Handoff:       "handoff body",
		LatestResult:  `{"summary_md":"ok"}`,
		ArtifactPaths: []string{"a.md", "b.md"},
		GitSummary:    "main.go | 2 ++",
		LastPhase:     "check",
		LastTaskState: "done",
	})
	for _, want := range []string{
		"default catalog is: plan -> implement -> check -> inspect -> review -> fix -> inspect2 -> acceptance",
		"Run budget: plan x1, implement x3, check x2",
		"Artifacts:\na.md, b.md",
		"Catalog: plan, implement, check",
	} {
		if !contains(prompt, want) {
			t.Fatalf("prompt missing %q:\n%s", want, prompt)
		}
	}
}

func contains(text, want string) bool {
	return strings.Contains(text, want)
}
