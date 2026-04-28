package modelcatalog

import (
	"fmt"
	"sort"
	"strings"
)

const (
	FamilyOpenAI    = "openai"
	FamilyAnthropic = "anthropic"

	ProviderCodex  = "codex"
	ProviderClaude = "claude"

	ModelGPT55          = "gpt-5.5"
	ModelClaudeOpus46   = "claude-opus-4-6"
	ModelClaudeOpus47   = "claude-opus-4-7"
	DefaultCodexModel   = ModelGPT55
	DefaultClaudeModel  = ModelClaudeOpus46
	DefaultCodexEffort  = "medium"
	DefaultClaudeEffort = "medium"
)

type Ref struct {
	Provider string
	Family   string
	Model    string
	Effort   string
}

type Capabilities struct {
	ReasoningEffort bool
	StructuredJSON  bool
	ToolUse         bool
	SupportsMutate  bool
	EffortValues    []string
}

type Model struct {
	Provider     string
	Family       string
	Name         string
	Aliases      []string
	Capabilities Capabilities
}

type Catalog struct {
	models  []Model
	aliases map[string]Model
}

func DefaultCatalog() Catalog {
	catalog := Catalog{
		models: []Model{
			{
				Provider: ProviderCodex,
				Family:   FamilyOpenAI,
				Name:     ModelGPT55,
				Aliases: []string{
					ModelGPT55,
					FamilyOpenAI + "/" + ModelGPT55,
					ProviderCodex + "/" + ModelGPT55,
					ProviderCodex + ":" + ModelGPT55,
				},
				Capabilities: Capabilities{
					ReasoningEffort: true,
					StructuredJSON:  true,
					ToolUse:         true,
					SupportsMutate:  true,
					EffortValues:    []string{"low", "medium", "high", "xhigh"},
				},
			},
			{
				Provider: ProviderClaude,
				Family:   FamilyAnthropic,
				Name:     ModelClaudeOpus46,
				Aliases: []string{
					ModelClaudeOpus46,
					FamilyAnthropic + "/" + ModelClaudeOpus46,
					ProviderClaude + "/" + ModelClaudeOpus46,
					ProviderClaude + ":" + ModelClaudeOpus46,
				},
				Capabilities: Capabilities{
					ReasoningEffort: true,
					StructuredJSON:  true,
					ToolUse:         true,
					SupportsMutate:  true,
					EffortValues:    []string{"low", "medium", "high", "max"},
				},
			},
			{
				Provider: ProviderClaude,
				Family:   FamilyAnthropic,
				Name:     ModelClaudeOpus47,
				Aliases: []string{
					ModelClaudeOpus47,
					FamilyAnthropic + "/" + ModelClaudeOpus47,
					ProviderClaude + "/" + ModelClaudeOpus47,
					ProviderClaude + ":" + ModelClaudeOpus47,
				},
				Capabilities: Capabilities{
					ReasoningEffort: true,
					StructuredJSON:  true,
					ToolUse:         true,
					SupportsMutate:  true,
					EffortValues:    []string{"low", "medium", "high", "xhigh", "max"},
				},
			},
		},
	}
	catalog.aliases = map[string]Model{}
	for _, model := range catalog.models {
		catalog.aliases[modelKey(model.Provider, model.Name)] = model
		catalog.aliases[modelKey(model.Family, model.Name)] = model
		catalog.aliases[strings.ToLower(model.Name)] = model
		for _, alias := range model.Aliases {
			catalog.aliases[strings.ToLower(strings.TrimSpace(alias))] = model
		}
	}
	return catalog
}

func (c Catalog) Resolve(input, preferredProvider, effort string) (Ref, error) {
	input = strings.TrimSpace(input)
	preferredProvider = strings.TrimSpace(preferredProvider)
	effort = strings.TrimSpace(effort)
	if input == "" {
		if preferredProvider == "" {
			preferredProvider = ProviderCodex
		}
		model := c.defaultModel(preferredProvider)
		if model.Name == "" {
			return Ref{}, fmt.Errorf("provider %q has no default model", preferredProvider)
		}
		return model.ref(effort)
	}
	normalized := normalizeModelInput(input)
	if model, ok := c.aliases[normalized]; ok {
		if err := validateProviderFamily(preferredProvider, model.Family); err != nil {
			return Ref{}, err
		}
		if preferredProvider != "" {
			model.Provider = preferredProvider
		}
		return model.ref(effort)
	}
	if family := familyForModelName(input); family != "" {
		if err := validateProviderFamily(preferredProvider, family); err != nil {
			return Ref{}, err
		}
		provider := preferredProvider
		if provider == "" {
			provider = defaultProviderForFamily(family)
		}
		effort = firstNonEmpty(effort, defaultEffort(provider))
		if err := validateEffort(effort, defaultEffortValuesForFamily(family)); err != nil {
			return Ref{}, fmt.Errorf("model %q: %w", input, err)
		}
		return Ref{Provider: provider, Family: family, Model: input, Effort: effort}, nil
	}
	return Ref{}, fmt.Errorf("unknown model %q", input)
}

