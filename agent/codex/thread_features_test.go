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
	"github.com/zoumo/agent-sdk-go/client/codex"
	"github.com/zoumo/agent-sdk-go/internal/testsupport/historytest"
)

const disabledSubagentFeatures = `"features.multi_agent":false,"features.multi_agent_v2.enabled":false`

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
			frames = append(frames, resumeReadFrames(190, "saved")...)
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

func TestCodexDisableSubagentsOnOpenAndResumeIsAttachmentScoped(t *testing.T) {
	const base = `"cwd":"/synthetic","approvalPolicy":"never","sandbox":"danger-full-access"`
	const restricted = base + `,"config":{"model_reasoning_effort":"high",` + disabledSubagentFeatures + `}`
	frames := append([]string(nil), mockCodexInit...)
	frames = append(frames,
		`>{"id":100,"method":"thread/start","params":{`+restricted+`}}`,
		`<{"id":100,"result":`+codexThreadStartResult("opened")+`}`,
		`>{"id":101,"method":"config/read","params":{"cwd":"/synthetic"}}`,
		`<{"id":101,"result":{"config":{"features":{"multi_agent":true,"multi_agent_v2":{"max_concurrent_threads_per_session":3}}}}}`,
		`>{"id":102,"method":"thread/start","params":{`+base+`,"config":{"features.multi_agent_v2.enabled":true}}}`,
		`<{"id":102,"result":`+codexThreadStartResult("default")+`}`,
	)
	frames = append(frames, resumeReadFrames(190, "saved")...)
	frames = append(frames,
		`>{"id":103,"method":"thread/resume","params":{`+restricted+`,"threadId":"saved","excludeTurns":true}}`,
		`<{"id":103,"result":`+codexThreadResumeResult("saved")+`}`,
	)
	frames = append(frames, codexCloseFrames(104, "saved")...)
	frames = append(frames, codexCloseFrames(105, "default")...)
	frames = append(frames, codexCloseFrames(106, "opened")...)
	core := newTestProvider(t, prepareCodexPeerWithExactFrames(t, "passed", nil, frames...))
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	_, err := core.Start(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, core.Stop(context.Background())) })

	options := agent.OpenOptions{
		Cwd:    "/synthetic",
		Tools:  agent.ToolOptions{DisableSubagents: true},
		Config: agent.SessionConfig{Effort: "high"},
	}
	opened, err := core.Open(ctx, options)
	require.NoError(t, err)
	closeSessionOnCleanup(t, opened)
	defaults, err := core.Open(ctx, agent.OpenOptions{Cwd: options.Cwd})
	require.NoError(t, err)
	closeSessionOnCleanup(t, defaults)
	resumed, err := core.Resume(ctx, agent.ResumeOptions{SessionID: "saved", OpenOptions: options})
	require.NoError(t, err)
	closeSessionOnCleanup(t, resumed)
	assert.Equal(t, defaults.EffectiveTools(), opened.EffectiveTools())
	assert.Equal(t, defaults.EffectiveTools(), resumed.EffectiveTools())
	require.NoError(t, resumed.Close(ctx))
	require.NoError(t, defaults.Close(ctx))
	require.NoError(t, opened.Close(ctx))
}

func TestCodexDisableSubagentsPreservesNativeRejection(t *testing.T) {
	const base = `"cwd":"/synthetic","approvalPolicy":"never","sandbox":"danger-full-access","config":{` + disabledSubagentFeatures + `}`
	const rejection = `"error":{"code":-32602,"message":"synthetic config rejection"}`
	frames := append([]string(nil), mockCodexInit...)
	frames = append(frames,
		`>{"id":100,"method":"thread/start","params":{`+base+`}}`,
		`<{"id":100,`+rejection+`}`,
	)
	frames = append(frames, resumeReadFrames(190, "saved")...)
	frames = append(frames,
		`>{"id":101,"method":"thread/resume","params":{`+base+`,"threadId":"saved","excludeTurns":true}}`,
		`<{"id":101,`+rejection+`}`,
		// Resume acquired an attachment before the native rejection.
		`>{"id":102,"method":"thread/unsubscribe","params":{"threadId":"saved"}}`,
		`<{"id":102,"result":{"status":"notSubscribed"}}`,
	)
	core := newTestProvider(t, prepareCodexPeerWithExactFrames(t, "passed", nil, frames...))
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	_, err := core.Start(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, core.Stop(context.Background())) })
	options := agent.OpenOptions{Cwd: "/synthetic", Tools: agent.ToolOptions{DisableSubagents: true}}

	opened, openErr := core.Open(ctx, options)
	resumed, resumeErr := core.Resume(ctx, agent.ResumeOptions{SessionID: "saved", OpenOptions: options})
	assert.Nil(t, opened)
	assert.Nil(t, resumed)
	for _, tc := range []struct {
		op  string
		err error
	}{
		{"open", openErr},
		{"resume", resumeErr},
	} {
		var classified *agent.Error
		require.ErrorAs(t, tc.err, &classified)
		assert.Equal(t, agent.ErrorNativeRejected, classified.Code)
		assert.Equal(t, tc.op+"_native_rejected", classified.Reason)
		var rpc *codex.RPCError
		require.ErrorAs(t, tc.err, &rpc)
		assert.EqualValues(t, -32602, rpc.Code)
		assert.Equal(t, "synthetic config rejection", rpc.Message)
	}
	var failure *agent.OpenFailure
	require.ErrorAs(t, resumeErr, &failure)
	assert.True(t, failure.Released)
}

func TestCodexWarmResumeWithReplaySubmitsThreadFeatures(t *testing.T) {
	t.Run("default", func(t *testing.T) { testWarmResumeWithReplay(t, false, `"features.multi_agent_v2":true`) })
	t.Run("disable subagents", func(t *testing.T) { testWarmResumeWithReplay(t, true, disabledSubagentFeatures) })
}

func testWarmResumeWithReplay(t *testing.T, disableSubagents bool, features string) {
	t.Helper()
	// The thread is already loaded (idle) before resume. Its retained native
	// metadata stays identical, and the resume response does not attest to the feature.
	thread := strings.Replace(codexThread("saved", ""), `"updatedAt": 2`, `"updatedAt": 1`, 1)
	p := &historyPeer{frames: append([]string(nil), mockCodexInit...), thread: thread}
	p.metadata()
	if !disableSubagents {
		p.rpc("config/read", `{"cwd":"/synthetic"}`, `{"config":{"features":null},"origins":{}}`)
	}
	p.rpc("thread/resume", `{"threadId":"saved","cwd":"/synthetic","excludeTurns":true,
		"approvalPolicy":"never","sandbox":"danger-full-access","config":{`+features+`}}`,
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
	t.Cleanup(func() { assert.NoError(t, core.Stop(context.Background())) })
	s, err := core.ResumeWithReplay(ctx, agent.ResumeOptions{
		SessionID: "saved",
		OpenOptions: agent.OpenOptions{
			Cwd:   "/synthetic",
			Tools: agent.ToolOptions{DisableSubagents: disableSubagents},
		},
	})
	require.NoError(t, err)
	closeSessionOnCleanup(t, s)
	replayed, err := historytest.Read(ctx, s, nil)
	require.NoError(t, err)
	assert.Equal(t, "ordered_second_read", replayed.Verification)
	assert.JSONEq(t, `{"nativeHome":"/synthetic","thread":`+thread+`}`, string(s.ReplaySource().Native))
	require.NoError(t, s.Close(ctx))
}
