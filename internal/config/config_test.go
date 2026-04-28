package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestDefaultUsesEightPhaseCatalog(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module example.com/test\n\ngo 1.24.0\n"), 0o644); err != nil {
		t.Fatalf("WriteFile(go.mod): %v", err)
	}
	if err := os.MkdirAll(filepath.Join(root, "cmd", "orxtr2"), 0o755); err != nil {
		t.Fatalf("MkdirAll(cmd/orxtr2): %v", err)
	}
	cfg := Default(root)
	models := DefaultModelPolicy()
	if cfg.DefaultProvider != models.DefaultProvider {
		t.Fatalf("default provider = %q", cfg.DefaultProvider)
	}
	wantNames := []string{"plan", "implement", "check", "inspect", "review", "fix", "inspect2", "acceptance"}
	if got := phaseNames(cfg.Phases); !reflect.DeepEqual(got, wantNames) {
		t.Fatalf("phase names = %#v", got)
	}
	if cfg.Compiler != models.Compiler {
		t.Fatalf("compiler = %+v", cfg.Compiler)
	}
	if cfg.Router != models.Router {
		t.Fatalf("router = %+v", cfg.Router)
	}
	assertDefaultPhaseModel(t, cfg.Phases[0], models.Phases[0])
	assertDefaultPhaseModel(t, cfg.Phases[2], models.Phases[2])
	if cfg.Phases[2].TimeoutSeconds != 0 {
		t.Fatalf("check timeout = %d", cfg.Phases[2].TimeoutSeconds)
	}
	if cfg.Phases[3].Mode != "mutate" {
		t.Fatalf("inspect = %+v", cfg.Phases[3])
	}
	assertDefaultPhaseModel(t, cfg.Phases[3], models.Phases[3])
	assertDefaultPhaseModel(t, cfg.Phases[4], models.Phases[4])
	if cfg.Phases[6].Mode != "mutate" {
		t.Fatalf("inspect2 = %+v", cfg.Phases[6])
	}
	assertDefaultPhaseModel(t, cfg.Phases[6], models.Phases[6])
	if !strings.Contains(cfg.Phases[2].Instructions, "verified_criteria") || !strings.Contains(cfg.Phases[4].Instructions, "R-1, R-2") {
		t.Fatalf("expected updated instructions in check/review phases: check=%q review=%q", cfg.Phases[2].Instructions, cfg.Phases[4].Instructions)
	}
	if got := cfg.Acceptance.Commands; len(got) != 2 || got[0] != "go test ./..." || got[1] != goBuildAcceptanceCommand("./cmd/orxtr2") {
		t.Fatalf("acceptance commands = %#v", got)
	}
	if cfg.Acceptance.Heuristic == "" {
		t.Fatal("expected acceptance heuristic")
	}
}

func TestDefaultFallsBackToGoBuildAllWhenCmdOrxtr2Missing(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module example.com/test\n\ngo 1.24.0\n"), 0o644); err != nil {
		t.Fatalf("WriteFile(go.mod): %v", err)
	}
	cfg := Default(root)
	if got := cfg.Acceptance.Commands; len(got) != 2 || got[1] != goBuildAcceptanceCommand("./...") {
		t.Fatalf("acceptance commands = %#v", got)
	}
}

func TestDefaultUsesSingleCmdTargetWhenOnlyOneExists(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module example.com/test\n\ngo 1.24.0\n"), 0o644); err != nil {
		t.Fatalf("WriteFile(go.mod): %v", err)
	}
	if err := os.MkdirAll(filepath.Join(root, "cmd", "demo"), 0o755); err != nil {
		t.Fatalf("MkdirAll(cmd/demo): %v", err)
	}
	cfg := Default(root)
	if got := cfg.Acceptance.Commands; len(got) != 2 || got[1] != goBuildAcceptanceCommand("./cmd/demo") {
		t.Fatalf("acceptance commands = %#v", got)
	}
}

