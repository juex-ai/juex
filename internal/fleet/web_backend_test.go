package fleet

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/juex-ai/juex/internal/app/config"
	"github.com/juex-ai/juex/internal/app/modulecatalog"

	"github.com/juex-ai/juex/internal/framework/agentstate"
	"github.com/juex-ai/juex/internal/framework/endpoint"
	statusapi "github.com/juex-ai/juex/internal/framework/status"
)

func TestEndpointReturnsOnlyBoundHealthyRuntime(t *testing.T) {
	entry := registryEntry("aaaaaa", "agent")
	runtimeState := endpoint.Runtime{
		AgentID:    entry.ID,
		InstanceID: "instance-one",
		PID:        42,
		Endpoint:   "tcp://127.0.0.1:43123",
		StartedAt:  time.Now().UTC(),
	}
	tests := []struct {
		name       string
		binding    agentstate.BindingKind
		runtimeErr error
		alive      bool
		probeErr   error
		wantOK     bool
	}{
		{name: "bound healthy", binding: agentstate.WorkspaceBound, alive: true, wantOK: true},
		{name: "orphaned healthy", binding: agentstate.WorkspaceOrphaned, alive: true},
		{name: "stopped", binding: agentstate.WorkspaceBound, runtimeErr: os.ErrNotExist},
		{name: "dead", binding: agentstate.WorkspaceBound, probeErr: errors.New("connection refused")},
		{
			name:    "mismatched",
			binding: agentstate.WorkspaceBound,
			alive:   true,
			probeErr: &endpoint.IdentityMismatchError{
				Expected: runtimeState,
				Actual:   endpoint.Runtime{AgentID: entry.ID, InstanceID: "other"},
			},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			deps := defaultDependencies()
			deps.listRegistry = func(string) ([]agentstate.RegistryEntry, error) {
				return []agentstate.RegistryEntry{entry}, nil
			}
			deps.inspectBinding = func(agentstate.RegistryEntry) agentstate.WorkspaceBinding {
				return agentstate.WorkspaceBinding{Kind: test.binding, Reason: "test binding"}
			}
			deps.readRuntime = func(agentstate.AgentAddress) (endpoint.Runtime, error) {
				return runtimeState, test.runtimeErr
			}
			deps.processAlive = func(int) (bool, error) { return test.alive, nil }
			deps.probe = func(context.Context, endpoint.Runtime) error { return test.probeErr }
			deps.acquireMaintenance = func(agentstate.AgentAddress) (maintenanceGuard, error) {
				return noopGuard{}, nil
			}
			manager := &Manager{configWriter: testConfigWriter,
				homeDir:      t.TempDir(),
				probeTimeout: time.Second,
				deps:         deps,
			}

			got, err := manager.Endpoint(context.Background(), entry.ID)
			if test.wantOK {
				if err != nil || !got.Matches(runtimeState) {
					t.Fatalf("Endpoint = %+v, %v", got, err)
				}
				return
			}
			var conflict *ConflictError
			if !errors.As(err, &conflict) {
				t.Fatalf("Endpoint error = %T %v, want ConflictError", err, err)
			}
		})
	}
}

func TestEndpointRejectsPIDReuseAfterHealthyStatusSnapshot(t *testing.T) {
	entry := registryEntry("aaaaaa", "agent")
	recordedProcessStart := time.Date(2026, 8, 23, 8, 0, 0, 0, time.UTC)
	runtimeState := endpoint.Runtime{
		AgentID:         entry.ID,
		InstanceID:      "instance-one",
		PID:             42,
		Endpoint:        "tcp://127.0.0.1:43123",
		StartedAt:       recordedProcessStart.Add(time.Second),
		ProcessIdentity: "recorded-process",
	}
	deps := defaultDependencies()
	deps.listRegistry = func(string) ([]agentstate.RegistryEntry, error) {
		return []agentstate.RegistryEntry{entry}, nil
	}
	deps.inspectBinding = func(agentstate.RegistryEntry) agentstate.WorkspaceBinding {
		return agentstate.WorkspaceBinding{Kind: agentstate.WorkspaceBound}
	}
	deps.readRuntime = func(agentstate.AgentAddress) (endpoint.Runtime, error) {
		return runtimeState, nil
	}
	deps.processAlive = func(int) (bool, error) { return true, nil }
	var processReads atomic.Int32
	deps.processIdentity = func(int) (string, error) {
		if processReads.Add(1) == 1 {
			return "recorded-process", nil
		}
		return "reused-process", nil
	}
	deps.probe = func(context.Context, endpoint.Runtime) error { return nil }
	manager := &Manager{configWriter: testConfigWriter, homeDir: t.TempDir(), probeTimeout: time.Second, deps: deps}

	_, err := manager.Endpoint(context.Background(), entry.ID)
	var conflict *ConflictError
	if !errors.As(err, &conflict) {
		t.Fatalf("Endpoint error = %T %v, want ConflictError", err, err)
	}
}

