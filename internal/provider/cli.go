package provider

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/mssoftjp/orxtr2/internal/model"
)

type CLIBroker struct{}

type DiagnosticKind string

const (
	DiagnosticMissingBinary    DiagnosticKind = "missing_binary"
	DiagnosticAuth             DiagnosticKind = "auth"
	DiagnosticCapability       DiagnosticKind = "capability"
	DiagnosticInvocation       DiagnosticKind = "cli_invocation"
	DiagnosticRepoCheck        DiagnosticKind = "repo_check"
	DiagnosticStructuredOutput DiagnosticKind = "structured_output"
)

type DiagnosticError struct {
	Provider string
	Kind     DiagnosticKind
	Summary  string
	Detail   string
}

type Status struct {
	Provider   string `json:"provider"`
	OK         bool   `json:"ok"`
	Kind       string `json:"kind"`
	Summary    string `json:"summary"`
	Detail     string `json:"detail"`
	NextAction string `json:"next_action"`
}

func (e *DiagnosticError) Error() string {
	if e == nil {
		return ""
	}
	if strings.TrimSpace(e.Detail) == "" {
		return fmt.Sprintf("%s: %s", e.Provider, e.Summary)
	}
	return fmt.Sprintf("%s: %s (%s)", e.Provider, e.Summary, e.Detail)
}

func (e *DiagnosticError) DiagnosticInfo() map[string]any {
	if e == nil {
		return nil
	}
	info := map[string]any{
		"provider": e.Provider,
		"kind":     string(e.Kind),
		"summary":  e.Summary,
		"detail":   e.Detail,
	}
	return info
}

func Describe(err error) string {
	var diag *DiagnosticError
	if errors.As(err, &diag) {
		return HumanStatus(StatusFromError(diag))
	}
	return err.Error()
}

func StatusFromError(err error) Status {
	status := Status{OK: err == nil}
	if err == nil {
		status.Summary = "ready"
		status.NextAction = "none"
		return status
	}
	var diag *DiagnosticError
	if errors.As(err, &diag) {
		status.Provider = diag.Provider
		status.Kind = string(diag.Kind)
		status.Summary = diag.Summary
		status.Detail = diag.Detail
		status.NextAction = nextActionForStatus(diag.Provider, diag.Kind)
		return status
	}
	status.Kind = string(DiagnosticInvocation)
	status.Summary = "provider check failed"
	status.Detail = err.Error()
	status.NextAction = nextActionForStatus("", DiagnosticInvocation)
	return status
}

func HumanStatus(status Status) string {
	if status.OK {
		return "ready"
	}
	providerName := firstNonEmpty(status.Provider, "provider")
	switch status.Kind {
	case string(DiagnosticMissingBinary):
		return fmt.Sprintf("missing CLI binary for %s (%s)", providerName, status.Detail)
	case string(DiagnosticAuth):
		return firstNonEmpty(fmt.Sprintf("authentication required for %s; %s: %s", providerName, loginAction(status.Provider), status.Detail), status.Summary)
	case string(DiagnosticCapability):
		return firstNonEmpty(fmt.Sprintf("%s CLI lacks the required flags or capabilities: %s", providerName, status.Detail), status.Summary)
	case string(DiagnosticRepoCheck):
		return firstNonEmpty(fmt.Sprintf("%s repository check failed; run inside a git repo or allow repo-check bypass where appropriate: %s", providerName, status.Detail), status.Summary)
	case string(DiagnosticStructuredOutput):
		return firstNonEmpty(fmt.Sprintf("%s structured output failed; confirm the CLI supports the expected schema flags: %s", providerName, status.Detail), status.Summary)
	default:
		return firstNonEmpty(status.Summary+": "+status.Detail, status.Detail, status.Summary, "provider check failed")
	}
}

