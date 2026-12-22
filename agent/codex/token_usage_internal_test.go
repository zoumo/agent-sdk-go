package agentcodex

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
)

func TestProjectTokenUsageSeparatesContextAndTotals(t *testing.T) {
	observedAt := time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC)
	tests := []struct {
		name       string
		raw        string
		threadID   string
		mainThread string
		check      func(*testing.T, agent.UsageUpdatePayload)
		reason     string
	}{
		{
			name:       "main thread with window",
			raw:        `{"total":{"totalTokens":40681,"inputTokens":40343,"outputTokens":338,"cachedInputTokens":8704},"last":{"totalTokens":15},"modelContextWindow":200000}`,
			threadID:   "root",
			mainThread: "root",
			check: func(t *testing.T, payload agent.UsageUpdatePayload) {
				assert.Equal(t, observedAt, payload.Context.ObservedAt)
				assert.Equal(t, int64(15), *payload.Context.UsedTokens)
				assert.Equal(t, int64(200000), *payload.Context.WindowTokens)
				assert.Equal(t, int64(40681), *payload.Totals.TotalTokens)
				assert.Equal(t, new(int64(8704)), payload.Totals.CacheReadTokens)
				assert.Nil(t, payload.Totals.CacheWriteTokens)
			},
		},
		{
			name:       "missing context retains totals",
			raw:        `{"total":{"totalTokens":99,"cacheWriteInputTokens":17},"last":{"cacheWriteInputTokens":3},"modelContextWindow":0}`,
			threadID:   "root",
			mainThread: "root",
			check: func(t *testing.T, payload agent.UsageUpdatePayload) {
				assert.Nil(t, payload.Context)
				assert.Equal(t, int64(99), *payload.Totals.TotalTokens)
				assert.Equal(t, new(int64(17)), payload.Totals.CacheWriteTokens)
				assert.Nil(t, payload.Totals.CacheReadTokens)
			},
		},
		{
			name:       "null context retains totals",
			raw:        `{"total":{"totalTokens":99},"last":null,"modelContextWindow":null}`,
			threadID:   "root",
			mainThread: "root",
			check: func(t *testing.T, payload agent.UsageUpdatePayload) {
				assert.Nil(t, payload.Context)
				assert.Equal(t, int64(99), *payload.Totals.TotalTokens)
			},
		},
		{
			name:       "explicit zero is an observation",
			raw:        `{"total":{"totalTokens":0,"cacheWriteInputTokens":0},"last":{"totalTokens":0},"modelContextWindow":0}`,
			threadID:   "root",
			mainThread: "root",
			check: func(t *testing.T, payload agent.UsageUpdatePayload) {
				assert.Equal(t, int64(0), *payload.Context.UsedTokens)
				assert.Nil(t, payload.Context.WindowTokens)
				assert.Equal(t, int64(0), *payload.Totals.TotalTokens)
				assert.Equal(t, new(int64(0)), payload.Totals.CacheWriteTokens)
			},
		},
		{
			name:       "overflowed context retains totals",
			raw:        `{"total":{"totalTokens":99},"last":{"totalTokens":9223372036854775808},"modelContextWindow":200000}`,
			threadID:   "root",
			mainThread: "root",
			check: func(t *testing.T, payload agent.UsageUpdatePayload) {
				assert.Nil(t, payload.Context)
				assert.Equal(t, int64(99), *payload.Totals.TotalTokens)
			},
		},
		{
			name:       "overflowed totals retain context",
			raw:        `{"total":{"totalTokens":9223372036854775808},"last":{"totalTokens":15},"modelContextWindow":200000}`,
			threadID:   "root",
			mainThread: "root",
			check: func(t *testing.T, payload agent.UsageUpdatePayload) {
				assert.Equal(t, int64(15), *payload.Context.UsedTokens)
				assert.Nil(t, payload.Totals)
			},
		},
		{
			name:       "child thread is isolated",
			raw:        `{"total":{"totalTokens":99},"last":{"totalTokens":15},"modelContextWindow":200000}`,
			threadID:   "child",
			mainThread: "root",
			reason:     "child_token_usage",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var value tokenUsagePayload
			require.NoError(t, json.Unmarshal([]byte(tt.raw), &value))
			payload, reason := projectTokenUsage(value, tt.threadID, tt.mainThread, observedAt)
			assert.Equal(t, tt.reason, reason)
			if tt.check != nil {
				require.Empty(t, reason)
				tt.check(t, payload)
			}
		})
	}
}