func TestEndpointRejectsUnreadableIdentityAfterHealthyStatusSnapshot(t *testing.T) {
	entry := registryEntry("aaaaaa", "agent")
	runtimeState := endpoint.Runtime{
		AgentID:         entry.ID,
		InstanceID:      "instance-one",
		PID:             42,
		Endpoint:        "tcp://127.0.0.1:43123",
		StartedAt:       time.Date(2026, 8, 23, 8, 0, 1, 0, time.UTC),
		ProcessIdentity: "recorded-process",
	}
	deps := defaultDependencies()
	deps.listRegistry = func(string) ([]agentstate.RegistryEntry, error) {
		return []agentstate.RegistryEntry{entry}, nil
	}
	deps.inspectBinding = func(agentstate.RegistryEntry) agentstate.WorkspaceBinding {
		return agentstate.WorkspaceBinding{Kind: agentstate.WorkspaceBound}
	}
	deps.readRuntime = func(agentstate.AgentAddress) (endpoint.Runtime, error) {
		return runtimeState, nil
	}
	deps.processAlive = func(int) (bool, error) { return true, nil }
	var processReads atomic.Int32
	deps.processIdentity = func(int) (string, error) {
		if processReads.Add(1) == 1 {
			return "recorded-process", nil
		}
		return "", errors.New("identity unavailable")
	}
	deps.probe = func(context.Context, endpoint.Runtime) error { return nil }
	manager := &Manager{configWriter: testConfigWriter, homeDir: t.TempDir(), probeTimeout: time.Second, deps: deps}

	_, err := manager.Endpoint(context.Background(), entry.ID)
	var conflict *ConflictError
	if !errors.As(err, &conflict) {
		t.Fatalf("Endpoint error = %T %v, want ConflictError", err, err)
	}
}

func TestReadOnlyStateRequiresBoundWorkspace(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	entry := registryEntry("aaaaaa", "agent")
	tests := []struct {
		name    string
		binding agentstate.BindingKind
		wantOK  bool
	}{
		{name: "bound", binding: agentstate.WorkspaceBound, wantOK: true},
		{name: "orphaned", binding: agentstate.WorkspaceOrphaned},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			deps := defaultDependencies()
			deps.listRegistry = func(string) ([]agentstate.RegistryEntry, error) {
				return []agentstate.RegistryEntry{entry}, nil
			}
			deps.inspectBinding = func(agentstate.RegistryEntry) agentstate.WorkspaceBinding {
				return agentstate.WorkspaceBinding{Kind: test.binding, Reason: "test binding"}
			}
			manager := &Manager{configWriter: testConfigWriter, homeDir: t.TempDir(), deps: deps}

			got, err := manager.ReadOnlyState(entry.ID)
			if test.wantOK {
				if err != nil {
					t.Fatal(err)
				}
				if got.ID != entry.ID || got.Workspace != entry.Agent.Workspace || got.StateDir != entry.Address.StateDir() {
					t.Fatalf("ReadOnlyState = %+v", got)
				}
				return
			}
			var conflict *ConflictError
			if !errors.As(err, &conflict) {
				t.Fatalf("ReadOnlyState error = %T %v, want ConflictError", err, err)
			}
		})
	}
}