func nextActionForStatus(provider string, kind DiagnosticKind) string {
	switch kind {
	case DiagnosticMissingBinary:
		return fmt.Sprintf("install the %s CLI and ensure it is on PATH", firstNonEmpty(provider, "provider"))
	case DiagnosticAuth:
		return loginAction(provider) + " and retry"
	case DiagnosticCapability:
		return fmt.Sprintf("upgrade the %s CLI to a version that supports the required structured output flags", firstNonEmpty(provider, "provider"))
	case DiagnosticRepoCheck:
		return "run inside a git repository or keep repo-check bypass enabled for this call"
	case DiagnosticStructuredOutput:
		if provider == "claude" {
			return "verify the claude CLI supports --print, --output-format, --json-schema, and --permission-mode"
		}
		return "verify the codex CLI supports --output-schema and --output-last-message"
	default:
		return "retry the provider command and inspect stderr details if it still fails"
	}
}

func (CLIBroker) Check(ctx context.Context, provider string) error {
	command, err := resolveCommand(provider)
	if err != nil {
		return err
	}
	path, err := exec.LookPath(command)
	if err != nil {
		return &DiagnosticError{Provider: provider, Kind: DiagnosticMissingBinary, Summary: "provider binary not found", Detail: command}
	}
	if provider == "claude" {
		return checkClaude(ctx, path)
	}
	checkCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	tempRoot, err := os.MkdirTemp("", "orxtr2-preflight-")
	if err != nil {
		return &DiagnosticError{Provider: provider, Kind: DiagnosticInvocation, Summary: "provider preflight setup failed", Detail: err.Error()}
	}
	defer func() {
		_ = os.RemoveAll(tempRoot)
	}()
	raw, err := (CLIBroker{}).Run(checkCtx, model.Call{
		Provider:        provider,
		Mode:            "inspect",
		Prompt:          `Return {"ok":true}.`,
		WorkspaceRoot:   tempRoot,
		AllowOutsideGit: true,
		OutputDir:       tempRoot,
		SchemaJSON:      `{"type":"object","additionalProperties":false,"properties":{"ok":{"type":"boolean"}},"required":["ok"]}`,
	})
	if err != nil {
		return err
	}
	var result struct {
		OK bool `json:"ok"`
	}
	if json.Unmarshal(raw, &result) != nil || !result.OK {
		return &DiagnosticError{Provider: provider, Kind: DiagnosticStructuredOutput, Summary: "provider preflight returned unexpected output", Detail: path}
	}
	return nil
}

func (CLIBroker) Run(ctx context.Context, call model.Call) (json.RawMessage, error) {
	command, err := resolveCommand(call.Provider)
	if err != nil {
		return nil, err
	}
	if _, err := exec.LookPath(command); err != nil {
		return nil, &DiagnosticError{Provider: call.Provider, Kind: DiagnosticMissingBinary, Summary: "provider binary not found", Detail: command}
	}
	if call.Provider == "claude" {
		return runClaude(ctx, command, call)
	}
	schemaPath, resultPath, ioDir, cleanup, err := prepareCodexFiles(call)
	if err != nil {
		return nil, &DiagnosticError{Provider: call.Provider, Kind: DiagnosticInvocation, Summary: "provider I/O setup failed", Detail: err.Error()}
	}
	defer cleanup()
	args := commandArgs(call, schemaPath, resultPath, ioDir)
	cmd := exec.CommandContext(ctx, command, args...)
	cmd.Dir = call.WorkspaceRoot
	cmd.Stdin = strings.NewReader(call.Prompt)
	var stdout bytes.Buffer
	var stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if raw, ok := readCodexResultFile(resultPath); ok {
			return raw, nil
		}
		if recovered, ok := recoverCodexStructuredOutput(stdout.Bytes()); ok {
			return recovered, nil
		}
		return nil, classifyCLIError(call.Provider, err, stderr.String(), stdout.String())
	}
	if out, ok := readCodexResultFile(resultPath); ok {
		return out, nil
	}
	if recovered, ok := recoverCodexStructuredOutput(stdout.Bytes()); ok {
		return recovered, nil
	}
	if raw, err := os.ReadFile(resultPath); err == nil {
		if len(bytes.TrimSpace(raw)) != 0 {
			return nil, &DiagnosticError{Provider: call.Provider, Kind: DiagnosticStructuredOutput, Summary: "provider wrote invalid JSON to result file", Detail: resultPath}
		}
	} else if !os.IsNotExist(err) {
		return nil, &DiagnosticError{Provider: call.Provider, Kind: DiagnosticStructuredOutput, Summary: "provider result file could not be read", Detail: err.Error()}
	} else {
		return nil, &DiagnosticError{Provider: call.Provider, Kind: DiagnosticStructuredOutput, Summary: "provider did not write the expected result file", Detail: resultPath}
	}
	out := bytes.TrimSpace(stdout.Bytes())
	if len(out) != 0 && json.Valid(out) {
		return out, nil
	}
	if len(out) != 0 {
		return nil, &DiagnosticError{Provider: call.Provider, Kind: DiagnosticStructuredOutput, Summary: "provider printed non-JSON output", Detail: strings.TrimSpace(string(out))}
	}
	return nil, &DiagnosticError{Provider: call.Provider, Kind: DiagnosticStructuredOutput, Summary: "provider returned empty structured output", Detail: strings.TrimSpace(stderr.String())}
}

