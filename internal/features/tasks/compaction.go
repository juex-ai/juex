package tasks

import (
	"context"

	runtimemodule "github.com/juex-ai/juex/internal/framework/module"
)

func (m *Module) CompactionContribution(ctx context.Context) (runtimemodule.CompactionContribution, error) {
	if err := ctx.Err(); err != nil {
		return runtimemodule.CompactionContribution{}, err
	}
	if m == nil || m.store == nil {
		return runtimemodule.CompactionContribution{}, nil
	}
	state, err := m.store.Snapshot()
	if err != nil {
		return runtimemodule.CompactionContribution{}, err
	}
	if len(state.Tasks) == 0 {
		return runtimemodule.CompactionContribution{}, nil
	}
	unfinished := state.unfinished()
	contextText, _ := unfinished.RenderProviderContext()
	return runtimemodule.CompactionContribution{
		ContextReplacements: map[string]string{"thread_tasks": contextText},
	}, nil
}