func configRevision(t *testing.T, entry agentstate.RegistryEntry) string {
	t.Helper()
	c, err := readAgentConfig(entry)
	if err != nil {
		t.Fatal(err)
	}
	return c.Revision
}

func TestUpdateConfigPreflightsBeforeWriting(t *testing.T) {
	home, _, entry := prepareFleetConfigTest(t)
	entry.Agent.Enabled = false
	old := []byte("old: unchanged\n")
	configPath := entry.Address.ConfigPath()
	if err := os.WriteFile(configPath, old, 0o600); err != nil {
		t.Fatal(err)
	}
	runtimeState := endpoint.Runtime{
		AgentID:    entry.ID,
		InstanceID: "instance-one",
		PID:        42,
		Endpoint:   "tcp://127.0.0.1:43123",
		StartedAt:  time.Now().UTC(),
	}
	deps := configTestDependencies(entry, runtimeState)
	shutdowns := 0
	deps.requestShutdown = func(context.Context, endpoint.Runtime) error {
		shutdowns++
		return nil
	}
	manager := &Manager{configWriter: testConfigWriter,
		homeDir:      home,
		probeTimeout: time.Second,
		stopTimeout:  time.Second,
		startTimeout: time.Second,
		deps:         deps,
	}

	if _, _, err := manager.UpdateConfig(context.Background(), entry.ID, validFleetConfig("new-model"), configRevision(t, entry)); err == nil {
		t.Fatal("UpdateConfig accepted a disabled agent")
	}
	got, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(old) || shutdowns != 0 {
		t.Fatalf("preflight changed state: config=%q shutdowns=%d", got, shutdowns)
	}
}

func TestUpdateConfigRejectsInvalidModuleDeclarationsBeforeWriting(t *testing.T) {
	for _, overlay := range []string{"preset: invalid\n", "modules:\n  invalid-module:\n    enabled: false\n"} {
		t.Run(overlay, func(t *testing.T) {
			home, _, entry := prepareFleetConfigTest(t)
			old := validFleetConfig("old-model")
			if err := os.WriteFile(entry.Address.ConfigPath(), old, 0o600); err != nil {
				t.Fatal(err)
			}
			runtimeState := endpoint.Runtime{
				AgentID: entry.ID, InstanceID: "instance-one", PID: 42,
				Endpoint: "tcp://127.0.0.1:43123", StartedAt: time.Now().UTC(),
			}
			deps := configTestDependencies(entry, runtimeState)
			shutdowns := 0
			deps.requestIdleRestart = func(context.Context, endpoint.Runtime) (bool, error) {
				shutdowns++
				return false, errors.New("unexpected restart")
			}
			manager := &Manager{configWriter: testConfigWriter, homeDir: home, probeTimeout: time.Second, deps: deps}
			candidate := append(validFleetConfig("new-model"), []byte(overlay)...)
			_, _, err := manager.UpdateConfig(context.Background(), entry.ID, candidate, configRevision(t, entry))
			var validation *ConfigValidationError
			if !errors.As(err, &validation) {
				t.Errorf("UpdateConfig error = %v, want invalid module validation", err)
			}
			got, err := os.ReadFile(entry.Address.ConfigPath())
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != string(old) || shutdowns != 0 {
				t.Fatalf("rejected update changed state: config=%q shutdowns=%d", got, shutdowns)
			}
		})
	}
}

func TestUpdateConfigRejectsAmbiguousRuntimeBeforeWriting(t *testing.T) {
	home, _, entry := prepareFleetConfigTest(t)
	old := []byte("old: unchanged\n")
	configPath := entry.Address.ConfigPath()
	if err := os.WriteFile(configPath, old, 0o600); err != nil {
		t.Fatal(err)
	}
	runtimeState := endpoint.Runtime{
		AgentID:    entry.ID,
		InstanceID: "instance-one",
		PID:        42,
		Endpoint:   "tcp://127.0.0.1:43123",
		StartedAt:  time.Now().UTC(),
	}
	deps := configTestDependencies(entry, runtimeState)
	deps.probe = func(context.Context, endpoint.Runtime) error {
		return &endpoint.IdentityMismatchError{
			Expected: runtimeState,
			Actual: endpoint.Runtime{
				AgentID:    entry.ID,
				InstanceID: "other",
			},
		}
	}
	manager := &Manager{configWriter: testConfigWriter,
		homeDir:      home,
		probeTimeout: time.Second,
		stopTimeout:  time.Second,
		startTimeout: time.Second,
		deps:         deps,
	}

	if _, _, err := manager.UpdateConfig(
		context.Background(),
		entry.ID,
		validFleetConfig("new-model"), configRevision(t, entry),
	); err == nil {
		t.Fatal("UpdateConfig accepted an ambiguous runtime")
	}
	got, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(old) {
		t.Fatalf("ambiguous preflight changed config: %q", got)
	}
}

