package runctx

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

const (
	privateDirMode  os.FileMode = 0o700
	privateFileMode os.FileMode = 0o600
)

type Context struct {
	Version   int            `json:"version"`
	Kind      string         `json:"kind"`
	SourceRun SourceRun      `json:"source_run"`
	Request   RequestSummary `json:"request"`
	Outcome   Outcome        `json:"outcome"`
	Carryover Carryover      `json:"carryover"`
}

type SourceRun struct {
	RunID         string `json:"run_id"`
	RunDir        string `json:"run_dir"`
	WorkspaceRoot string `json:"workspace_root"`
	ExecutionRoot string `json:"execution_root"`
	Branch        string `json:"branch"`
	Head          string `json:"head"`
}

type RequestSummary struct {
	Goal        string   `json:"goal"`
	Tasks       []string `json:"tasks"`
	DoneWhen    []string `json:"done_when"`
	Constraints []string `json:"constraints"`
}

type Outcome struct {
	TaskState  string   `json:"task_state"`
	Verdict    string   `json:"verdict"`
	SummaryMD  string   `json:"summary_md"`
	NextAction string   `json:"next_action"`
	Questions  []string `json:"questions"`
	Warnings   []string `json:"warnings"`
	Quality    *Quality `json:"quality,omitempty"`
}

type Quality struct {
	Completion        string   `json:"completion"`
	VerificationLevel string   `json:"verification_level"`
	Confidence        string   `json:"confidence"`
	Reasons           []string `json:"reasons"`
	OpenItems         []string `json:"open_items,omitempty"`
	Risks             []string `json:"risks,omitempty"`
}

type Carryover struct {
	HandoffMD         string              `json:"handoff_md"`
	LatestPhase       string              `json:"latest_phase"`
	ChangedFiles      []string            `json:"changed_files"`
	GitDiffStat       string              `json:"git_diff_stat"`
	ArtifactRefs      []string            `json:"artifact_refs"`
	OutstandingIssues []OutstandingIssue  `json:"outstanding_issues"`
	AddressedIssues   []AddressedIssue    `json:"addressed_issues"`
	VerifiedCriteria  []VerifiedCriterion `json:"verified_criteria"`
}

type OutstandingIssue struct {
	ID          string `json:"id"`
	Severity    string `json:"severity"`
	Description string `json:"description"`
}

type AddressedIssue struct {
	ID          string `json:"id"`
	Resolution  string `json:"resolution"`
	Description string `json:"description"`
}

type VerifiedCriterion struct {
	Criterion string `json:"criterion"`
	Met       bool   `json:"met"`
	Evidence  string `json:"evidence"`
}

func Save(path string, ctx Context) error {
	data, err := json.MarshalIndent(ctx, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	if err := os.MkdirAll(filepath.Dir(path), privateDirMode); err != nil {
		return err
	}
	if err := os.Chmod(filepath.Dir(path), privateDirMode); err != nil {
		return err
	}
	if err := os.WriteFile(path, data, privateFileMode); err != nil {
		return err
	}
	return os.Chmod(path, privateFileMode)
}

func Load(path string) (Context, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Context{}, err
	}
	var ctx Context
	if err := json.Unmarshal(data, &ctx); err != nil {
		return Context{}, err
	}
	if err := Validate(ctx); err != nil {
		return Context{}, err
	}
	return ctx, nil
}

func Validate(ctx Context) error {
	if ctx.Version != 1 {
		return fmt.Errorf("invalid run context version %d", ctx.Version)
	}
	if ctx.Kind != "orxtr2/run-context" {
		return fmt.Errorf("invalid run context kind %q", ctx.Kind)
	}
	if ctx.SourceRun.RunID == "" {
		return errors.New("run context source_run.run_id is required")
	}
	if ctx.Outcome.TaskState == "" {
		return errors.New("run context outcome.task_state is required")
	}
	return nil
}
