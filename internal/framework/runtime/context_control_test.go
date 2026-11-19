package runtime

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/juex-ai/juex/internal/features/contextcontrol"
	notesmodule "github.com/juex-ai/juex/internal/features/notes"
	tasksmodule "github.com/juex-ai/juex/internal/features/tasks"
	"github.com/juex-ai/juex/internal/foundation/llm"
	runtimemodule "github.com/juex-ai/juex/internal/framework/module"
	"github.com/juex-ai/juex/internal/framework/thread"
)

func TestNewContextDoesNotRestoreStateAfterJournalCommit(t *testing.T) {
	engine, _ := newEngine(t, &mockProvider{}, false)
	store := thread.NewStore(t.TempDir())
	threadState, err := store.EnsureMain()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = threadState.Close() })
	engine.Thread = threadState
	tasks := tasksmodule.NewStore(engine.Thread.Dir, tasksmodule.Options{})
	notes := notesmodule.NewNotesStore(engine.Thread.Dir)
	if _, err := tasks.Create(tasksmodule.Create{Status: tasksmodule.Done, Title: "Tracked work", Description: "finish the committed renewal", Acceptance: "do not restore old state"}); err != nil {
		t.Fatal(err)
	}
	if _, err := notes.Update("- [ ] clear after the boundary"); err != nil {
		t.Fatal(err)
	}
	installThreadStateModulesWithStores(t, engine, tasks, notes)

	indexPath := store.IndexPath()
	if err := os.Remove(indexPath); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(indexPath, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(indexPath, "block"), []byte("prevent index replacement"), 0o600); err != nil {
		t.Fatal(err)
	}

	err = engine.NewContext(context.Background())
	var persistErr *thread.ProjectionPersistError
	if !errors.As(err, &persistErr) {
		t.Fatalf("NewContext() error = %v, want ProjectionPersistError", err)
	}
	if got := engine.Thread.Projection().CurrentGeneration.ID; got != "g000002" {
		t.Fatalf("committed Generation = %q, want g000002", got)
	}
	if snapshot, snapshotErr := tasks.StatusSnapshot(); snapshotErr != nil || snapshot != nil {
		t.Fatalf("Tasks restored after committed boundary: %+v, %v", snapshot, snapshotErr)
	}
	if snapshot, snapshotErr := notes.StatusSnapshot(); snapshotErr != nil || snapshot != nil {
		t.Fatalf("Notes restored after committed boundary: %+v, %v", snapshot, snapshotErr)
	}
}

func TestNewContextStopsBeforeGenerationWhenModuleStateCannotClear(t *testing.T) {
	engine, _ := newEngine(t, &mockProvider{}, false)
	tasks := tasksmodule.NewStore(engine.Thread.Dir, tasksmodule.Options{})
	if _, err := tasks.Create(tasksmodule.Create{Status: tasksmodule.Done, Title: "Tracked work", Description: "finish the migration", Acceptance: "module files remain authoritative"}); err != nil {
		t.Fatal(err)
	}
	tasksBefore, err := os.ReadFile(tasks.Path)
	if err != nil {
		t.Fatal(err)
	}
	notesPath := prepareTestNotesPath(t, engine.Thread.Dir)
	if err := os.Remove(notesPath); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(notesPath, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(notesPath, "block"), []byte("keep directory non-empty"), 0o600); err != nil {
		t.Fatal(err)
	}
	installThreadStateModulesWithStores(t, engine, tasks, notesmodule.NewNotesStore(engine.Thread.Dir))

	engine.autoCompactFailures = 3
	err = engine.NewContext(context.Background())
	if err == nil || !strings.Contains(err.Error(), `module "notes" clear context state`) {
		t.Fatalf("NewContext() error = %v", err)
	}
	if engine.autoCompactFailures != 3 {
		t.Fatal("failed renewal cleared compaction failures")
	}
	tasksAfter, err := os.ReadFile(tasks.Path)
	if err != nil {
		t.Fatalf("read restored Tasks state: %v", err)
	}
	if string(tasksAfter) != string(tasksBefore) {
		t.Fatalf("restored Tasks state = %q, want %q", tasksAfter, tasksBefore)
	}
	projection := engine.Thread.Projection()
	if projection.CurrentGeneration.ID != thread.InitialGeneration || projection.Counts.GenerationCount != 1 {
		t.Fatalf("failed clear created Generation: %+v", projection.CurrentGeneration)
	}
}

