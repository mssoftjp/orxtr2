package router

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/mssoftjp/orxtr2/internal/config"
	"github.com/mssoftjp/orxtr2/internal/model"
)

type Decision struct {
	Decision   string   `json:"decision"`
	NextPhase  string   `json:"next_phase"`
	Reason     string   `json:"reason"`
	ReasonCode string   `json:"reason_code,omitempty"`
	Questions  []string `json:"questions"`
	Source     string   `json:"source,omitempty"`
}

type Input struct {
	DetailJSON       string
	StatusJSON       string
	PhaseCatalog     []config.PhaseConfig
	Handoff          string
	LatestResult     string
	ArtifactPaths    []string
	GitSummary       string
	LastPhase        string
	LastTaskState    string
	AcceptanceFailed bool
}

type Engine struct {
	Broker        model.Broker
	Model         config.ModelConfig
	WorkspaceRoot string
}

func (e Engine) Decide(ctx context.Context, input Input) (Decision, error) {
	raw, err := e.Broker.Run(ctx, model.Call{
		Provider:      e.Model.Provider,
		Model:         e.Model.Model,
		Effort:        e.Model.Effort,
		Mode:          "inspect",
		Prompt:        buildPrompt(input),
		WorkspaceRoot: e.WorkspaceRoot,
		SchemaJSON:    decisionSchema,
	})
	if err != nil {
		return Decision{}, err
	}
	var decision Decision
	if err := json.Unmarshal(raw, &decision); err != nil {
		return Decision{}, err
	}
	return decision, nil
}

func Validate(decision Decision, phases []config.PhaseConfig, runs map[string]int) error {
	switch decision.Decision {
	case "continue":
		if strings.TrimSpace(decision.NextPhase) == "" {
			return errors.New("next_phase is required when decision=continue")
		}
		phase, ok := findPhase(phases, decision.NextPhase)
		if !ok {
			return fmt.Errorf("unknown phase %q", decision.NextPhase)
		}
		if runs[decision.NextPhase] >= phase.MaxRuns {
			return fmt.Errorf("phase %q exhausted run budget", decision.NextPhase)
		}
	case "done", "needs_input", "blocked", "retryable_error":
		if strings.TrimSpace(decision.NextPhase) != "" {
			return errors.New("next_phase must be empty for terminal decisions")
		}
		if (decision.Decision == "needs_input" || decision.Decision == "blocked") && strings.TrimSpace(decision.Reason) == "" && len(decision.Questions) == 0 {
			return errors.New("terminal decision requires reason or questions")
		}
	default:
		return fmt.Errorf("invalid decision %q", decision.Decision)
	}
	return nil
}

func Fallback(lastPhase string, lastTaskState string, lastVerdict string, phases []config.PhaseConfig, runs map[string]int, acceptanceFailed bool) Decision {
	switch {
	case lastPhase == "acceptance" && acceptanceFailed:
		if next, ok := nextRunnablePhase(phases, runs, "implement"); ok {
			return Decision{
				Decision:   "continue",
				NextPhase:  next,
				Reason:     "acceptance failed; rerun implement so the failing verification can be fixed before review and acceptance run again",
				ReasonCode: "acceptance_retry",
				Source:     "fallback",
			}
		}
		return Decision{
			Decision:   "blocked",
			Reason:     "acceptance failed and the implement retry budget is exhausted",
			ReasonCode: "acceptance_retry_exhausted",
			Source:     "fallback",
		}
	}
	if decision, ok := Deterministic(lastPhase, lastTaskState, lastVerdict, phases, runs); ok {
		decision.Source = "deterministic"
		return decision
	}
	return Decision{
		Decision:   "blocked",
		Reason:     "router fallback could not determine the next phase",
		ReasonCode: "fallback_undetermined",
		Source:     "fallback",
	}
}

