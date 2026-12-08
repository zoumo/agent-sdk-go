//go:build linux || darwin || freebsd || openbsd || netbsd || dragonfly

package antigravity_test

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
	adapter "github.com/zoumo/agent-sdk-go/agent/antigravity"
	native "github.com/zoumo/agent-sdk-go/client/antigravity"
	"github.com/zoumo/agent-sdk-go/processenv"
)

func TestNativeEnvironmentSelectsSessionStore(t *testing.T) {
	root := t.TempDir()
	homeA, homeB := filepath.Join(root, "A"), filepath.Join(root, "B")
	sessionsA := []native.SessionInfo{{SessionID: "shared", Title: "from A"}, {SessionID: "a-only", Title: "only A"}}
	sessionsB := []native.SessionInfo{{SessionID: "shared", Title: "from B"}, {SessionID: "b-only", Title: "only B"}}
	for home, sessions := range map[string][]native.SessionInfo{homeA: sessionsA, homeB: sessionsB} {
		require.NoError(t, os.Mkdir(home, 0o700))
		store, err := json.Marshal(sessions)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(filepath.Join(home, "sessions.json"), store, 0o600))
	}

	t.Setenv("HOME", homeA)
	t.Setenv("SDK_AGY_TEST_HOST_ONLY", "present")
	testBinary, err := os.Executable()
	require.NoError(t, err)
	command := filepath.Join(root, "fake-agy")
	require.NoError(t, os.WriteFile(command, []byte(`#!/bin/sh
exec "$SDK_AGY_TEST_BINARY" -test.run='^TestEnvironmentACPPeer$' -- "$@"
`), 0o700))
	baseEnv := []string{"SDK_AGY_TEST_BINARY=" + testBinary, "GORACE=atexit_sleep_ms=0"}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	source := filepath.Join(t.TempDir(), "environment")
	require.NoError(t, os.WriteFile(source, []byte("HOME='"+homeB+"'\n"), 0o600))
	declaration := processenv.Declaration{EnvFrom: []processenv.ImportSource{{FileRef: &processenv.FileRef{Path: source}}}}

	t.Run("native discovery", func(t *testing.T) {
		for _, testCase := range []struct {
			name        string
			env         []string
			replaceEnv  bool
			environment processenv.Declaration
			want        []native.SessionInfo
		}{
			{name: "inherited A", env: baseEnv, want: sessionsA},
			{name: "isolated B", env: append(slices.Clone(baseEnv), "SDK_AGY_TEST_ISOLATED=1"), replaceEnv: true, environment: declaration, want: sessionsB},
		} {
			t.Run(testCase.name, func(t *testing.T) {
				client, err := native.Start(ctx, native.ProcessOptions{
					Command: command, Cwd: root, GeminiDir: root, Env: testCase.env, ReplaceEnv: testCase.replaceEnv, Environment: testCase.environment,
				})
				require.NoError(t, err)
				t.Cleanup(func() { assert.NoError(t, client.Close()) })
				_, err = client.Initialize(ctx, nil)
				require.NoError(t, err)
				list, err := client.ListSessions(ctx, native.ListSessionsOptions{Cwd: root})
				require.NoError(t, err)
				assert.Equal(t, testCase.want, list.Sessions)
			})
		}
	})

	coreEnv := append(slices.Clone(baseEnv), "HOME="+homeB, "SDK_AGY_TEST_ISOLATED=1")
	core := adapter.New(adapter.Config{
		Command: command, GeminiDir: root, Env: coreEnv, ReplaceEnv: true,
		Environment: processenv.Declaration{Env: []processenv.NamedValue{
			processenv.Literal("HOME", homeA),
			processenv.Literal("SDK_AGY_TEST_EMPTY", "declared"),
		}},
	})
	coreEnv[len(coreEnv)-1] = "SDK_AGY_TEST_ISOLATED=0"
	_, err = core.Start(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, core.Stop(context.WithoutCancel(t.Context()))) })

	t.Run("open uses the Core environment snapshot", func(t *testing.T) {
		session, err := core.Open(ctx, agent.OpenOptions{Cwd: root})
		require.NoError(t, err)
		assert.Equal(t, "opened-A", session.ID())
		require.NoError(t, session.Close(ctx))
	})

	t.Run("resume and history use the operation environment", func(t *testing.T) {
		overlay := map[string]string{"HOME": homeB, "SDK_AGY_TEST_REQUIRE_EMPTY": "1", "SDK_AGY_TEST_EMPTY": ""}
		opened, err := core.Open(ctx, agent.OpenOptions{Cwd: root, ProcessEnv: overlay})
		require.NoError(t, err)
		assert.Equal(t, "opened-B", opened.ID())
		require.NoError(t, opened.Close(ctx))

		resume := agent.ResumeOptions{OpenOptions: agent.OpenOptions{Cwd: root, ProcessEnv: overlay}, SessionID: "b-only"}
		session, err := core.Resume(ctx, resume)
		require.NoError(t, err)
		assert.Equal(t, "b-only", session.ID())
		require.NoError(t, session.Close(ctx))

		historyOptions := agent.MainHistoryOptions{Cwd: root, ProcessEnv: overlay, SessionID: "shared"}
		history, err := core.ReadMainHistory(ctx, historyOptions)
		require.NoError(t, err)
		assert.Equal(t, "shared", history.SessionID)
		assert.Equal(t, []agent.HistoryMessage{historyText(agent.HistoryRoleAssistant, "from B")}, history.Messages)

		resume.SessionID = "a-only"
		session, err = core.Resume(ctx, resume)
		assert.Equal(t, agent.ErrorNativeRejected, agent.CodeOf(err))
		assert.Nil(t, session)

		historyOptions.SessionID = "a-only"
		history, err = core.ReadMainHistory(ctx, historyOptions)
		assert.Equal(t, agent.ErrorNativeRejected, agent.CodeOf(err))
		assert.Empty(t, history)
	})
}