func (c Catalog) DefaultModel(provider string) string {
	return c.defaultModel(provider).Name
}

func (c Catalog) Known(provider string) []string {
	provider = strings.TrimSpace(provider)
	var out []string
	for _, model := range c.models {
		if provider == "" || model.Provider == provider {
			out = append(out, model.Name)
		}
	}
	sort.Strings(out)
	return out
}

func (c Catalog) Capabilities(ref Ref) (Capabilities, bool) {
	model, ok := c.aliases[modelKey(ref.Provider, ref.Model)]
	if !ok {
		model, ok = c.aliases[modelKey(ref.Family, ref.Model)]
	}
	if !ok {
		return Capabilities{}, false
	}
	return model.Capabilities, true
}

func FamilyForProvider(provider string) string {
	return providerFamily(provider)
}

func DefaultProviderForFamily(family string) string {
	return defaultProviderForFamily(family)
}

func (c Catalog) defaultModel(provider string) Model {
	for _, model := range c.models {
		if model.Provider == strings.TrimSpace(provider) {
			return model
		}
	}
	return Model{}
}

func (m Model) ref(effort string) (Ref, error) {
	effort = firstNonEmpty(effort, defaultEffort(m.Provider))
	if err := validateEffort(effort, m.Capabilities.EffortValues); err != nil {
		return Ref{}, fmt.Errorf("model %q: %w", m.Name, err)
	}
	return Ref{
		Provider: m.Provider,
		Family:   m.Family,
		Model:    m.Name,
		Effort:   effort,
	}, nil
}

func normalizeModelInput(input string) string {
	input = strings.TrimSpace(input)
	input = strings.ReplaceAll(input, ":", "/")
	return strings.ToLower(input)
}

func modelKey(namespace, model string) string {
	return strings.ToLower(strings.TrimSpace(namespace) + "/" + strings.TrimSpace(model))
}

func familyForModelName(model string) string {
	model = strings.ToLower(strings.TrimSpace(model))
	switch {
	case strings.HasPrefix(model, "gpt-"):
		return FamilyOpenAI
	case strings.HasPrefix(model, "claude-"):
		return FamilyAnthropic
	default:
		return ""
	}
}

func providerFamily(provider string) string {
	switch strings.TrimSpace(provider) {
	case ProviderCodex:
		return FamilyOpenAI
	case ProviderClaude:
		return FamilyAnthropic
	default:
		return ""
	}
}

func validateProviderFamily(provider, family string) error {
	provider = strings.TrimSpace(provider)
	if provider == "" {
		return nil
	}
	got := providerFamily(provider)
	if got == "" || got == family {
		return nil
	}
	return fmt.Errorf("provider %q cannot run %s-family model", provider, family)
}

func validateEffort(effort string, allowed []string) error {
	effort = strings.TrimSpace(effort)
	if effort == "" || len(allowed) == 0 {
		return nil
	}
	for _, value := range allowed {
		if effort == value {
			return nil
		}
	}
	return fmt.Errorf("effort %q is not supported; allowed values: %s", effort, strings.Join(allowed, ", "))
}

func defaultEffortValuesForFamily(family string) []string {
	switch strings.TrimSpace(family) {
	case FamilyOpenAI:
		return []string{"low", "medium", "high", "xhigh"}
	case FamilyAnthropic:
		return []string{"low", "medium", "high", "max"}
	default:
		return nil
	}
}

func defaultProviderForFamily(family string) string {
	switch strings.TrimSpace(family) {
	case FamilyOpenAI:
		return ProviderCodex
	case FamilyAnthropic:
		return ProviderClaude
	default:
		return ""
	}
}

func defaultEffort(provider string) string {
	switch strings.TrimSpace(provider) {
	case ProviderCodex:
		return DefaultCodexEffort
	case ProviderClaude:
		return DefaultClaudeEffort
	default:
		return "medium"
	}
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}
