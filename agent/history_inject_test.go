package agent_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
)

func historyText(role agent.HistoryRole, text string) agent.HistoryMessage {
	return agent.HistoryMessage{
		Role:    role,
		Content: agent.ContentBlock{Text: &agent.ContentBlockText{Text: text}},
	}
}

type contractHistoryInjector struct{}

func (contractHistoryInjector) InjectHistory(context.Context, []agent.HistoryMessage) (agent.InjectReceipt, error) {
	return agent.InjectReceipt{}, nil
}

func (contractHistoryInjector) InjectReadiness() agent.InjectReadinessInfo {
	return agent.InjectReadinessInfo{Status: agent.InjectReadinessUnknown}
}

func (contractHistoryInjector) MeasureInjectHistory([]agent.HistoryMessage) (agent.InjectEncodingMeasurement, error) {
	return agent.InjectEncodingMeasurement{}, nil
}

func (contractHistoryInjector) MeasureInject(agent.Input) (agent.InjectEncodingMeasurement, error) {
	return agent.InjectEncodingMeasurement{}, nil
}

func TestHistoryInjectContractsCanBeImplementedByConsumers(t *testing.T) {
	var impl any = contractHistoryInjector{}
	_, ok := impl.(agent.HistoryInjector)
	assert.True(t, ok)
	_, ok = impl.(agent.InjectReadinessReader)
	assert.True(t, ok)
	_, ok = impl.(agent.InjectHistoryMeasurer)
	assert.True(t, ok)
	_, ok = impl.(agent.InjectMeasurer)
	assert.True(t, ok)

	// Existing Session contract remains independent of optional history injection.
	_, ok = any(contractSession{}).(agent.HistoryInjector)
	assert.False(t, ok)
	_, ok = any(contractSession{}).(agent.InjectReadinessReader)
	assert.False(t, ok)
}

func TestValidateHistoryMessages(t *testing.T) {
	t.Run("rejects empty batch", func(t *testing.T) {
		for _, batch := range [][]agent.HistoryMessage{nil, {}} {
			err := agent.ValidateHistoryMessages(batch)
			require.Error(t, err)
			assert.Equal(t, agent.ErrorInvalidArgument, agent.CodeOf(err))
		}
	})

	t.Run("rejects disallowed roles", func(t *testing.T) {
		for _, role := range []agent.HistoryRole{"", "system", "developer", "tool", "USER", "ASSISTANT", "function"} {
			err := agent.ValidateHistoryMessages([]agent.HistoryMessage{
				historyText(agent.HistoryRoleUser, "ok"),
				historyText(role, "nope"),
			})
			require.Error(t, err, "role=%q", role)
			assert.Equal(t, agent.ErrorInvalidArgument, agent.CodeOf(err))
		}
	})

	t.Run("rejects empty text non-text invalid UTF-8 and annotations", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			msg  agent.HistoryMessage
			code agent.ErrorCode
		}{
			{"empty text", historyText(agent.HistoryRoleUser, ""), agent.ErrorInvalidArgument},
			{"missing content", agent.HistoryMessage{Role: agent.HistoryRoleUser}, agent.ErrorInvalidArgument},
			{"image content", agent.HistoryMessage{
				Role:    agent.HistoryRoleUser,
				Content: agent.ContentBlock{Image: &agent.ContentBlockImage{Data: "aGk=", MIMEType: "image/png"}},
			}, agent.ErrorInvalidArgument},
			{"mixed text and image", agent.HistoryMessage{
				Role: agent.HistoryRoleUser,
				Content: agent.ContentBlock{
					Text:  &agent.ContentBlockText{Text: "hi"},
					Image: &agent.ContentBlockImage{Data: "aGk=", MIMEType: "image/png"},
				},
			}, agent.ErrorInvalidArgument},
			{"annotated text", agent.HistoryMessage{
				Role:    agent.HistoryRoleUser,
				Content: agent.ContentBlock{Text: &agent.ContentBlockText{Text: "hi", Annotations: &agent.Annotations{}}},
			}, agent.ErrorUnsupported},
			{"invalid utf8", historyText(agent.HistoryRoleUser, string([]byte{0xff, 0xfe})), agent.ErrorInvalidArgument},
			{"truncated multibyte", historyText(agent.HistoryRoleAssistant, "你好"[:4]), agent.ErrorInvalidArgument},
		} {
			t.Run(tc.name, func(t *testing.T) {
				err := agent.ValidateHistoryMessages([]agent.HistoryMessage{tc.msg})
				require.Error(t, err)
				assert.Equal(t, tc.code, agent.CodeOf(err))
			})
		}
	})

	t.Run("accepts ordered user and assistant text including escapes and multibyte", func(t *testing.T) {
		err := agent.ValidateHistoryMessages([]agent.HistoryMessage{
			historyText(agent.HistoryRoleUser, "历史：<>&\"\\\n\x00\u2028\u2029 你好 🚀"),
			historyText(agent.HistoryRoleAssistant, "已确认：改为 10 分钟。"),
		})
		require.NoError(t, err)
	})
}

func TestInjectEncodingMeasurementFitsFrame(t *testing.T) {
	assert.False(t, (agent.InjectEncodingMeasurement{EnvelopeBytes: 10, MaxFrameBytes: 0}).FitsFrame())
	assert.False(t, (agent.InjectEncodingMeasurement{EnvelopeBytes: 10, MaxFrameBytes: -1}).FitsFrame())
	assert.True(t, (agent.InjectEncodingMeasurement{EnvelopeBytes: 100, MaxFrameBytes: 100}).FitsFrame())
	assert.False(t, (agent.InjectEncodingMeasurement{EnvelopeBytes: 101, MaxFrameBytes: 100}).FitsFrame())
}
