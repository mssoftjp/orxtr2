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
	Decision  string   `json:"decision"`
	NextPhase string   `json:"next_phase"`
	Reason    string   `json:"reason"`
	Questions []string `json:"questions"`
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

func Fallback(lastPhase string, lastTaskState string, phases []config.PhaseConfig, runs map[string]int, acceptanceFailed bool) Decision {
	switch {
	case lastPhase == "acceptance" && acceptanceFailed:
		if next, ok := nextRunnablePhase(phases, runs, "implement"); ok {
			return Decision{Decision: "continue", NextPhase: next, Reason: "acceptance retry fallback"}
		}
		return Decision{Decision: "blocked", Reason: "acceptance failed and no implement budget remains"}
	case lastTaskState == "needs_input":
		return Decision{Decision: "needs_input", Reason: "phase requested user input"}
	case lastTaskState == "blocked":
		return Decision{Decision: "blocked", Reason: "phase blocked"}
	case lastTaskState == "retryable_error":
		return Decision{Decision: "retryable_error", Reason: "phase reported retryable error"}
	case lastPhase == "acceptance" && lastTaskState == "done":
		return Decision{Decision: "done", Reason: "acceptance succeeded"}
	}
	if next, ok := nextPhaseInCatalog(lastPhase, phases, runs); ok {
		return Decision{Decision: "continue", NextPhase: next, Reason: "deterministic fallback"}
	}
	return Decision{Decision: "blocked", Reason: "router fallback could not determine the next phase"}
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

func buildPrompt(input Input) string {
	return strings.TrimSpace(fmt.Sprintf(
		"Decide the next phase.\n\nDetail:\n%s\n\nStatus:\n%s\n\nHandoff:\n%s\n\nLatest result:\n%s\n\nArtifacts:\n%s\n\nGit summary:\n%s\n\nCatalog: %s",
		input.DetailJSON, input.StatusJSON, input.Handoff, input.LatestResult, strings.Join(input.ArtifactPaths, ", "), input.GitSummary, catalogNames(input.PhaseCatalog),
	))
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

const decisionSchema = `{"type":"object","additionalProperties":false,"properties":{"decision":{"type":"string","enum":["continue","done","needs_input","blocked","retryable_error"]},"next_phase":{"type":"string"},"reason":{"type":"string"},"questions":{"type":"array","items":{"type":"string"}}},"required":["decision","next_phase","reason","questions"]}`
