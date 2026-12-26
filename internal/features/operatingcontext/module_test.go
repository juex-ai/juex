package operatingcontext

import (
	"strings"
	"testing"
	"time"

	runtimemodule "github.com/juex-ai/juex/internal/framework/module"
)

func TestContextContainsOnlyOperatingEnvironment(t *testing.T) {
	work := t.TempDir()
	mod := &Module{WorkDir: work, Now: func() time.Time { return time.Date(2026, 5, 1, 12, 30, 45, 0, time.UTC) }}
	sections, err := mod.Context(t.Context(), runtimemodule.ContextRequest{Purpose: runtimemodule.ContextPurposeProviderIteration})
	if err != nil || len(sections) != 1 {
		t.Fatalf("context=%+v, %v", sections, err)
	}
	for _, want := range []string{"- cwd: " + work, "- os:", "- time: 2026-05-01T12:30:45Z"} {
		if !strings.Contains(sections[0].Text, want) {
			t.Errorf("missing %q", want)
		}
	}
	if strings.Contains(sections[0].Text, "Agent state dir") {
		t.Errorf("unexpected state directory without runtime state: %s", sections[0].Text)
	}
	if sections[0].Path != "" || sections[0].Key != "operating_context" || sections[0].Projection != runtimemodule.ContextProjectionSystemPrompt {
		t.Fatalf("context=%+v", sections)
	}
	if other, err := mod.Context(t.Context(), runtimemodule.ContextRequest{Purpose: runtimemodule.ContextPurposeThreadStart}); err != nil || len(other) != 0 {
		t.Fatalf("start context=%+v, %v", other, err)
	}
}

func TestContextIncludesAgentHistoryLocations(t *testing.T) {
	mod := &Module{WorkDir: t.TempDir()}
	state := t.TempDir()
	sections, err := mod.Context(t.Context(), runtimemodule.ContextRequest{
		Purpose: runtimemodule.ContextPurposeProviderIteration,
		Runtime: runtimemodule.RuntimeContext{AgentStateDir: state},
	})
	if err != nil || len(sections) != 1 {
		t.Fatalf("context=%+v, %v", sections, err)
	}
	want := "- Agent state dir (read/write): " + state + " (current conversations in threads/, archived in archive/)"
	if !strings.Contains(sections[0].Text, want) {
		t.Errorf("missing %q in %s", want, sections[0].Text)
	}
}