func TestUpdateConfigUsesRestartContinuationPolicy(t *testing.T) {
	tests := []struct {
		name           string
		activity       statusapi.ActivityState
		turnState      statusapi.TurnState
		resumeErr      error
		wantRequired   bool
		wantSent       bool
		wantResumeCall int32
		wantDiagnostic string
	}{
		{
			name: "busy runtime keeps working", activity: statusapi.ActivityWorking,
		},
		{
			name:     "idle restart does not resume",
			activity: statusapi.ActivityIdle,
		},
		{
			name:           "failed turn resumes after config change",
			activity:       statusapi.ActivityIdle,
			turnState:      statusapi.TurnErrored,
			wantRequired:   true,
			wantSent:       true,
			wantResumeCall: 1,
		},
		{
			name:     "resume failure remains non fatal",
			activity: statusapi.ActivityIdle, turnState: statusapi.TurnErrored,
			resumeErr:      errors.New("resume rejected"),
			wantRequired:   true,
			wantResumeCall: 1,
			wantDiagnostic: "resume rejected",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			home, _, entry := prepareFleetConfigTest(t)
			manager, newRuntime, resumeCalls := configRestartTestManager(
				t,
				home,
				entry,
				test.activity,
				test.turnState,
				test.resumeErr,
			)

			configState, restarted, err := manager.UpdateConfig(
				context.Background(),
				entry.ID,
				validFleetConfig("new-model"), configRevision(t, entry),
			)
			if err != nil {
				t.Fatal(err)
			}
			if !configState.Exists || !strings.Contains(configState.Content, "new-model") {
				t.Fatalf("config state = %+v", configState)
			}
			wantPID := newRuntime.PID
			if test.activity == statusapi.ActivityWorking {
				wantPID = 42
			}
			if restarted.Deferred != (test.activity == statusapi.ActivityWorking) || restarted.RuntimeHealth != RuntimeHealthy || restarted.PID != wantPID {
				t.Fatalf("status = %+v", restarted.AgentStatus)
			}
			if restarted.Resume.Required != test.wantRequired ||
				restarted.Resume.Sent != test.wantSent ||
				resumeCalls.Load() != test.wantResumeCall {
				t.Fatalf("resume = %+v, calls = %d", restarted.Resume, resumeCalls.Load())
			}
			if test.wantSent && (restarted.Resume.ThreadID != "234567" ||
				restarted.Resume.TurnID != "turn-resume") {
				t.Fatalf("resume = %+v", restarted.Resume)
			}
			if !strings.Contains(restarted.Resume.Error, test.wantDiagnostic) {
				t.Fatalf("resume diagnostic = %q, want %q", restarted.Resume.Error, test.wantDiagnostic)
			}
			body, err := os.ReadFile(entry.Address.ConfigPath())
			if err != nil {
				t.Fatal(err)
			}
			if string(body) != string(validFleetConfig("new-model")) {
				t.Fatalf("written config:\n%s", body)
			}
		})
	}
}

