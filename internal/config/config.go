package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode"

	"github.com/mssoftjp/orxtr2/internal/modelcatalog"
)

const (
	DirName        = ".orxtr2"
	FileName       = "config.json"
	SampleFileName = "config.sample.json"
	Version        = 1

	DefaultProviderName = modelcatalog.ProviderCodex
	ClaudeProviderName  = modelcatalog.ProviderClaude
	DefaultCodexModel   = modelcatalog.DefaultCodexModel
	DefaultClaudeModel  = modelcatalog.DefaultClaudeModel
)

type ModelConfig struct {
	Provider string `json:"provider"`
	Model    string `json:"model"`
	Effort   string `json:"effort"`
}

type CapabilityPolicy struct {
	WriteFiles bool     `json:"write_files"`
	Network    bool     `json:"network"`
	Commands   []string `json:"commands,omitempty"`
}

type PhaseConfig struct {
	Name           string           `json:"name"`
	Kind           string           `json:"kind"`
	Mode           string           `json:"mode"`
	Provider       string           `json:"provider,omitempty"`
	Model          string           `json:"model,omitempty"`
	Effort         string           `json:"effort,omitempty"`
	Fallback       *ModelConfig     `json:"fallback,omitempty"`
	Purpose        string           `json:"purpose"`
	Instructions   string           `json:"instructions"`
	OutputFile     string           `json:"output_file"`
	MaxRuns        int              `json:"max_runs"`
	TimeoutSeconds int              `json:"timeout_seconds,omitempty"`
	Capabilities   CapabilityPolicy `json:"capabilities,omitempty"`
}

type WorktreeConfig struct {
	Enabled      bool   `json:"enabled"`
	Root         string `json:"root,omitempty"`
	BranchPrefix string `json:"branch_prefix"`
}

type AcceptanceConfig struct {
	Commands           []string `json:"commands"`
	Heuristic          string   `json:"heuristic,omitempty"`
	CommandsConfigured bool     `json:"-"`
}

type Config struct {
	Version         int              `json:"version"`
	DefaultProvider string           `json:"default_provider"`
	Compiler        ModelConfig      `json:"compiler"`
	Router          ModelConfig      `json:"router"`
	Worktree        WorktreeConfig   `json:"worktree"`
	Acceptance      AcceptanceConfig `json:"acceptance"`
	Phases          []PhaseConfig    `json:"phases"`
}

type Source struct {
	Kind string `json:"kind"`
	Path string `json:"path"`
}

type ModelPolicy struct {
	DefaultProvider string
	Compiler        ModelConfig
	Router          ModelConfig
	Phases          []PhaseModelPolicy
}

type PhaseModelPolicy struct {
	Name     string
	Primary  ModelConfig
	Fallback *ModelConfig
}

type DefaultProviderRow struct {
	Phase    string
	Kind     string
	Default  string
	Fallback string
}

func DefaultModelPolicy() ModelPolicy {
	catalog := modelcatalog.DefaultCatalog()
	modelConfig := func(providerName, effort string) ModelConfig {
		ref, err := catalog.Resolve("", providerName, effort)
		if err != nil {
			return ModelConfig{Provider: providerName, Effort: effort}
		}
		return ModelConfig{Provider: ref.Provider, Model: ref.Model, Effort: ref.Effort}
	}
	return ModelPolicy{
		DefaultProvider: DefaultProviderName,
		Compiler:        modelConfig(DefaultProviderName, "high"),
		Router:          modelConfig(DefaultProviderName, "high"),
		Phases: []PhaseModelPolicy{
			{Name: "plan", Primary: modelConfig(DefaultProviderName, "high")},
			{Name: "implement", Primary: modelConfig(DefaultProviderName, "medium")},
			{Name: "check", Primary: modelConfig(DefaultProviderName, "low")},
			{Name: "inspect", Primary: modelConfig(DefaultProviderName, "low")},
			{Name: "review", Primary: modelConfig(DefaultProviderName, "medium")},
			{Name: "fix", Primary: modelConfig(DefaultProviderName, "low")},
			{Name: "inspect2", Primary: modelConfig(DefaultProviderName, "low")},
		},
	}
}

