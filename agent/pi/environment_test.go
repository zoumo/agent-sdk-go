package agentpi_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
	agentpi "github.com/zoumo/agent-sdk-go/agent/pi"
	"github.com/zoumo/agent-sdk-go/processenv"
)

func TestPiNativeEnvironmentSelectsLaunchAndHistory(t *testing.T) {
	const id = "01-test"
	const onlyHost = "only-host"
	cwd, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	hostHome, hostHistory, selectedHome := t.TempDir(), t.TempDir(), t.TempDir()
	selectedAgent := filepath.Join(selectedHome, ".pi", "agent")
	selectedHistory := filepath.Join(selectedHome, "from-native-settings")
	require.NoError(t, os.MkdirAll(selectedAgent, 0o700))
	require.NoError(t, os.Mkdir(selectedHistory, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(selectedAgent, "settings.json"), []byte(`{"sessionDir":"~/from-native-settings"}`), 0o600))

	hostKey := "HOME"
	if runtime.GOOS == "windows" {
		hostKey = "USERPROFILE"
	}
	t.Setenv(hostKey, hostHome)
	t.Setenv("PI_CODING_AGENT_SESSION_DIR", hostHistory)
	t.Setenv("PI_CODING_AGENT_DIR", t.TempDir())
	t.Setenv("SDK_PI_ONLY_IN_HOST", "inherited")
	t.Setenv("SDK_PI_VALUE", "host")
	writeHistory := func(dir, sessionID, content string) string {
		file := filepath.Join(dir, sessionID+".jsonl")
		data := fmt.Appendf(nil, `{"type":"session","id":%q,"cwd":%q}`+"\n"+`{"type":"message","id":"first","parentId":null,"message":{"role":"user","content":%q}}`+"\n", sessionID, cwd, content)
		require.NoError(t, os.WriteFile(file, data, 0o600))
		return file
	}
	writeHistory(hostHistory, id, "host")
	writeHistory(hostHistory, onlyHost, "host")
	file := writeHistory(selectedHistory, id, "selected")
	source := filepath.Join(t.TempDir(), "environment")
	require.NoError(t, os.WriteFile(source, []byte("PROVIDER_HISTORY='"+hostHistory+"'\n"), 0o600))

	for _, replace := range []bool{false, true} {
		t.Run(fmt.Sprintf("replace environment %t", replace), func(t *testing.T) {
			exe, err := os.Executable()
			require.NoError(t, err)
			marker := filepath.Join(t.TempDir(), "launched")
			env := []string{
				"SDK_PI_PEER=1", "SDK_PI_LAUNCH_MARKER=" + marker,
				"PI_CODING_AGENT_DIR=" + selectedAgent, "GORACE=atexit_sleep_ms=0",
			}
			if replace {
				env = append(env, "PATH="+filepath.Dir(exe))
				exe = filepath.Base(exe)
			}
			if runtime.GOOS == "windows" {
				env = append(env, "SYSTEMROOT="+os.Getenv("SYSTEMROOT"))
			}
			expected := map[string]*string{
				hostKey: &selectedHome, "PI_CODING_AGENT_DIR": &selectedAgent,
				"PI_CODING_AGENT_SESSION_DIR": new(""), "SDK_PI_ONLY_IN_HOST": nil, "SDK_PI_VALUE": new("operation"),
				"SDK_PI_DECLARED_ONLY": new("declared"),
			}
			if !replace {
				expected["SDK_PI_ONLY_IN_HOST"] = new("inherited")
			}
			wantEnv, err := json.Marshal(expected)
			require.NoError(t, err)
			env = append(env, "SDK_PI_EXPECT_ENVIRONMENT="+string(wantEnv))
			declaration := processenv.Declaration{}.WithOverrides(env...)
			if replace {
				declaration = processenv.Complete(env)
			}
			declaration.Env = []processenv.NamedValue{
				{
					Name: "PI_CODING_AGENT_SESSION_DIR", ValueFrom: &processenv.ValueSource{
						FileKeyRef: &processenv.FileKeyRef{Path: source, Key: "PROVIDER_HISTORY"},
					},
				},
				processenv.Literal(hostKey, hostHome),
				processenv.Literal("SDK_PI_VALUE", "declared"),
				processenv.Literal("SDK_PI_DECLARED_ONLY", "declared"),
			}
			var launchDir string
			requestDir := cwd
			if replace {
				launchDir, requestDir = cwd, t.TempDir()
			}
			core := agentpi.New(agentpi.Config{
				Launch:                 &agentpi.LaunchOptions{Executable: exe, Args: []string{"-test.run=^TestPiRPCPeer$", "--"}, Env: declaration, Dir: launchDir},
				DisableContextSampling: true,
			})
			ctx := t.Context()
			_, err = core.Start(ctx)
			require.NoError(t, err)
			t.Cleanup(func() { assert.NoError(t, core.Stop(context.Background())) })
			options := agent.OpenOptions{Cwd: requestDir, ProcessEnv: map[string]string{
				hostKey: selectedHome, "PI_CODING_AGENT_SESSION_DIR": "", "SDK_PI_VALUE": "operation",
			}}
			historyOptions := agent.MainHistoryOptions{Cwd: requestDir, SessionID: id, ProcessEnv: options.ProcessEnv}
			history, err := core.ReadMainHistory(ctx, historyOptions)
			require.NoError(t, err)
			assert.Equal(t, id, history.SessionID)
			require.Len(t, history.Messages, 1)
			require.NotNil(t, history.Messages[0].Content.Text)
			assert.Equal(t, "selected", history.Messages[0].Content.Text.Text)
			assert.NoFileExists(t, marker)

			historyOptions.SessionID = onlyHost
			_, err = core.ReadMainHistory(ctx, historyOptions)
			require.ErrorIs(t, err, os.ErrNotExist)
			missing := agent.ResumeOptions{OpenOptions: options, SessionID: onlyHost}
			_, err = core.Resume(ctx, missing)
			require.ErrorIs(t, err, os.ErrNotExist)
			_, err = core.ResumeWithReplay(ctx, missing)
			require.ErrorIs(t, err, os.ErrNotExist)
			assert.NoFileExists(t, marker)

			options.ProcessEnv[hostKey] = ""
			_, err = core.Open(ctx, options)
			var failure *agent.Error
			require.ErrorAs(t, err, &failure)
			require.ErrorContains(t, failure.Cause, "effective "+hostKey)
			assert.NoFileExists(t, marker)
			options.ProcessEnv[hostKey] = selectedHome

			session, err := core.Open(ctx, options)
			require.NoError(t, err)
			assert.FileExists(t, marker)
			require.NoError(t, session.Close(ctx))

			options.ProcessEnv["SDK_PI_EXPECT_SESSION"] = file
			session, err = core.Resume(ctx, agent.ResumeOptions{OpenOptions: options, SessionID: id})
			require.NoError(t, err)
			assert.Equal(t, id, session.ID())
			require.NoError(t, session.Close(ctx))
		})
	}
}
