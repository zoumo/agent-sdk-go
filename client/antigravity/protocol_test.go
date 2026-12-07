package antigravity

import (
	"encoding/json"
	"testing"

	"github.com/ironpark/acp-go/acp1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestACPProtocolVersion(t *testing.T) {
	assert.Equal(t, 1, acp1.ProtocolVersion)
}

func TestPromptUsageDistinguishesPresence(t *testing.T) {
	for _, tc := range []struct {
		name  string
		raw   string
		usage bool
		total bool
		value uint64
	}{
		{name: "missing", raw: `{"stopReason":"end_turn"}`},
		{name: "null", raw: `{"stopReason":"end_turn","usage":null}`},
		{name: "empty", raw: `{"stopReason":"end_turn","usage":{}}`, usage: true},
		{name: "null total", raw: `{"stopReason":"end_turn","usage":{"totalTokens":null}}`, usage: true},
		{
			name: "explicit zero", raw: `{"stopReason":"end_turn","usage":{"totalTokens":0}}`,
			usage: true, total: true,
		},
		{
			name: "positive", raw: `{"stopReason":"end_turn","usage":{"totalTokens":30740}}`,
			usage: true, total: true, value: 30740,
		},
		{name: "invalid count", raw: `{"stopReason":"end_turn","usage":{"totalTokens":-1}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var response PromptResponse
			require.NoError(t, json.Unmarshal([]byte(tc.raw), &response))
			assert.Equal(t, "end_turn", response.StopReason)
			if !tc.usage {
				assert.Nil(t, response.Usage)
				return
			}
			require.NotNil(t, response.Usage)
			assert.Equal(t, tc.total, response.Usage.HasTotalTokens())
			assert.Equal(t, tc.value, response.Usage.TotalTokens)
		})
	}
}

func TestPromptResponsePreservesMeta(t *testing.T) {
	var response PromptResponse
	require.NoError(t, json.Unmarshal(
		[]byte(`{"stopReason":"end_turn","_meta":{"native":"preserved"}}`),
		&response,
	))
	assert.JSONEq(t, `{"native":"preserved"}`, string(response.Meta))
}
