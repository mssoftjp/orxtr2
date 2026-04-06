package request

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"github.com/mssoftjp/orxtr2/internal/config"
	"github.com/mssoftjp/orxtr2/internal/model"
	"github.com/mssoftjp/orxtr2/internal/workspace"
)

type ProvidedArtifact struct {
	Name    string `json:"name"`
	Summary string `json:"summary"`
}

type ConstraintSet struct {
	Required  []string `json:"required"`
	Forbidden []string `json:"forbidden"`
}

type Assumptions struct {
	Allowed []string `json:"allowed"`
}

type WorkspaceRef struct {
	Root          string `json:"root"`
	InvocationCWD string `json:"invocation_cwd"`
	RelativeCWD   string `json:"relative_cwd"`
	IsGitRepo     bool   `json:"is_git_repo"`
}

type Detail struct {
	Version           int                `json:"version"`
	RawRequest        string             `json:"raw_request"`
	RequestSource     string             `json:"request_source"`
	Goal              string             `json:"goal"`
	Tasks             []string           `json:"tasks"`
	DoneWhen          []string           `json:"done_when"`
	Constraints       ConstraintSet      `json:"constraints"`
	Assumptions       Assumptions        `json:"assumptions"`
	Notes             []string           `json:"notes"`
	ProvidedArtifacts []ProvidedArtifact `json:"provided_artifacts"`
	Workspace         WorkspaceRef       `json:"workspace"`
	ProviderHint      string             `json:"provider_hint"`
	PhaseCatalogNames []string           `json:"phase_catalog_names"`
}

type Compiler interface {
	Compile(ctx context.Context, prompt string) (CompilerResult, error)
}

type CompilerResult struct {
	Goal     string   `json:"goal"`
	Tasks    []string `json:"tasks"`
	DoneWhen []string `json:"done_when"`
	Notes    []string `json:"notes"`
}

type BrokerCompiler struct {
	Broker        model.Broker
	Model         config.ModelConfig
	WorkspaceRoot string
}

func (c BrokerCompiler) Compile(ctx context.Context, prompt string) (CompilerResult, error) {
	raw, err := c.Broker.Run(ctx, model.Call{
		Provider:      c.Model.Provider,
		Model:         c.Model.Model,
		Effort:        c.Model.Effort,
		Mode:          "inspect",
		Prompt:        prompt,
		WorkspaceRoot: c.WorkspaceRoot,
		SchemaJSON:    compilerSchema,
	})
	if err != nil {
		return CompilerResult{}, err
	}
	var result CompilerResult
	if err := json.Unmarshal(raw, &result); err != nil {
		return CompilerResult{}, err
	}
	return result, nil
}

