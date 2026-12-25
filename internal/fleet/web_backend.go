package fleet

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"

	"github.com/juex-ai/juex/internal/framework/agentstate"
	"github.com/juex-ai/juex/internal/framework/endpoint"
)

type AgentConfig struct {
	Revision string `json:"revision"`
	Path     string `json:"path"`
	Content  string `json:"content"`
	Exists   bool   `json:"exists"`
}

type ConfigValidationError struct {
	Err error
}

func (e *ConfigValidationError) Error() string {
	return fmt.Sprintf("fleet: invalid Agent config: %v", e.Err)
}

func (e *ConfigValidationError) Unwrap() error {
	return e.Err
}

// Endpoint returns runtime metadata only after re-verifying that the selected
// agent still owns a reachable endpoint.
func (m *Manager) Endpoint(ctx context.Context, selector string) (endpoint.Runtime, error) {
	entry, err := m.resolve(selector)
	if err != nil {
		return endpoint.Runtime{}, err
	}
	status := m.inspectStatus(ctx, entry)
	if status.Binding != BindingBound || status.RuntimeHealth != RuntimeHealthy {
		return endpoint.Runtime{}, &ConflictError{
			AgentID: entry.ID,
			Reason:  "agent does not have a verified healthy runtime",
		}
	}

	runtimeState, err := m.deps.readRuntime(entry.Address)
	if err != nil {
		return endpoint.Runtime{}, &ConflictError{
			AgentID: entry.ID,
			Reason:  fmt.Sprintf("re-read runtime before proxying: %v", err),
		}
	}
	process := m.inspectRecordedProcess(runtimeState)
	if !process.ExistenceKnown || !process.Alive {
		return endpoint.Runtime{}, &ConflictError{
			AgentID: entry.ID,
			Reason:  "runtime process is no longer alive",
		}
	}
	if process.Identity == processIdentityReplaced {
		return endpoint.Runtime{}, &ConflictError{
			AgentID: entry.ID,
			Reason:  "runtime PID is now owned by a different process",
		}
	}
	if !acceptsRecordedProcessIdentity(runtimeState, process) {
		reason := "runtime process identity is no longer verified"
		if process.Err != nil {
			reason = fmt.Sprintf("verify runtime process identity: %v", process.Err)
		}
		return endpoint.Runtime{}, &ConflictError{AgentID: entry.ID, Reason: reason}
	}
	probeCtx, cancel := context.WithTimeout(ctx, m.probeTimeout)
	probeErr := m.deps.probe(probeCtx, runtimeState)
	cancel()
	if probeErr != nil {
		return endpoint.Runtime{}, &ConflictError{
			AgentID: entry.ID,
			Reason:  fmt.Sprintf("runtime endpoint is no longer verified: %v", probeErr),
		}
	}
	return runtimeState, nil
}

// ReadOnlyState resolves durable agent paths without requiring a running
// endpoint. Orphaned and invalid bindings are rejected before exposing paths.
func (m *Manager) ReadOnlyState(selector string) (ReadOnlyAgentState, error) {
	entry, err := m.resolve(selector)
	if err != nil {
		return ReadOnlyAgentState{}, err
	}
	binding := m.deps.inspectBinding(entry)
	if binding.Kind != agentstate.WorkspaceBound {
		return ReadOnlyAgentState{}, &ConflictError{
			AgentID: entry.ID,
			Reason:  "cannot read Threads for an unbound workspace: " + binding.Reason,
		}
	}
	return ReadOnlyAgentState{
		HomeDir: m.homeDir, ConfigPath: entry.Address.ConfigPath(),
		ID:        entry.ID,
		Name:      entry.Agent.Name,
		Workspace: entry.Agent.Workspace,
		StateDir:  entry.Address.StateDir(),
	}, nil
}

func (m *Manager) Config(selector string) (AgentConfig, error) {
	entry, err := m.resolve(selector)
	if err != nil {
		return AgentConfig{}, err
	}
	status := m.inspectStatus(context.Background(), entry)
	if status.Binding != BindingBound {
		return AgentConfig{}, &ConflictError{
			AgentID: entry.ID,
			Reason:  "cannot access config for " + string(status.Binding) + " workspace binding",
		}
	}
	return readAgentConfig(entry)
}

func (m *Manager) UpdateConfig(
	ctx context.Context,
	selector string,
	content []byte,
	revision string,
) (AgentConfig, RestartResult, error) {
	entry, err := m.resolve(selector)
	if err != nil {
		return AgentConfig{}, RestartResult{}, err
	}
	guard, err := acquireLifecycleLock(m.store(), entry.ID)
	if err != nil {
		return AgentConfig{}, RestartResult{}, err
	}
	defer func() { _ = guard.Close() }()

	entry, err = m.reload(entry.ID)
	if err != nil {
		return AgentConfig{}, RestartResult{}, err
	}
	status := m.inspectStatus(ctx, entry)
	if err := startableConflict(entry, status); err != nil {
		return AgentConfig{}, RestartResult{AgentStatus: status}, err
	}
	if status.RuntimeHealth == RuntimeAmbiguous {
		return AgentConfig{}, RestartResult{AgentStatus: status}, &ConflictError{
			AgentID: entry.ID,
			Reason:  "runtime ownership is ambiguous; refusing config update",
		}
	}
	currentConfig, err := readAgentConfig(entry)
	if err != nil {
		return AgentConfig{}, RestartResult{AgentStatus: status}, err
	}
	if revision != currentConfig.Revision {
		return AgentConfig{}, RestartResult{AgentStatus: status}, &ConflictError{AgentID: entry.ID, Reason: "configuration changed; reload before applying"}
	}
	content, err = mergeRedactedEnvironmentValues(content, currentConfig)
	if err != nil {
		return AgentConfig{}, RestartResult{AgentStatus: status}, &ConfigValidationError{Err: err}
	}
	if m.configWriter == nil {
		return AgentConfig{}, RestartResult{AgentStatus: status}, errors.New("fleet: config writer is not configured")
	}
	if err := m.configWriter(m.homeDir, entry.ID, content, revision); err != nil {
		return AgentConfig{}, RestartResult{AgentStatus: status}, err
	}
	configState, err := readAgentConfig(entry)
	if err != nil {
		return AgentConfig{}, RestartResult{AgentStatus: status}, err
	}
	restarted, err := m.restartEntry(ctx, entry, false, restartIfIdle)
	return configState, restarted, err
}

func readAgentConfig(entry agentstate.RegistryEntry) (AgentConfig, error) {
	path := entry.Address.ConfigPath()
	content, err := os.ReadFile(path)
	state := AgentConfig{Path: path, Revision: fmt.Sprintf("%x", sha256.Sum256(content))}
	if errors.Is(err, os.ErrNotExist) {
		return state, nil
	}
	if err != nil {
		return AgentConfig{}, fmt.Errorf("fleet: read Agent config: %w", err)
	}
	state.Content = string(content)
	state.Exists = true
	return state, nil
}
