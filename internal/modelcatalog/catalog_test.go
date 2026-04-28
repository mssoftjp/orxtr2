package modelcatalog

import "testing"

func TestResolveAcceptsAPIStyleNames(t *testing.T) {
	catalog := DefaultCatalog()
	tests := []struct {
		name              string
		input             string
		preferredProvider string
		want              Ref
	}{
		{
			name:  "plain gpt",
			input: ModelGPT55,
			want:  Ref{Provider: ProviderCodex, Family: FamilyOpenAI, Model: ModelGPT55, Effort: DefaultCodexEffort},
		},
		{
			name:  "openai slash",
			input: FamilyOpenAI + "/" + ModelGPT55,
			want:  Ref{Provider: ProviderCodex, Family: FamilyOpenAI, Model: ModelGPT55, Effort: DefaultCodexEffort},
		},
		{
			name:  "codex colon",
			input: ProviderCodex + ":" + ModelGPT55,
			want:  Ref{Provider: ProviderCodex, Family: FamilyOpenAI, Model: ModelGPT55, Effort: DefaultCodexEffort},
		},
		{
			name:  "anthropic slash",
			input: FamilyAnthropic + "/" + ModelClaudeOpus46,
			want:  Ref{Provider: ProviderClaude, Family: FamilyAnthropic, Model: ModelClaudeOpus46, Effort: DefaultClaudeEffort},
		},
		{
			name:              "compatible preferred provider",
			input:             ModelGPT55,
			preferredProvider: ProviderCodex,
			want:              Ref{Provider: ProviderCodex, Family: FamilyOpenAI, Model: ModelGPT55, Effort: DefaultCodexEffort},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := catalog.Resolve(tt.input, tt.preferredProvider, "")
			if err != nil {
				t.Fatalf("Resolve: %v", err)
			}
			if got != tt.want {
				t.Fatalf("Resolve = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestResolveInfersFamilyForFutureModelNames(t *testing.T) {
	catalog := DefaultCatalog()
	got, err := catalog.Resolve("gpt-5.6", "", "high")
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if got != (Ref{Provider: ProviderCodex, Family: FamilyOpenAI, Model: "gpt-5.6", Effort: "high"}) {
		t.Fatalf("Resolve = %+v", got)
	}
}

func TestResolveRejectsProviderFamilyMismatch(t *testing.T) {
	catalog := DefaultCatalog()
	if _, err := catalog.Resolve(FamilyAnthropic+"/"+ModelClaudeOpus46, ProviderCodex, ""); err == nil {
		t.Fatal("expected mismatch error")
	}
	if _, err := catalog.Resolve("gpt-5.6", ProviderClaude, ""); err == nil {
		t.Fatal("expected inferred family mismatch error")
	}
}

func TestResolveValidatesModelSpecificEffortValues(t *testing.T) {
	catalog := DefaultCatalog()
	tests := []struct {
		name   string
		model  string
		effort string
	}{
		{name: "gpt xhigh", model: ModelGPT55, effort: "xhigh"},
		{name: "opus 4.6 max", model: ModelClaudeOpus46, effort: "max"},
		{name: "opus 4.7 xhigh", model: ModelClaudeOpus47, effort: "xhigh"},
		{name: "opus 4.7 max", model: ModelClaudeOpus47, effort: "max"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := catalog.Resolve(tt.model, "", tt.effort)
			if err != nil {
				t.Fatalf("Resolve: %v", err)
			}
			if got.Effort != tt.effort {
				t.Fatalf("effort = %q, want %q", got.Effort, tt.effort)
			}
		})
	}
}

func TestResolveRejectsUnsupportedEffortValues(t *testing.T) {
	catalog := DefaultCatalog()
	tests := []struct {
		name   string
		model  string
		effort string
	}{
		{name: "gpt max", model: ModelGPT55, effort: "max"},
		{name: "opus 4.6 xhigh", model: ModelClaudeOpus46, effort: "xhigh"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := catalog.Resolve(tt.model, "", tt.effort); err == nil {
				t.Fatal("expected unsupported effort error")
			}
		})
	}
}

func TestCapabilitiesAreFamilySpecific(t *testing.T) {
	catalog := DefaultCatalog()
	ref, err := catalog.Resolve(ModelClaudeOpus46, "", "")
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	capabilities, ok := catalog.Capabilities(ref)
	if !ok {
		t.Fatal("missing capabilities")
	}
	if !capabilities.StructuredJSON || !capabilities.SupportsMutate || len(capabilities.EffortValues) == 0 {
		t.Fatalf("capabilities = %+v", capabilities)
	}
}
