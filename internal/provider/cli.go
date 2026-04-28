package provider

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/mssoftjp/orxtr2/internal/model"
	"github.com/mssoftjp/orxtr2/internal/modelcatalog"
)

type CLIBroker struct{}

type DiagnosticKind string

const (
	DiagnosticMissingBinary    DiagnosticKind = "missing_binary"
	DiagnosticAuth             DiagnosticKind = "auth"
	DiagnosticNetwork          DiagnosticKind = "network"
	DiagnosticSandbox          DiagnosticKind = "sandbox"
	DiagnosticCapability       DiagnosticKind = "capability"
	DiagnosticInvocation       DiagnosticKind = "cli_invocation"
	DiagnosticRepoCheck        DiagnosticKind = "repo_check"
	DiagnosticStructuredOutput DiagnosticKind = "structured_output"
)

type ErrorAxis struct {
	Origin    string `json:"origin"`
	Transient bool   `json:"transient"`
	Scope     string `json:"scope"`
}

type DiagnosticError struct {
	Provider string
	Kind     DiagnosticKind
	Summary  string
	Detail   string
	Axis     ErrorAxis
}

type Status struct {
	Provider   string `json:"provider"`
	OK         bool   `json:"ok"`
	Kind       string `json:"kind"`
	Origin     string `json:"origin"`
	Transient  bool   `json:"transient"`
	Scope      string `json:"scope"`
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
		"origin":   firstNonEmpty(e.Axis.Origin, axisForKind(e.Kind).Origin),
		"transient": func() bool {
			if e.Axis.Origin != "" || e.Axis.Scope != "" || e.Axis.Transient {
				return e.Axis.Transient
			}
			return axisForKind(e.Kind).Transient
		}(),
		"scope":   firstNonEmpty(e.Axis.Scope, axisForKind(e.Kind).Scope),
		"summary": e.Summary,
		"detail":  e.Detail,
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
		axis := diag.Axis
		if axis.Origin == "" && axis.Scope == "" && !axis.Transient {
			axis = axisForKind(diag.Kind)
		}
		status.Origin = axis.Origin
		status.Transient = axis.Transient
		status.Scope = axis.Scope
		status.Summary = diag.Summary
		status.Detail = diag.Detail
		status.NextAction = nextActionForStatus(diag.Provider, status)
		return status
	}
	axis := axisForKind(DiagnosticInvocation)
	status.Kind = string(DiagnosticInvocation)
	status.Origin = axis.Origin
	status.Transient = axis.Transient
	status.Scope = axis.Scope
	status.Summary = "provider check failed"
	status.Detail = err.Error()
	status.NextAction = nextActionForStatus("", status)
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
	case string(DiagnosticNetwork):
		return firstNonEmpty(fmt.Sprintf("%s connectivity failed; external provider calls are unavailable from this environment: %s", providerName, status.Detail), status.Summary)
	case string(DiagnosticSandbox):
		return firstNonEmpty(fmt.Sprintf("%s hit sandbox or local permission restrictions: %s", providerName, status.Detail), status.Summary)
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

func nextActionForStatus(provider string, status Status) string {
	switch status.Kind {
	case string(DiagnosticMissingBinary):
		return fmt.Sprintf("install the %s CLI and ensure it is on PATH", firstNonEmpty(provider, "provider"))
	case string(DiagnosticAuth):
		return loginAction(provider) + " and retry"
	case string(DiagnosticNetwork):
		return "retry outside restricted environments or restore network connectivity, then run the provider check again"
	case string(DiagnosticSandbox):
		return "rerun in an environment without sandbox or local permission restrictions, or adjust the command to avoid the blocked operation"
	case string(DiagnosticCapability):
		return fmt.Sprintf("upgrade the %s CLI to a version that supports the required structured output flags", firstNonEmpty(provider, "provider"))
	case string(DiagnosticRepoCheck):
		return "run inside a git repository or keep repo-check bypass enabled for this call"
	case string(DiagnosticStructuredOutput):
		if provider == "claude" {
			return "verify the claude CLI supports --print, --output-format, --json-schema, and --permission-mode"
		}
		return "verify the codex CLI supports --output-schema and --output-last-message"
	default:
		return "retry the provider command and inspect stderr details if it still fails"
	}
}

func axisForKind(kind DiagnosticKind) ErrorAxis {
	switch kind {
	case DiagnosticMissingBinary:
		return ErrorAxis{Origin: "missing_binary", Transient: false, Scope: "configuration"}
	case DiagnosticAuth:
		return ErrorAxis{Origin: "auth", Transient: false, Scope: "configuration"}
	case DiagnosticNetwork:
		return ErrorAxis{Origin: "network", Transient: true, Scope: "environment"}
	case DiagnosticSandbox:
		return ErrorAxis{Origin: "sandbox", Transient: false, Scope: "environment"}
	case DiagnosticCapability:
		return ErrorAxis{Origin: "capability", Transient: false, Scope: "provider"}
	case DiagnosticRepoCheck:
		return ErrorAxis{Origin: "repo_check", Transient: false, Scope: "configuration"}
	case DiagnosticStructuredOutput:
		return ErrorAxis{Origin: "structured_output", Transient: false, Scope: "provider"}
	default:
		return ErrorAxis{Origin: "invocation", Transient: false, Scope: "provider"}
	}
}

