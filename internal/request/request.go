package request

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/mssoftjp/orxtr2/internal/config"
	"github.com/mssoftjp/orxtr2/internal/model"
	"github.com/mssoftjp/orxtr2/internal/runctx"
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
	PriorRunContext   *runctx.Context    `json:"prior_run_context,omitempty"`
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
	detail.Goal = firstNonEmpty(sectionFirstValue(sections, "goal"), sectionFirstValue(sections, "mission"), firstSentence(raw))
	detail.Tasks = sectionItems(sections, "tasks")
	detail.DoneWhen = doneWhenItems(sections["done_when"])
	detail.Constraints.Required = append(detail.Constraints.Required, sectionItems(sections, "constraints_required")...)
	detail.Constraints.Required = append(detail.Constraints.Required, sectionItems(sections, "requirements")...)
	detail.Constraints.Forbidden = sectionItems(sections, "constraints_forbidden")
	detail.Assumptions.Allowed = sectionItems(sections, "assumptions_allowed")
	detail.Notes = append(detail.Notes, sectionItems(sections, "notes")...)
	if len(detail.ProvidedArtifacts) == 0 {
		detail.ProvidedArtifacts = parseArtifacts(raw)
	}

	usedCompiler := false
	if needsCompiler(detail) && compiler != nil {
		result, err := compiler.Compile(ctx, buildCompilerPrompt(raw))
		if err != nil {
			detail.Notes = append(detail.Notes, "compiler unavailable: "+err.Error())
		} else {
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
			detail.Notes = append(detail.Notes, prefixItems(trimNonEmpty(result.Notes), "compiler: ")...)
		}
	}
	if strings.TrimSpace(detail.Goal) == "" {
		detail.Goal = firstSentence(raw)
	}
	if len(detail.Tasks) == 0 {
		detail.Tasks = []string{"Implement the request in the current workspace."}
	}
	detail.Constraints.Required = trimNonEmpty(detail.Constraints.Required)
	detail.Constraints.Forbidden = trimNonEmpty(detail.Constraints.Forbidden)
	detail.Assumptions.Allowed = trimNonEmpty(detail.Assumptions.Allowed)
	detail.Notes = dedupeTrimmed(detail.Notes)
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
		if name, ok := normalizeHeading(trimmed); ok {
			current = name
			continue
		}
		if name, value, ok := inlineLabel(trimmed); ok {
			if existing := strings.TrimSpace(value); existing != "" {
				sections[name] += existing + "\n"
			}
			current = name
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
		if item, ok := bulletItem(line); ok {
			out = append(out, item)
		}
	}
	return trimNonEmpty(out)
}

func sectionItems(sections map[string]string, key string) []string {
	return normalizedSectionItems(key, sections[key])
}

func normalizedSectionItems(key, section string) []string {
	if items := compactLines(section); len(items) > 1 && len(bullets(section)) == 0 {
		return items
	}
	if items := mixedSectionItems(section); len(items) > 0 {
		return items
	}
	switch key {
	case "done_when":
		return splitSentences(paragraphs(section))
	case "constraints_required", "constraints_forbidden", "requirements", "assumptions_allowed":
		return splitSentences(paragraphs(section))
	default:
		return paragraphs(section)
	}
}

func doneWhenItems(section string) []string {
	items := normalizedSectionItems("done_when", section)
	if len(items) > 1 {
		if concrete := concreteDoneWhen(items); len(concrete) > 0 {
			return concrete
		}
		return items
	}
	candidate := firstNonEmpty(items...)
	if shouldEscalateAmbiguousDoneWhen(candidate) {
		return nil
	}
	return items
}

func parseArtifacts(raw string) []ProvidedArtifact {
	section := parseSections(raw)["provided_artifacts"]
	lines := strings.Split(section, "\n")
	var out []ProvidedArtifact
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(trimmed, "### "):
			name := strings.TrimSpace(strings.TrimPrefix(trimmed, "### "))
			out = append(out, ProvidedArtifact{Name: name, Summary: "provided by request"})
		case strings.HasPrefix(trimmed, "- "), strings.HasPrefix(trimmed, "* "):
			item := strings.TrimSpace(trimmed[2:])
			name, summary := artifactParts(item)
			if name != "" {
				out = append(out, ProvidedArtifact{Name: name, Summary: summary})
			}
		default:
			if name, summary := artifactParts(trimmed); name != "" {
				out = append(out, ProvidedArtifact{Name: name, Summary: summary})
			}
		}
	}
	return dedupeArtifacts(out)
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

func paragraphs(section string) []string {
	var out []string
	for _, paragraph := range strings.Split(section, "\n\n") {
		paragraph = normalizeWhitespace(paragraph)
		if paragraph == "" {
			continue
		}
		if strings.HasPrefix(paragraph, "#") {
			continue
		}
		out = append(out, paragraph)
	}
	return trimNonEmpty(out)
}

