package agentclaude_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
	agentclaude "github.com/zoumo/agent-sdk-go/agent/claude"
	"github.com/zoumo/agent-sdk-go/internal/testsupport/modelcatalogtest"
	"github.com/zoumo/agent-sdk-go/processenv"
)

const claudeModelPeerEnv = "AGENT_SDK_TEST_CLAUDE_MODEL_PEER"

func TestListModelsLifecycleAndCache(t *testing.T) {
	ctx := t.Context()
	core, directory := newClaudeModelPeer(t)
	var lister agent.ModelLister = core
	_, err := lister.ListModels(ctx, agent.ListModelsOptions{})
	requireModelListError(t, err, agent.ErrorFailedPrecondition, agent.ErrorReasonCoreNotStarted)
	require.NoFileExists(t, filepath.Join(directory, "probes"))

	_, err = core.Start(ctx)
	require.NoError(t, err)
	require.NoFileExists(t, filepath.Join(directory, "probes"))

	setModelPeerScenario(t, directory, "models")
	expected := agent.ModelCatalog{Models: []agent.Model{
		{ID: "default", Name: "Default (recommended)", Description: "Native default", IsDefault: true},
		{ID: "org/custom[1m]", Name: "Native custom", ReasoningEfforts: []agent.ReasoningEffort{{ID: "high"}, {ID: "native-extra"}}},
	}}
	catalog, err := lister.ListModels(ctx, agent.ListModelsOptions{})
	require.NoError(t, err)
	require.Equal(t, expected, catalog)
	assert.NoError(t, (agent.SessionConfig{Model: catalog.Models[1].ID}).Validate())
	catalog.Models[1].ReasoningEfforts[0].ID = "mutated"

	setModelPeerScenario(t, directory, "abnormal-exit")
	catalog, err = lister.ListModels(ctx, agent.ListModelsOptions{})
	require.NoError(t, err)
	require.Equal(t, expected, catalog)
	requireProbeCount(t, directory, 1)
	_, err = lister.ListModels(ctx, agent.ListModelsOptions{Refresh: true})
	requireModelListError(t, err, agent.ErrorUnavailable, agent.ErrorReasonListModelsUnavailable)
	catalog, err = lister.ListModels(ctx, agent.ListModelsOptions{})
	require.NoError(t, err)
	require.Equal(t, expected, catalog)
	requireProbeCount(t, directory, 2)

	setModelPeerScenario(t, directory, "model-with-nul")
	modelcatalogtest.CheckRejectedID(t, ctx, core, agent.ListModelsOptions{Refresh: true}, "bad\x00id")
	catalog, err = lister.ListModels(ctx, agent.ListModelsOptions{})
	require.NoError(t, err)
	assert.Equal(t, expected, catalog)

	setModelPeerScenario(t, directory, "empty")
	catalog, err = lister.ListModels(ctx, agent.ListModelsOptions{Refresh: true})
	require.NoError(t, err)
	require.NotNil(t, catalog.Models)
	require.Empty(t, catalog.Models)
	setModelPeerScenario(t, directory, "unsupported")
	catalog, err = lister.ListModels(ctx, agent.ListModelsOptions{})
	require.NoError(t, err)
	require.NotNil(t, catalog.Models)
	require.Empty(t, catalog.Models)
	requireProbeCount(t, directory, 4)
	require.NoError(t, core.Stop(ctx))
	_, err = lister.ListModels(ctx, agent.ListModelsOptions{})
	requireModelListError(t, err, agent.ErrorClosed, agent.ErrorReasonCoreStopped)
}

func TestListModelsRetriesNULModelID(t *testing.T) {
	ctx := t.Context()
	core, directory := newClaudeModelPeer(t)
	_, err := core.Start(ctx)
	require.NoError(t, err)
	setModelPeerScenario(t, directory, "model-with-nul")
	modelcatalogtest.CheckRejectedID(t, ctx, core, agent.ListModelsOptions{}, "bad\x00id")
	setModelPeerScenario(t, directory, "empty")
	catalog, err := core.ListModels(ctx, agent.ListModelsOptions{})
	require.NoError(t, err)
	assert.Equal(t, []agent.Model{}, catalog.Models)
	requireProbeCount(t, directory, 2)
}

