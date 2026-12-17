package agentcodex_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/client/codex"
)

func TestResumeAbortsAttachmentWhenInstructionsFail(test *testing.T) {
	const (
		threadID    = "root-resume"
		otherThread = "root-other"
		prompt      = "synthetic resume instructions"
	)
	for _, scenario := range []struct {
		name             string
		unsubscribeReply string
		cleanupEvidence  string
	}{
		{
			name:             "detach confirmed",
			unsubscribeReply: `"result":{"status":"unsubscribed"}`,
		},
		{
			name:             "detach rejected",
			unsubscribeReply: `"error":{"code":-32603,"message":"synthetic unsubscribe rejection"}`,
			cleanupEvidence:  "synthetic unsubscribe rejection",
		},
		{
			name:             "unknown detach status",
			unsubscribeReply: `"result":{"status":"futureStatus"}`,
			cleanupEvidence:  "unknown unsubscribe result",
		},
	} {
		test.Run(scenario.name, func(test *testing.T) {
			ctx, cancel := context.WithTimeout(test.Context(), 10*time.Second)
			defer cancel()

			followupThread := threadID
			if scenario.cleanupEvidence != "" {
				followupThread = otherThread
			}
			frames := append([]string(nil), mockCodexInit...)
			frames = append(frames, resumeReadFrames(190, threadID)...)
			frames = append(frames,
				codexResumeWithoutSubagentsRequest(test, 92, threadID, prompt),
				`<{"id":92,"result":`+codexThreadResumeResult(threadID)+`}`,
				codexResumeInstructionFrames(93, threadID, prompt)[0],
				`<{"id":93,"error":{"code":-32602,"message":"synthetic instructions rejection"}}`,
				`>{"id":94,"method":"thread/unsubscribe","params":{"threadId":"root-resume"}}`,
				`<{"id":94,`+scenario.unsubscribeReply+`}`,
			)
			if scenario.cleanupEvidence != "" {
				// The retry may read metadata, but ownership still blocks attachment.
				frames = append(frames, resumeReadFrames(192, threadID)...)
			}
			frames = append(frames, resumeReadFrames(191, followupThread)...)
			frames = append(frames,
				codexResumeWithoutSubagentsRequest(test, 95, followupThread, ""),
				`<{"id":95,"result":`+codexThreadResumeResult(followupThread)+`}`,
			)
			frames = append(frames, codexCloseFrames(96, followupThread)...)

			core := newTestProvider(test, prepareCodexPeerWithExactFrames(test, "passed", nil, frames...))
			_, err := core.Start(ctx)
			require.NoError(test, err)
			options := agent.ResumeOptions{
				SessionID: threadID,
				OpenOptions: agent.OpenOptions{
					Cwd:                    "/synthetic",
					AdditionalSystemPrompt: prompt,
					Tools:                  agent.ToolOptions{DisableSubagents: true},
				},
			}
			session, err := core.Resume(ctx, options)
			require.Error(test, err)
			require.Nil(test, session)
			assert.Equal(test, agent.ErrorNativeRejected, agent.CodeOf(err))
			var released *codex.ResumeReleasedError
			assert.NotErrorAs(test, err, &released)
			var failure *agent.OpenFailure
			require.ErrorAs(test, err, &failure)
			assert.Equal(test, scenario.cleanupEvidence == "", failure.Released)
			var injection *codex.CallError
			require.ErrorAs(test, err, &injection)
			assert.Equal(test, "thread/inject_items", injection.Method)
			assert.Equal(test, codex.Responded, injection.Dispatch)
			var rpc *codex.RPCError
			require.ErrorAs(test, injection, &rpc)
			assert.EqualValues(test, -32602, rpc.Code)
			assert.Equal(test, "synthetic instructions rejection", rpc.Message)

			options.AdditionalSystemPrompt = ""
			if scenario.cleanupEvidence != "" {
				assert.ErrorContains(test, err, scenario.cleanupEvidence)
				blocked, retryErr := core.Resume(ctx, options)
				require.Nil(test, blocked)
				require.ErrorIs(test, retryErr, codex.ErrOwnershipConflict)
				var retry *codex.CallError
				require.ErrorAs(test, retryErr, &retry)
				assert.Equal(test, "thread/resume", retry.Method)
				assert.Equal(test, codex.NotSent, retry.Dispatch)
				options.SessionID = otherThread
			}
			resumed, err := core.Resume(ctx, options)
			require.NoError(test, err)
			closeSessionOnCleanup(test, resumed)
			assert.Equal(test, followupThread, resumed.ID())
			require.NoError(test, resumed.Close(ctx))
		})
	}
}

func codexResumeWithoutSubagentsRequest(test *testing.T, id int, threadID, prompt string) string {
	test.Helper()
	instructions := ""
	if prompt != "" {
		instructions = `,"developerInstructions":` + marshalJSONString(prompt)
	}
	return expectDefaultCodexPermissions(test, fmt.Sprintf(
		`>{"id":%d,"method":"thread/resume","params":{"cwd":"/synthetic","excludeTurns":true,"threadId":%q,"config":{`+disabledSubagentFeatures+`}%s}}`,
		id, threadID, instructions,
	))
}
