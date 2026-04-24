package request

import (
	"context"
	"errors"
	"testing"

	"github.com/mssoftjp/orxtr2/internal/config"
	"github.com/mssoftjp/orxtr2/internal/workspace"
)

type fakeCompiler struct {
	called bool
}

func (f *fakeCompiler) Compile(context.Context, string) (CompilerResult, error) {
	f.called = true
	return CompilerResult{
		Goal:     "fallback goal",
		Tasks:    []string{"task"},
		DoneWhen: []string{"done"},
	}, nil
}

type failingCompiler struct{}

func (failingCompiler) Compile(context.Context, string) (CompilerResult, error) {
	return CompilerResult{}, errors.New("compiler unavailable")
}

func TestBuildWithoutCompilerWhenSectionsExist(t *testing.T) {
	raw := "## Goal\nShip it\n\n## Tasks\n- add cli\n- add tests\n\n## Done When\n- go test ./...\n"
	fc := &fakeCompiler{}
	detail, used, err := Build(context.Background(), raw, "inline", workspace.Info{Root: "/repo"}, config.Default("/repo").Phases, nil, "codex", fc)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if used || fc.called {
		t.Fatal("compiler should not be used")
	}
	if detail.Goal != "Ship it" || len(detail.Tasks) != 2 || len(detail.DoneWhen) != 1 {
		t.Fatalf("unexpected detail: %+v", detail)
	}
}

func TestBuildParsesArtifacts(t *testing.T) {
	raw := "## Provided Artifacts\n### plan.md\ntext\n### implement.md\ntext\n"
	detail, _, err := Build(context.Background(), raw, "inline", workspace.Info{Root: "/repo"}, config.Default("/repo").Phases, nil, "codex", nil)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if len(detail.ProvidedArtifacts) != 2 {
		t.Fatalf("artifact count = %d", len(detail.ProvidedArtifacts))
	}
}

func TestBuildParsesHardConstraints(t *testing.T) {
	raw := "## Goal\nShip it\n\n## Tasks\n- add cli\n\n## Done When\n- tests pass\n\n## Hard constraints\n- use json output\n- keep current workspace\n\n## Requirements\n- add docs\n"
	detail, used, err := Build(context.Background(), raw, "inline", workspace.Info{Root: "/repo"}, config.Default("/repo").Phases, nil, "codex", nil)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if used {
		t.Fatal("compiler should not be used")
	}
	if len(detail.Constraints.Required) != 3 {
		t.Fatalf("required constraints = %#v", detail.Constraints.Required)
	}
	if detail.Constraints.Required[0] != "use json output" || detail.Constraints.Required[1] != "keep current workspace" || detail.Constraints.Required[2] != "add docs" {
		t.Fatalf("required constraints = %#v", detail.Constraints.Required)
	}
}

func TestBuildParsesPlainTextLabelsAndParagraphLists(t *testing.T) {
	raw := "Mission: Improve the CLI output.\n\nTasks:\n1. Refine doctor output\n2. Add show status JSON\n\nDone when: doctor is clearer\nshow status has machine-readable output\n\nConstraints:\nkeep the runtime simple\n\nForbidden actions:\n- add resume support\n\nAllowed assumptions: codex remains the only provider\n"
	detail, used, err := Build(context.Background(), raw, "inline", workspace.Info{Root: "/repo"}, config.Default("/repo").Phases, nil, "codex", nil)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if used {
		t.Fatal("compiler should not be used")
	}
	if detail.Goal != "Improve the CLI output." {
		t.Fatalf("goal = %q", detail.Goal)
	}
	if len(detail.Tasks) != 2 || detail.Tasks[0] != "Refine doctor output" || detail.Tasks[1] != "Add show status JSON" {
		t.Fatalf("tasks = %#v", detail.Tasks)
	}
	if len(detail.DoneWhen) != 2 {
		t.Fatalf("done_when = %#v", detail.DoneWhen)
	}
	if len(detail.Constraints.Required) != 1 || detail.Constraints.Required[0] != "keep the runtime simple" {
		t.Fatalf("required constraints = %#v", detail.Constraints.Required)
	}
	if len(detail.Constraints.Forbidden) != 1 || detail.Constraints.Forbidden[0] != "add resume support" {
		t.Fatalf("forbidden constraints = %#v", detail.Constraints.Forbidden)
	}
	if len(detail.Assumptions.Allowed) != 1 || detail.Assumptions.Allowed[0] != "codex remains the only provider" {
		t.Fatalf("assumptions = %#v", detail.Assumptions.Allowed)
	}
}

func TestBuildSplitsParagraphConstraintsAndDoneWhenSentences(t *testing.T) {
	raw := "Goal: Tighten the request parser.\n\nTasks: keep parsing stable.\n\nDone when: plain text requests are normalized. inline labels are accepted; tests stay green.\n\nConstraints:\nKeep the runtime simple. Preserve the existing JSON contract.\n\nForbidden actions:\nDo not add resume support. Do not expand provider abstraction.\n"
	detail, used, err := Build(context.Background(), raw, "inline", workspace.Info{Root: "/repo"}, config.Default("/repo").Phases, nil, "codex", nil)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if used {
		t.Fatal("compiler should not be used")
	}
	if len(detail.DoneWhen) != 3 {
		t.Fatalf("done_when = %#v", detail.DoneWhen)
	}
	if len(detail.Constraints.Required) != 2 || detail.Constraints.Required[1] != "Preserve the existing JSON contract" {
		t.Fatalf("required constraints = %#v", detail.Constraints.Required)
	}
	if len(detail.Constraints.Forbidden) != 2 {
		t.Fatalf("forbidden constraints = %#v", detail.Constraints.Forbidden)
	}
}

