package provider

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mssoftjp/orxtr2/internal/model"
	"github.com/mssoftjp/orxtr2/internal/modelcatalog"
)

func TestCLIBrokerRunUsesWorkspaceRootAndCodexResultFile(t *testing.T) {
	binDir := t.TempDir()
	workspaceRoot := t.TempDir()
	outputDir := t.TempDir()
	argsLog := filepath.Join(t.TempDir(), "args.log")
	promptLog := filepath.Join(t.TempDir(), "prompt.log")
	script := filepath.Join(binDir, "codex")
	body := `#!/bin/sh
set -eu
result_path=""
schema_path=""
while [ "$#" -gt 0 ]; do
  case "$1" in
    --output-last-message)
      result_path="$2"
      shift 2
      ;;
    --output-schema)
      schema_path="$2"
      shift 2
      ;;
    *)
      printf '%s\n' "$1" >>"` + argsLog + `"
      shift
      ;;
  esac
done
cat >"` + promptLog + `"
[ -n "$schema_path" ] && [ -f "$schema_path" ]
printf '{"cwd":"%s"}\n' "$(pwd)" >"$result_path"
`
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	oldPath := os.Getenv("PATH")
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+oldPath)

	raw, err := (CLIBroker{}).Run(context.Background(), model.Call{
		Provider:        "codex",
		Model:           "gpt-5.4",
		Effort:          "high",
		Mode:            "inspect",
		Prompt:          "ignored",
		WorkspaceRoot:   workspaceRoot,
		OutputDir:       outputDir,
		SchemaJSON:      `{"type":"object"}`,
		AllowOutsideGit: true,
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got, want := string(raw), "{\"cwd\":\""+workspaceRoot+"\"}"; got != want {
		t.Fatalf("output = %s, want %s", got, want)
	}
	argsData, err := os.ReadFile(argsLog)
	if err != nil {
		t.Fatalf("ReadFile(args): %v", err)
	}
	for _, want := range []string{
		"exec",
		"--json",
		"--add-dir",
		"--sandbox",
		"read-only",
		"--cd",
		workspaceRoot,
		"--model",
		"gpt-5.4",
		"--config",
		`model_reasoning_effort="high"`,
		"--skip-git-repo-check",
		"-",
	} {
		if !containsLine(string(argsData), want) {
			t.Fatalf("args missing %q:\n%s", want, string(argsData))
		}
	}
	promptData, err := os.ReadFile(promptLog)
	if err != nil {
		t.Fatalf("ReadFile(prompt): %v", err)
	}
	if string(promptData) != "ignored" {
		t.Fatalf("prompt = %q, want %q", string(promptData), "ignored")
	}
}

func TestCommandArgsUseFullAutoForMutate(t *testing.T) {
	got := commandArgs(model.Call{
		Provider:      "codex",
		Model:         "gpt-5.4",
		Effort:        "medium",
		Mode:          "mutate",
		WorkspaceRoot: "/tmp/work",
	}, "/tmp/schema.json", "/tmp/result.json", "/tmp/io")
	for _, want := range []string{
		"exec",
		"--json",
		"--output-schema",
		"/tmp/schema.json",
		"--output-last-message",
		"/tmp/result.json",
		"--add-dir",
		"/tmp/io",
		"--full-auto",
		"--cd",
		"/tmp/work",
		"--model",
		"gpt-5.4",
		"--config",
		`model_reasoning_effort="medium"`,
		"-",
	} {
		if !sliceContains(got, want) {
			t.Fatalf("args missing %q: %#v", want, got)
		}
	}
	if sliceContains(got, "--sandbox") {
		t.Fatalf("mutate args should not include --sandbox when using --full-auto: %#v", got)
	}
}

func TestNormalizeModelCallAcceptsAPIStyleModel(t *testing.T) {
	got, err := normalizeModelCall(model.Call{
		Provider: modelcatalog.ProviderCodex,
		Model:    modelcatalog.FamilyOpenAI + "/" + modelcatalog.ModelGPT55,
		Mode:     "inspect",
	})
	if err != nil {
		t.Fatalf("normalizeModelCall: %v", err)
	}
	if got.Provider != modelcatalog.ProviderCodex || got.Model != modelcatalog.ModelGPT55 || got.Effort != modelcatalog.DefaultCodexEffort {
		t.Fatalf("normalized call = %+v", got)
	}
}

func TestNormalizeModelCallRejectsProviderFamilyMismatch(t *testing.T) {
	_, err := normalizeModelCall(model.Call{
		Provider: modelcatalog.ProviderCodex,
		Model:    modelcatalog.FamilyAnthropic + "/" + modelcatalog.ModelClaudeOpus46,
	})
	if err == nil {
		t.Fatal("expected mismatch error")
	}
}

func TestNormalizeModelCallRejectsUnsupportedEffort(t *testing.T) {
	_, err := normalizeModelCall(model.Call{
		Provider: modelcatalog.ProviderCodex,
		Model:    modelcatalog.ModelGPT55,
		Effort:   "max",
	})
	if err == nil {
		t.Fatal("expected unsupported effort error")
	}
}

func TestResolveCommandRejectsUnknownProvider(t *testing.T) {
	if got, err := resolveCommand("claude"); err != nil || got != "claude" {
		t.Fatalf("resolveCommand(claude) = %q, %v", got, err)
	}
	if _, err := resolveCommand("mystery"); err == nil {
		t.Fatal("expected unsupported provider error")
	}
}

func TestCLIBrokerCheckSupportsClaudeAndRunParsesStructuredOutput(t *testing.T) {
	binDir := t.TempDir()
	script := filepath.Join(binDir, "claude")
	body := `#!/bin/sh
set -eu
if [ "$1" = "auth" ] && [ "$2" = "status" ]; then
  printf '{"loggedIn":true}\n'
  exit 0
fi
if [ "$1" = "--help" ]; then
  printf '%s\n' '--print --output-format --json-schema --permission-mode'
  exit 0
fi
printf '%s\n' '{"type":"result","structured_output":{"ok":true}}'
`
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	if err := (CLIBroker{}).Check(context.Background(), "claude"); err != nil {
		t.Fatalf("Check: %v", err)
	}
	raw, err := (CLIBroker{}).Run(context.Background(), model.Call{
		Provider:      "claude",
		Model:         "claude-opus-4-6",
		Effort:        "high",
		Mode:          "inspect",
		Prompt:        "ignored",
		WorkspaceRoot: t.TempDir(),
		SchemaJSON:    `{"type":"object","properties":{"ok":{"type":"boolean"}},"required":["ok"]}`,
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if string(raw) != `{"ok":true}` {
		t.Fatalf("raw = %s", raw)
	}
}

func TestCLIBrokerCheckUsesClaudeStructuredPreflight(t *testing.T) {
	binDir := t.TempDir()
	script := filepath.Join(binDir, "claude")
	body := `#!/bin/sh
set -eu
printf '%s\n' '{"type":"result","structured_output":{"ok":true}}'
`
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	if err := (CLIBroker{}).Check(context.Background(), "claude"); err != nil {
		t.Fatalf("Check: %v", err)
	}
}

func TestCLIBrokerRunRecoversClaudeStructuredOutputOnExitError(t *testing.T) {
	binDir := t.TempDir()
	script := filepath.Join(binDir, "claude")
	body := `#!/bin/sh
set -eu
printf '%s\n' '{"type":"result","structured_output":{"ok":true}}'
echo "warning on stderr" >&2
exit 1
`
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	raw, err := (CLIBroker{}).Run(context.Background(), model.Call{
		Provider:      "claude",
		Model:         "claude-opus-4-6",
		Effort:        "high",
		Mode:          "inspect",
		Prompt:        "ignored",
		WorkspaceRoot: t.TempDir(),
		SchemaJSON:    `{"type":"object","properties":{"ok":{"type":"boolean"}},"required":["ok"]}`,
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if string(raw) != `{"ok":true}` {
		t.Fatalf("raw = %s", raw)
	}
}

func TestCLIBrokerRunParsesLargeClaudeStructuredOutputLine(t *testing.T) {
	binDir := t.TempDir()
	script := filepath.Join(binDir, "claude")
	largePayload := strings.Repeat("x", 200000)
	body := "#!/bin/sh\nset -eu\nprintf '%s\\n' '{\"type\":\"result\",\"structured_output\":{\"ok\":true,\"payload\":\"" + largePayload + "\"}}'\n"
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	raw, err := (CLIBroker{}).Run(context.Background(), model.Call{
		Provider:      "claude",
		Model:         "claude-opus-4-6",
		Effort:        "high",
		Mode:          "inspect",
		Prompt:        "ignored",
		WorkspaceRoot: t.TempDir(),
		SchemaJSON:    `{"type":"object","properties":{"ok":{"type":"boolean"},"payload":{"type":"string"}},"required":["ok","payload"]}`,
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !strings.Contains(string(raw), `"payload":"`+largePayload+`"`) {
		t.Fatalf("raw payload missing")
	}
}

func TestCLIBrokerRunIgnoresClaudeVerboseLinesBeforeStructuredOutput(t *testing.T) {
	binDir := t.TempDir()
	script := filepath.Join(binDir, "claude")
	body := `#!/bin/sh
set -eu
printf '%s\n' 'verbose: starting run'
printf '%s\n' '{"type":"result","structured_output":{"ok":true}}'
`
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	raw, err := (CLIBroker{}).Run(context.Background(), model.Call{
		Provider:      "claude",
		Model:         "claude-opus-4-6",
		Effort:        "high",
		Mode:          "inspect",
		Prompt:        "ignored",
		WorkspaceRoot: t.TempDir(),
		SchemaJSON:    `{"type":"object","properties":{"ok":{"type":"boolean"}},"required":["ok"]}`,
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if string(raw) != `{"ok":true}` {
		t.Fatalf("raw = %s", raw)
	}
}

func TestCLIBrokerRunClassifiesAuthFailure(t *testing.T) {
	binDir := t.TempDir()
	script := filepath.Join(binDir, "codex")
	body := `#!/bin/sh
echo "authentication required" >&2
exit 1
`
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	_, err := (CLIBroker{}).Run(context.Background(), model.Call{
		Provider:      "codex",
		Mode:          "inspect",
		Prompt:        "ignored",
		WorkspaceRoot: t.TempDir(),
		OutputDir:     t.TempDir(),
	})
	var diag *DiagnosticError
	if !errors.As(err, &diag) {
		t.Fatalf("expected diagnostic error, got %v", err)
	}
	if diag.Kind != DiagnosticAuth {
		t.Fatalf("kind = %q", diag.Kind)
	}
}

func TestCLIBrokerRunClassifiesCapabilityFailure(t *testing.T) {
	binDir := t.TempDir()
	script := filepath.Join(binDir, "codex")
	body := `#!/bin/sh
echo "unknown flag: --output-last-message" >&2
exit 1
`
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	_, err := (CLIBroker{}).Run(context.Background(), model.Call{
		Provider:      "codex",
		Mode:          "inspect",
		Prompt:        "ignored",
		WorkspaceRoot: t.TempDir(),
		OutputDir:     t.TempDir(),
	})
	var diag *DiagnosticError
	if !errors.As(err, &diag) {
		t.Fatalf("expected diagnostic error, got %v", err)
	}
	if diag.Kind != DiagnosticCapability {
		t.Fatalf("kind = %q", diag.Kind)
	}
}

func TestCLIBrokerRunRecoversCodexStructuredOutputFromJSONLOnExitError(t *testing.T) {
	binDir := t.TempDir()
	script := filepath.Join(binDir, "codex")
	body := `#!/bin/sh
cat >/dev/null
printf '%s\n' '{"type":"thread.started","thread_id":"thread_123"}'
printf '%s\n' '{"type":"turn.started"}'
printf '%s\n' '{"type":"item.completed","item":{"type":"agent_message","text":"{\"task_state\":\"done\",\"verdict\":\"\",\"summary_md\":\"recovered\",\"next_action\":\"none\",\"questions\":[],\"warnings\":[]}"}}'
printf '%s\n' '{"type":"turn.completed"}'
echo "warning on stderr" >&2
exit 1
`
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	raw, err := (CLIBroker{}).Run(context.Background(), model.Call{
		Provider:      "codex",
		Mode:          "mutate",
		Prompt:        "ignored",
		WorkspaceRoot: t.TempDir(),
		OutputDir:     t.TempDir(),
		SchemaJSON:    `{"type":"object","additionalProperties":false}`,
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := string(raw); !strings.Contains(got, `"summary_md":"recovered"`) {
		t.Fatalf("raw = %s", got)
	}
}

func TestCLIBrokerRunUsesCodexResultFileOnExitError(t *testing.T) {
	binDir := t.TempDir()
	script := filepath.Join(binDir, "codex")
	body := `#!/bin/sh
set -eu
result_path=""
while [ "$#" -gt 0 ]; do
  case "$1" in
    --output-last-message)
      result_path="$2"
      shift 2
      ;;
    *)
      shift
      ;;
  esac
done
cat >/dev/null
printf '{"task_state":"done","verdict":"","summary_md":"result_file_recovered","next_action":"none","questions":[],"warnings":[]}\n' >"$result_path"
echo "warning on stderr" >&2
exit 1
`
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	raw, err := (CLIBroker{}).Run(context.Background(), model.Call{
		Provider:      "codex",
		Mode:          "inspect",
		Prompt:        "ignored",
		WorkspaceRoot: t.TempDir(),
		OutputDir:     t.TempDir(),
		SchemaJSON:    `{"type":"object","additionalProperties":false}`,
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := string(raw); !strings.Contains(got, `"summary_md":"result_file_recovered"`) {
		t.Fatalf("raw = %s", got)
	}
}

func TestCLIBrokerRunRecoversCodexStructuredOutputWhenResultFileIsMissing(t *testing.T) {
	binDir := t.TempDir()
	script := filepath.Join(binDir, "codex")
	body := `#!/bin/sh
cat >/dev/null
printf '%s\n' '{"type":"thread.started","thread_id":"thread_123"}'
printf '%s\n' '{"type":"turn.started"}'
printf '%s\n' '{"type":"item.completed","item":{"type":"agent_message","text":"{\"task_state\":\"done\",\"verdict\":\"\",\"summary_md\":\"recovered_missing_file\",\"next_action\":\"none\",\"questions\":[],\"warnings\":[]}"}}'
printf '%s\n' '{"type":"turn.completed"}'
exit 0
`
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	raw, err := (CLIBroker{}).Run(context.Background(), model.Call{
		Provider:      "codex",
		Mode:          "mutate",
		Prompt:        "ignored",
		WorkspaceRoot: t.TempDir(),
		OutputDir:     t.TempDir(),
		SchemaJSON:    `{"type":"object","additionalProperties":false}`,
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := string(raw); !strings.Contains(got, `"summary_md":"recovered_missing_file"`) {
		t.Fatalf("raw = %s", got)
	}
}

func TestRecoverCodexStructuredOutputRejectsTurnFailed(t *testing.T) {
	raw, ok := recoverCodexStructuredOutput([]byte(strings.Join([]string{
		`{"type":"item.completed","item":{"type":"agent_message","text":"{\"task_state\":\"done\"}"}}`,
		`{"type":"turn.failed"}`,
	}, "\n")))
	if ok || raw != nil {
		t.Fatalf("recoverCodexStructuredOutput() = %q, %v; want nil, false", string(raw), ok)
	}
}

func TestCLIBrokerRunClassifiesRepoCheckFailure(t *testing.T) {
	binDir := t.TempDir()
	script := filepath.Join(binDir, "codex")
	body := `#!/bin/sh
echo "not a git repository" >&2
exit 1
`
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	_, err := (CLIBroker{}).Run(context.Background(), model.Call{
		Provider:      "codex",
		Mode:          "inspect",
		Prompt:        "ignored",
		WorkspaceRoot: t.TempDir(),
		OutputDir:     t.TempDir(),
	})
	var diag *DiagnosticError
	if !errors.As(err, &diag) {
		t.Fatalf("expected diagnostic error, got %v", err)
	}
	if diag.Kind != DiagnosticRepoCheck {
		t.Fatalf("kind = %q", diag.Kind)
	}
	if !strings.Contains(HumanStatus(StatusFromError(diag)), "repository check failed") {
		t.Fatalf("human status = %q", HumanStatus(StatusFromError(diag)))
	}
	if got := StatusFromError(diag).NextAction; !strings.Contains(got, "git repository") {
		t.Fatalf("next action = %q", got)
	}
}

func TestCLIBrokerRunRetriesWithRepoCheckBypass(t *testing.T) {
	binDir := t.TempDir()
	script := filepath.Join(binDir, "codex")
	counter := filepath.Join(t.TempDir(), "count")
	body := `#!/bin/sh
set -eu
result_path=""
skip_repo_check="0"
while [ "$#" -gt 0 ]; do
  case "$1" in
    --output-last-message)
      result_path="$2"
      shift 2
      ;;
    --skip-git-repo-check)
      skip_repo_check="1"
      shift
      ;;
    *)
      shift
      ;;
  esac
done
count=0
if [ -f "` + counter + `" ]; then
  count=$(cat "` + counter + `")
fi
count=$((count+1))
printf '%s' "$count" >"` + counter + `"
if [ "$skip_repo_check" != "1" ]; then
  echo "not a git repository" >&2
  exit 1
fi
printf '{"task_state":"done","verdict":"","summary_md":"repo_check_recovered","next_action":"none","questions":[],"warnings":[]}' >"$result_path"
`
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	raw, err := (CLIBroker{}).Run(context.Background(), model.Call{
		Provider:      "codex",
		Mode:          "inspect",
		Prompt:        "ignored",
		WorkspaceRoot: t.TempDir(),
		OutputDir:     t.TempDir(),
		SchemaJSON:    `{"type":"object","additionalProperties":false}`,
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := string(raw); !strings.Contains(got, `"summary_md":"repo_check_recovered"`) {
		t.Fatalf("raw = %s", got)
	}
	count, err := os.ReadFile(counter)
	if err != nil {
		t.Fatalf("ReadFile(counter): %v", err)
	}
	if string(count) != "2" {
		t.Fatalf("attempt count = %q, want 2", string(count))
	}
}

func TestCLIBrokerRunRetriesTransientNetworkFailure(t *testing.T) {
	binDir := t.TempDir()
	script := filepath.Join(binDir, "codex")
	counter := filepath.Join(t.TempDir(), "count")
	body := `#!/bin/sh
set -eu
result_path=""
while [ "$#" -gt 0 ]; do
  case "$1" in
    --output-last-message)
      result_path="$2"
      shift 2
      ;;
    *)
      shift
      ;;
  esac
done
count=0
if [ -f "` + counter + `" ]; then
  count=$(cat "` + counter + `")
fi
count=$((count+1))
printf '%s' "$count" >"` + counter + `"
if [ "$count" = "1" ]; then
  echo "failed to lookup address information" >&2
  exit 1
fi
printf '{"task_state":"done","verdict":"","summary_md":"network_recovered","next_action":"none","questions":[],"warnings":[]}' >"$result_path"
`
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	raw, err := (CLIBroker{}).Run(context.Background(), model.Call{
		Provider:      "codex",
		Mode:          "inspect",
		Prompt:        "ignored",
		WorkspaceRoot: t.TempDir(),
		OutputDir:     t.TempDir(),
		SchemaJSON:    `{"type":"object","additionalProperties":false}`,
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := string(raw); !strings.Contains(got, `"summary_md":"network_recovered"`) {
		t.Fatalf("raw = %s", got)
	}
	count, err := os.ReadFile(counter)
	if err != nil {
		t.Fatalf("ReadFile(counter): %v", err)
	}
	if string(count) != "2" {
		t.Fatalf("attempt count = %q, want 2", string(count))
	}
}

func TestCLIBrokerRunDoesNotRetryTransientNetworkFailureForMutate(t *testing.T) {
	binDir := t.TempDir()
	script := filepath.Join(binDir, "codex")
	counter := filepath.Join(t.TempDir(), "count")
	body := `#!/bin/sh
set -eu
result_path=""
while [ "$#" -gt 0 ]; do
  case "$1" in
    --output-last-message)
      result_path="$2"
      shift 2
      ;;
    *)
      shift
      ;;
  esac
done
count=0
if [ -f "` + counter + `" ]; then
  count=$(cat "` + counter + `")
fi
count=$((count+1))
printf '%s' "$count" >"` + counter + `"
echo "failed to lookup address information" >&2
exit 1
`
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	_, err := (CLIBroker{}).Run(context.Background(), model.Call{
		Provider:      "codex",
		Mode:          "mutate",
		Prompt:        "ignored",
		WorkspaceRoot: t.TempDir(),
		OutputDir:     t.TempDir(),
		SchemaJSON:    `{"type":"object","additionalProperties":false}`,
	})
	var diag *DiagnosticError
	if !errors.As(err, &diag) {
		t.Fatalf("expected DiagnosticError, got %v", err)
	}
	if diag.Kind != DiagnosticNetwork {
		t.Fatalf("kind = %q", diag.Kind)
	}
	count, readErr := os.ReadFile(counter)
	if readErr != nil {
		t.Fatalf("ReadFile(counter): %v", readErr)
	}
	if string(count) != "1" {
		t.Fatalf("attempt count = %q, want 1", string(count))
	}
}

func TestCLIBrokerRunRetriesTransientTimeoutForNonMutate(t *testing.T) {
	binDir := t.TempDir()
	script := filepath.Join(binDir, "codex")
	counter := filepath.Join(t.TempDir(), "count")
	body := `#!/bin/sh
set -eu
result_path=""
while [ "$#" -gt 0 ]; do
  case "$1" in
    --output-last-message)
      result_path="$2"
      shift 2
      ;;
    *)
      shift
      ;;
  esac
done
count=0
if [ -f "` + counter + `" ]; then
  count=$(cat "` + counter + `")
fi
count=$((count+1))
printf '%s' "$count" >"` + counter + `"
if [ "$count" = "1" ]; then
  echo "timed out" >&2
  exit 1
fi
printf '{"task_state":"done","verdict":"","summary_md":"timeout_recovered","next_action":"none","questions":[],"warnings":[]}' >"$result_path"
`
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	raw, err := (CLIBroker{}).Run(context.Background(), model.Call{
		Provider:      "codex",
		Mode:          "inspect",
		Prompt:        "ignored",
		WorkspaceRoot: t.TempDir(),
		OutputDir:     t.TempDir(),
		SchemaJSON:    `{"type":"object","additionalProperties":false}`,
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := string(raw); !strings.Contains(got, `"summary_md":"timeout_recovered"`) {
		t.Fatalf("raw = %s", got)
	}
	count, err := os.ReadFile(counter)
	if err != nil {
		t.Fatalf("ReadFile(counter): %v", err)
	}
	if string(count) != "2" {
		t.Fatalf("attempt count = %q, want 2", string(count))
	}
}

func TestCLIBrokerRunClassifiesMissingStructuredOutput(t *testing.T) {
	binDir := t.TempDir()
	script := filepath.Join(binDir, "codex")
	body := `#!/bin/sh
exit 0
`
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	_, err := (CLIBroker{}).Run(context.Background(), model.Call{
		Provider:      "codex",
		Mode:          "inspect",
		Prompt:        "ignored",
		WorkspaceRoot: t.TempDir(),
		OutputDir:     t.TempDir(),
	})
	var diag *DiagnosticError
	if !errors.As(err, &diag) {
		t.Fatalf("expected diagnostic error, got %v", err)
	}
	if diag.Kind != DiagnosticStructuredOutput {
		t.Fatalf("kind = %q", diag.Kind)
	}
	if got := StatusFromError(diag).NextAction; !strings.Contains(got, "--output-schema") {
		t.Fatalf("next action = %q", got)
	}
}

func TestClassifyCLIErrorRecognizesNetworkFailure(t *testing.T) {
	err := classifyCLIError("codex", errors.New("boom"), "failed to lookup address information", "")
	var diag *DiagnosticError
	if !errors.As(err, &diag) {
		t.Fatalf("expected DiagnosticError, got %v", err)
	}
	if diag.Kind != DiagnosticNetwork {
		t.Fatalf("kind = %q", diag.Kind)
	}
	status := StatusFromError(diag)
	if status.Origin != "network" || !status.Transient || status.Scope != "environment" {
		t.Fatalf("status = %+v", status)
	}
	if !strings.Contains(status.NextAction, "network connectivity") {
		t.Fatalf("next action = %q", status.NextAction)
	}
}

func TestClassifyCLIErrorRecognizesSandboxFailure(t *testing.T) {
	err := classifyCLIError("codex", errors.New("boom"), "Operation not permitted", "")
	var diag *DiagnosticError
	if !errors.As(err, &diag) {
		t.Fatalf("expected DiagnosticError, got %v", err)
	}
	if diag.Kind != DiagnosticSandbox {
		t.Fatalf("kind = %q", diag.Kind)
	}
	status := StatusFromError(diag)
	if status.Origin != "sandbox" || status.Scope != "environment" {
		t.Fatalf("status = %+v", status)
	}
	if !strings.Contains(HumanStatus(status), "sandbox") {
		t.Fatalf("human status = %q", HumanStatus(status))
	}
}

func TestClassifyCLIErrorTreatsPermissionDeniedAsSandbox(t *testing.T) {
	err := classifyCLIError("codex", errors.New("boom"), "permission denied", "")
	var diag *DiagnosticError
	if !errors.As(err, &diag) {
		t.Fatalf("expected DiagnosticError, got %v", err)
	}
	if diag.Kind != DiagnosticSandbox {
		t.Fatalf("kind = %q", diag.Kind)
	}
	status := StatusFromError(diag)
	if status.Origin != "sandbox" || status.Scope != "environment" {
		t.Fatalf("status = %+v", status)
	}
}

func TestCLIBrokerCheckAllowsOutsideGit(t *testing.T) {
	binDir := t.TempDir()
	argsLog := filepath.Join(t.TempDir(), "args.log")
	script := filepath.Join(binDir, "codex")
	body := `#!/bin/sh
set -eu
result_path=""
while [ "$#" -gt 0 ]; do
  case "$1" in
    --output-last-message)
      result_path="$2"
      shift 2
      ;;
    *)
      printf '%s\n' "$1" >>"` + argsLog + `"
      shift
      ;;
  esac
done
printf '{"ok":true}\n' >"$result_path"
`
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	if err := (CLIBroker{}).Check(context.Background(), "codex"); err != nil {
		t.Fatalf("Check: %v", err)
	}
	argsData, err := os.ReadFile(argsLog)
	if err != nil {
		t.Fatalf("ReadFile(args): %v", err)
	}
	if !containsLine(string(argsData), "--skip-git-repo-check") {
		t.Fatalf("check args missing --skip-git-repo-check:\n%s", string(argsData))
	}
}

func TestDescribeIncludesKindAndDetail(t *testing.T) {
	got := Describe(&DiagnosticError{Provider: "codex", Kind: DiagnosticAuth, Summary: "provider authentication failed", Detail: "login required"})
	if !strings.Contains(got, "authentication required") || !strings.Contains(got, "login required") {
		t.Fatalf("describe = %q", got)
	}
}

func TestStatusFromErrorAndHumanStatus(t *testing.T) {
	status := StatusFromError(&DiagnosticError{Provider: "codex", Kind: DiagnosticCapability, Summary: "provider CLI does not support the required flags", Detail: "unknown flag: --output-last-message"})
	if status.OK || status.Kind != string(DiagnosticCapability) {
		t.Fatalf("status = %+v", status)
	}
	if got := HumanStatus(status); !strings.Contains(got, "codex CLI lacks the required flags or capabilities") {
		t.Fatalf("human status = %q", got)
	}
}

func TestDiagnosticErrorFormattingAndInfo(t *testing.T) {
	err := &DiagnosticError{Provider: "codex", Kind: DiagnosticInvocation, Summary: "provider command failed", Detail: "exit status 1"}
	if got := err.Error(); !strings.Contains(got, "codex: provider command failed") || !strings.Contains(got, "exit status 1") {
		t.Fatalf("Error() = %q", got)
	}
	info := err.DiagnosticInfo()
	if info["provider"] != "codex" || info["kind"] != string(DiagnosticInvocation) || info["detail"] != "exit status 1" {
		t.Fatalf("DiagnosticInfo = %#v", info)
	}
}

func TestPrepareCodexFilesWritesSchemaAndCleansUp(t *testing.T) {
	root := t.TempDir()
	schemaPath, resultPath, ioDir, cleanup, err := prepareCodexFiles(model.Call{
		OutputDir:  root,
		SchemaJSON: `{"type":"object"}`,
	})
	if err != nil {
		t.Fatalf("prepareCodexFiles: %v", err)
	}
	if schemaPath == "" || resultPath == "" || ioDir == "" {
		t.Fatalf("paths = %q %q %q", schemaPath, resultPath, ioDir)
	}
	schemaBody, err := os.ReadFile(schemaPath)
	if err != nil {
		t.Fatalf("ReadFile(schema): %v", err)
	}
	if string(schemaBody) != `{"type":"object"}` {
		t.Fatalf("schema body = %q", string(schemaBody))
	}
	cleanup()
	if _, err := os.Stat(ioDir); !os.IsNotExist(err) {
		t.Fatalf("ioDir should be removed, stat err=%v", err)
	}
}

func TestClassifyCLIErrorUsesFallbackRunErrorWhenStderrEmpty(t *testing.T) {
	err := classifyCLIError("codex", errors.New("boom"), "", "")
	var diag *DiagnosticError
	if !errors.As(err, &diag) {
		t.Fatalf("expected DiagnosticError, got %v", err)
	}
	if diag.Kind != DiagnosticInvocation || diag.Detail != "boom" {
		t.Fatalf("diag = %+v", diag)
	}
}

func TestClassifyCLIErrorUsesCodexJSONStdoutWhenStderrEmpty(t *testing.T) {
	stdout := strings.Join([]string{
		`{"type":"error","message":"top-level error"}`,
		`{"type":"turn.failed","error":{"message":"schema invalid: missing line"}}`,
	}, "\n")
	err := classifyCLIError("codex", errors.New("boom"), "", stdout)
	var diag *DiagnosticError
	if !errors.As(err, &diag) {
		t.Fatalf("expected DiagnosticError, got %v", err)
	}
	if diag.Kind != DiagnosticInvocation {
		t.Fatalf("diag.Kind = %q", diag.Kind)
	}
	if !strings.Contains(diag.Detail, "schema invalid: missing line") {
		t.Fatalf("diag.Detail = %q", diag.Detail)
	}
}

func containsLine(text, want string) bool {
	for _, line := range splitLines(text) {
		if line == want {
			return true
		}
	}
	return false
}

func sliceContains(items []string, want string) bool {
	for _, item := range items {
		if item == want {
			return true
		}
	}
	return false
}

func splitLines(text string) []string {
	var out []string
	start := 0
	for i := 0; i < len(text); i++ {
		if text[i] != '\n' {
			continue
		}
		out = append(out, text[start:i])
		start = i + 1
	}
	if start <= len(text) {
		out = append(out, text[start:])
	}
	return out
}