func configRestartTestManager(
	t *testing.T,
	home string,
	entry agentstate.RegistryEntry,
	activity statusapi.ActivityState,
	turnState statusapi.TurnState,
	resumeErr error,
) (*Manager, endpoint.Runtime, *atomic.Int32) {
	t.Helper()
	oldRuntime := endpoint.Runtime{
		AgentID:    entry.ID,
		InstanceID: "instance-one",
		PID:        42,
		Endpoint:   "tcp://127.0.0.1:43123",
		StartedAt:  time.Now().UTC(),
	}
	newRuntime := endpoint.Runtime{
		AgentID:    entry.ID,
		InstanceID: "instance-two",
		PID:        99,
		Endpoint:   "tcp://127.0.0.1:43124",
		StartedAt:  time.Now().UTC().Add(time.Second),
	}
	var state atomic.Int32
	var activityReads atomic.Int32
	var resumeCalls atomic.Int32
	deps := configTestDependencies(entry, oldRuntime)
	deps.readRuntime = func(agentstate.AgentAddress) (endpoint.Runtime, error) {
		switch state.Load() {
		case 0:
			return oldRuntime, nil
		case 1:
			return endpoint.Runtime{}, os.ErrNotExist
		default:
			return newRuntime, nil
		}
	}
	deps.processAlive = func(pid int) (bool, error) {
		return (state.Load() == 0 && pid == oldRuntime.PID) ||
			(state.Load() == 2 && pid == newRuntime.PID), nil
	}
	deps.requestIdleRestart = func(_ context.Context, got endpoint.Runtime) (bool, error) {
		if !got.Matches(oldRuntime) {
			t.Fatalf("shutdown runtime = %+v", got)
		}
		if activity == statusapi.ActivityWorking {
			return false, endpoint.ErrRuntimeBusy
		}
		state.Store(1)
		return true, nil
	}
	deps.spawn = func(string, string, agentstate.RegistryEntry) (spawnedProcess, error) {
		state.Store(2)
		return spawnedProcess{PID: newRuntime.PID, Done: make(chan error), LogPath: "fleet.log"}, nil
	}
	deps.readRestartActivity = func(_ context.Context, got endpoint.Runtime) (restartActivity, error) {
		if call := activityReads.Add(1); call == 1 {
			if !got.Matches(oldRuntime) {
				t.Fatalf("detect runtime = %+v", got)
			}
			if activity == statusapi.ActivityIdle && turnState != statusapi.TurnErrored {
				return restartActivity{State: statusapi.ActivityIdle}, nil
			}
			if turnState == statusapi.TurnErrored {
				return restartActivity{
					ThreadID: "234567", TurnID: "turn-original", State: activity,
					TurnState: statusapi.TurnErrored, TurnErrorKind: statusapi.StatusErrorAuth,
				}, nil
			}
			return restartActivity{
				ThreadID:  "234567",
				TurnID:    "turn-original",
				State:     activity,
				TurnState: statusapi.TurnActive,
			}, nil
		}
		if !got.Matches(newRuntime) {
			t.Fatalf("confirm runtime = %+v", got)
		}
		if turnState == statusapi.TurnErrored {
			return restartActivity{
				ThreadID: "234567", TurnID: "turn-original", State: statusapi.ActivityIdle,
				TurnState: statusapi.TurnErrored, TurnErrorKind: statusapi.StatusErrorAuth,
			}, nil
		}
		return restartActivity{
			ThreadID:      "234567",
			TurnID:        "turn-original",
			State:         statusapi.ActivityIdle,
			TurnState:     statusapi.TurnCancelled,
			TurnErrorKind: statusapi.StatusErrorRuntimeRestart,
		}, nil
	}
	deps.postRestartResume = func(
		_ context.Context,
		got endpoint.Runtime,
		threadID string,
		retryTurnID string,
		prompt string,
	) (string, error) {
		resumeCalls.Add(1)
		if !got.Matches(newRuntime) || threadID != "234567" ||
			retryTurnID != "turn-original" ||
			!strings.Contains(prompt, "System notice") {
			t.Fatalf("resume runtime/Thread/retry Turn/prompt = %+v/%q/%q/%q", got, threadID, retryTurnID, prompt)
		}
		if resumeErr != nil {
			return "", resumeErr
		}
		return "turn-resume", nil
	}
	return &Manager{configWriter: testConfigWriter,
		homeDir:      home,
		probeTimeout: time.Second,
		stopTimeout:  time.Second,
		startTimeout: time.Second,
		deps:         deps,
	}, newRuntime, &resumeCalls
}

