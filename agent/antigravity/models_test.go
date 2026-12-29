//go:build linux || darwin || freebsd || openbsd || netbsd || dragonfly

package antigravity_test

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
	adapter "github.com/zoumo/agent-sdk-go/agent/antigravity"
	native "github.com/zoumo/agent-sdk-go/client/antigravity"
	"github.com/zoumo/agent-sdk-go/internal/testsupport/modelcatalogtest"
	"github.com/zoumo/agent-sdk-go/processenv"
)

const (
	modelProbeResult      = `{"sessionId":"private","models":{"currentModelId":"native/high","availableModels":[{"modelId":"native/high","name":"Native","description":"Native description"},{"modelId":"another-low"}]},"configOptions":[{"type":"select","category":"model","currentValue":"native/high"},{"type":"select","category":"thought_level","currentValue":"deep","options":[{"value":"deep","description":"Native effort"}]}]}`
	mixedModelProbeResult = `{"sessionId":"private","models":{"availableModels":[{"modelId":"partial"},{"modelId":"bad\u0000id"}]}}`
)

func TestAntigravityModelProbeLifecycle(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	core, launches, observed := newModelProbeCore(t, modelProbeResult, `{"sessionId":"private","models":{}}`, mixedModelProbeResult)
	var lister agent.ModelLister = core
	_, err := lister.ListModels(ctx, agent.ListModelsOptions{})
	assertAgentModelProbeError(t, err, agent.ErrorReasonCoreNotStarted)
	require.Empty(t, launches)
	_, err = core.Start(ctx)
	require.NoError(t, err)
	require.Empty(t, launches)

	catalog, err := lister.ListModels(ctx, agent.ListModelsOptions{})
	require.NoError(t, err)
	require.Equal(t, []agent.Model{
		{
			ID: "native/high", Name: "Native", Description: "Native description", IsDefault: true,
			ReasoningEfforts: []agent.ReasoningEffort{{ID: "deep", Description: "Native effort"}}, DefaultReasoningEffort: "deep",
		},
		{ID: "another-low"},
	}, catalog.Models)
	assert.NoError(t, (agent.SessionConfig{Model: catalog.Models[0].ID}).Validate())
	first := nextModelProbe(t, ctx, launches)
	assertProbeReleased(t, first)
	require.FileExists(t, observed+"0.exited")
	catalog.Models[0].ReasoningEfforts[0].ID = "changed"
	catalog.Models[0].Name = "changed"

	_, err = lister.ListModels(ctx, agent.ListModelsOptions{Refresh: true})
	assertAgentModelProbeError(t, err, agent.ErrorReasonListModelsUnavailable)
	second := nextModelProbe(t, ctx, launches)
	assertProbeReleased(t, second)
	require.FileExists(t, observed+"1.exited")
	require.NotEqual(t, first.GeminiDir, second.GeminiDir)
	cached, err := lister.ListModels(ctx, agent.ListModelsOptions{})
	require.NoError(t, err)
	assert.Equal(t, "Native", cached.Models[0].Name)
	assert.Equal(t, "deep", cached.Models[0].ReasoningEfforts[0].ID)
	require.Empty(t, launches)

	modelcatalogtest.CheckRejectedID(t, ctx, core, agent.ListModelsOptions{Refresh: true}, "bad\x00id")
	assertProbeReleased(t, nextModelProbe(t, ctx, launches))
	require.FileExists(t, observed+"2.exited")
	after, err := lister.ListModels(ctx, agent.ListModelsOptions{})
	require.NoError(t, err)
	assert.Equal(t, cached, after)
	require.Empty(t, launches)

	require.NoError(t, core.Stop(ctx))
	_, err = lister.ListModels(ctx, agent.ListModelsOptions{})
	assertAgentModelProbeError(t, err, agent.ErrorReasonCoreStopped)
	require.Empty(t, launches)
}