func TestEnvironmentACPPeer(t *testing.T) {
	if !slices.Contains(os.Args, "acp") {
		return
	}
	isolated := os.Getenv("SDK_AGY_TEST_ISOLATED") == "1"
	_, inherited := os.LookupEnv("SDK_AGY_TEST_HOST_ONLY")
	require.NotEqual(t, isolated, inherited)
	if os.Getenv("SDK_AGY_TEST_REQUIRE_EMPTY") == "1" {
		value, set := os.LookupEnv("SDK_AGY_TEST_EMPTY")
		require.True(t, set)
		require.Empty(t, value)
	}

	dirFlag := slices.Index(os.Args, "--gemini-dir")
	require.GreaterOrEqual(t, dirFlag, 0)
	require.Less(t, dirFlag+1, len(os.Args))
	home := os.Getenv("HOME")
	require.Equal(t, os.Args[dirFlag+1], filepath.Dir(home))
	require.Contains(t, []string{"A", "B"}, filepath.Base(home))
	data, err := os.ReadFile(filepath.Join(home, "sessions.json"))
	require.NoError(t, err)
	var sessions []native.SessionInfo
	require.NoError(t, json.Unmarshal(data, &sessions))

	output := json.NewEncoder(os.Stdout)
	input := bufio.NewScanner(os.Stdin)
	for input.Scan() {
		var request frame
		require.NoError(t, json.Unmarshal(input.Bytes(), &request))
		reply := map[string]any{"jsonrpc": "2.0", "id": request.ID}
		switch request.Method {
		case "initialize":
			reply["result"] = map[string]any{"protocolVersion": 1, "agentCapabilities": map[string]any{
				"loadSession": true, "sessionCapabilities": map[string]any{"list": struct{}{}},
			}}
		case "session/new":
			reply["result"] = map[string]string{"sessionId": "opened-" + filepath.Base(home)}
		case "session/list":
			reply["result"] = map[string]any{"sessions": sessions}
		case "session/resume", "session/load":
			var params struct {
				SessionID string `json:"sessionId"`
			}
			require.NoError(t, json.Unmarshal(request.Params, &params))
			index := slices.IndexFunc(sessions, func(info native.SessionInfo) bool { return info.SessionID == params.SessionID })
			if index < 0 {
				reply["error"] = map[string]any{"code": -32602, "message": "session not found"}
				break
			}
			if request.Method == "session/load" {
				require.NoError(t, output.Encode(map[string]any{
					"jsonrpc": "2.0", "method": "session/update",
					"params": map[string]any{"sessionId": params.SessionID, "update": map[string]any{
						"sessionUpdate": "agent_message_chunk",
						"content":       map[string]string{"type": "text", "text": sessions[index].Title},
					}},
				}))
			}
			reply["result"] = map[string]string{"sessionId": params.SessionID}
		default:
			t.Fatalf("unexpected method %q", request.Method)
		}
		require.NoError(t, output.Encode(reply))
	}
	require.NoError(t, input.Err())
	os.Exit(0)
}