func readCodexResultFile(resultPath string) (json.RawMessage, bool) {
	raw, err := os.ReadFile(resultPath)
	if err != nil {
		return nil, false
	}
	out := bytes.TrimSpace(raw)
	if len(out) == 0 || !json.Valid(out) {
		return nil, false
	}
	return out, true
}

func recoverCodexStructuredOutput(stdout []byte) (json.RawMessage, bool) {
	scanner := bufio.NewScanner(bytes.NewReader(stdout))
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	var recovered json.RawMessage
	sawTurnCompleted := false
	sawTurnFailed := false
	for scanner.Scan() {
		var payload map[string]any
		if err := json.Unmarshal(scanner.Bytes(), &payload); err != nil {
			continue
		}
		switch providerString(payload, "type") {
		case "turn.completed":
			sawTurnCompleted = true
		case "turn.failed":
			sawTurnFailed = true
		case "item.completed":
			item, _ := payload["item"].(map[string]any)
			if providerString(item, "type") != "agent_message" {
				continue
			}
			text := strings.TrimSpace(providerString(item, "text"))
			if text == "" || !json.Valid([]byte(text)) {
				continue
			}
			recovered = json.RawMessage(text)
		}
	}
	if scanner.Err() != nil || !sawTurnCompleted || sawTurnFailed || len(recovered) == 0 {
		return nil, false
	}
	return recovered, true
}

func providerString(payload map[string]any, key string) string {
	if payload == nil {
		return ""
	}
	value, _ := payload[key].(string)
	return value
}

func resolveCommand(provider string) (string, error) {
	switch strings.TrimSpace(provider) {
	case "codex":
		return "codex", nil
	case "claude":
		return "claude", nil
	default:
		return "", fmt.Errorf("provider %q is not supported by this build", strings.TrimSpace(provider))
	}
}

func commandArgs(call model.Call, schemaPath, resultPath, ioDir string) []string {
	args := []string{"exec", "--json"}
	if strings.TrimSpace(schemaPath) != "" {
		args = append(args, "--output-schema", schemaPath)
	}
	if strings.TrimSpace(resultPath) != "" {
		args = append(args, "--output-last-message", resultPath)
	}
	if strings.TrimSpace(ioDir) != "" {
		args = append(args, "--add-dir", ioDir)
	}
	switch strings.TrimSpace(call.Mode) {
	case "mutate":
		args = append(args, "--full-auto")
	default:
		args = append(args, "--sandbox", "read-only")
	}
	if strings.TrimSpace(call.WorkspaceRoot) != "" {
		args = append(args, "--cd", call.WorkspaceRoot)
	}
	if strings.TrimSpace(call.Model) != "" {
		args = append(args, "--model", call.Model)
	}
	if strings.TrimSpace(call.Effort) != "" {
		args = append(args, "--config", `model_reasoning_effort="`+call.Effort+`"`)
	}
	if call.AllowOutsideGit {
		args = append(args, "--skip-git-repo-check")
	}
	args = append(args, "-")
	return args
}