func prepareFleetConfigTest(t *testing.T) (string, string, agentstate.RegistryEntry) {
	t.Helper()
	homeRoot := t.TempDir()
	home := filepath.Join(homeRoot, ".juex")
	workspace := t.TempDir()
	t.Setenv("HOME", homeRoot)
	t.Setenv("USERPROFILE", homeRoot)
	t.Setenv("JUEX_HOME", home)
	for _, key := range []string{
		"PROVIDER_API_ID",
		"PROVIDER_API_PROTOCOL",
		"PROVIDER_API_BASE",
		"PROVIDER_API_KEY",
		"PROVIDER_API_MODEL",
		"PROVIDER_THINKING_EFFORT",
	} {
		t.Setenv(key, "")
	}
	if err := os.MkdirAll(filepath.Join(workspace, ".juex"), 0o700); err != nil {
		t.Fatal(err)
	}
	entry := registryEntryAtHome(home, "aaaaaa", "agent")
	entry.Agent.Workspace = workspace
	entry.Agent.Autostart = false
	if err := os.MkdirAll(entry.Address.StateDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(entry.Agent)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(entry.Address.StateDir(), "agent.json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	return home, workspace, entry
}

func configTestDependencies(entry agentstate.RegistryEntry, runtimeState endpoint.Runtime) dependencies {
	deps := defaultDependencies()
	deps.listRegistry = func(string) ([]agentstate.RegistryEntry, error) {
		return []agentstate.RegistryEntry{entry}, nil
	}
	deps.inspectBinding = func(agentstate.RegistryEntry) agentstate.WorkspaceBinding {
		return agentstate.WorkspaceBinding{Kind: agentstate.WorkspaceBound}
	}
	deps.readRuntime = func(agentstate.AgentAddress) (endpoint.Runtime, error) { return runtimeState, nil }
	deps.processAlive = func(int) (bool, error) { return true, nil }
	deps.probe = func(context.Context, endpoint.Runtime) error { return nil }
	deps.acquireMaintenance = func(agentstate.AgentAddress) (maintenanceGuard, error) {
		return noopGuard{}, nil
	}
	return deps
}

func validFleetConfig(model string) []byte {
	return []byte(`models: [local:` + model + `]
providers:
  - id: local
    protocol: openai/chat
    base_url: http://127.0.0.1:12345
    api_key: test-key
    models:
      - id: ` + model + `
`)
}

func testConfigWriter(homeDir, agentID string, content []byte, revision string) error {
	_, err := config.WriteAgentConfigIfRevision(modulecatalog.Inventory(), content, homeDir, agentID, revision, nil)
	var validation *config.AgentConfigValidationError
	if errors.As(err, &validation) {
		return &ConfigValidationError{Err: validation.Err}
	}
	return err
}

func TestConfigPublicationHoldsLifecycleLockBeforeRestart(t *testing.T) {
	home, _, entry := prepareFleetConfigTest(t)
	manager, _, _ := configRestartTestManager(t, home, entry, statusapi.ActivityIdle, "", nil)
	wrote := false
	manager.configWriter = func(gotHome, gotID string, content []byte, revision string) error {
		if gotHome != home || gotID != entry.ID {
			t.Fatalf("publication target=%s/%s", gotHome, gotID)
		}
		guard, err := acquireLifecycleLock(manager.store(), entry.ID)
		if guard != nil {
			_ = guard.Close()
		}
		var conflict *ConflictError
		if !errors.As(err, &conflict) {
			t.Fatalf("publication is outside the lifecycle lock: %v", err)
		}
		if err := testConfigWriter(gotHome, gotID, content, revision); err != nil {
			return err
		}
		wrote = true
		return nil
	}
	restart := manager.deps.requestIdleRestart
	manager.deps.requestIdleRestart = func(ctx context.Context, state endpoint.Runtime) (bool, error) {
		if !wrote {
			t.Fatal("restart preceded atomic configuration publication")
		}
		return restart(ctx, state)
	}
	if _, _, err := manager.UpdateConfig(t.Context(), entry.ID, validFleetConfig("next-model"), configRevision(t, entry)); err != nil {
		t.Fatal(err)
	}
	if !wrote {
		t.Fatal("config writer was not called")
	}
}