func DefaultProviderModel(providerName string) string {
	return modelcatalog.DefaultCatalog().DefaultModel(providerName)
}

func DefaultProviderRows() []DefaultProviderRow {
	phases := defaultPhases()
	rows := make([]DefaultProviderRow, 0, len(phases))
	for _, phase := range phases {
		row := DefaultProviderRow{
			Phase:    phase.Name,
			Kind:     phase.Kind,
			Default:  "configured shell commands",
			Fallback: "none",
		}
		if phase.Mode != "" && phase.Kind == "agent" {
			row.Kind = phase.Kind + " / " + phase.Mode
		}
		if phase.Kind == "agent" {
			row.Default = formatModel(phase.Provider, phase.Model, phase.Effort)
			if phase.Fallback != nil {
				row.Fallback = formatModel(phase.Fallback.Provider, phase.Fallback.Model, phase.Fallback.Effort)
			}
		}
		rows = append(rows, row)
	}
	return rows
}

func Default(workspaceRoot string) Config {
	models := DefaultModelPolicy()
	return Config{
		Version:         Version,
		DefaultProvider: models.DefaultProvider,
		Compiler:        models.Compiler,
		Router:          models.Router,
		Worktree: WorktreeConfig{
			Enabled:      true,
			BranchPrefix: "orxtr2/",
		},
		Acceptance: AcceptanceConfig{
			Commands:           detectAcceptanceCommands(workspaceRoot),
			Heuristic:          detectAcceptanceHeuristic(workspaceRoot),
			CommandsConfigured: true,
		},
		Phases: defaultPhases(),
	}
}

func (a *AcceptanceConfig) UnmarshalJSON(data []byte) error {
	type rawAcceptanceConfig struct {
		Commands  []string `json:"commands"`
		Heuristic string   `json:"heuristic,omitempty"`
	}
	var aux rawAcceptanceConfig
	if err := json.Unmarshal(data, &aux); err != nil {
		return err
	}
	var presence map[string]json.RawMessage
	if err := json.Unmarshal(data, &presence); err != nil {
		return err
	}
	a.Commands = aux.Commands
	a.Heuristic = aux.Heuristic
	_, a.CommandsConfigured = presence["commands"]
	return nil
}

func defaultPhases() []PhaseConfig {
	return applyDefaultModelPolicy(defaultPhaseTemplates(), DefaultModelPolicy())
}

