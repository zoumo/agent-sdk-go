package agentpi

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/client/pi"
)

func TestUsagePayloadSeparatesContextAndNativeTotals(t *testing.T) {
	observedAt := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	used, window, percent := int64(2124), int64(1048576), 0.2025604248046875
	total := int64(4219)
	cost := json.Number("0.00034169399999999997")

	payload := usagePayload(pi.StatsSnapshot{
		ContextUsage: &pi.ContextUsage{Tokens: &used, ContextWindow: window, Percent: &percent},
		TokensTotal:  &total,
		Cost:         &cost,
	}, observedAt)

	require.NotNil(t, payload.Context)
	assert.Equal(t, agent.ContextUsageAvailable, payload.Context.State)
	assert.Equal(t, observedAt, payload.Context.ObservedAt)
	assert.Equal(t, int64(2124), *payload.Context.UsedTokens)
	assert.Equal(t, int64(1048576), *payload.Context.WindowTokens)
	assert.InDelta(t, percent, *payload.Context.UsedPercent, 0)
	assert.Nil(t, payload.Context.Model)
	require.NotNil(t, payload.Totals)
	assert.Equal(t, agent.UsageScopeSession, payload.Totals.Scope)
	assert.Equal(t, agent.UsageCoverageNative, payload.Totals.Coverage)
	assert.Equal(t, int64(4219), *payload.Totals.TotalTokens)
	require.NotNil(t, payload.Totals.Cost)
	assert.Equal(t, cost, payload.Totals.Cost.Amount)
	assert.Equal(t, "USD", payload.Totals.Cost.Currency)
	assert.Nil(t, payload.Turn)
}

func TestUsagePayloadPreservesUnknownZeroAndMissingValues(t *testing.T) {
	observedAt := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	zero, window := int64(0), int64(100)
	zeroTotal, zeroCost := int64(0), json.Number("0")

	explicitZero := usagePayload(pi.StatsSnapshot{
		ContextUsage: &pi.ContextUsage{Tokens: &zero, ContextWindow: window, Percent: new(float64)},
		TokensTotal:  &zeroTotal,
		Cost:         &zeroCost,
	}, observedAt)
	require.NotNil(t, explicitZero.Context)
	assert.Equal(t, agent.ContextUsageAvailable, explicitZero.Context.State)
	assert.Zero(t, *explicitZero.Context.UsedTokens)
	assert.Equal(t, int64(100), *explicitZero.Context.WindowTokens)
	assert.Zero(t, *explicitZero.Context.UsedPercent)
	require.NotNil(t, explicitZero.Totals)
	assert.Zero(t, *explicitZero.Totals.TotalTokens)
	assert.Equal(t, "0", explicitZero.Totals.Cost.Amount.String())

	unknown := usagePayload(pi.StatsSnapshot{
		ContextUnknown: true,
		TokensTotal:    &zeroTotal,
	}, observedAt)
	require.NotNil(t, unknown.Context)
	assert.Equal(t, agent.ContextUsageUnknown, unknown.Context.State)
	assert.Nil(t, unknown.Context.UsedTokens)
	assert.Nil(t, unknown.Context.WindowTokens)
	assert.Nil(t, unknown.Context.UsedPercent)
	require.NotNil(t, unknown.Totals)
	assert.Equal(t, int64(0), *unknown.Totals.TotalTokens)
	assert.Nil(t, unknown.Totals.Cost)

	absent := usagePayload(pi.StatsSnapshot{TokensTotal: &zeroTotal}, observedAt)
	assert.Nil(t, absent.Context)
	require.NotNil(t, absent.Totals)
	assert.Zero(t, *absent.Totals.TotalTokens)
}

func TestUsagePayloadOmitsInconsistentWindowAndPercentage(t *testing.T) {
	observedAt := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	used, percent := int64(42), 50.0
	payload := usagePayload(pi.StatsSnapshot{
		ContextUsage: &pi.ContextUsage{Tokens: &used, Percent: &percent},
	}, observedAt)

	require.NotNil(t, payload.Context)
	assert.Equal(t, int64(42), *payload.Context.UsedTokens)
	assert.Nil(t, payload.Context.WindowTokens)
	assert.Nil(t, payload.Context.UsedPercent)
	assert.Nil(t, payload.Totals)
}

func TestUsagePayloadDoesNotInventMissingCost(t *testing.T) {
	observedAt := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	total := int64(99)
	payload := usagePayload(pi.StatsSnapshot{TokensTotal: &total}, observedAt)

	assert.Nil(t, payload.Context)
	require.NotNil(t, payload.Totals)
	assert.Equal(t, int64(99), *payload.Totals.TotalTokens)
	assert.Nil(t, payload.Totals.Cost)
}

func TestUsagePayloadReportsCostWithoutInventingTokens(t *testing.T) {
	observedAt := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	cost := json.Number("0.25")
	payload := usagePayload(pi.StatsSnapshot{Cost: &cost}, observedAt)

	assert.Nil(t, payload.Context)
	require.NotNil(t, payload.Totals)
	assert.Nil(t, payload.Totals.TotalTokens)
	require.NotNil(t, payload.Totals.Cost)
	assert.Equal(t, cost, payload.Totals.Cost.Amount)
	assert.Equal(t, "USD", payload.Totals.Cost.Currency)
	assert.Nil(t, payload.Turn)
}

func TestUsagePayloadOmitsEmptyUpdates(t *testing.T) {
	observedAt := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	payload := usagePayload(pi.StatsSnapshot{}, observedAt)
	assert.True(t, emptyUsagePayload(payload))

	invalidContext := usagePayload(pi.StatsSnapshot{
		ContextUsage: &pi.ContextUsage{ContextWindow: 100},
	}, observedAt)
	assert.True(t, emptyUsagePayload(invalidContext))
}