func TestListModelsProbeFailures(t *testing.T) {
	for _, scenario := range []struct {
		name   string
		code   agent.ErrorCode
		reason string
	}{
		{"unsupported", agent.ErrorUnsupported, agent.ErrorReasonListModelsUnsupported},
		{"rejected", agent.ErrorUnavailable, agent.ErrorReasonListModelsUnavailable},
		{"missing-models", agent.ErrorUnavailable, agent.ErrorReasonListModelsUnavailable},
		{"null-models", agent.ErrorUnavailable, agent.ErrorReasonListModelsUnavailable},
		{"wrong-models-key", agent.ErrorUnavailable, agent.ErrorReasonListModelsUnavailable},
		{"wrong-id", agent.ErrorUnavailable, agent.ErrorReasonListModelsUnavailable},
		{"abnormal-exit", agent.ErrorUnavailable, agent.ErrorReasonListModelsUnavailable},
		{"oversized", agent.ErrorUnavailable, agent.ErrorReasonListModelsUnavailable},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			core, directory := newClaudeModelPeer(t)
			_, err := core.Start(t.Context())
			require.NoError(t, err)
			setModelPeerScenario(t, directory, scenario.name)
			_, err = core.ListModels(t.Context(), agent.ListModelsOptions{})
			requireModelListError(t, err, scenario.code, scenario.reason)
			setModelPeerScenario(t, directory, "empty")
			catalog, err := core.ListModels(t.Context(), agent.ListModelsOptions{})
			require.NoError(t, err)
			require.NotNil(t, catalog.Models)
			require.Empty(t, catalog.Models)
			requireProbeCount(t, directory, 2)
		})
	}
}

func TestListModelsCancellationReleasesProbe(t *testing.T) {
	core, directory := newClaudeModelPeer(t)
	_, err := core.Start(t.Context())
	require.NoError(t, err)
	setModelPeerScenario(t, directory, "hang")

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	result := make(chan error, 1)
	go func() {
		_, err := core.ListModels(ctx, agent.ListModelsOptions{})
		result <- err
	}()
	require.EventuallyWithT(t, func(collect *assert.CollectT) {
		assert.FileExists(collect, filepath.Join(directory, "waiting"))
	}, 5*time.Second, 10*time.Millisecond)
	requireModelListError(t, core.Stop(t.Context()), agent.ErrorFailedPrecondition, agent.ErrorReasonCoreHasOpenSessions)
	cancel()
	select {
	case err := <-result:
		require.Equal(t, context.Canceled, err)
	case <-time.After(3 * time.Second):
		t.Fatal("canceled model listing did not return")
	}

	require.EventuallyWithT(t, func(collect *assert.CollectT) {
		assert.NoError(collect, core.Stop(t.Context()))
	}, 3*time.Second, 10*time.Millisecond)
	if runtime.GOOS == "darwin" || runtime.GOOS == "linux" {
		data, err := os.ReadFile(filepath.Join(directory, "waiting"))
		require.NoError(t, err)
		pid, err := strconv.Atoi(string(data))
		require.NoError(t, err)
		process, err := os.FindProcess(pid)
		require.NoError(t, err)
		require.ErrorIs(t, process.Kill(), os.ErrProcessDone)
	}
	requireProbeCount(t, directory, 1)
}

func TestListModelsRefusesSessionArguments(t *testing.T) {
	core, directory := newClaudeModelPeer(t, "--resume", "existing-session")
	_, err := core.Start(t.Context())
	require.NoError(t, err)
	_, err = core.ListModels(t.Context(), agent.ListModelsOptions{})
	requireModelListError(t, err, agent.ErrorUnavailable, agent.ErrorReasonListModelsUnavailable)
	require.NoFileExists(t, filepath.Join(directory, "probes"))
}

func newClaudeModelPeer(t *testing.T, args ...string) (*agentclaude.Core, string) {
	t.Helper()
	executable, err := os.Executable()
	require.NoError(t, err)
	directory := t.TempDir()
	core := agentclaude.New(agentclaude.Config{
		Launch: &agentclaude.LaunchOptions{
			Executable: executable, Args: args, Dir: directory,
			Env: (processenv.Declaration{}).WithOverrides(claudeModelPeerEnv + "=" + directory),
		},
		InitializeTimeout: 15 * time.Second,
	})
	t.Cleanup(func() { assert.NoError(t, core.Stop(context.Background())) })
	return core, directory
}

