package router

import (
	"testing"

	"github.com/mssoftjp/orxtr2/internal/config"
)

func TestValidateAndFallback(t *testing.T) {
	phases := config.Default("/repo").Phases
	runs := map[string]int{}
	if err := Validate(Decision{Decision: "continue", NextPhase: "implement"}, phases, runs); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if err := Validate(Decision{Decision: "continue", NextPhase: "missing"}, phases, runs); err == nil {
		t.Fatal("expected invalid phase error")
	}
	fallback := Fallback("plan", "done", phases, runs, false)
	if fallback.NextPhase != "implement" {
		t.Fatalf("fallback next phase = %q", fallback.NextPhase)
	}
	cases := map[string]string{
		"implement": "review",
		"review":    "acceptance",
	}
	for last, want := range cases {
		fallback = Fallback(last, "done", phases, runs, false)
		if fallback.NextPhase != want {
			t.Fatalf("%s fallback next phase = %q, want %q", last, fallback.NextPhase, want)
		}
	}
	fallback = Fallback("acceptance", "done", phases, runs, false)
	if fallback.Decision != "done" {
		t.Fatalf("acceptance fallback decision = %q, want done", fallback.Decision)
	}
	fallback = Fallback("acceptance", "retryable_error", phases, map[string]int{"implement": 0}, true)
	if fallback.Decision != "continue" || fallback.NextPhase != "implement" {
		t.Fatalf("acceptance fallback = %+v", fallback)
	}
	if fallback.Source != "fallback" || fallback.Reason == "" {
		t.Fatalf("acceptance fallback reason/source = %+v", fallback)
	}
}

func TestDeterministicAndAcceptanceRetryFallback(t *testing.T) {
	phases := config.Default("/repo").Phases
	runs := map[string]int{}
	decision, ok := Deterministic("review", "done", phases, runs)
	if !ok || decision.Decision != "continue" || decision.NextPhase != "acceptance" {
		t.Fatalf("deterministic decision = %+v ok=%v", decision, ok)
	}
	fallback := Fallback("acceptance", "unknown", phases, map[string]int{"implement": 0}, true)
	if fallback.Decision != "continue" || fallback.NextPhase != "implement" {
		t.Fatalf("acceptance fallback = %+v", fallback)
	}
	fallback = Fallback("acceptance", "unknown", phases, map[string]int{"implement": phases[1].MaxRuns}, true)
	if fallback.Decision != "blocked" || fallback.Reason == "" {
		t.Fatalf("acceptance exhausted fallback = %+v", fallback)
	}
}