func defaultPhaseTemplates() []PhaseConfig {
	inspectInstructions := "Compare the output of the prior phase against the plan checklist and any outstanding review issues. For each plan item (P-1, P-2, ...) or review issue (R-1, R-2, ...) not yet addressed: verify or fix it directly. If a gap requires code changes, make them. Never return blocked or needs_input - always produce output and move forward. In your summary, list what you supplemented and what was already covered."
	return []PhaseConfig{
		{Name: "plan", Kind: "agent", Mode: "inspect", Purpose: "Shape the approach and produce a verifiable checklist", Instructions: "Analyze the request, codebase structure, constraints, and verification needs. Produce a plan with these required sections:\n## Checklist - numbered items (P-1, P-2, ...) covering every deliverable and verification need. Later phases will verify against these IDs.\n## Target files - files to create or modify, with rationale for each.\n## Verification - how to confirm each checklist item is done (test, build, manual check, etc.).\n## Risks - assumptions or ambiguities that could derail implementation.", OutputFile: "plan.md", MaxRuns: 1, Capabilities: CapabilityPolicy{WriteFiles: false, Network: false}},
		{Name: "implement", Kind: "agent", Mode: "mutate", Purpose: "Implement the change", Instructions: "Follow the plan artifact. For each checklist item (P-1, P-2, ...), implement the change and note which items you addressed in your summary. If you deviate from the plan, explain why. Do not skip checklist items silently. Update tests to cover the changes.", OutputFile: "implement.md", MaxRuns: 3, Capabilities: CapabilityPolicy{WriteFiles: true, Network: false}},
		{Name: "check", Kind: "agent", Mode: "inspect", Purpose: "Lightweight verification against plan", Instructions: "Verify the implementation against the plan checklist. For each checklist item (P-1, P-2, ...), confirm: (1) the change exists in the working tree, (2) no obvious defect (compilation error, syntax error, broken import), (3) tests cover the change if the plan requires it. Report each item individually in verified_criteria. Do not assess code quality or design - that is the review phase's job.", OutputFile: "check.md", MaxRuns: 2, Capabilities: CapabilityPolicy{WriteFiles: false, Network: false}},
		{Name: "inspect", Kind: "agent", Mode: "mutate", Purpose: "Supplement gaps left by the prior phase", Instructions: inspectInstructions, OutputFile: "inspect.md", MaxRuns: 1, Capabilities: CapabilityPolicy{WriteFiles: true, Network: false}},
		{Name: "review", Kind: "agent", Mode: "inspect", Purpose: "Review for correctness, completeness, and risk", Instructions: "Review the implementation for correctness, completeness, and risk. (1) Verify against plan checklist items - flag any that are unaddressed or incorrectly implemented. (2) Check for bugs, regressions, edge cases, and missing error handling. (3) Check test coverage against the plan's verification section. For each issue, assign a stable ID (R-1, R-2, ...), severity, file location, and description. Focus on what is wrong or missing, not style preferences. If you cannot execute tests, state what you verified by reading and what remains unverified.", OutputFile: "review.md", MaxRuns: 2, Capabilities: CapabilityPolicy{WriteFiles: false, Network: false}},
		{Name: "fix", Kind: "agent", Mode: "mutate", Purpose: "Address review findings", Instructions: "Address every issue from the prior review phase. For each issue ID (R-1, R-2, ...), either fix it and explain the change, or explain why it is not actionable (false positive, out of scope, etc.). Every issue ID must appear in addressed_issues - none may be silently skipped. After fixing, run available verification (tests, build) to confirm no regressions.", OutputFile: "fix.md", MaxRuns: 2, Capabilities: CapabilityPolicy{WriteFiles: true, Network: false}},
		{Name: "inspect2", Kind: "agent", Mode: "mutate", Purpose: "Supplement gaps left by the prior phase", Instructions: inspectInstructions, OutputFile: "inspect2.md", MaxRuns: 1, Capabilities: CapabilityPolicy{WriteFiles: true, Network: false}},
		{Name: "acceptance", Kind: "command", Mode: "command", Purpose: "Run acceptance commands", Instructions: "Run the configured acceptance commands in the execution root.", OutputFile: "acceptance.md", MaxRuns: 2, Capabilities: CapabilityPolicy{WriteFiles: false, Network: false}},
	}
}

func applyDefaultModelPolicy(phases []PhaseConfig, models ModelPolicy) []PhaseConfig {
	phaseModels := map[string]PhaseModelPolicy{}
	for _, phase := range models.Phases {
		phaseModels[phase.Name] = phase
	}
	for i := range phases {
		if phases[i].Kind != "agent" {
			continue
		}
		model, ok := phaseModels[phases[i].Name]
		if !ok {
			phases[i].Provider = models.DefaultProvider
			continue
		}
		phases[i].Provider = model.Primary.Provider
		phases[i].Model = model.Primary.Model
		phases[i].Effort = model.Primary.Effort
		phases[i].Fallback = cloneModelConfig(model.Fallback)
	}
	return phases
}

func cloneModelConfig(cfg *ModelConfig) *ModelConfig {
	if cfg == nil {
		return nil
	}
	clone := *cfg
	return &clone
}

func formatModel(providerName, model, effort string) string {
	return strings.TrimSpace(providerName + " " + model + " " + effort)
}