func Build(ctx context.Context, raw, source string, ws workspace.Info, phases []config.PhaseConfig, artifacts []ProvidedArtifact, providerHint string, compiler Compiler) (Detail, bool, error) {
	detail := Detail{
		Version:           1,
		RawRequest:        strings.TrimSpace(raw),
		RequestSource:     source,
		ProvidedArtifacts: artifacts,
		Workspace:         WorkspaceRef{Root: ws.Root, InvocationCWD: ws.InvocationCWD, RelativeCWD: ws.RelativeCWD, IsGitRepo: ws.IsGitRepo},
		ProviderHint:      providerHint,
		PhaseCatalogNames: phaseNames(phases),
	}
	sections := parseSections(raw)
	detail.Goal = firstNonEmpty(firstLine(sections["goal"]), firstLine(sections["mission"]), firstSentence(raw))
	detail.Tasks = bullets(sections["tasks"])
	detail.DoneWhen = bullets(sections["done when"])
	detail.Constraints.Required = append(detail.Constraints.Required, bullets(sections["hard constraints"])...)
	detail.Constraints.Required = append(detail.Constraints.Required, bullets(sections["requirements"])...)
	detail.Constraints.Forbidden = bullets(sections["forbidden actions"])
	detail.Assumptions.Allowed = bullets(sections["allowed assumptions"])
	detail.Notes = append(detail.Notes, bullets(sections["notes"])...)
	if len(detail.ProvidedArtifacts) == 0 {
		detail.ProvidedArtifacts = parseArtifacts(raw)
	}

	usedCompiler := false
	if needsCompiler(detail) && compiler != nil {
		result, err := compiler.Compile(ctx, buildCompilerPrompt(raw))
		if err != nil {
			return Detail{}, false, err
		}
		usedCompiler = true
		if strings.TrimSpace(detail.Goal) == "" {
			detail.Goal = strings.TrimSpace(result.Goal)
		}
		if len(detail.Tasks) == 0 {
			detail.Tasks = trimNonEmpty(result.Tasks)
		}
		if len(detail.DoneWhen) == 0 {
			detail.DoneWhen = trimNonEmpty(result.DoneWhen)
		}
		detail.Notes = append(detail.Notes, trimNonEmpty(result.Notes)...)
	}
	if strings.TrimSpace(detail.Goal) == "" {
		detail.Goal = firstSentence(raw)
	}
	if len(detail.Tasks) == 0 {
		detail.Tasks = []string{"Implement the request in the current workspace."}
	}
	detail.Constraints.Required = trimNonEmpty(detail.Constraints.Required)
	detail.Constraints.Forbidden = trimNonEmpty(detail.Constraints.Forbidden)
	return detail, usedCompiler, nil
}

func needsCompiler(detail Detail) bool {
	return strings.TrimSpace(detail.Goal) == "" || len(detail.Tasks) == 0 || len(detail.DoneWhen) == 0
}

func phaseNames(phases []config.PhaseConfig) []string {
	names := make([]string, 0, len(phases))
	for _, phase := range phases {
		names = append(names, phase.Name)
	}
	return names
}

func parseSections(raw string) map[string]string {
	lines := strings.Split(raw, "\n")
	sections := map[string]string{}
	current := "body"
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "## ") {
			current = strings.ToLower(strings.TrimSpace(strings.TrimPrefix(trimmed, "## ")))
			continue
		}
		sections[current] += line + "\n"
	}
	return sections
}

func bullets(section string) []string {
	lines := strings.Split(section, "\n")
	var out []string
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(trimmed, "- "):
			out = append(out, strings.TrimSpace(trimmed[2:]))
		case regexp.MustCompile(`^\d+\.\s+`).MatchString(trimmed):
			parts := regexp.MustCompile(`^\d+\.\s+`).ReplaceAllString(trimmed, "")
			out = append(out, strings.TrimSpace(parts))
		}
	}
	return trimNonEmpty(out)
}

func parseArtifacts(raw string) []ProvidedArtifact {
	section := parseSections(raw)["provided artifacts"]
	lines := strings.Split(section, "\n")
	var out []ProvidedArtifact
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if !strings.HasPrefix(trimmed, "### ") {
			continue
		}
		name := strings.TrimSpace(strings.TrimPrefix(trimmed, "### "))
		out = append(out, ProvidedArtifact{Name: name, Summary: "provided by request"})
	}
	return out
}

func firstLine(s string) string {
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(line)
		if line != "" {
			return line
		}
	}
	return ""
}

func firstSentence(s string) string {
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		return strings.TrimSpace(line)
	}
	return ""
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

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

func buildCompilerPrompt(raw string) string {
	return fmt.Sprintf("Normalize this request into goal/tasks/done_when/notes.\n\n%s", strings.TrimSpace(raw))
}

const compilerSchema = `{"type":"object","additionalProperties":false,"properties":{"goal":{"type":"string"},"tasks":{"type":"array","items":{"type":"string"}},"done_when":{"type":"array","items":{"type":"string"}},"notes":{"type":"array","items":{"type":"string"}}},"required":["goal","tasks","done_when","notes"]}`