func newDiagnosticError(provider string, kind DiagnosticKind, summary, detail string) *DiagnosticError {
	return &DiagnosticError{
		Provider: provider,
		Kind:     kind,
		Summary:  summary,
		Detail:   detail,
		Axis:     axisForKind(kind),
	}
}

func (CLIBroker) Check(ctx context.Context, provider string) error {
	command, err := resolveCommand(provider)
	if err != nil {
		return err
	}
	path, err := exec.LookPath(command)
	if err != nil {
		return newDiagnosticError(provider, DiagnosticMissingBinary, "provider binary not found", command)
	}
	checkCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	tempRoot, err := os.MkdirTemp("", "orxtr2-preflight-")
	if err != nil {
		return newDiagnosticError(provider, DiagnosticInvocation, "provider preflight setup failed", err.Error())
	}
	defer func() {
		_ = os.RemoveAll(tempRoot)
	}()
	raw, err := preflightStructuredOutputCheck(checkCtx, path, model.Call{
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
		return newDiagnosticError(provider, DiagnosticStructuredOutput, "provider preflight returned unexpected output", path)
	}
	return nil
}

func preflightStructuredOutputCheck(ctx context.Context, commandPath string, call model.Call) (json.RawMessage, error) {
	if call.Provider == modelcatalog.ProviderClaude {
		return runClaude(ctx, commandPath, call)
	}
	return (CLIBroker{}).runOnce(ctx, call)
}

func (b CLIBroker) Run(ctx context.Context, call model.Call) (json.RawMessage, error) {
	raw, err := b.runOnce(ctx, call)
	if err == nil {
		return raw, nil
	}
	var diag *DiagnosticError
	if !errors.As(err, &diag) {
		return nil, err
	}
	switch diag.Kind {
	case DiagnosticRepoCheck:
		if !call.AllowOutsideGit {
			retried := call
			retried.AllowOutsideGit = true
			return b.runOnce(ctx, retried)
		}
	}
	if diag.Axis.Transient && strings.TrimSpace(call.Mode) != "mutate" {
		return b.runOnce(ctx, call)
	}
	return nil, err
}

func (CLIBroker) runOnce(ctx context.Context, call model.Call) (json.RawMessage, error) {
	var err error
	call, err = normalizeModelCall(call)
	if err != nil {
		return nil, newDiagnosticError(call.Provider, DiagnosticCapability, "provider model is incompatible", err.Error())
	}
	command, err := resolveCommand(call.Provider)
	if err != nil {
		return nil, err
	}
	if _, err := exec.LookPath(command); err != nil {
		return nil, newDiagnosticError(call.Provider, DiagnosticMissingBinary, "provider binary not found", command)
	}
	if call.Provider == modelcatalog.ProviderClaude {
		return runClaude(ctx, command, call)
	}
	schemaPath, resultPath, ioDir, cleanup, err := prepareCodexFiles(call)
	if err != nil {
		return nil, newDiagnosticError(call.Provider, DiagnosticInvocation, "provider I/O setup failed", err.Error())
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
			return nil, newDiagnosticError(call.Provider, DiagnosticStructuredOutput, "provider wrote invalid JSON to result file", resultPath)
		}
	} else if !os.IsNotExist(err) {
		return nil, newDiagnosticError(call.Provider, DiagnosticStructuredOutput, "provider result file could not be read", err.Error())
	} else {
		return nil, newDiagnosticError(call.Provider, DiagnosticStructuredOutput, "provider did not write the expected result file", resultPath)
	}
	out := bytes.TrimSpace(stdout.Bytes())
	if len(out) != 0 && json.Valid(out) {
		return out, nil
	}
	if len(out) != 0 {
		return nil, newDiagnosticError(call.Provider, DiagnosticStructuredOutput, "provider printed non-JSON output", strings.TrimSpace(string(out)))
	}
	return nil, newDiagnosticError(call.Provider, DiagnosticStructuredOutput, "provider returned empty structured output", strings.TrimSpace(stderr.String()))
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
	case modelcatalog.ProviderCodex:
		return modelcatalog.ProviderCodex, nil
	case modelcatalog.ProviderClaude:
		return modelcatalog.ProviderClaude, nil
	default:
		return "", fmt.Errorf("provider %q is not supported by this build", strings.TrimSpace(provider))
	}
}