func TestBuildFallsBackToCompilerForAmbiguousDoneWhen(t *testing.T) {
	raw := "Goal: Tighten the request parser.\n\nTasks:\n- add tests\n\nDone when: looks good\n"
	fc := &fakeCompiler{}
	detail, used, err := Build(context.Background(), raw, "inline", workspace.Info{Root: "/repo"}, config.Default("/repo").Phases, nil, "codex", fc)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if !used || !fc.called {
		t.Fatal("compiler should be used for ambiguous done_when")
	}
	if len(detail.DoneWhen) != 1 || detail.DoneWhen[0] != "done" {
		t.Fatalf("done_when = %#v", detail.DoneWhen)
	}
}

func TestBuildKeepsMixedBulletsParagraphsAndArtifactBullets(t *testing.T) {
	raw := "Mission: Tighten finishing quality.\n\nTasks:\nAdd stable JSON for doctor and show.\n- cover broken config\n- cover running and done\n\nDone when:\n- doctor --json has a stable schema\nlooks good\n- show status --json is machine-readable\n\nProvided Artifacts:\n- plan.md: prior execution plan\n- notes.txt\n"
	detail, used, err := Build(context.Background(), raw, "inline", workspace.Info{Root: "/repo"}, config.Default("/repo").Phases, nil, "codex", nil)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if used {
		t.Fatal("compiler should not be used")
	}
	if len(detail.Tasks) != 3 {
		t.Fatalf("tasks = %#v", detail.Tasks)
	}
	if len(detail.DoneWhen) != 2 || detail.DoneWhen[0] != "doctor --json has a stable schema" || detail.DoneWhen[1] != "show status --json is machine-readable" {
		t.Fatalf("done_when = %#v", detail.DoneWhen)
	}
	if len(detail.ProvidedArtifacts) != 2 || detail.ProvidedArtifacts[0].Summary != "prior execution plan" {
		t.Fatalf("provided_artifacts = %#v", detail.ProvidedArtifacts)
	}
}

func TestBuildParsesJapaneseLabelsWithoutCompiler(t *testing.T) {
	raw := "目的：入力を柔らかく受け取れるようにしたい\n\nやること：\n・日本語の曖昧な依頼を正規化する\n・実バイナリで確認する\n\n終わり：\n1) detail.json に goal/tasks/done_when が入る\n2) run が最後まで進む\n\n禁止：大きな仕組みにしすぎない\n\n前提：codex provider を使う\n\nメモ：入口の翻訳を優先する\n"
	fc := &fakeCompiler{}
	detail, used, err := Build(context.Background(), raw, "inline", workspace.Info{Root: "/repo"}, config.Default("/repo").Phases, nil, "codex", fc)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if used || fc.called {
		t.Fatal("compiler should not be used")
	}
	if detail.Goal != "入力を柔らかく受け取れるようにしたい" {
		t.Fatalf("goal = %q", detail.Goal)
	}
	if len(detail.Tasks) != 2 || detail.Tasks[0] != "日本語の曖昧な依頼を正規化する" || detail.Tasks[1] != "実バイナリで確認する" {
		t.Fatalf("tasks = %#v", detail.Tasks)
	}
	if len(detail.DoneWhen) != 2 || detail.DoneWhen[0] != "detail.json に goal/tasks/done_when が入る" || detail.DoneWhen[1] != "run が最後まで進む" {
		t.Fatalf("done_when = %#v", detail.DoneWhen)
	}
	if len(detail.Constraints.Forbidden) != 1 || detail.Constraints.Forbidden[0] != "大きな仕組みにしすぎない" {
		t.Fatalf("forbidden = %#v", detail.Constraints.Forbidden)
	}
	if len(detail.Assumptions.Allowed) != 1 || detail.Assumptions.Allowed[0] != "codex provider を使う" {
		t.Fatalf("assumptions = %#v", detail.Assumptions.Allowed)
	}
	if len(detail.Notes) != 1 || detail.Notes[0] != "入口の翻訳を優先する" {
		t.Fatalf("notes = %#v", detail.Notes)
	}
}

func TestBuildContinuesWhenCompilerFails(t *testing.T) {
	raw := "コードベースを見て、リリースできる品質まで整理して"
	detail, used, err := Build(context.Background(), raw, "inline", workspace.Info{Root: "/repo"}, config.Default("/repo").Phases, nil, "codex", failingCompiler{})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if used {
		t.Fatal("compiler should not be marked used")
	}
	if detail.Goal != raw {
		t.Fatalf("goal = %q", detail.Goal)
	}
	if len(detail.Tasks) != 1 || detail.Tasks[0] != "Implement the request in the current workspace." {
		t.Fatalf("tasks = %#v", detail.Tasks)
	}
	if len(detail.Notes) != 1 || detail.Notes[0] != "compiler unavailable: compiler unavailable" {
		t.Fatalf("notes = %#v", detail.Notes)
	}
}
