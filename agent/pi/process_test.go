package agentpi_test

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
	agentpi "github.com/zoumo/agent-sdk-go/agent/pi"
	"github.com/zoumo/agent-sdk-go/processenv"
)

func TestPiProcessExitKeepsSiblingAndCoreAvailable(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	executable, err := os.Executable()
	require.NoError(t, err)
	core := agentpi.New(agentpi.Config{
		Launch:                 &agentpi.LaunchOptions{Executable: executable, Args: []string{"-test.run=^TestPiRPCPeer$", "--"}, Env: processenv.Declaration{}.WithOverrides("SDK_PI_PEER=1", "GORACE=atexit_sleep_ms=0")},
		DisableContextSampling: true,
	})
	_, err = core.Start(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { _ = core.Stop(context.Background()) })
	open := func(id string) agent.Session {
		session, err := core.Open(ctx, agent.OpenOptions{Cwd: t.TempDir(), ProcessEnv: map[string]string{"SDK_PI_PEER_SESSION_ID": id}})
		require.NoError(t, err)
		t.Cleanup(func() { _ = session.Close(context.Background()) })
		return session
	}
	failed, healthy := open("failed"), open("healthy")
	process, ok := failed.(agent.LocalProcessOwner).LocalProcess()
	require.True(t, ok)
	_, err = failed.StartOrSteer(ctx, agent.Input{Content: []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: "exit peer"}}}})
	require.Error(t, err)
	cause := failed.Wait(ctx)
	require.Error(t, cause)
	require.Same(t, cause, failed.Wait(ctx))
	exit, err := process.WaitExit(ctx)
	require.NoError(t, err)
	require.False(t, exit.Expected)
	require.NoError(t, process.WaitRelease(ctx))
	probe, cancelProbe := context.WithCancel(ctx)
	cancelProbe()
	require.ErrorIs(t, healthy.Wait(probe), context.Canceled)
	_, err = healthy.StartOrSteer(ctx, agent.Input{Content: []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: "hello"}}}})
	require.NoError(t, err)
	require.NoError(t, healthy.Close(ctx))
	require.NoError(t, healthy.Wait(ctx))
	require.ErrorIs(t, core.Wait(probe), context.Canceled)
	require.NoError(t, core.Stop(ctx))
	require.NoError(t, core.Wait(ctx))
}

func TestPiUnifiedProcessReleasePreservesCleanupFailure(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	root := t.TempDir()
	t.Setenv("TMPDIR", root)
	t.Setenv("TMP", root)
	executable, err := os.Executable()
	require.NoError(t, err)
	core := agentpi.New(agentpi.Config{
		Launch:                 &agentpi.LaunchOptions{Executable: executable, Args: []string{"-test.run=^TestPiRPCPeer$", "--"}, Env: processenv.Declaration{}.WithOverrides("SDK_PI_PEER=1", "GORACE=atexit_sleep_ms=0")},
		DisableContextSampling: true,
	})
	_, err = core.Start(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { _ = core.Stop(context.Background()) })
	session, err := core.Open(ctx, agent.OpenOptions{Cwd: t.TempDir(), AdditionalSystemPrompt: "synthetic"})
	require.NoError(t, err)
	t.Cleanup(func() { _ = session.Close(context.Background()) })
	owner, ok := session.(agent.LocalProcessOwner)
	require.True(t, ok)
	process, ok := owner.LocalProcess()
	require.True(t, ok)

	paths, err := filepath.Glob(filepath.Join(root, "pi-system-prompt-*"))
	require.NoError(t, err)
	require.Len(t, paths, 1)
	path := paths[0]
	require.NoError(t, os.Remove(path))
	require.NoError(t, os.Mkdir(path, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(path, "hold"), nil, 0o600))

	var cleanupErr *os.PathError
	require.ErrorAs(t, session.Close(ctx), &cleanupErr)
	exit, err := process.WaitExit(ctx)
	require.NoError(t, err)
	assert.True(t, exit.Expected)
	assert.NoError(t, exit.WaitErr)
	released := process.WaitRelease(ctx)
	require.ErrorIs(t, released, cleanupErr)
	assert.Same(t, released, process.WaitRelease(ctx))
}

func TestPiFrameLifetime(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	executable, err := os.Executable()
	require.NoError(t, err)
	core := agentpi.New(agentpi.Config{
		Launch:                 &agentpi.LaunchOptions{Executable: executable, Args: []string{"-test.run=^TestPiRPCPeer$", "--"}, Env: processenv.Declaration{}.WithOverrides("SDK_PI_PEER=1", "GORACE=atexit_sleep_ms=0")},
		DisableContextSampling: true,
	})
	_, err = core.Start(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { _ = core.Stop(context.Background()) })
	session, err := core.Open(ctx, agent.OpenOptions{Cwd: t.TempDir()})
	require.NoError(t, err)
	t.Cleanup(func() { _ = session.Close(context.Background()) })
	process, ok := session.(agent.LocalProcessOwner).LocalProcess()
	require.True(t, ok)
	stream, err := session.Events()
	require.NoError(t, err)
	_, err = session.StartOrSteer(ctx, agent.Input{Content: []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: "retain frames"}}}})
	require.NoError(t, err)
	next := func() agent.Event {
		t.Helper()
		event, readErr := stream.Next(ctx)
		require.NoError(t, readErr)
		return event
	}
	require.IsType(t, agent.StateUpdatePayload{}, next().Payload)
	require.IsType(t, agent.NativeEventPayload{}, next().Payload)
	require.Equal(t, agent.NativeEventPayload{Reason: agent.NativeEventUnsupported}, next().Payload)
	first := next().Payload.(agent.MessageChunk)
	require.Equal(t, agent.NativeEventPayload{Reason: agent.NativeEventUnsupported}, next().Payload)
	second := next().Payload.(agent.MessageChunk)
	malformed := next().Native
	var results []json.RawMessage
	for range 3 {
		payload := next().Payload.(agent.ToolResultPayload)
		require.NotNil(t, payload.RawOutput)
		results = append(results, (*payload.RawOutput).(json.RawMessage))
	}
	require.IsType(t, agent.StateUpdatePayload{}, next().Payload)
	require.NoError(t, session.Close(ctx))
	exit, err := process.WaitExit(ctx)
	require.NoError(t, err)
	require.True(t, exit.Expected)
	require.NoError(t, exit.WaitErr)
	require.NoError(t, process.WaitRelease(ctx))
	_, err = stream.Next(ctx)
	require.ErrorIs(t, err, io.EOF)

	assert.Equal(t, first.MessageID, second.MessageID)
	assert.Equal(t, "first second", first.Content[0].Text.Text+second.Content[0].Text.Text)
	assert.Equal(t, json.RawMessage(`{"type":"message_update","assistantMessageEvent":{"type":"text_delta","delta":42}}`), malformed.Raw) //nolint:testifylint // Exact wire bytes include spacing and field order.
	for i, fill := range []string{"a", "b", "c"} {
		assert.Equal(t, `{ "future":1e2, "text":"`+strings.Repeat(fill, 8192)+`" }`, string(results[i]))
		results[i][0] = '!'
	}
}
