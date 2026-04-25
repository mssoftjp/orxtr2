package runctx

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestSaveLoadRoundtrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ctx.json")
	want := Context{
		Version: 1,
		Kind:    "orxtr2/run-context",
		SourceRun: SourceRun{
			RunID:         "20260411T010203-abcd",
			RunDir:        "/repo/.orxtr2/runs/run-20260411T010203-abcd",
			WorkspaceRoot: "/repo",
			ExecutionRoot: "/repo",
			Branch:        "main",
			Head:          "abc123",
		},
		Request: RequestSummary{
			Goal:        "Ship it",
			Tasks:       []string{"update code"},
			DoneWhen:    []string{"tests pass"},
			Constraints: []string{"keep it simple"},
		},
		Outcome: Outcome{
			TaskState:  "done",
			Verdict:    "clean",
			SummaryMD:  "done",
			NextAction: "none",
			Questions:  []string{"none"},
			Warnings:   []string{"warning"},
		},
		Carryover: Carryover{
			HandoffMD:    "# handoff",
			LatestPhase:  "acceptance",
			ChangedFiles: []string{"main.go"},
			GitDiffStat:  "main.go | 2 +-",
			ArtifactRefs: []string{"/repo/.orxtr2/current/phases/01-plan/plan.md"},
			OutstandingIssues: []OutstandingIssue{{
				ID:          "R1",
				Severity:    "must_fix",
				Description: "fix it",
			}},
			AddressedIssues: []AddressedIssue{{
				ID:          "R1",
				Resolution:  "fixed",
				Description: "handled it",
			}},
			VerifiedCriteria: []VerifiedCriterion{{
				Criterion: "tests pass",
				Met:       true,
				Evidence:  "go test ./...",
			}},
		},
	}
	if err := Save(path, want); err != nil {
		t.Fatalf("Save: %v", err)
	}
	got, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("roundtrip mismatch:\n got=%+v\nwant=%+v", got, want)
	}
}

func TestLoadValidatesVersion(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ctx.json")
	writeContextFile(t, path, `{"version":99,"kind":"orxtr2/run-context","source_run":{"run_id":"run-1"},"outcome":{"task_state":"done"}}`)
	if _, err := Load(path); err == nil {
		t.Fatal("expected version validation error")
	}
}

func TestLoadValidatesKind(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ctx.json")
	writeContextFile(t, path, `{"version":1,"kind":"wrong","source_run":{"run_id":"run-1"},"outcome":{"task_state":"done"}}`)
	if _, err := Load(path); err == nil {
		t.Fatal("expected kind validation error")
	}
}

func TestValidateRejectsEmptyRunID(t *testing.T) {
	err := Validate(Context{
		Version: 1,
		Kind:    "orxtr2/run-context",
		Outcome: Outcome{TaskState: "done"},
	})
	if err == nil {
		t.Fatal("expected run id validation error")
	}
}

func TestSaveCreatesParentDirs(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "nested", "dir", "ctx.json")
	ctx := Context{
		Version:   1,
		Kind:      "orxtr2/run-context",
		SourceRun: SourceRun{RunID: "run-1"},
		Outcome:   Outcome{TaskState: "done"},
	}
	if err := Save(path, ctx); err != nil {
		t.Fatalf("Save: %v", err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("Stat: %v", err)
	}
	assertMode(t, filepath.Dir(path), privateDirMode)
	assertMode(t, path, privateFileMode)
}

func TestLoadNonExistentFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "missing.json")
	if _, err := Load(path); !os.IsNotExist(err) {
		t.Fatalf("Load error = %v, want not exist", err)
	}
}

func writeContextFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
}

func assertMode(t *testing.T, path string, want os.FileMode) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("Stat(%s): %v", path, err)
	}
	if got := info.Mode().Perm(); got != want {
		t.Fatalf("mode(%s) = %v, want %v", path, got, want)
	}
}