func Deterministic(lastPhase string, lastTaskState string, lastVerdict string, phases []config.PhaseConfig, runs map[string]int) (Decision, bool) {
	switch lastTaskState {
	case "needs_input":
		return Decision{Decision: "needs_input", Reason: "the latest phase explicitly requested user input", ReasonCode: "terminal_needs_input"}, true
	case "blocked":
		return Decision{Decision: "blocked", Reason: "the latest phase blocked further progress", ReasonCode: "terminal_blocked"}, true
	case "retryable_error":
		if isVerificationPhase(lastPhase) {
			if next, ok := nextRunnablePhaseAfterMatching(phases, runs, lastPhase, isFixPhase); ok {
				return Decision{Decision: "continue", NextPhase: next, Reason: "the verification phase found issues; continue to the nearest later fix phase before acceptance", ReasonCode: "verification_to_fix"}, true
			}
		}
		return Decision{Decision: "retryable_error", Reason: "the latest phase reported a retryable error", ReasonCode: "terminal_retryable_error"}, true
	}
	if lastTaskState != "done" {
		return Decision{}, false
	}
	if strings.HasPrefix(lastPhase, "review") {
		phase, _ := findPhase(phases, lastPhase)
		switch strings.TrimSpace(lastVerdict) {
		case "clean":
			if next, ok := nextRunnablePhaseAfterCleanReview(lastPhase, phases, runs); ok {
				return Decision{
					Decision:   "continue",
					NextPhase:  next,
					Reason:     "review found no actionable issues; skip fix and continue to the next non-fix phase",
					ReasonCode: "review_clean_skip_fix",
				}, true
			}
			return Decision{Decision: "done", Reason: "review found no actionable issues and there is no later non-fix phase to run", ReasonCode: "review_clean_complete"}, true
		case "issues_found":
			if phase.MaxRuns > 0 && runs[lastPhase] >= phase.MaxRuns {
				return Decision{
					Decision:   "blocked",
					Reason:     "review found actionable issues on its final allowed pass; stop instead of routing to another fix without re-review budget",
					ReasonCode: "review_final_pass_blocked",
				}, true
			}
			if next, ok := nextRunnablePhaseAfterMatching(phases, runs, lastPhase, isFixPhase); ok {
				return Decision{
					Decision:   "continue",
					NextPhase:  next,
					Reason:     "review found actionable issues; continue to the nearest later fix phase",
					ReasonCode: "review_to_fix",
				}, true
			}
			return Decision{Decision: "blocked", Reason: "review found actionable issues but no downstream fix phase is available", ReasonCode: "review_fix_missing"}, true
		case "partial":
			if phase.MaxRuns > 0 && runs[lastPhase] >= phase.MaxRuns {
				return Decision{
					Decision:   "blocked",
					Reason:     "review ended with partial verification on its final allowed pass; stop instead of continuing without a verified rerun path",
					ReasonCode: "review_partial_blocked",
				}, true
			}
			if next, ok := nextRunnablePhaseAfterMatching(phases, runs, lastPhase, isFixPhase); ok {
				return Decision{
					Decision:   "continue",
					NextPhase:  next,
					Reason:     "review verification was incomplete; continue to the nearest later fix phase before rerunning review",
					ReasonCode: "review_partial_to_fix",
				}, true
			}
			return Decision{Decision: "blocked", Reason: "review verification was incomplete and no downstream fix phase is available", ReasonCode: "review_partial_fix_missing"}, true
		}
	}
	if strings.HasPrefix(lastPhase, "fix") {
		if next, ok := previousRunnablePhaseBeforeMatching(phases, runs, lastPhase, func(phase config.PhaseConfig) bool {
			return strings.HasPrefix(phase.Name, "review")
		}); ok {
			return Decision{
				Decision:   "continue",
				NextPhase:  next,
				Reason:     "fix completed; rerun the nearest earlier review phase while review budget remains",
				ReasonCode: "fix_to_review",
			}, true
		}
	}
	if lastPhase == "acceptance" {
		return Decision{Decision: "done", Reason: "acceptance succeeded; finish the run", ReasonCode: "acceptance_complete"}, true
	}
	if next, ok := nextPhaseInCatalog(lastPhase, phases, runs); ok {
		return Decision{
			Decision:   "continue",
			NextPhase:  next,
			Reason:     "continue with the next phase in the standard plan-implement-check-inspect-review-fix-inspect2-acceptance flow",
			ReasonCode: "catalog_next_phase",
		}, true
	}
	return Decision{}, false
}

func nextPhaseInCatalog(lastPhase string, phases []config.PhaseConfig, runs map[string]int) (string, bool) {
	for i, phase := range phases {
		if phase.Name != lastPhase {
			continue
		}
		for _, next := range phases[i+1:] {
			if runs[next.Name] < next.MaxRuns {
				return next.Name, true
			}
		}
		return "", false
	}
	return "", false
}

func nextRunnablePhase(phases []config.PhaseConfig, runs map[string]int, name string) (string, bool) {
	phase, ok := findPhase(phases, name)
	if !ok || runs[name] >= phase.MaxRuns {
		return "", false
	}
	return name, true
}