func prepareCodexFiles(call model.Call) (string, string, string, func(), error) {
	baseDir := strings.TrimSpace(call.OutputDir)
	if baseDir == "" {
		baseDir = strings.TrimSpace(call.WorkspaceRoot)
	}
	if baseDir == "" {
		baseDir = "."
	}
	if err := os.MkdirAll(baseDir, 0o755); err != nil {
		return "", "", "", nil, err
	}
	ioDir, err := os.MkdirTemp(baseDir, "codex-io-")
	if err != nil {
		return "", "", "", nil, err
	}
	cleanup := func() {
		_ = os.RemoveAll(ioDir)
	}
	var schemaPath string
	if strings.TrimSpace(call.SchemaJSON) != "" {
		schemaFile, err := os.CreateTemp(ioDir, "codex-schema-*.json")
		if err != nil {
			return "", "", "", cleanup, err
		}
		schemaPath = schemaFile.Name()
		if _, err := schemaFile.WriteString(call.SchemaJSON); err != nil {
			_ = schemaFile.Close()
			cleanup()
			return "", "", "", nil, err
		}
		if err := schemaFile.Close(); err != nil {
			cleanup()
			return "", "", "", nil, err
		}
	}
	resultFile, err := os.CreateTemp(ioDir, "codex-result-*.json")
	if err != nil {
		cleanup()
		return "", "", "", nil, err
	}
	resultPath := filepath.Clean(resultFile.Name())
	if err := resultFile.Close(); err != nil {
		cleanup()
		return "", "", "", nil, err
	}
	return schemaPath, resultPath, ioDir, cleanup, nil
}

func classifyCLIError(provider string, runErr error, stderr, stdout string) error {
	detail := strings.TrimSpace(stderr)
	if detail == "" {
		detail = codexErrorDetail(stdout)
	}
	lower := strings.ToLower(detail)
	switch {
	case errors.Is(runErr, context.DeadlineExceeded), strings.Contains(lower, "timed out"):
		return &DiagnosticError{Provider: provider, Kind: DiagnosticInvocation, Summary: "provider command timed out", Detail: detail}
	case strings.Contains(lower, "auth"), strings.Contains(lower, "login"), strings.Contains(lower, "unauthorized"), strings.Contains(lower, "permission denied"), strings.Contains(lower, "api key"):
		return &DiagnosticError{Provider: provider, Kind: DiagnosticAuth, Summary: "provider authentication failed", Detail: detail}
	case strings.Contains(lower, "git repository"), strings.Contains(lower, "not a git repository"), strings.Contains(lower, "repo check"), strings.Contains(lower, "repository check"):
		return &DiagnosticError{Provider: provider, Kind: DiagnosticRepoCheck, Summary: "provider repository check failed", Detail: detail}
	case strings.Contains(lower, "unknown option"), strings.Contains(lower, "unknown flag"), strings.Contains(lower, "unsupported"), strings.Contains(lower, "not supported"):
		return &DiagnosticError{Provider: provider, Kind: DiagnosticCapability, Summary: "provider CLI does not support the required flags", Detail: detail}
	default:
		if detail == "" {
			detail = runErr.Error()
		}
		return &DiagnosticError{Provider: provider, Kind: DiagnosticInvocation, Summary: "provider command failed", Detail: detail}
	}
}

func codexErrorDetail(stdout string) string {
	scanner := bufio.NewScanner(strings.NewReader(stdout))
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	lastMessage := ""
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || !json.Valid([]byte(line)) {
			continue
		}
		var payload map[string]any
		if err := json.Unmarshal([]byte(line), &payload); err != nil {
			continue
		}
		if msg := strings.TrimSpace(providerString(payload, "message")); msg != "" {
			lastMessage = msg
		}
		if errPayload, _ := payload["error"].(map[string]any); errPayload != nil {
			if msg := strings.TrimSpace(providerString(errPayload, "message")); msg != "" {
				lastMessage = msg
			}
		}
	}
	return lastMessage
}