func detectAcceptanceCommands(workspaceRoot string) []string {
	if _, err := os.Stat(filepath.Join(workspaceRoot, "go.mod")); err == nil {
		commands := []string{"go test ./..."}
		commands = append(commands, goBuildAcceptanceCommand(detectGoBuildTarget(workspaceRoot)))
		return commands
	}
	return nil
}

func detectAcceptanceHeuristic(workspaceRoot string) string {
	if _, err := os.Stat(filepath.Join(workspaceRoot, "go.mod")); err == nil {
		target := detectGoBuildTarget(workspaceRoot)
		switch target {
		case "./cmd/orxtr2":
			return "Go workspace detected: prefer go test ./... and a temporary-output go build for ./cmd/orxtr2 because cmd/orxtr2 is present."
		case "./...":
			return "Go workspace detected: use go test ./... and a temporary-output go build for ./... because there is no single cmd/* target to prefer."
		default:
			return fmt.Sprintf("Go workspace detected: use go test ./... and a temporary-output go build for %s because it is the only cmd/* target.", target)
		}
	}
	return "No default acceptance heuristic matched; acceptance commands are empty until configured."
}

func goBuildAcceptanceCommand(target string) string {
	return fmt.Sprintf(`tmp_dir="$(mktemp -d "${TMPDIR:-/tmp}/orxtr2-go-build.XXXXXX")" && trap 'rm -rf "$tmp_dir"' EXIT && go build -o "$tmp_dir" %s`, target)
}

func detectGoBuildTarget(workspaceRoot string) string {
	cmdRoot := filepath.Join(workspaceRoot, "cmd")
	if info, err := os.Stat(filepath.Join(cmdRoot, "orxtr2")); err == nil && info.IsDir() {
		return "./cmd/orxtr2"
	}
	entries, err := os.ReadDir(cmdRoot)
	if err != nil {
		return "./..."
	}
	var candidates []string
	for _, entry := range entries {
		if entry.IsDir() {
			candidates = append(candidates, entry.Name())
		}
	}
	if len(candidates) == 1 {
		return "./cmd/" + candidates[0]
	}
	return "./..."
}

func Path(workspaceRoot string) string {
	return filepath.Join(workspaceRoot, DirName, FileName)
}

func SamplePath(workspaceRoot string) string {
	return filepath.Join(workspaceRoot, DirName, SampleFileName)
}