func TestAntigravityListModelsRetriesNULModelID(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	core, launches, observed := newModelProbeCore(t, mixedModelProbeResult, `{"sessionId":"private","models":{"availableModels":[]}}`)
	_, err := core.Start(ctx)
	require.NoError(t, err)
	modelcatalogtest.CheckRejectedID(t, ctx, core, agent.ListModelsOptions{}, "bad\x00id")
	assertProbeReleased(t, nextModelProbe(t, ctx, launches))
	require.FileExists(t, observed+"0.exited")
	catalog, err := core.ListModels(ctx, agent.ListModelsOptions{})
	require.NoError(t, err)
	assert.Equal(t, []agent.Model{}, catalog.Models)
	if assert.Len(t, launches, 1) {
		assertProbeReleased(t, nextModelProbe(t, ctx, launches))
		require.FileExists(t, observed+"1.exited")
	}
}

func TestAntigravityModelProbeWireResults(t *testing.T) {
	for _, testCase := range []struct {
		name   string
		reply  string
		reason string
		want   []agent.Model
	}{
		{name: "explicit empty", reply: `{"sessionId":"private","models":{"availableModels":[]}}`, want: []agent.Model{}},
		{
			name:  "effort is not correlated by ID suffix",
			reply: `{"sessionId":"private","models":{"currentModelId":"native-high","availableModels":[{"modelId":"native-high"}]},"configOptions":[{"type":"select","category":"model","currentValue":"native"},{"type":"select","category":"thought_level","currentValue":"high","options":[{"value":"high"}]}]}`,
			want:  []agent.Model{{ID: "native-high", IsDefault: true}},
		},
		{name: "omitted model state", reply: `{"sessionId":"private"}`, reason: agent.ErrorReasonListModelsUnavailable},
		{name: "null list", reply: `{"sessionId":"private","models":{"availableModels":null}}`, reason: agent.ErrorReasonListModelsUnavailable},
		{name: "missing ID", reply: `{"sessionId":"private","models":{"availableModels":[{"name":"not an ID"}]}}`, reason: agent.ErrorReasonListModelsUnavailable},
		{name: "no native session method", reply: `{"code":-32601,"message":"method not found"}`, reason: agent.ErrorReasonListModelsUnsupported},
		{name: "native rejection", reply: `{"code":-32000,"message":"cannot create session"}`, reason: agent.ErrorReasonListModelsUnavailable},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			core, launches, observed := newModelProbeCore(t, testCase.reply)
			_, err := core.Start(ctx)
			require.NoError(t, err)
			catalog, err := core.ListModels(ctx, agent.ListModelsOptions{})
			if testCase.reason == "" {
				require.NoError(t, err)
				assert.Equal(t, testCase.want, catalog.Models)
				cached, err := core.ListModels(ctx, agent.ListModelsOptions{})
				require.NoError(t, err)
				assert.Equal(t, catalog, cached)
			} else {
				assertAgentModelProbeError(t, err, testCase.reason)
				assert.Nil(t, catalog.Models)
			}
			assertProbeReleased(t, nextModelProbe(t, ctx, launches))
			require.FileExists(t, observed+"0.exited")
			require.Empty(t, launches)
		})
	}
}

func TestAntigravityModelProbeRejectsConflictingStorageFlags(t *testing.T) {
	for _, args := range [][]string{{"--gemini-dir=other"}, {"-app_data_dir", "other"}, {"--"}} {
		t.Run(args[0], func(t *testing.T) {
			var started atomic.Bool
			core := adapter.New(adapter.Config{
				Launch: &adapter.LaunchOptions{Args: args},
				ClientFactory: func(context.Context, native.ProcessOptions) (*native.Client, error) {
					started.Store(true)
					return nil, errors.New("unexpected launch")
				},
			})
			_, err := core.Start(t.Context())
			require.NoError(t, err)
			_, err = core.ListModels(t.Context(), agent.ListModelsOptions{})
			assertAgentModelProbeError(t, err, agent.ErrorReasonListModelsUnavailable)
			assert.False(t, started.Load())
			require.NoError(t, core.Stop(t.Context()))
		})
	}
}

