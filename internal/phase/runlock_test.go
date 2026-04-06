package phase

import (
	"strings"
	"testing"
)

func TestNewActiveRunErrorIncludesDetailsOnlyForRunningStatus(t *testing.T) {
	running := &Status{
		RunState:      "running",
		CurrentPhase:  "review",
		UpdatedAt:     "2026-04-07T12:34:56Z",
		ExecutionRoot: "/repo",
	}
	got := newActiveRunError(running).Error()
	for _, want := range []string{"phase=review", "updated_at=2026-04-07T12:34:56Z", "execution_root=/repo"} {
		if !strings.Contains(got, want) {
			t.Fatalf("running error missing %q: %s", want, got)
		}
	}

	finished := &Status{
		RunState:      "finished",
		CurrentPhase:  "acceptance",
		UpdatedAt:     "2026-04-07T12:34:56Z",
		ExecutionRoot: "/repo",
	}
	got = newActiveRunError(finished).Error()
	for _, unwanted := range []string{"phase=", "updated_at=", "execution_root="} {
		if strings.Contains(got, unwanted) {
			t.Fatalf("finished error should omit stale detail %q: %s", unwanted, got)
		}
	}
	if !strings.Contains(got, "another run is active in this workspace") {
		t.Fatalf("finished error missing base message: %s", got)
	}
}