func nextRunnablePhaseAfterMatching(phases []config.PhaseConfig, runs map[string]int, after string, match func(config.PhaseConfig) bool) (string, bool) {
	afterFound := false
	for _, phase := range phases {
		if !afterFound {
			if phase.Name == after {
				afterFound = true
			}
			continue
		}
		if !match(phase) {
			continue
		}
		if runs[phase.Name] >= phase.MaxRuns {
			continue
		}
		return phase.Name, true
	}
	return "", false
}

func nextRunnableNonFixPhaseAfter(after string, phases []config.PhaseConfig, runs map[string]int) (string, bool) {
	return nextRunnablePhaseAfterMatching(phases, runs, after, func(phase config.PhaseConfig) bool {
		return !isFixPhase(phase)
	})
}

func nextRunnablePhaseAfterCleanReview(after string, phases []config.PhaseConfig, runs map[string]int) (string, bool) {
	return nextRunnablePhaseAfterMatching(phases, runs, after, func(phase config.PhaseConfig) bool {
		return !shouldSkipAfterCleanReview(phase)
	})
}

func shouldSkipAfterCleanReview(phase config.PhaseConfig) bool {
	return isFixPhase(phase) || strings.HasPrefix(phase.Name, "inspect")
}

func previousRunnablePhaseBeforeMatching(phases []config.PhaseConfig, runs map[string]int, before string, match func(config.PhaseConfig) bool) (string, bool) {
	beforeIndex := -1
	for i, phase := range phases {
		if phase.Name == before {
			beforeIndex = i
			break
		}
	}
	if beforeIndex <= 0 {
		return "", false
	}
	for i := beforeIndex - 1; i >= 0; i-- {
		phase := phases[i]
		if !match(phase) {
			continue
		}
		if runs[phase.Name] >= phase.MaxRuns {
			return "", false
		}
		return phase.Name, true
	}
	return "", false
}

func isVerificationPhase(name string) bool {
	return name == "check" || strings.HasPrefix(name, "review")
}

func isFixPhase(phase config.PhaseConfig) bool {
	return phase.Kind == "agent" && phase.Mode == "mutate" && strings.HasPrefix(phase.Name, "fix")
}

func buildPrompt(input Input) string {
	return strings.TrimSpace(fmt.Sprintf(
		"Decide the next phase only when the normal policy is insufficient.\n"+
			"Prefer the configured catalog. The default catalog is: plan -> implement -> check -> inspect -> review -> fix -> inspect2 -> acceptance.\n"+
			"When check or a review phase reports a retryable insufficiency, the nearest later fix phase is usually the clearest recovery path.\n"+
			"Terminal states from a phase should usually stay terminal unless acceptance failed and rerunning implement is the clearest recovery path.\n"+
			"Use continue only when another phase should run now. Preserve user questions when the phase needs input.\n\n"+
			"Last phase: %s\nLast task_state: %s\nAcceptance failed: %t\nRun budget: %s\n\n"+
			"Detail JSON:\n%s\n\nStatus JSON:\n%s\n\nHandoff:\n%s\n\nLatest result JSON:\n%s\n\nArtifacts:\n%s\n\nGit summary:\n%s\n\nCatalog: %s",
		input.LastPhase, input.LastTaskState, input.AcceptanceFailed, budgetSummary(input.PhaseCatalog), input.DetailJSON, input.StatusJSON, input.Handoff, input.LatestResult, strings.Join(input.ArtifactPaths, ", "), input.GitSummary, catalogNames(input.PhaseCatalog),
	))
}

func budgetSummary(phases []config.PhaseConfig) string {
	parts := make([]string, 0, len(phases))
	for _, phase := range phases {
		parts = append(parts, fmt.Sprintf("%s x%d", phase.Name, phase.MaxRuns))
	}
	return strings.Join(parts, ", ")
}

func catalogNames(phases []config.PhaseConfig) string {
	names := make([]string, 0, len(phases))
	for _, phase := range phases {
		names = append(names, phase.Name)
	}
	return strings.Join(names, ", ")
}

func findPhase(phases []config.PhaseConfig, name string) (config.PhaseConfig, bool) {
	for _, phase := range phases {
		if phase.Name == name {
			return phase, true
		}
	}
	return config.PhaseConfig{}, false
}

const decisionSchema = `{"type":"object","additionalProperties":false,"properties":{"decision":{"type":"string","enum":["continue","done","needs_input","blocked","retryable_error"]},"next_phase":{"type":"string"},"reason":{"type":"string"},"reason_code":{"type":"string"},"questions":{"type":"array","items":{"type":"string"}}},"required":["decision","next_phase","reason","reason_code","questions"]}`
