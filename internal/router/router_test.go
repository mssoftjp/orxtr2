package router

import (
	"testing"

	"github.com/mssoftjp/orxtr2/internal/config"
)

func TestDeterministicFollowsSixPhaseCatalog(t *testing.T) {
	phases := config.Default("/repo").Phases
	runs := map[string]int{}
	cases := map[string]string{
		"plan":      "implement",
		"implement": "check",
		"check":     "review",
		"review":    "fix",
		"fix":       "acceptance",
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
	}
	for _, tc := range cases {
		decision, ok := Deterministic(tc.last, "retryable_error", phases, runs)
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
		config.Default("/repo").Phases[5],
	)

	decision, ok := Deterministic("review2", "retryable_error", phases, map[string]int{})
	if !ok || decision.Decision != "continue" || decision.NextPhase != "fix2" {
		t.Fatalf("review2 retryable_error = %+v ok=%v", decision, ok)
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
	runs := map[string]int{"fix": 2}
	if err := Validate(Decision{Decision: "continue", NextPhase: "implement"}, phases, map[string]int{}); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if err := Validate(Decision{Decision: "continue", NextPhase: "fix"}, phases, runs); err == nil {
		t.Fatal("expected exhausted phase error")
	}
}
