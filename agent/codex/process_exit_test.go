package agentcodex_test

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
	agentcodex "github.com/zoumo/agent-sdk-go/agent/codex"
	"github.com/zoumo/agent-sdk-go/client/codex"
	"github.com/zoumo/agent-sdk-go/processenv"
)

func TestCodexCoreSharedProcessRetainsFinalOutput(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	provider := startOwnedCodexCore(t, ctx)
	process, ok := provider.LocalProcess()
	require.True(t, ok)
	first, err := provider.Open(ctx, agent.OpenOptions{Cwd: t.TempDir()})
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, first.Close(context.Background())) })
	second, err := provider.Open(ctx, agent.OpenOptions{Cwd: t.TempDir()})
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, second.Close(context.Background())) })
	require.NotEqual(t, first.ID(), second.ID())
	streams := make([]agent.EventStream, 0, 2)
	for _, session := range []agent.Session{first, second} {
		stream, err := session.Events()
		require.NoError(t, err)
		streams = append(streams, stream)
	}
	require.Error(t, provider.Stop(ctx), "open sessions must still prevent Core stop")

	client, err := provider.NativeClient()
	require.NoError(t, err)
	require.NoError(t, client.Call(ctx, "synthetic/finalExit", nil, nil))
	exit, err := process.WaitExit(ctx)
	require.NoError(t, err)
	assert.False(t, exit.Expected, "rejected Stop must not mark exit expected")
	assert.NoError(t, exit.WaitErr)
	require.NoError(t, process.WaitRelease(ctx))
	for index, session := range []agent.Session{first, second} {
		select {
		case <-session.Done():
		case <-ctx.Done():
			require.FailNow(t, "shared process exit did not settle the Session")
		}
		event, err := streams[index].Next(ctx)
		require.NoError(t, err)
		assert.Equal(t, agent.EventAgentMessage, event.Type())
		assert.Equal(t, session.ID(), event.SessionID)
		assert.Equal(t, "final-"+session.ID(), event.ItemID)
		_, err = streams[index].Next(ctx)
		require.Error(t, err)
		assert.Same(t, session.Err(), err)
	}
	require.NoError(t, provider.Stop(ctx))
	late, ok := provider.LocalProcess()
	require.True(t, ok)
	again, err := late.WaitExit(ctx)
	require.NoError(t, err)
	assert.Equal(t, exit, again)
}

func TestCodexCoreProcessExitWithoutLiveSessions(t *testing.T) {
	for _, test := range []struct {
		name       string
		hadSession bool
	}{
		{name: "no session"},
		{name: "after session close", hadSession: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			provider := startOwnedCodexCore(t, ctx)
			process, ok := provider.LocalProcess()
			require.True(t, ok)
			if test.hadSession {
				session, err := provider.Open(ctx, agent.OpenOptions{Cwd: t.TempDir()})
				require.NoError(t, err)
				t.Cleanup(func() { assert.NoError(t, session.Close(context.Background())) })
				require.NoError(t, session.Close(ctx))
			}
			client, err := provider.NativeClient()
			require.NoError(t, err)
			triggerDone := make(chan error, 1)
			go func() { triggerDone <- client.Call(ctx, "synthetic/finalExit", nil, nil) }()
			exit, err := process.WaitExit(ctx)
			require.NoError(t, err)
			require.NoError(t, <-triggerDone)
			assert.False(t, exit.Expected)
			assert.NoError(t, exit.WaitErr)
			require.NoError(t, process.WaitRelease(ctx))
			require.NoError(t, provider.Stop(ctx))
		})
	}
}

func TestCodexCoreStopMarksProcessExitExpected(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	provider := startOwnedCodexCore(t, ctx)
	require.NoError(t, provider.Stop(ctx))
	process, ok := provider.LocalProcess()
	require.True(t, ok)
	exit, err := process.WaitExit(ctx)
	require.NoError(t, err)
	assert.True(t, exit.Expected)
	assert.NoError(t, exit.WaitErr)
	require.NoError(t, process.WaitRelease(ctx))
}

func startOwnedCodexCore(t *testing.T, ctx context.Context) *agentcodex.Core {
	t.Helper()
	executable, err := os.Executable()
	require.NoError(t, err)
	env := (processenv.Declaration{}).WithOverrides(
		"CODEX_CORE_EXIT_TEST_PEER=1",
		"GORACE=atexit_sleep_ms=0",
	)
	provider := agentcodex.New(agentcodex.Config{Stdio: codex.StdioOptions{
		Executable: executable,
		Args:       []string{"-test.run=^TestOwnedCodexCoreExitPeer$"},
		Env:        env,
	}})
	t.Cleanup(func() { assert.NoError(t, provider.Stop(context.Background())) })
	process, ok := provider.LocalProcess()
	require.False(t, ok)
	require.Nil(t, process)
	_, err = provider.Start(ctx)
	require.NoError(t, err)
	return provider
}

func TestOwnedCodexCoreExitPeer(t *testing.T) {
	if os.Getenv("CODEX_CORE_EXIT_TEST_PEER") != "1" {
		return
	}
	var threads []string
	scanner := bufio.NewScanner(os.Stdin)
	for scanner.Scan() {
		var request struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		require.NoError(t, json.Unmarshal(scanner.Bytes(), &request))
		var result string
		switch request.Method {
		case "initialize":
			result = `{"userAgent":"synthetic","codexHome":"/synthetic","platformFamily":"unix","platformOs":"linux"}`
		case "initialized":
			continue
		case "config/read":
			result = configuredCodexFeature
		case "thread/start":
			thread := "thread-" + strconv.Itoa(len(threads)+1)
			threads = append(threads, thread)
			result = strings.ReplaceAll(codexThreadStartResult(thread), "\n", "")
		case "thread/unsubscribe":
			result = `{"status":"unsubscribed"}`
		case "synthetic/finalExit":
			for _, thread := range threads {
				_, err := fmt.Fprintf(os.Stdout, `{"method":"item/completed","params":{"threadId":%q,"turnId":"turn","completedAtMs":1,"item":{"type":"agentMessage","id":%q,"text":"final"}}}`+"\n", thread, "final-"+thread)
				require.NoError(t, err)
			}
			_, err := fmt.Fprintf(os.Stdout, `{"id":%s,"result":null}`+"\n", request.ID)
			require.NoError(t, err)
			os.Exit(0)
		default:
			t.Fatalf("unexpected method %q", request.Method)
		}
		_, err := fmt.Fprintf(os.Stdout, `{"id":%s,"result":%s}`+"\n", request.ID, result)
		require.NoError(t, err)
	}
	require.NoError(t, scanner.Err())
	os.Exit(0)
}