func compactLines(section string) []string {
	var out []string
	for _, line := range strings.Split(section, "\n") {
		line = normalizeWhitespace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		out = append(out, line)
	}
	return trimNonEmpty(out)
}

func mixedSectionItems(section string) []string {
	lines := strings.Split(section, "\n")
	var out []string
	var paragraph []string
	flushParagraph := func() {
		if len(paragraph) == 0 {
			return
		}
		text := normalizeWhitespace(strings.Join(paragraph, " "))
		if text != "" && !strings.HasPrefix(text, "#") {
			out = append(out, text)
		}
		paragraph = nil
	}
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			flushParagraph()
			continue
		}
		if strings.HasPrefix(trimmed, "#") {
			continue
		}
		if item, ok := bulletItem(trimmed); ok {
			flushParagraph()
			out = append(out, item)
			continue
		}
		paragraph = append(paragraph, trimmed)
	}
	flushParagraph()
	if len(out) > 1 {
		return trimNonEmpty(out)
	}
	if len(out) == 1 {
		return trimNonEmpty(splitSentences(out))
	}
	return nil
}

func bulletItem(line string) (string, bool) {
	trimmed := strings.TrimSpace(line)
	switch {
	case strings.HasPrefix(trimmed, "- "):
		return strings.TrimSpace(trimmed[2:]), true
	case strings.HasPrefix(trimmed, "* "):
		return strings.TrimSpace(trimmed[2:]), true
	case strings.HasPrefix(trimmed, "・"):
		return strings.TrimSpace(strings.TrimPrefix(trimmed, "・")), true
	case regexp.MustCompile(`^\d+\.\s+`).MatchString(trimmed):
		parts := regexp.MustCompile(`^\d+\.\s+`).ReplaceAllString(trimmed, "")
		return strings.TrimSpace(parts), true
	case regexp.MustCompile(`^\d+\)\s*`).MatchString(trimmed):
		parts := regexp.MustCompile(`^\d+\)\s*`).ReplaceAllString(trimmed, "")
		return strings.TrimSpace(parts), true
	default:
		return "", false
	}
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

func sectionFirstValue(sections map[string]string, key string) string {
	if items := sectionItems(sections, key); len(items) > 0 {
		return items[0]
	}
	return firstLine(sections[key])
}

func normalizeHeading(line string) (string, bool) {
	if !strings.HasPrefix(line, "#") {
		return "", false
	}
	title := strings.TrimLeft(line, "#")
	return canonicalSection(title)
}

func inlineLabel(line string) (string, string, bool) {
	trimmed := strings.TrimSpace(line)
	for _, wrapper := range []string{"**", "__", "`"} {
		trimmed = strings.TrimPrefix(trimmed, wrapper)
		trimmed = strings.TrimSuffix(trimmed, wrapper)
	}
	for _, label := range labelOrder() {
		prefixes := []string{
			label + ":",
			label + "：",
			label + " -",
			label + " —",
		}
		for _, prefix := range prefixes {
			if strings.HasPrefix(strings.ToLower(trimmed), prefix) {
				name, ok := canonicalSection(label)
				if !ok {
					return "", "", false
				}
				value := strings.TrimSpace(trimmed[len(prefix):])
				value = strings.TrimPrefix(value, ":")
				value = strings.TrimSpace(value)
				return name, value, true
			}
		}
	}
	return "", "", false
}

func canonicalSection(name string) (string, bool) {
	key := strings.ToLower(normalizeWhitespace(name))
	switch key {
	case "goal", "目的", "ゴール", "目標":
		return "goal", true
	case "mission", "ミッション":
		return "mission", true
	case "tasks", "task", "work items", "やること", "タスク", "作業", "作業項目":
		return "tasks", true
	case "done when", "done_when", "acceptance", "acceptance criteria", "success criteria", "完了条件", "完了", "終わり", "成功条件", "受け入れ条件":
		return "done_when", true
	case "hard constraints", "constraints", "required constraints", "制約", "必須制約":
		return "constraints_required", true
	case "requirements", "required", "要件", "必須", "必要なこと":
		return "requirements", true
	case "forbidden actions", "forbidden", "forbidden constraints", "禁止", "禁止事項", "やらないこと", "避けること":
		return "constraints_forbidden", true
	case "allowed assumptions", "assumptions", "allowed", "前提", "仮定", "許容する前提":
		return "assumptions_allowed", true
	case "notes", "note", "メモ", "ノート", "補足":
		return "notes", true
	case "provided artifacts", "artifacts", "提供物", "添付", "成果物":
		return "provided_artifacts", true
	default:
		return "", false
	}
}

func labelOrder() []string {
	labels := []string{
		"done when",
		"forbidden actions",
		"allowed assumptions",
		"hard constraints",
		"provided artifacts",
		"acceptance criteria",
		"success criteria",
		"requirements",
		"constraints",
		"assumptions",
		"mission",
		"tasks",
		"goal",
		"notes",
		"受け入れ条件",
		"許容する前提",
		"必要なこと",
		"禁止事項",
		"やらないこと",
		"避けること",
		"必須制約",
		"完了条件",
		"成功条件",
		"作業項目",
		"ミッション",
		"やること",
		"提供物",
		"成果物",
		"目的",
		"ゴール",
		"目標",
		"タスク",
		"作業",
		"終わり",
		"完了",
		"制約",
		"要件",
		"必須",
		"禁止",
		"前提",
		"仮定",
		"メモ",
		"ノート",
		"補足",
		"添付",
	}
	sort.Slice(labels, func(i, j int) bool { return len(labels[i]) > len(labels[j]) })
	return labels
}

func normalizeWhitespace(value string) string {
	return strings.Join(strings.Fields(strings.TrimSpace(value)), " ")
}

func splitSentences(items []string) []string {
	var out []string
	splitter := regexp.MustCompile(`(?:[.;]\s+|\n+)`)
	for _, item := range items {
		item = normalizeWhitespace(item)
		if item == "" {
			continue
		}
		parts := splitter.Split(item, -1)
		if len(parts) == 1 {
			out = append(out, item)
			continue
		}
		for _, part := range parts {
			part = strings.TrimSpace(part)
			part = strings.TrimSuffix(part, ".")
			part = strings.TrimSuffix(part, ";")
			if part != "" {
				out = append(out, part)
			}
		}
	}
	return trimNonEmpty(out)
}

func shouldEscalateAmbiguousDoneWhen(value string) bool {
	normalized := strings.ToLower(normalizeWhitespace(value))
	if normalized == "" {
		return false
	}
	for _, phrase := range []string{
		"done",
		"complete",
		"completed",
		"looks good",
		"finished",
		"works",
		"works well",
		"good enough",
		"ready",
		"usable",
		"stable",
		"practical",
	} {
		if normalized == phrase {
			return true
		}
	}
	return len(strings.Fields(normalized)) <= 6 && strings.Contains(normalized, "good")
}

func prefixItems(items []string, prefix string) []string {
	out := make([]string, 0, len(items))
	for _, item := range items {
		out = append(out, prefix+item)
	}
	return out
}

func dedupeTrimmed(items []string) []string {
	seen := map[string]struct{}{}
	var out []string
	for _, item := range trimNonEmpty(items) {
		if _, ok := seen[item]; ok {
			continue
		}
		seen[item] = struct{}{}
		out = append(out, item)
	}
	return out
}

func artifactParts(line string) (string, string) {
	line = strings.TrimSpace(line)
	if line == "" {
		return "", ""
	}
	for _, sep := range []string{":", " - "} {
		if before, after, ok := strings.Cut(line, sep); ok {
			name := strings.TrimSpace(before)
			summary := strings.TrimSpace(after)
			if strings.Contains(name, ".") {
				return name, firstNonEmpty(summary, "provided by request")
			}
		}
	}
	if strings.Contains(line, ".") && !strings.Contains(line, " ") {
		return line, "provided by request"
	}
	return "", ""
}

func dedupeArtifacts(items []ProvidedArtifact) []ProvidedArtifact {
	seen := map[string]struct{}{}
	var out []ProvidedArtifact
	for _, item := range items {
		name := strings.TrimSpace(item.Name)
		if name == "" {
			continue
		}
		if _, ok := seen[name]; ok {
			continue
		}
		seen[name] = struct{}{}
		item.Name = name
		item.Summary = firstNonEmpty(item.Summary, "provided by request")
		out = append(out, item)
	}
	return out
}

func concreteDoneWhen(items []string) []string {
	var out []string
	for _, item := range trimNonEmpty(items) {
		if shouldEscalateAmbiguousDoneWhen(item) {
			continue
		}
		out = append(out, item)
	}
	return out
}

func buildCompilerPrompt(raw string) string {
	return fmt.Sprintf("Normalize this request into goal/tasks/done_when/notes.\n\n%s", strings.TrimSpace(raw))
}

const compilerSchema = `{"type":"object","additionalProperties":false,"properties":{"goal":{"type":"string"},"tasks":{"type":"array","items":{"type":"string"}},"done_when":{"type":"array","items":{"type":"string"}},"notes":{"type":"array","items":{"type":"string"}}},"required":["goal","tasks","done_when","notes"]}`