func TestContextNewToolCreatesGenerationAndEndsTurn(t *testing.T) {
	provider := &mockProvider{script: []llm.Response{{
		Message: llm.Message{Role: llm.RoleAssistant, Blocks: []llm.Block{{
			Type: llm.BlockToolUse, ToolUseID: "renew", ToolName: contextcontrol.ToolNew, Input: map[string]any{},
		}}},
		StopReason: llm.StopToolUse,
	}}}
	engine, _ := newEngine(t, provider, false)
	module := contextcontrol.New(engine)
	installModuleTools(t, engine.Tools, module)

	output, err := engine.Turn(context.Background(), "finish this task")
	if err != nil {
		t.Fatal(err)
	}
	if output != "Context renewed." || provider.called != 1 {
		t.Fatalf("Turn() = %q, provider calls = %d", output, provider.called)
	}
	state := engine.Thread.ReplaySnapshot()
	if state.Projection.CurrentGeneration.ID != "g000002" || state.Projection.Counts.GenerationCount != 2 {
		t.Fatalf("generation = %+v", state.Projection.CurrentGeneration)
	}
	if len(state.ProviderMessages) != 0 || len(state.Activities) != 1 || state.Activities[0].Type != "context.renewed" {
		t.Fatalf("renewed replay = %+v", state)
	}
	if state.Projection.Counts.TurnCount != 1 || state.Projection.ExecutionState != thread.ExecutionIdle {
		t.Fatalf("projection = %+v", state.Projection)
	}
}

func TestContextCompactToolRunsBetweenProviderIterations(t *testing.T) {
	provider := &mockProvider{script: []llm.Response{
		{
			Message: llm.Message{Role: llm.RoleAssistant, Blocks: []llm.Block{{
				Type: llm.BlockToolUse, ToolUseID: "compact", ToolName: contextcontrol.ToolCompact,
				Input: map[string]any{"instructions": "retain the implementation state"},
			}}},
			StopReason: llm.StopToolUse,
		},
		{Message: llm.TextMessage(llm.RoleAssistant, "compaction summary"), StopReason: llm.StopEndTurn},
		{Message: llm.TextMessage(llm.RoleAssistant, "continued"), StopReason: llm.StopEndTurn},
	}}
	engine, _ := newEngine(t, provider, false)
	engine.ContextWindow = 8192
	engine.Compaction = DefaultCompactionPolicy()
	module := contextcontrol.New(engine)
	installModuleTools(t, engine.Tools, module)

	output, err := engine.Turn(context.Background(), "continue after reducing context")
	if err != nil {
		t.Fatal(err)
	}
	if output != "continued" || provider.called != 3 {
		t.Fatalf("Turn() = %q, provider calls = %d", output, provider.called)
	}
	state := engine.Thread.ReplaySnapshot()
	if state.Projection.CurrentGeneration.ID != "g000002" || len(state.Activities) != 1 || state.Activities[0].Type != "context.compacted" {
		t.Fatalf("compacted replay = %+v", state)
	}
	if len(provider.histories) != 3 || len(provider.histories[2]) == 0 || provider.histories[2][0].Kind != llm.MessageKindCompact {
		t.Fatalf("post-compact provider history = %+v", provider.histories)
	}
}

func TestContextControlRecitationReportsWindowAndGeneration(t *testing.T) {
	engine, _ := newEngine(t, &mockProvider{}, false)
	engine.ContextWindow = 1000
	if err := engine.Thread.Append(llm.TextMessage(llm.RoleUser, strings.Repeat("context ", 40))); err != nil {
		t.Fatal(err)
	}
	engine.setContextPromptInputs("system guidance", []llm.ToolSpec{{Name: "read"}})
	sections, err := contextcontrol.New(engine).Context(context.Background(), runtimemodule.ContextRequest{
		Purpose: runtimemodule.ContextPurposeProviderIteration,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(sections) != 1 || sections[0].Projection != runtimemodule.ContextProjectionRuntimeMessage {
		t.Fatalf("sections = %+v", sections)
	}
	for _, want := range []string{"1000 tokens", "Thread " + engine.Thread.ID, "Generation g000001", "context_compact", "context_new"} {
		if !strings.Contains(sections[0].Text, want) {
			t.Fatalf("recitation %q does not contain %q", sections[0].Text, want)
		}
	}
}
