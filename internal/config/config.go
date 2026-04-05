package config

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

const DirName = ".orxtr2"
const FileName = "config.json"

type ModelConfig struct {
	Provider string `json:"provider"`
	Model    string `json:"model"`
	Effort   string `json:"effort"`
}

type PhaseConfig struct {
	Name         string `json:"name"`
	Kind         string `json:"kind"`
	Mode         string `json:"mode"`
	Provider     string `json:"provider"`
	Model        string `json:"model"`
	Effort       string `json:"effort"`
	Purpose      string `json:"purpose"`
	Instructions string `json:"instructions"`
	OutputFile   string `json:"output_file"`
	MaxRuns      int    `json:"max_runs"`
}

type WorktreeConfig struct {
	Enabled      bool   `json:"enabled"`
	Path         string `json:"path"`
	BranchPrefix string `json:"branch_prefix"`
}

type AcceptanceConfig struct {
	Commands []string `json:"commands"`
}

type Config struct {
	Compiler   ModelConfig      `json:"compiler"`
	Router     ModelConfig      `json:"router"`
	Worktree   WorktreeConfig   `json:"worktree"`
	Acceptance AcceptanceConfig `json:"acceptance"`
	Phases     []PhaseConfig    `json:"phases"`
}

func Default(workspaceRoot string) Config {
	return Config{
		Compiler: ModelConfig{
			Provider: "codex",
			Model:    "gpt5.4",
			Effort:   "high",
		},
		Router: ModelConfig{
			Provider: "codex",
			Model:    "gpt5.4",
			Effort:   "high",
		},
		Worktree: WorktreeConfig{
			Enabled:      true,
			BranchPrefix: "orxtr2/",
		},
		Acceptance: AcceptanceConfig{
			Commands: detectAcceptanceCommands(workspaceRoot),
		},
		Phases: defaultPhases(),
	}
}

func defaultPhases() []PhaseConfig {
	return []PhaseConfig{
		{
			Name:         "plan1",
			Kind:         "agent",
			Mode:         "inspect",
			Provider:     "claude",
			Model:        "opus4.6",
			Effort:       "high",
			Purpose:      "全体感を整える",
			Instructions: "依頼の全体像、制約、実装方針、フェーズの狙いを整理する。",
			OutputFile:   "plan1.md",
			MaxRuns:      1,
		},
		{
			Name:         "plan2",
			Kind:         "agent",
			Mode:         "inspect",
			Provider:     "codex",
			Model:        "gpt5.4",
			Effort:       "high",
			Purpose:      "詳細を詰める",
			Instructions: "plan1 を前提に、実装対象、手順、検証方法、未解決事項を具体化する。",
			OutputFile:   "plan2.md",
			MaxRuns:      1,
		},
		{
			Name:         "implement",
			Kind:         "agent",
			Mode:         "mutate",
			Provider:     "codex",
			Model:        "gpt5.4",
			Effort:       "medium",
			Purpose:      "実装",
			Instructions: "plan1 と plan2 を踏まえて実装し、必要なコード変更を進める。",
			OutputFile:   "implement.md",
			MaxRuns:      3,
		},
		{
			Name:         "check",
			Kind:         "agent",
			Mode:         "inspect",
			Provider:     "codex",
			Model:        "gpt5.4",
			Effort:       "medium",
			Purpose:      "不足や進捗不足の確認",
			Instructions: "実装の不足、見落とし、進捗不足を確認し、やり直しが必要か判断する。",
			OutputFile:   "check.md",
			MaxRuns:      3,
		},
		{
			Name:         "review",
			Kind:         "agent",
			Mode:         "inspect",
			Provider:     "codex",
			Model:        "gpt5.4",
			Effort:       "medium",
			Purpose:      "レビュー",
			Instructions: "コードレビューを行い、回帰、欠落、設計上の問題を洗い出す。",
			OutputFile:   "review.md",
			MaxRuns:      2,
		},
		{
			Name:         "fix",
			Kind:         "agent",
			Mode:         "mutate",
			Provider:     "codex",
			Model:        "gpt5.4",
			Effort:       "medium",
			Purpose:      "修正",
			Instructions: "review の指摘に対応し、必要な修正を行う。",
			OutputFile:   "fix.md",
			MaxRuns:      2,
		},
		{
			Name:         "review2",
			Kind:         "agent",
			Mode:         "inspect",
			Provider:     "codex",
			Model:        "gpt5.4",
			Effort:       "medium",
			Purpose:      "再レビュー",
			Instructions: "fix 後の状態を再確認し、残件があるかをレビューする。",
			OutputFile:   "review2.md",
			MaxRuns:      2,
		},
		{
			Name:         "fix2",
			Kind:         "agent",
			Mode:         "mutate",
			Provider:     "codex",
			Model:        "gpt5.4",
			Effort:       "medium",
			Purpose:      "再修正",
			Instructions: "review2 の指摘が妥当であれば修正する。",
			OutputFile:   "fix2.md",
			MaxRuns:      2,
		},
		{
			Name:         "acceptance",
			Kind:         "command",
			Mode:         "command",
			Purpose:      "受け入れテスト",
			Instructions: "workspace 設定の acceptance.commands を順に実行する。",
			OutputFile:   "acceptance.md",
			MaxRuns:      2,
		},
	}
}

func detectAcceptanceCommands(workspaceRoot string) []string {
	if _, err := os.Stat(filepath.Join(workspaceRoot, "go.mod")); err == nil {
		return []string{"go test ./..."}
	}
	return nil
}

func Path(workspaceRoot string) string {
	return filepath.Join(workspaceRoot, DirName, FileName)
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
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return Config{}, err
	}
	data = append(data, '\n')
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

func Load(workspaceRoot string) (Config, error) {
	path := Path(workspaceRoot)
	data, err := os.ReadFile(path)
	if err != nil {
		return Config{}, err
	}
	var cfg Config
	if err := json.Unmarshal(data, &cfg); err != nil {
		return Config{}, err
	}
	applyDefaults(&cfg, workspaceRoot)
	return cfg, nil
}

func applyDefaults(cfg *Config, workspaceRoot string) {
	def := Default(workspaceRoot)
	if strings.TrimSpace(cfg.Compiler.Provider) == "" {
		cfg.Compiler = def.Compiler
	}
	if strings.TrimSpace(cfg.Router.Provider) == "" {
		cfg.Router = def.Router
	}
	if strings.TrimSpace(cfg.Worktree.BranchPrefix) == "" {
		cfg.Worktree.BranchPrefix = def.Worktree.BranchPrefix
	}
	if len(cfg.Acceptance.Commands) == 0 {
		cfg.Acceptance.Commands = def.Acceptance.Commands
	}
	if len(cfg.Phases) == 0 {
		cfg.Phases = def.Phases
	}
}