func checkClaude(ctx context.Context, commandPath string) error {
	authOut, err := exec.CommandContext(ctx, commandPath, "auth", "status").CombinedOutput()
	if err != nil {
		return &DiagnosticError{Provider: "claude", Kind: DiagnosticAuth, Summary: "provider authentication failed", Detail: strings.TrimSpace(string(authOut))}
	}
	var authStatus struct {
		LoggedIn bool `json:"loggedIn"`
	}
	if err := json.Unmarshal(bytes.TrimSpace(authOut), &authStatus); err != nil {
		return &DiagnosticError{Provider: "claude", Kind: DiagnosticCapability, Summary: "provider auth status returned unexpected output", Detail: strings.TrimSpace(string(authOut))}
	}
	if !authStatus.LoggedIn {
		return &DiagnosticError{Provider: "claude", Kind: DiagnosticAuth, Summary: "provider authentication failed", Detail: "claude auth status reports logged out"}
	}
	helpOut, err := exec.CommandContext(ctx, commandPath, "--help").CombinedOutput()
	if err != nil {
		return &DiagnosticError{Provider: "claude", Kind: DiagnosticCapability, Summary: "provider CLI help failed", Detail: strings.TrimSpace(string(helpOut))}
	}
	helpText := string(helpOut)
	for _, flag := range []string{"--print", "--output-format", "--json-schema", "--permission-mode"} {
		if !strings.Contains(helpText, flag) {
			return &DiagnosticError{Provider: "claude", Kind: DiagnosticCapability, Summary: "provider CLI does not support the required flags", Detail: "missing " + flag}
		}
	}
	return nil
}

func runClaude(ctx context.Context, command string, call model.Call) (json.RawMessage, error) {
	args := claudeCommandArgs(call)
	cmd := exec.CommandContext(ctx, command, args...)
	cmd.Dir = call.WorkspaceRoot
	cmd.Stdin = strings.NewReader(call.Prompt)
	var stdout bytes.Buffer
	var stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return nil, classifyCLIError(call.Provider, err, stderr.String(), stdout.String())
	}
	if raw, ok := lastClaudeStructuredOutput(stdout.Bytes()); ok {
		return raw, nil
	}
	out := strings.TrimSpace(stdout.String())
	if out != "" {
		return nil, &DiagnosticError{Provider: call.Provider, Kind: DiagnosticStructuredOutput, Summary: "provider returned no structured output", Detail: out}
	}
	return nil, &DiagnosticError{Provider: call.Provider, Kind: DiagnosticStructuredOutput, Summary: "provider returned empty structured output", Detail: strings.TrimSpace(stderr.String())}
}

func claudeCommandArgs(call model.Call) []string {
	args := []string{
		"--print",
		"--output-format", "stream-json",
		"--verbose",
		"--permission-mode", claudePermissionMode(call.Mode),
	}
	if strings.TrimSpace(call.SchemaJSON) != "" {
		args = append(args, "--json-schema", strings.TrimSpace(call.SchemaJSON))
	}
	if strings.TrimSpace(call.Model) != "" {
		args = append(args, "--model", call.Model)
	}
	if strings.TrimSpace(call.Effort) != "" {
		args = append(args, "--effort", call.Effort)
	}
	return args
}

func claudePermissionMode(mode string) string {
	if strings.TrimSpace(mode) == "mutate" {
		return "dontAsk"
	}
	return "plan"
}

func lastClaudeStructuredOutput(stdout []byte) (json.RawMessage, bool) {
	scanner := bufio.NewScanner(bytes.NewReader(stdout))
	var last json.RawMessage
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var payload map[string]any
		if err := json.Unmarshal([]byte(line), &payload); err != nil {
			continue
		}
		if raw, ok := payload["structured_output"]; ok {
			if encoded, err := json.Marshal(raw); err == nil && json.Valid(encoded) {
				last = encoded
			}
			continue
		}
		if rawType, _ := payload["type"].(string); rawType == "result" {
			if text, _ := payload["result"].(string); json.Valid([]byte(strings.TrimSpace(text))) {
				last = json.RawMessage(strings.TrimSpace(text))
			}
		}
	}
	return last, len(last) != 0
}

func loginAction(provider string) string {
	switch provider {
	case "claude":
		return "run `claude login`"
	case "codex":
		return "run `codex login`"
	default:
		return "re-authenticate with the provider CLI"
	}
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}