func TestInitAndLoad(t *testing.T) {
	root := t.TempDir()
	if _, err := Init(root, false); err != nil {
		t.Fatalf("Init: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, ".orxtr2", "config.json")); err != nil {
		t.Fatalf("config missing: %v", err)
	}
	cfg, err := Load(root)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Version != 1 {
		t.Fatalf("version = %d", cfg.Version)
	}
}

func TestLoadResolvedPrefersSampleWhenWorkspaceConfigMissing(t *testing.T) {
	root := t.TempDir()
	cfg := Default(root)
	if err := os.MkdirAll(filepath.Join(root, ".orxtr2"), 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := write(filepath.Join(root, ".orxtr2", SampleFileName), cfg); err != nil {
		t.Fatalf("write sample: %v", err)
	}
	loaded, source, err := LoadResolved(root)
	if err != nil {
		t.Fatalf("LoadResolved: %v", err)
	}
	if source.Kind != "sample" {
		t.Fatalf("source = %+v", source)
	}
	if loaded.DefaultProvider != cfg.DefaultProvider {
		t.Fatalf("loaded config = %+v", loaded)
	}
}

func TestValidateRejectsBadFallback(t *testing.T) {
	cfg := Default(t.TempDir())
	cfg.Phases[0].Fallback = &ModelConfig{}
	if err := Validate(cfg); err == nil {
		t.Fatal("expected validation error")
	}
}

func TestValidateRejectsProviderModelFamilyMismatch(t *testing.T) {
	cfg := Default(t.TempDir())
	cfg.Phases[0].Provider = DefaultProviderName
	cfg.Phases[0].Model = "anthropic/" + DefaultClaudeModel
	err := Validate(cfg)
	if err == nil {
		t.Fatal("expected validation error")
	}
	if !strings.Contains(err.Error(), "cannot run anthropic-family model") {
		t.Fatalf("error = %v", err)
	}
}

func TestValidateRejectsUnsupportedModelEffort(t *testing.T) {
	cfg := Default(t.TempDir())
	cfg.Phases[0].Effort = "max"
	err := Validate(cfg)
	if err == nil {
		t.Fatal("expected validation error")
	}
	if !strings.Contains(err.Error(), `effort "max" is not supported`) {
		t.Fatalf("error = %v", err)
	}
}

func TestValidateRejectsNegativeTimeoutSeconds(t *testing.T) {
	cfg := Default(t.TempDir())
	cfg.Phases[0].TimeoutSeconds = -1
	if err := Validate(cfg); err == nil {
		t.Fatal("expected validation error")
	}
}

func TestValidateRejectsUnsafePhaseNames(t *testing.T) {
	cases := []string{
		"../review",
		"review/fix",
		"..",
		"review fix",
	}
	for _, name := range cases {
		t.Run(name, func(t *testing.T) {
			cfg := Default(t.TempDir())
			cfg.Phases[0].Name = name
			if err := Validate(cfg); err == nil {
				t.Fatal("expected validation error")
			}
		})
	}
}

func TestValidateRejectsMismatchedPhaseKindAndMode(t *testing.T) {
	cfg := Default(t.TempDir())
	cfg.Phases[0].Mode = "command"
	if err := Validate(cfg); err == nil {
		t.Fatal("expected agent command mode validation error")
	}

	cfg = Default(t.TempDir())
	cfg.Phases[len(cfg.Phases)-1].Mode = "inspect"
	if err := Validate(cfg); err == nil {
		t.Fatal("expected command inspect mode validation error")
	}
}

func TestValidateRejectsOutputFilePaths(t *testing.T) {
	for _, name := range []string{"../plan.md", "nested/plan.md", `nested\plan.md`} {
		t.Run(name, func(t *testing.T) {
			cfg := Default(t.TempDir())
			cfg.Phases[0].OutputFile = name
			if err := Validate(cfg); err == nil {
				t.Fatal("expected output_file path validation error")
			}
		})
	}
}

func TestApplyDefaultsPreservesPartialModelOverrides(t *testing.T) {
	root := t.TempDir()
	cfg := Config{
		Compiler: ModelConfig{Model: "custom-compiler"},
		Router:   ModelConfig{Effort: "medium"},
	}
	applyDefaults(&cfg, root)
	if cfg.Compiler.Provider != "codex" || cfg.Compiler.Model != "custom-compiler" || cfg.Compiler.Effort != "high" {
		t.Fatalf("compiler = %+v", cfg.Compiler)
	}
	if cfg.Router.Provider != DefaultProviderName || cfg.Router.Model != DefaultCodexModel || cfg.Router.Effort != "medium" {
		t.Fatalf("router = %+v", cfg.Router)
	}
}

func TestApplyDefaultsPreservesExplicitEmptyAcceptanceCommands(t *testing.T) {
	root := t.TempDir()
	cfg := Config{
		Acceptance: AcceptanceConfig{
			Commands:           []string{},
			CommandsConfigured: true,
		},
	}
	applyDefaults(&cfg, root)
	if cfg.Acceptance.Commands == nil {
		t.Fatal("commands should remain explicitly empty, not nil")
	}
	if len(cfg.Acceptance.Commands) != 0 {
		t.Fatalf("commands = %#v", cfg.Acceptance.Commands)
	}
}

func TestLoadResolvedPreservesExplicitEmptyAcceptanceCommands(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, ".orxtr2"), 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, ".orxtr2", "config.json"), []byte("{\"version\":1,\"default_provider\":\"codex\",\"compiler\":{\"provider\":\"codex\",\"model\":\"gpt-5.4\",\"effort\":\"high\"},\"router\":{\"provider\":\"codex\",\"model\":\"gpt-5.4\",\"effort\":\"high\"},\"worktree\":{\"enabled\":true,\"branch_prefix\":\"orxtr2/\"},\"acceptance\":{\"commands\":[]},\"phases\":[]}"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	cfg, _, err := LoadResolved(root)
	if err != nil {
		t.Fatalf("LoadResolved: %v", err)
	}
	if cfg.Acceptance.Commands == nil {
		t.Fatal("commands should remain explicitly empty, not nil")
	}
	if len(cfg.Acceptance.Commands) != 0 {
		t.Fatalf("commands = %#v", cfg.Acceptance.Commands)
	}
}

func TestCheckedInConfigMatchesDefault(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("Abs: %v", err)
	}
	want := Default(root)
	for _, rel := range []string{filepath.Join(".orxtr2", "config.json"), filepath.Join(".orxtr2", "config.sample.json")} {
		data, err := os.ReadFile(filepath.Join(root, rel))
		if err != nil {
			t.Fatalf("ReadFile(%s): %v", rel, err)
		}
		var got Config
		if err := json.Unmarshal(data, &got); err != nil {
			t.Fatalf("Unmarshal(%s): %v", rel, err)
		}
		applyDefaults(&got, root)
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("%s does not match default config\n got=%#v\nwant=%#v", rel, got, want)
		}
	}
}

