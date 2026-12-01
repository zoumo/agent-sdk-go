package agentcodex_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/internal/testsupport/historytest"
)

func TestCodexThreadFeatureDefaults(t *testing.T) {
	const scalar = `,"features.multi_agent_v2":true`
	const leaf = `,"features.multi_agent_v2.enabled":true`
	for _, tc := range []struct {
		name   string
		cwd    string
		reply  string
		config string
		warn   string
	}{
		{
			name:   "absent in a null features field",
			cwd:    "/synthetic/empty",
			reply:  `"result":{"config":{"features":null},"origins":{}}`,
			config: scalar,
		},
		{
			name:   "absent alongside other features",
			cwd:    "/synthetic/other",
			reply:  `"result":{"config":{"features":{"multi_agent":true}},"origins":{}}`,
			config: scalar,
		},
		{
			name:  "explicit scalar false from trusted project",
			cwd:   "/synthetic/trusted/subdir",
			reply: `"result":{"config":{"features":{"multi_agent_v2":false}},"origins":{"features.multi_agent_v2":{"name":{"type":"project","dotCodexFolder":"/synthetic/trusted/.codex"},"version":"local"}}}`,
		},
		{
			name:  "explicit scalar false from startup flags",
			cwd:   "/synthetic/cli",
			reply: `"result":{"config":{"features":{"multi_agent_v2":false}},"origins":{"features.multi_agent_v2":{"name":{"type":"sessionFlags"},"version":"cli"}}}`,
		},
		{
			name:  "explicit scalar true",
			cwd:   "/synthetic/scalar",
			reply: `"result":{"config":{"features":{"multi_agent_v2":true}},"origins":{}}`,
		},
		{
			name:  "explicit table false with settings",
			cwd:   "/synthetic/disabled",
			reply: `"result":{"config":{"features":{"multi_agent_v2":{"enabled":false,"max_concurrent_threads_per_session":3}}},"origins":{}}`,
		},
		{
			name:  "explicit table true",
			cwd:   "/synthetic/enabled",
			reply: `"result":{"config":{"features":{"multi_agent_v2":{"enabled":true}}},"origins":{}}`,
		},
		{
			name:   "table with settings and no explicit enabled value",
			cwd:    "/synthetic/settings",
			reply:  `"result":{"config":{"features":{"multi_agent_v2":{"max_concurrent_threads_per_session":3}}},"origins":{}}`,
			config: leaf,
		},
		{
			name:  "native rejection falls back to the existing config",
			cwd:   "/synthetic/rejected",
			reply: `"error":{"code":-32601,"message":"private synthetic detail"}`,
			warn:  `"rpc.code":-32601`,
		},
		{
			name:  "missing configuration falls back",
			cwd:   "/synthetic/missing",
			reply: `"result":{"origins":{}}`,
			warn:  "returned no configuration",
		},
		{
			name:  "invalid enablement falls back",
			cwd:   "/synthetic/malformed",
			reply: `"result":{"config":{"features":{"multi_agent_v2":{"enabled":"private synthetic detail"}}},"origins":{}}`,
			warn:  "returned an invalid feature value",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			logs := captureDefaultLogs(t)
			frames := append([]string(nil), mockCodexInit...)
			frames[0] = strings.Replace(frames[0], `"experimentalApi":true`, `"experimentalApi":false`, 1)
			// The stable read and thread default work even with experimental API off.
			const permissions = `"approvalPolicy":"never","sandbox":"danger-full-access"`
			config := `"config":{"tools.experimental_request_user_input.enabled":false,"model_reasoning_effort":"high"` + tc.config + `}`
			params := fmt.Sprintf(`"cwd":%q,%s,%s`, tc.cwd, permissions, config)
			frames = append(frames,
				fmt.Sprintf(`>{"id":100,"method":"config/read","params":{"cwd":%q}}`, tc.cwd),
				`<{"id":100,`+tc.reply+`}`,
				`>{"id":101,"method":"thread/start","params":{`+params+`}}`,
				`<{"id":101,"result":`+codexThreadStartResult("opened")+`}`,
			)
			frames = append(frames, codexCloseFrames(102, "opened")...)
			frames = append(frames,
				fmt.Sprintf(`>{"id":103,"method":"config/read","params":{"cwd":%q}}`, tc.cwd),
				`<{"id":103,`+tc.reply+`}`,
				`>{"id":104,"method":"thread/resume","params":{`+params+`,"threadId":"saved","excludeTurns":true}}`,
				`<{"id":104,"result":`+codexThreadResumeResult("saved")+`}`,
			)
			frames = append(frames, codexCloseFrames(105, "saved")...)
			core := newTestProviderWithExperimentalAPI(t, prepareCodexPeerWithExactFrames(t, "passed", nil, frames...), false)
			_, err := core.Start(ctx)
			require.NoError(t, err)

			options := agent.OpenOptions{Cwd: tc.cwd, Config: agent.SessionConfig{Effort: "high"}}
			opened, err := core.Open(ctx, options)
			require.NoError(t, err)
			require.NoError(t, opened.Close(ctx))
			resumed, err := core.Resume(ctx, agent.ResumeOptions{SessionID: "saved", OpenOptions: options})
			require.NoError(t, err)
			require.NoError(t, resumed.Close(ctx))

			if tc.warn == "" {
				assert.NotContains(t, logs.String(), "skipping thread feature default")
			} else {
				assert.Equal(t, 2, strings.Count(logs.String(), "skipping thread feature default"))
				assert.Contains(t, logs.String(), tc.warn)
				assert.NotContains(t, logs.String(), "private synthetic detail")
			}
		})
	}
}

func TestCodexWarmResumeWithReplaySubmitsThreadFeatureDefault(t *testing.T) {
	// The thread is already loaded (idle) before resume. Its retained native
	// metadata stays identical, and the resume response does not attest to the feature.
	thread := strings.Replace(codexThread("saved", ""), `"updatedAt": 2`, `"updatedAt": 1`, 1)
	p := &historyPeer{frames: append([]string(nil), mockCodexInit...), thread: thread}
	p.metadata()
	p.rpc("config/read", `{"cwd":"/synthetic"}`, `{"config":{"features":null},"origins":{}}`)
	p.rpc("thread/resume", `{"threadId":"saved","cwd":"/synthetic","excludeTurns":true,
		"approvalPolicy":"never","sandbox":"danger-full-access","config":{"features.multi_agent_v2":true}}`,
		codexThreadStartResult("saved"))
	p.metadata()
	p.rpc("thread/turns/list", turnParams, historyPage("null"))
	p.rpc("thread/turns/list", turnParams, historyPage("null"))
	p.metadata()
	p.rpc("thread/unsubscribe", `{"threadId":"saved"}`, `{"status":"unsubscribed"}`)

	core := newTestProvider(t, prepareCodexPeerWithExactFrames(t, "passed", nil, p.frames...))
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	_, err := core.Start(ctx)
	require.NoError(t, err)
	s, err := core.ResumeWithReplay(ctx, agent.ResumeOptions{SessionID: "saved", OpenOptions: agent.OpenOptions{Cwd: "/synthetic"}})
	require.NoError(t, err)
	closeSessionOnCleanup(t, s)
	replayed, err := historytest.Read(ctx, s, nil)
	require.NoError(t, err)
	assert.Equal(t, "ordered_second_read", replayed.Verification)
	assert.JSONEq(t, `{"nativeHome":"/synthetic","thread":`+thread+`}`, string(s.ReplaySource().Native))
	require.NoError(t, s.Close(ctx))
}
