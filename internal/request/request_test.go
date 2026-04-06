package request

import (
	"context"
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
	raw := "## Provided Artifacts\n### plan1.md\ntext\n### plan2.md\ntext\n"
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
