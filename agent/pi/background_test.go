package agentpi_test

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
)

func TestBashBackgroundRequiresNativeEvidence(t *testing.T) {
	for _, tc := range []struct {
		name    string
		command string
	}{
		{name: "ordinary", command: "sleep 4"},
		{name: "detached", command: "sleep 14 </dev/null >/dev/null 2>&1 &"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Synthetic Pi RPC frames. The command text is data and is never executed.
			f := newUsageFixture(t, usagePeerScript{
				PromptEvents: []json.RawMessage{
					json.RawMessage(`{"type":"agent_start"}`),
					fmt.Appendf(nil, `{"type":"tool_execution_start","toolCallId":"bash-1","toolName":"bash","args":{"command":%q}}`, tc.command),
					json.RawMessage(`{"type":"tool_execution_end","toolCallId":"bash-1","toolName":"bash","isError":false,"result":{"content":[{"type":"text","text":"done"}]}}`),
					json.RawMessage(`{"type":"agent_end","messages":[]}`),
				},
				PromptTail: []json.RawMessage{json.RawMessage(`{"type":"agent_settled","aborted":false}`)},
			}, false, true)

			forged, err := agent.NewBackgroundCancel(json.RawMessage(`{"toolCallId":"bash-1"}`))
			require.NoError(t, err)
			assert.NotNil(t, f.session.Status().Background)
			assert.Empty(t, f.session.Status().Background)
			_, err = f.session.StartOrSteer(f.ctx, agent.Input{Content: []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: "run bash"}}}})
			require.NoError(t, err)

			next := func(want agent.EventType) agent.Event {
				t.Helper()
				event, err := f.stream.Next(f.ctx)
				require.NoError(t, err)
				require.Equal(t, want, event.Type())
				require.NoError(t, event.Validate())
				return event
			}

			running := agent.SessionStatus{State: agent.StateRunning, Background: []agent.BackgroundWork{}}
			started := next(agent.EventSessionStateUpdate).Payload.(agent.StateUpdatePayload)
			assert.Equal(t, running, started.SessionStatus)
			call := next(agent.EventAgentToolCall).Payload.(agent.ToolCallPayload)
			assert.Equal(t, "bash-1", call.ToolCallID)
			assert.Equal(t, agent.ToolKindExecute, call.Kind)
			assert.Equal(t, running, f.session.Status())
			assert.Equal(t, agent.ErrorUnsupported, agent.CodeOf(f.session.CancelBackground(f.ctx, forged)))

			result := next(agent.EventAgentToolResult).Payload.(agent.ToolResultPayload)
			assert.Equal(t, call.ToolCallID, result.ToolCallID)
			assert.Equal(t, "completed", result.Status)
			require.NotNil(t, result.RawOutput)
			output, ok := (*result.RawOutput).(json.RawMessage)
			require.True(t, ok)
			assert.JSONEq(t, `{"content":[{"type":"text","text":"done"}]}`, string(output))
			end := next(agent.EventSessionNativeEvent)
			assert.Equal(t, agent.NativeEventPayload{Reason: agent.NativeEventConsumed}, end.Payload)
			assert.JSONEq(t, `{"type":"agent_end","messages":[]}`, string(end.Native.Raw))
			assert.Equal(t, running, f.session.Status())

			require.NoError(t, os.WriteFile(f.holdPath, nil, 0o600))
			settled := next(agent.EventSessionStateUpdate)
			idle := agent.SessionStatus{State: agent.StateIdle, Background: []agent.BackgroundWork{}}
			assert.Equal(t, idle, settled.Payload.(agent.StateUpdatePayload).SessionStatus)
			assert.Equal(t, idle, f.session.Status())

			commands, err := os.ReadFile(f.logPath)
			require.NoError(t, err)
			assert.Equal(t, []string{"get_state", "prompt"}, strings.Fields(string(commands)))
		})
	}
}