func TestReadmeDefaultProviderTableMatchesPolicy(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("Abs: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(root, "README.md"))
	if err != nil {
		t.Fatalf("ReadFile(README.md): %v", err)
	}
	if table := defaultProviderTableMarkdown(); !strings.Contains(string(data), table) {
		t.Fatalf("README default provider table is out of sync with DefaultProviderRows()\nwant table:\n%s", table)
	}
	models := DefaultModelPolicy()
	for _, want := range []string{
		`"compiler": {"provider": "` + models.Compiler.Provider + `", "model": "` + models.Compiler.Model + `", "effort": "` + models.Compiler.Effort + `"}`,
		`"router": {"provider": "` + models.Router.Provider + `", "model": "` + models.Router.Model + `", "effort": "` + models.Router.Effort + `"}`,
	} {
		if !strings.Contains(string(data), want) {
			t.Fatalf("README minimal config snippet is out of sync, missing %q", want)
		}
	}
}

func phaseNames(phases []PhaseConfig) []string {
	names := make([]string, 0, len(phases))
	for _, phase := range phases {
		names = append(names, phase.Name)
	}
	return names
}

func assertDefaultPhaseModel(t *testing.T, phase PhaseConfig, want PhaseModelPolicy) {
	t.Helper()
	if phase.Name != want.Name {
		t.Fatalf("phase name = %q, want %q", phase.Name, want.Name)
	}
	if phase.Provider != want.Primary.Provider || phase.Model != want.Primary.Model || phase.Effort != want.Primary.Effort {
		t.Fatalf("phase %s model = %s, want %s", phase.Name, formatModel(phase.Provider, phase.Model, phase.Effort), formatModel(want.Primary.Provider, want.Primary.Model, want.Primary.Effort))
	}
	if !reflect.DeepEqual(phase.Fallback, want.Fallback) {
		t.Fatalf("phase %s fallback = %+v, want %+v", phase.Name, phase.Fallback, want.Fallback)
	}
}

func defaultProviderTableMarkdown() string {
	var lines []string
	lines = append(lines,
		"| Phase | Kind | Default | Fallback |",
		"| --- | --- | --- | --- |",
	)
	for _, row := range DefaultProviderRows() {
		defaultCell := row.Default
		if row.Default != "configured shell commands" {
			defaultCell = "`" + row.Default + "`"
		}
		fallbackCell := row.Fallback
		if row.Fallback != "none" {
			fallbackCell = "`" + row.Fallback + "`"
		}
		lines = append(lines, "| `"+row.Phase+"` | "+row.Kind+" | "+defaultCell+" | "+fallbackCell+" |")
	}
	return strings.Join(lines, "\n")
}
