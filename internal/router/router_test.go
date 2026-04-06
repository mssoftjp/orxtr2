package router

import (
	"testing"

	"github.com/mssoftjp/orxtr2/internal/config"
)

func TestDeterministicFollowsNinePhaseCatalog(t *testing.T) {
	phases := config.Default("/repo").Phases
	runs := map[string]int{}
	cases := map[string]string{
		"plan1":     "plan2",
		"plan2":     "implement",
		"implement": "check",
		"check":     "review",
		"review":    "fix",
		"fix":       "review2",
		"review2":   "fix2",
		"fix2":      "acceptance",
	}
	for last, want := range cases {
		decision, ok := Deterministic(last, "done", phases, runs)
		if !ok || decision.Decision != "continue" || decision.NextPhase != want {
			t.Fatalf("%s decision = %+v ok=%v", last, decision, ok)
		}
	}
	decision, ok := Deterministic("acceptance", "done", phases, runs)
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
		{last: "review2", want: "fix2"},
	}
	for _, tc := range cases {
		decision, ok := Deterministic(tc.last, "retryable_error", phases, runs)
		if !ok || decision.Decision != "continue" || decision.NextPhase != tc.want {
			t.Fatalf("%s retryable_error = %+v ok=%v", tc.last, decision, ok)
		}
	}
}

func TestFallbackHandlesAcceptanceRetry(t *testing.T) {
	phases := config.Default("/repo").Phases
	fallback := Fallback("acceptance", "retryable_error", phases, map[string]int{"implement": 0}, true)
	if fallback.Decision != "continue" || fallback.NextPhase != "implement" || fallback.ReasonCode != "acceptance_retry" {
		t.Fatalf("acceptance fallback = %+v", fallback)
	}
	fallback = Fallback("acceptance", "retryable_error", phases, map[string]int{"implement": 3}, true)
	if fallback.Decision != "blocked" || fallback.ReasonCode != "acceptance_retry_exhausted" {
		t.Fatalf("acceptance exhausted fallback = %+v", fallback)
	}
}

func TestValidateUsesRunBudgets(t *testing.T) {
	phases := config.Default("/repo").Phases
	runs := map[string]int{"fix2": 2}
	if err := Validate(Decision{Decision: "continue", NextPhase: "implement"}, phases, map[string]int{}); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if err := Validate(Decision{Decision: "continue", NextPhase: "fix2"}, phases, runs); err == nil {
		t.Fatal("expected exhausted phase error")
	}
}
