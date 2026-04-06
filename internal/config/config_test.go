package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDefaultUsesCodexCatalog(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module example.com/test\n\ngo 1.24.0\n"), 0o644); err != nil {
		t.Fatalf("WriteFile(go.mod): %v", err)
	}
	if err := os.MkdirAll(filepath.Join(root, "cmd", "orxtr2"), 0o755); err != nil {
		t.Fatalf("MkdirAll(cmd/orxtr2): %v", err)
	}
	cfg := Default(root)
	if cfg.DefaultProvider != "codex" {
		t.Fatalf("default provider = %q", cfg.DefaultProvider)
	}
	if len(cfg.Phases) != 4 {
		t.Fatalf("phase count = %d", len(cfg.Phases))
	}
	if cfg.Phases[0].Name != "plan" || cfg.Phases[0].OutputFile != "plan.md" {
		t.Fatalf("unexpected first phase: %+v", cfg.Phases[0])
	}
	if cfg.Phases[2].Model != "gpt-5.4-mini" {
		t.Fatalf("review model = %q", cfg.Phases[2].Model)
	}
	if got := cfg.Acceptance.Commands; len(got) != 2 || got[0] != "go test ./..." || got[1] != "go build ./cmd/orxtr2" {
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
	if got := cfg.Acceptance.Commands; len(got) != 2 || got[1] != "go build ./..." {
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
	if got := cfg.Acceptance.Commands; len(got) != 2 || got[1] != "go build ./cmd/demo" {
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

func TestValidateRejectsBadPhase(t *testing.T) {
	cfg := Default(t.TempDir())
	cfg.Phases[0].MaxRuns = 0
	if err := Validate(cfg); err == nil {
		t.Fatal("expected validation error")
	}
}