func setModelPeerScenario(t *testing.T, directory, scenario string) {
	t.Helper()
	require.NoError(t, os.WriteFile(filepath.Join(directory, "scenario"), []byte(scenario), 0o600))
}

func requireProbeCount(t *testing.T, directory string, count int) {
	t.Helper()
	probes, err := os.ReadFile(filepath.Join(directory, "probes"))
	require.NoError(t, err)
	require.Len(t, probes, count)
}

func requireModelListError(t *testing.T, err error, code agent.ErrorCode, reason string) {
	t.Helper()
	var native *agent.Error
	require.ErrorAs(t, err, &native)
	require.Equal(t, code, native.Code)
	require.Equal(t, reason, native.Reason)
}

func runClaudeModelPeer(directory string) int {
	expectedArgs := []string{
		"-p", "--input-format", "stream-json", "--output-format", "stream-json", "--verbose",
		"--no-session-persistence", "--strict-mcp-config", "--settings", `{"disableAllHooks":true}`,
	}
	info, err := os.Stat(directory)
	if err != nil {
		return 80
	}
	cwd, err := os.Stat(".")
	if err != nil || !os.SameFile(info, cwd) || !slices.Equal(os.Args[1:], expectedArgs) {
		return 81
	}
	frame, err := io.ReadAll(os.Stdin)
	if err != nil {
		return 82
	}
	var request struct {
		RequestID string            `json:"request_id"`
		Type      string            `json:"type"`
		Request   map[string]string `json:"request"`
	}
	if err := json.Unmarshal(frame, &request); err != nil || request.RequestID == "" ||
		request.Type != "control_request" || len(request.Request) != 1 || request.Request["subtype"] != "list_models" {
		return 83
	}
	log, err := os.OpenFile("probes", os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return 84
	}
	_, writeErr := log.WriteString(".")
	if closeErr := log.Close(); writeErr != nil || closeErr != nil {
		return 85
	}
	scenario, err := os.ReadFile("scenario")
	if err != nil {
		return 86
	}
	payload := `{"models":[]}`
	exitCode := 0
	switch string(scenario) {
	case "hang":
		if err := os.WriteFile("waiting", []byte(strconv.Itoa(os.Getpid())), 0o600); err != nil {
			return 87
		}
		time.Sleep(time.Minute)
		return 88
	case "unsupported":
		fmt.Printf("{\"type\":\"control_response\",\"response\":{\"request_id\":%q,\"subtype\":\"error\",\"error\":\"Unsupported control request subtype: list_models\"}}\n", request.RequestID)
		return 0
	case "rejected":
		fmt.Printf("{\"type\":\"control_response\",\"response\":{\"request_id\":%q,\"subtype\":\"error\",\"error\":\"account catalog unavailable\"}}\n", request.RequestID)
		return 0
	case "missing-models":
		payload = `{}`
	case "null-models":
		payload = `{"models":null}`
	case "wrong-models-key":
		payload = `{"Models":[]}`
	case "abnormal-exit":
		exitCode = 42
	case "wrong-id":
		request.RequestID += "-unrelated"
	case "oversized":
		fmt.Print(string(make([]byte, 5<<20)))
	case "models":
		fmt.Print(`{"type":"control_response","response":{"request_id":"unrelated","subtype":"success","response":{}}}` + "\n")
		payload = `{"models":[
			{"value":"default","resolvedModel":"native-revision","displayName":"Default (recommended)","description":"Native default"},
			{"value":"org/custom[1m]","resolvedModel":"custom","displayName":"Native custom","supportsEffort":true,"supportedEffortLevels":["high","native-extra"]},
			{"value":"disabled\u0000id","disabled":true}
		]}`
	case "model-with-nul":
		payload = `{"models":[{"value":"partial"},{"value":"bad\u0000id"}]}`
	case "empty":
	default:
		return 89
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, []byte(payload)); err != nil {
		return 90
	}
	fmt.Print(`{"type":"system","subtype":"init"}` + "\n")
	fmt.Printf("{\"type\":\"control_response\",\"response\":{\"request_id\":%q,\"subtype\":\"success\",\"response\":%s}}\n", request.RequestID, compact.Bytes())
	return exitCode
}