func Init(workspaceRoot string, force bool) (Config, error) {
	cfg := Default(workspaceRoot)
	path := Path(workspaceRoot)
	if !force {
		if _, err := os.Stat(path); err == nil {
			return Config{}, errors.New("config already exists")
		}
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return Config{}, err
	}
	if err := write(path, cfg); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

func Load(workspaceRoot string) (Config, error) {
	cfg, _, err := LoadResolved(workspaceRoot)
	return cfg, err
}

func LoadResolved(workspaceRoot string) (Config, Source, error) {
	source := Source{Kind: "default"}
	path := Path(workspaceRoot)
	if _, err := os.Stat(path); err == nil {
		cfg, err := loadPath(path, workspaceRoot)
		if err != nil {
			return Config{}, Source{Kind: "workspace_config", Path: path}, err
		}
		return cfg, Source{Kind: "workspace_config", Path: path}, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return Config{}, Source{Kind: "workspace_config", Path: path}, err
	}
	samplePath := SamplePath(workspaceRoot)
	if _, err := os.Stat(samplePath); err == nil {
		cfg, err := loadPath(samplePath, workspaceRoot)
		if err != nil {
			return Config{}, Source{Kind: "sample", Path: samplePath}, err
		}
		return cfg, Source{Kind: "sample", Path: samplePath}, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return Config{}, Source{Kind: "sample", Path: samplePath}, err
	}
	cfg := Default(workspaceRoot)
	return cfg, source, nil
}

func loadPath(path, workspaceRoot string) (Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Config{}, err
	}
	var cfg Config
	if err := json.Unmarshal(data, &cfg); err != nil {
		return Config{}, err
	}
	applyDefaults(&cfg, workspaceRoot)
	if err := Validate(cfg); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

func Validate(cfg Config) error {
	if cfg.Version <= 0 {
		return errors.New("version must be positive")
	}
	if strings.TrimSpace(cfg.DefaultProvider) == "" {
		return errors.New("default_provider is required")
	}
	if err := validateModel("compiler", cfg.Compiler); err != nil {
		return err
	}
	if err := validateModel("router", cfg.Router); err != nil {
		return err
	}
	if strings.TrimSpace(cfg.Worktree.BranchPrefix) == "" {
		return errors.New("worktree.branch_prefix is required")
	}
	if len(cfg.Phases) == 0 {
		return errors.New("phases must not be empty")
	}
	seen := map[string]struct{}{}
	for _, phase := range cfg.Phases {
		if strings.TrimSpace(phase.Name) == "" {
			return errors.New("phase name is required")
		}
		if !validPhaseName(phase.Name) {
			return fmt.Errorf("phase %q has invalid name: use only letters, digits, dots, underscores, and hyphens", phase.Name)
		}
		if _, ok := seen[phase.Name]; ok {
			return fmt.Errorf("duplicate phase %q", phase.Name)
		}
		seen[phase.Name] = struct{}{}
		switch phase.Kind {
		case "agent", "command":
		default:
			return fmt.Errorf("phase %q has invalid kind %q", phase.Name, phase.Kind)
		}
		switch phase.Mode {
		case "inspect", "mutate", "command":
		default:
			return fmt.Errorf("phase %q has invalid mode %q", phase.Name, phase.Mode)
		}
		if phase.Kind == "agent" && phase.Mode == "command" {
			return fmt.Errorf("phase %q kind agent cannot use mode command", phase.Name)
		}
		if phase.Kind == "command" && phase.Mode != "command" {
			return fmt.Errorf("phase %q kind command requires mode command", phase.Name)
		}
		if phase.Kind == "agent" {
			if strings.TrimSpace(phase.Provider) == "" && strings.TrimSpace(cfg.DefaultProvider) == "" {
				return fmt.Errorf("phase %q requires a provider", phase.Name)
			}
			effectiveModel := phaseModelConfig(phase, cfg.DefaultProvider)
			if err := validateModelCompatibility("phase "+phase.Name, effectiveModel); err != nil {
				return err
			}
			if phase.Fallback != nil {
				if strings.TrimSpace(phase.Fallback.Provider) == "" {
					return fmt.Errorf("phase %q fallback.provider is required", phase.Name)
				}
				if strings.TrimSpace(phase.Fallback.Model) == "" {
					return fmt.Errorf("phase %q fallback.model is required", phase.Name)
				}
				if err := validateModelCompatibility("phase "+phase.Name+" fallback", *phase.Fallback); err != nil {
					return err
				}
			}
		}
		if strings.TrimSpace(phase.OutputFile) == "" {
			return fmt.Errorf("phase %q output_file is required", phase.Name)
		}
		if !validOutputFileName(phase.OutputFile) {
			return fmt.Errorf("phase %q output_file must be a plain file name", phase.Name)
		}
		if phase.MaxRuns <= 0 {
			return fmt.Errorf("phase %q max_runs must be positive", phase.Name)
		}
		if phase.TimeoutSeconds < 0 {
			return fmt.Errorf("phase %q timeout_seconds must be non-negative", phase.Name)
		}
	}
	return nil
}

func validPhaseName(name string) bool {
	name = strings.TrimSpace(name)
	if name == "" || name == "." || name == ".." {
		return false
	}
	for _, r := range name {
		switch {
		case unicode.IsLetter(r), unicode.IsDigit(r):
			continue
		case r == '-', r == '_', r == '.':
			continue
		default:
			return false
		}
	}
	return true
}

func validOutputFileName(name string) bool {
	name = strings.TrimSpace(name)
	if name == "" || name == "." || name == ".." {
		return false
	}
	if strings.ContainsAny(name, `/\`) {
		return false
	}
	return filepath.Base(name) == name
}

func ResolvePhases(cfg Config) []PhaseConfig {
	phases := make([]PhaseConfig, len(cfg.Phases))
	copy(phases, cfg.Phases)
	for i := range phases {
		if strings.TrimSpace(phases[i].Provider) == "" {
			phases[i].Provider = cfg.DefaultProvider
		}
		if phases[i].Fallback != nil && strings.TrimSpace(phases[i].Fallback.Provider) == "" {
			phases[i].Fallback.Provider = cfg.DefaultProvider
		}
		if capabilityPolicyEmpty(phases[i].Capabilities) && phases[i].Mode == "mutate" {
			phases[i].Capabilities.WriteFiles = true
		}
	}
	return phases
}

func capabilityPolicyEmpty(policy CapabilityPolicy) bool {
	return !policy.WriteFiles && !policy.Network && len(policy.Commands) == 0
}

func applyDefaults(cfg *Config, workspaceRoot string) {
	def := Default(workspaceRoot)
	if cfg.Version == 0 {
		cfg.Version = def.Version
	}
	if strings.TrimSpace(cfg.DefaultProvider) == "" {
		cfg.DefaultProvider = def.DefaultProvider
	}
	if strings.TrimSpace(cfg.Compiler.Provider) == "" {
		cfg.Compiler.Provider = def.Compiler.Provider
	}
	if strings.TrimSpace(cfg.Compiler.Model) == "" {
		cfg.Compiler.Model = def.Compiler.Model
	}
	if strings.TrimSpace(cfg.Compiler.Effort) == "" {
		cfg.Compiler.Effort = def.Compiler.Effort
	}
	if strings.TrimSpace(cfg.Router.Provider) == "" {
		cfg.Router.Provider = def.Router.Provider
	}
	if strings.TrimSpace(cfg.Router.Model) == "" {
		cfg.Router.Model = def.Router.Model
	}
	if strings.TrimSpace(cfg.Router.Effort) == "" {
		cfg.Router.Effort = def.Router.Effort
	}
	if strings.TrimSpace(cfg.Worktree.BranchPrefix) == "" {
		cfg.Worktree.BranchPrefix = def.Worktree.BranchPrefix
	}
	if !cfg.Acceptance.CommandsConfigured {
		cfg.Acceptance.Commands = def.Acceptance.Commands
		cfg.Acceptance.CommandsConfigured = true
	}
	if strings.TrimSpace(cfg.Acceptance.Heuristic) == "" {
		cfg.Acceptance.Heuristic = def.Acceptance.Heuristic
	}
	if len(cfg.Phases) == 0 {
		cfg.Phases = def.Phases
	}
	for i := range cfg.Phases {
		if capabilityPolicyEmpty(cfg.Phases[i].Capabilities) && cfg.Phases[i].Mode == "mutate" {
			cfg.Phases[i].Capabilities.WriteFiles = true
		}
	}
}

func validateModel(name string, cfg ModelConfig) error {
	if strings.TrimSpace(cfg.Provider) == "" {
		return fmt.Errorf("%s.provider is required", name)
	}
	if strings.TrimSpace(cfg.Model) == "" {
		return fmt.Errorf("%s.model is required", name)
	}
	if err := validateModelCompatibility(name, cfg); err != nil {
		return err
	}
	return nil
}

func validateModelCompatibility(name string, cfg ModelConfig) error {
	if _, err := modelcatalog.DefaultCatalog().Resolve(cfg.Model, cfg.Provider, cfg.Effort); err != nil {
		return fmt.Errorf("%s model is incompatible: %w", name, err)
	}
	return nil
}

func phaseModelConfig(phase PhaseConfig, defaultProvider string) ModelConfig {
	provider := strings.TrimSpace(phase.Provider)
	if provider == "" {
		provider = defaultProvider
	}
	return ModelConfig{Provider: provider, Model: phase.Model, Effort: phase.Effort}
}

func write(path string, value any) error {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return os.WriteFile(path, data, 0o644)
}
