package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const (
	DirName        = ".orxtr2"
	FileName       = "config.json"
	SampleFileName = "config.sample.json"
	Version        = 1
)

type ModelConfig struct {
	Provider string `json:"provider"`
	Model    string `json:"model"`
	Effort   string `json:"effort"`
}

type PhaseConfig struct {
	Name         string       `json:"name"`
	Kind         string       `json:"kind"`
	Mode         string       `json:"mode"`
	Provider     string       `json:"provider,omitempty"`
	Model        string       `json:"model,omitempty"`
	Effort       string       `json:"effort,omitempty"`
	Fallback     *ModelConfig `json:"fallback,omitempty"`
	Purpose      string       `json:"purpose"`
	Instructions string       `json:"instructions"`
	OutputFile   string       `json:"output_file"`
	MaxRuns      int          `json:"max_runs"`
}

type WorktreeConfig struct {
	Enabled      bool   `json:"enabled"`
	Root         string `json:"root,omitempty"`
	BranchPrefix string `json:"branch_prefix"`
}

type AcceptanceConfig struct {
	Commands  []string `json:"commands"`
	Heuristic string   `json:"heuristic,omitempty"`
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

func Default(workspaceRoot string) Config {
	return Config{
		Version:         Version,
		DefaultProvider: "codex",
		Compiler: ModelConfig{
			Provider: "codex",
			Model:    "gpt-5.4",
			Effort:   "high",
		},
		Router: ModelConfig{
			Provider: "codex",
			Model:    "gpt-5.4",
			Effort:   "high",
		},
		Worktree: WorktreeConfig{
			Enabled:      true,
			BranchPrefix: "orxtr2/",
		},
		Acceptance: AcceptanceConfig{
			Commands:  detectAcceptanceCommands(workspaceRoot),
			Heuristic: detectAcceptanceHeuristic(workspaceRoot),
		},
		Phases: defaultPhases(),
	}
}

func defaultPhases() []PhaseConfig {
	return []PhaseConfig{
		{Name: "plan1", Kind: "agent", Mode: "inspect", Provider: "claude", Model: "claude-opus-4-6", Effort: "high", Fallback: &ModelConfig{Provider: "codex", Model: "gpt-5.4", Effort: "high"}, Purpose: "Shape the initial approach", Instructions: "Review the request, constraints, target files, and verification needs. Produce an initial execution plan that matches the original requirement intent.", OutputFile: "plan1.md", MaxRuns: 1},
		{Name: "plan2", Kind: "agent", Mode: "inspect", Provider: "codex", Model: "gpt-5.4", Effort: "high", Purpose: "Refine the executable plan", Instructions: "Refine the approach into an implementation-ready plan with explicit file targets, verification steps, and handoff expectations.", OutputFile: "plan2.md", MaxRuns: 1},
		{Name: "implement", Kind: "agent", Mode: "mutate", Provider: "codex", Model: "gpt-5.4", Effort: "medium", Purpose: "Implement the change", Instructions: "Implement the requested behavior, update docs and tests as needed, and summarize the concrete changes.", OutputFile: "implement.md", MaxRuns: 3},
		{Name: "check", Kind: "agent", Mode: "inspect", Provider: "codex", Model: "gpt-5.4-mini", Effort: "medium", Purpose: "Run a lightweight verification pass", Instructions: "Perform a lightweight verification pass, focusing on obvious defects, missing updates, and whether the change is ready for deeper review.", OutputFile: "check.md", MaxRuns: 2},
		{Name: "review", Kind: "agent", Mode: "inspect", Provider: "claude", Model: "claude-opus-4-6", Effort: "high", Fallback: &ModelConfig{Provider: "codex", Model: "gpt-5.4", Effort: "high"}, Purpose: "Review the result", Instructions: "Review the current changes with a bug, regression, and missing-test focus. Keep it concise and actionable.", OutputFile: "review.md", MaxRuns: 2},
		{Name: "fix", Kind: "agent", Mode: "mutate", Provider: "codex", Model: "gpt-5.4", Effort: "medium", Purpose: "Address review findings", Instructions: "Address issues found during check or review, update verification as needed, and summarize what changed.", OutputFile: "fix.md", MaxRuns: 2},
		{Name: "review2", Kind: "agent", Mode: "inspect", Provider: "claude", Model: "claude-opus-4-6", Effort: "high", Fallback: &ModelConfig{Provider: "codex", Model: "gpt-5.4", Effort: "high"}, Purpose: "Confirm the fixes", Instructions: "Review the latest changes again with a strict bug, regression, and missing-test focus before acceptance.", OutputFile: "review2.md", MaxRuns: 2},
		{Name: "fix2", Kind: "agent", Mode: "mutate", Provider: "codex", Model: "gpt-5.4", Effort: "medium", Purpose: "Address follow-up review findings", Instructions: "Apply any remaining corrections from the second review and summarize the final adjustments.", OutputFile: "fix2.md", MaxRuns: 2},
		{Name: "acceptance", Kind: "command", Mode: "command", Purpose: "Run acceptance commands", Instructions: "Run the configured acceptance commands in the execution root.", OutputFile: "acceptance.md", MaxRuns: 2},
	}
}

func detectAcceptanceCommands(workspaceRoot string) []string {
	if _, err := os.Stat(filepath.Join(workspaceRoot, "go.mod")); err == nil {
		commands := []string{"go test ./..."}
		commands = append(commands, "go build "+detectGoBuildTarget(workspaceRoot))
		return commands
	}
	return nil
}

func detectAcceptanceHeuristic(workspaceRoot string) string {
	if _, err := os.Stat(filepath.Join(workspaceRoot, "go.mod")); err == nil {
		target := detectGoBuildTarget(workspaceRoot)
		switch target {
		case "./cmd/orxtr2":
			return "Go workspace detected: prefer go test ./... and go build ./cmd/orxtr2 because cmd/orxtr2 is present."
		case "./...":
			return "Go workspace detected: use go test ./... and go build ./... because there is no single cmd/* target to prefer."
		default:
			return fmt.Sprintf("Go workspace detected: use go test ./... and go build %s because it is the only cmd/* target.", target)
		}
	}
	return "No default acceptance heuristic matched; acceptance commands are empty until configured."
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
		if _, ok := seen[phase.Name]; ok {
			return fmt.Errorf("duplicate phase %q", phase.Name)
		}
		seen[phase.Name] = struct{}{}
		if strings.TrimSpace(phase.Name) == "" {
			return errors.New("phase name is required")
		}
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
		if phase.Kind == "agent" {
			if strings.TrimSpace(phase.Provider) == "" && strings.TrimSpace(cfg.DefaultProvider) == "" {
				return fmt.Errorf("phase %q requires a provider", phase.Name)
			}
			if phase.Fallback != nil {
				if strings.TrimSpace(phase.Fallback.Provider) == "" {
					return fmt.Errorf("phase %q fallback.provider is required", phase.Name)
				}
				if strings.TrimSpace(phase.Fallback.Model) == "" {
					return fmt.Errorf("phase %q fallback.model is required", phase.Name)
				}
			}
		}
		if strings.TrimSpace(phase.OutputFile) == "" {
			return fmt.Errorf("phase %q output_file is required", phase.Name)
		}
		if phase.MaxRuns <= 0 {
			return fmt.Errorf("phase %q max_runs must be positive", phase.Name)
		}
	}
	return nil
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
	}
	return phases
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
	if len(cfg.Acceptance.Commands) == 0 {
		cfg.Acceptance.Commands = def.Acceptance.Commands
	}
	if strings.TrimSpace(cfg.Acceptance.Heuristic) == "" {
		cfg.Acceptance.Heuristic = def.Acceptance.Heuristic
	}
	if len(cfg.Phases) == 0 {
		cfg.Phases = def.Phases
	}
}

func validateModel(name string, cfg ModelConfig) error {
	if strings.TrimSpace(cfg.Provider) == "" {
		return fmt.Errorf("%s.provider is required", name)
	}
	if strings.TrimSpace(cfg.Model) == "" {
		return fmt.Errorf("%s.model is required", name)
	}
	return nil
}

func write(path string, value any) error {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return os.WriteFile(path, data, 0o644)
}