func normalizeModelCall(call model.Call) (model.Call, error) {
	ref, err := modelcatalog.DefaultCatalog().Resolve(call.Model, call.Provider, call.Effort)
	if err != nil {
		return call, err
	}
	if strings.TrimSpace(call.Provider) == "" {
		call.Provider = ref.Provider
	}
	call.Model = ref.Model
	if strings.TrimSpace(call.Effort) == "" {
		call.Effort = ref.Effort
	}
	return call, nil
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
		diag := newDiagnosticError(provider, DiagnosticInvocation, "provider command timed out", detail)
		diag.Axis.Transient = true
		return diag
	case looksLikeSandboxFailure(lower):
		return newDiagnosticError(provider, DiagnosticSandbox, "provider command hit sandbox or local permission restrictions", detail)
	case strings.Contains(lower, "auth"), strings.Contains(lower, "login"), strings.Contains(lower, "unauthorized"), strings.Contains(lower, "api key"), strings.Contains(lower, "forbidden"):
		return newDiagnosticError(provider, DiagnosticAuth, "provider authentication failed", detail)
	case strings.Contains(lower, "git repository"), strings.Contains(lower, "not a git repository"), strings.Contains(lower, "repo check"), strings.Contains(lower, "repository check"):
		return newDiagnosticError(provider, DiagnosticRepoCheck, "provider repository check failed", detail)
	case strings.Contains(lower, "unknown option"), strings.Contains(lower, "unknown flag"), strings.Contains(lower, "unsupported"), strings.Contains(lower, "not supported"):
		return newDiagnosticError(provider, DiagnosticCapability, "provider CLI does not support the required flags", detail)
	case looksLikeNetworkFailure(lower):
		return newDiagnosticError(provider, DiagnosticNetwork, "provider connectivity failed", detail)
	default:
		if detail == "" {
			detail = runErr.Error()
		}
		return newDiagnosticError(provider, DiagnosticInvocation, "provider command failed", detail)
	}
}

func looksLikeNetworkFailure(detail string) bool {
	for _, marker := range []string{
		"failed to lookup address information",
		"nodename nor servname provided",
		"name or service not known",
		"temporary failure in name resolution",
		"no such host",
		"network is unreachable",
		"network unreachable",
		"error sending request",
		"failed to connect to websocket",
		"connection refused",
		"connection reset",
		"connection timed out",
		"stream disconnected before completion",
	} {
		if strings.Contains(detail, marker) {
			return true
		}
	}
	return false
}

func looksLikeSandboxFailure(detail string) bool {
	for _, marker := range []string{
		"operation not permitted",
		"permission denied",
		"read-only file system",
		"sandbox restriction",
		"access is denied",
	} {
		if strings.Contains(detail, marker) {
			return true
		}
	}
	return false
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
		if raw, parseErr := lastClaudeStructuredOutput(stdout.Bytes()); parseErr == nil && len(raw) != 0 {
			return raw, nil
		}
		return nil, classifyCLIError(call.Provider, err, stderr.String(), stdout.String())
	}
	raw, parseErr := lastClaudeStructuredOutput(stdout.Bytes())
	if parseErr != nil {
		return nil, newDiagnosticError(call.Provider, DiagnosticStructuredOutput, "provider returned unreadable structured output", parseErr.Error())
	}
	if len(raw) != 0 {
		return raw, nil
	}
	out := strings.TrimSpace(stdout.String())
	if out != "" {
		return nil, newDiagnosticError(call.Provider, DiagnosticStructuredOutput, "provider returned no structured output", out)
	}
	return nil, newDiagnosticError(call.Provider, DiagnosticStructuredOutput, "provider returned empty structured output", strings.TrimSpace(stderr.String()))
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

func lastClaudeStructuredOutput(stdout []byte) (json.RawMessage, error) {
	reader := bufio.NewReader(bytes.NewReader(stdout))
	var last json.RawMessage
	for {
		line, err := reader.ReadBytes('\n')
		if len(line) > 0 {
			line = bytes.TrimSpace(line)
			if len(line) > 0 && json.Valid(line) {
				var payload map[string]any
				if jerr := json.Unmarshal(line, &payload); jerr == nil {
					if raw, ok := payload["structured_output"]; ok {
						if encoded, merr := json.Marshal(raw); merr == nil && json.Valid(encoded) {
							last = encoded
						}
					} else if rawType, _ := payload["type"].(string); rawType == "result" {
						if text, _ := payload["result"].(string); json.Valid([]byte(strings.TrimSpace(text))) {
							last = json.RawMessage(strings.TrimSpace(text))
						}
					}
				}
			}
		}
		if err != nil {
			if err == io.EOF {
				break
			}
			return nil, err
		}
	}
	return last, nil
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