func TestAntigravityCanceledModelProbeReleasesProcess(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	core, launches, observed := newModelProbeCore(t, "")
	_, err := core.Start(ctx)
	require.NoError(t, err)
	probeCtx, cancelProbe := context.WithCancel(ctx)
	defer cancelProbe()
	result := make(chan error, 1)
	go func() {
		_, err := core.ListModels(probeCtx, agent.ListModelsOptions{})
		result <- err
	}()
	opts := nextModelProbe(t, ctx, launches)
	require.Eventually(t, func() bool {
		_, err := os.Stat(observed + "0.attached")
		return err == nil
	}, 5*time.Second, 10*time.Millisecond)
	assertAgentModelProbeError(t, core.Stop(ctx), agent.ErrorReasonCoreHasOpenSessions)
	cancelProbe()
	select {
	case err := <-result:
		require.ErrorIs(t, err, context.Canceled)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	require.Eventually(t, func() bool { return core.Stop(ctx) == nil }, 5*time.Second, 10*time.Millisecond)
	assertProbeReleased(t, opts)
	require.FileExists(t, observed+"0.exited")
}

func assertAgentModelProbeError(t *testing.T, err error, reason string) {
	t.Helper()
	var typed *agent.Error
	require.ErrorAs(t, err, &typed)
	assert.Equal(t, reason, typed.Reason)
	switch reason {
	case agent.ErrorReasonListModelsUnavailable:
		assert.Equal(t, agent.ErrorUnavailable, typed.Code)
	case agent.ErrorReasonListModelsUnsupported:
		assert.Equal(t, agent.ErrorUnsupported, typed.Code)
	}
}

func nextModelProbe(t *testing.T, ctx context.Context, launches <-chan native.ProcessOptions) native.ProcessOptions {
	t.Helper()
	select {
	case options := <-launches:
		return options
	case <-ctx.Done():
		t.Fatal(ctx.Err())
		return native.ProcessOptions{}
	}
}

func assertProbeReleased(t *testing.T, options native.ProcessOptions) {
	t.Helper()
	assert.NoDirExists(t, filepath.Dir(options.Cwd))
	assert.NoDirExists(t, options.GeminiDir)
}

func newModelProbeCore(t *testing.T, replies ...string) (*adapter.Core, <-chan native.ProcessOptions, string) {
	t.Helper()
	root := t.TempDir()
	source := filepath.Join(root, "live-gemini")
	require.NoError(t, os.MkdirAll(filepath.Join(source, "antigravity-cli"), 0o700))
	require.NoError(t, os.MkdirAll(filepath.Join(source, "config"), 0o700))
	files := map[string]string{
		filepath.Join(source, "antigravity-cli", "settings.json"):    "native settings",
		filepath.Join(source, "config", "config.json"):               "gateway config",
		filepath.Join(source, "antigravity-cli", "history.json"):     "live chat history",
		filepath.Join(source, "antigravity-cli", "oauth_creds.json"): "not a real credential",
		filepath.Join(root, "explicit.json"):                         "explicit settings",
	}
	for path, contents := range files {
		require.NoError(t, os.WriteFile(path, []byte(contents), 0o600))
	}
	t.Cleanup(func() {
		for path, contents := range files {
			data, err := os.ReadFile(path)
			assert.NoError(t, err)
			assert.Equal(t, contents, string(data))
		}
	})

	binary, err := os.Executable()
	require.NoError(t, err)
	command := filepath.Join(root, "fake-agy")
	require.NoError(t, os.WriteFile(command, []byte(`#!/bin/sh
exec "$SDK_AGY_PROBE_BINARY" -test.run='^TestAntigravityModelProbeACPPeer$' -- "$@"
`), 0o700))
	observed := filepath.Join(root, "probe-")
	launches := make(chan native.ProcessOptions, len(replies)+1)
	var started atomic.Int32
	core := adapter.New(adapter.Config{
		Launch: &adapter.LaunchOptions{
			Executable: command, Dir: root, Args: []string{"--settings", "explicit.json"},
			Env: processenv.Complete([]string{"SDK_AGY_PROBE_BINARY=" + binary, "GORACE=atexit_sleep_ms=0"}),
		},
		AuthMethod: "synthetic-auth", GeminiDir: source,
		ClientFactory: func(ctx context.Context, options native.ProcessOptions) (*native.Client, error) {
			launches <- options
			index := int(started.Add(1)) - 1
			if index >= len(replies) {
				return nil, errors.New("unexpected extra probe launch")
			}
			options.Env = options.Env.WithOverrides(
				"SDK_AGY_PROBE_PAYLOAD="+replies[index],
				"SDK_AGY_PROBE_OBSERVED="+observed+strconv.Itoa(index),
			)
			return native.Start(ctx, options)
		},
	})
	t.Cleanup(func() { assert.NoError(t, core.Stop(context.Background())) })
	return core, launches, observed
}

func TestAntigravityModelProbeACPPeer(t *testing.T) {
	if !slices.Contains(os.Args, "acp") {
		return
	}
	observed := os.Getenv("SDK_AGY_PROBE_OBSERVED")
	require.NotEmpty(t, observed)
	dirFlag := slices.Index(os.Args, "--gemini-dir")
	require.GreaterOrEqual(t, dirFlag, 0)
	require.Less(t, dirFlag+1, len(os.Args))
	geminiDir := os.Args[dirFlag+1]
	workspace, err := os.Getwd()
	require.NoError(t, err)
	canonicalHome, err := filepath.EvalSymlinks(geminiDir)
	require.NoError(t, err)
	require.Equal(t, filepath.Dir(workspace), filepath.Dir(canonicalHome))
	require.Contains(t, os.Args, "--sandbox")
	require.Contains(t, os.Args, "--disable-telemetry")
	settingsArg := slices.IndexFunc(os.Args, func(arg string) bool { return strings.HasPrefix(arg, "--settings=") })
	require.NotEqual(t, -1, settingsArg)
	settings := strings.TrimPrefix(os.Args[settingsArg], "--settings=")
	require.Equal(t, filepath.Dir(geminiDir), filepath.Dir(settings))
	for path, expected := range map[string]string{
		settings: "explicit settings",
		filepath.Join(geminiDir, "antigravity-cli", "settings.json"): "native settings",
		filepath.Join(geminiDir, "config", "config.json"):            "gateway config",
	} {
		data, err := os.ReadFile(path)
		require.NoError(t, err)
		require.Equal(t, expected, string(data))
	}
	history := filepath.Join(geminiDir, "antigravity-cli", "history.json")
	require.NoFileExists(t, history)
	require.NoFileExists(t, filepath.Join(geminiDir, "antigravity-cli", "oauth_creds.json"))
	require.NoError(t, os.WriteFile(settings, []byte("native change to scratch settings"), 0o600))

	payload := os.Getenv("SDK_AGY_PROBE_PAYLOAD")
	output := json.NewEncoder(os.Stdout)
	input := bufio.NewScanner(os.Stdin)
	methods := []string{"initialize", "authenticate", "session/new"}
	for _, method := range methods {
		require.True(t, input.Scan())
		var request frame
		require.NoError(t, json.Unmarshal(input.Bytes(), &request))
		require.Equal(t, method, request.Method)
		reply := map[string]any{"jsonrpc": "2.0", "id": request.ID}
		switch method {
		case "initialize":
			reply["result"] = json.RawMessage(`{"protocolVersion":1}`)
		case "authenticate":
			require.JSONEq(t, `{"methodId":"synthetic-auth"}`, string(request.Params))
			reply["result"] = struct{}{}
		case "session/new":
			expected, err := json.Marshal(map[string]any{"cwd": filepath.Join(filepath.Dir(geminiDir), "workspace"), "mcpServers": []any{}})
			require.NoError(t, err)
			require.JSONEq(t, string(expected), string(request.Params))
			require.NoError(t, os.WriteFile(history, []byte("private history"), 0o600))
			require.NoError(t, os.WriteFile(observed+".attached", nil, 0o600))
			if payload == "" {
				continue
			}
			if strings.HasPrefix(payload, `{"code":`) {
				reply["error"] = json.RawMessage(payload)
			} else {
				reply["result"] = json.RawMessage(payload)
			}
		}
		require.NoError(t, output.Encode(reply))
	}
	require.False(t, input.Scan(), "unexpected ACP request: %s", input.Text())
	require.NoError(t, input.Err())
	require.DirExists(t, geminiDir)
	require.NoError(t, os.WriteFile(observed+".exited", nil, 0o600))
	os.Exit(0)
}
