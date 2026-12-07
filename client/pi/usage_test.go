package pi_test

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/client/pi"
)

func TestStatsSnapshotPreservesPresenceAndValidity(t *testing.T) {
	responses := []string{
		`{"sessionId":"native-1","tokens":{"total":0},"cost":0,"contextUsage":{"tokens":0,"contextWindow":100,"percent":0}}`,
		`{"sessionId":"native-1","tokens":{"total":99},"contextUsage":{"tokens":42,"percent":50}}`,
		`{"sessionId":"native-1","tokens":{"total":null},"cost":null,"contextUsage":null}`,
		`{"sessionId":"native-1","tokens":{"total":7},"cost":0.25}`,
		`{"sessionId":"native-1","tokens":{"total":8},"contextUsage":null}`,
		`{"sessionId":"native-1","tokens":{"total":9},"cost":"bad","contextUsage":{"tokens":null,"contextWindow":100}}`,
		`{"sessionId":"native-1","tokens":{"total":10},"cost":-1,"contextUsage":{"tokens":5,"contextWindow":-1,"percent":101}}`,
		`{"sessionId":"native-1","tokens":{"total":11},"contextUsage":{"tokens":"bad","contextWindow":100}}`,
		`{"sessionId":"native-1","tokens":{"total":12},"contextUsage":{"contextWindow":100}}`,
		`{"sessionId":"native-1","tokens":{"total":1e100},"contextUsage":{"tokens":1e100}}`,
		`{"sessionId":"native-1"}`,
	}
	s, ctx := runPeer(t, func(p peer) error {
		for _, response := range responses {
			command, err := p.receive()
			if err != nil {
				return err
			}
			if err := p.reply(command, json.RawMessage(response)); err != nil {
				return err
			}
		}
		return p.expectEOF()
	})

	zero, err := s.StatsSnapshot(ctx)
	require.NoError(t, err)
	require.NotNil(t, zero.ContextUsage)
	require.NotNil(t, zero.ContextUsage.Tokens)
	assert.Equal(t, int64(0), *zero.ContextUsage.Tokens)
	assert.Equal(t, int64(100), zero.ContextUsage.ContextWindow)
	require.NotNil(t, zero.ContextUsage.Percent)
	assert.Zero(t, *zero.ContextUsage.Percent)
	require.NotNil(t, zero.TokensTotal)
	assert.Zero(t, *zero.TokensTotal)
	require.NotNil(t, zero.Cost)
	assert.Equal(t, "0", zero.Cost.String())

	noWindow, err := s.StatsSnapshot(ctx)
	require.NoError(t, err)
	require.NotNil(t, noWindow.ContextUsage)
	assert.False(t, noWindow.ContextUnknown)
	assert.Equal(t, int64(42), *noWindow.ContextUsage.Tokens)
	assert.Zero(t, noWindow.ContextUsage.ContextWindow)
	require.NotNil(t, noWindow.ContextUsage.Percent)
	assert.InDelta(t, 50, *noWindow.ContextUsage.Percent, 0)
	assert.Equal(t, int64(99), *noWindow.TokensTotal)
	assert.Nil(t, noWindow.Cost)

	nullContextNoTotals, err := s.StatsSnapshot(ctx)
	require.NoError(t, err)
	assert.Nil(t, nullContextNoTotals.ContextUsage)
	assert.True(t, nullContextNoTotals.ContextUnknown)
	assert.Nil(t, nullContextNoTotals.TokensTotal)
	assert.Nil(t, nullContextNoTotals.Cost)

	missingWithTotals, err := s.StatsSnapshot(ctx)
	require.NoError(t, err)
	assert.Nil(t, missingWithTotals.ContextUsage)
	assert.False(t, missingWithTotals.ContextUnknown)
	require.NotNil(t, missingWithTotals.TokensTotal)
	assert.Equal(t, int64(7), *missingWithTotals.TokensTotal)
	require.NotNil(t, missingWithTotals.Cost)
	assert.Equal(t, "0.25", missingWithTotals.Cost.String())

	nullContext, err := s.StatsSnapshot(ctx)
	require.NoError(t, err)
	assert.Nil(t, nullContext.ContextUsage)
	assert.True(t, nullContext.ContextUnknown)
	require.NotNil(t, nullContext.TokensTotal)
	assert.Equal(t, int64(8), *nullContext.TokensTotal)

	nullTokens, err := s.StatsSnapshot(ctx)
	require.NoError(t, err)
	assert.Nil(t, nullTokens.ContextUsage)
	assert.True(t, nullTokens.ContextUnknown)
	require.NotNil(t, nullTokens.TokensTotal)
	assert.Equal(t, int64(9), *nullTokens.TokensTotal)
	assert.Nil(t, nullTokens.Cost)

	invalidValues, err := s.StatsSnapshot(ctx)
	require.NoError(t, err)
	require.NotNil(t, invalidValues.ContextUsage)
	assert.False(t, invalidValues.ContextUnknown)
	assert.Equal(t, int64(5), *invalidValues.ContextUsage.Tokens)
	assert.Zero(t, invalidValues.ContextUsage.ContextWindow)
	assert.Nil(t, invalidValues.ContextUsage.Percent)
	require.NotNil(t, invalidValues.TokensTotal)
	assert.Equal(t, int64(10), *invalidValues.TokensTotal)
	assert.Nil(t, invalidValues.Cost)

	invalidTokens, err := s.StatsSnapshot(ctx)
	require.NoError(t, err)
	assert.Nil(t, invalidTokens.ContextUsage)
	assert.False(t, invalidTokens.ContextUnknown)
	require.NotNil(t, invalidTokens.TokensTotal)
	assert.Equal(t, int64(11), *invalidTokens.TokensTotal)

	missingTokens, err := s.StatsSnapshot(ctx)
	require.NoError(t, err)
	assert.Nil(t, missingTokens.ContextUsage)
	assert.False(t, missingTokens.ContextUnknown)
	require.NotNil(t, missingTokens.TokensTotal)
	assert.Equal(t, int64(12), *missingTokens.TokensTotal)

	overflow, err := s.StatsSnapshot(ctx)
	require.NoError(t, err)
	assert.Nil(t, overflow.ContextUsage)
	assert.False(t, overflow.ContextUnknown)
	assert.Nil(t, overflow.TokensTotal)

	absent, err := s.StatsSnapshot(ctx)
	require.NoError(t, err)
	assert.Nil(t, absent.ContextUsage)
	assert.False(t, absent.ContextUnknown)
	assert.Nil(t, absent.TokensTotal)
	assert.Nil(t, absent.Cost)
}

func TestStatsSnapshotIdentityMismatchDoesNotCloseSession(t *testing.T) {
	s, ctx := runPeer(t, func(p peer) error {
		command, err := p.receive()
		if err != nil {
			return err
		}
		if err := p.reply(command, json.RawMessage(`{"sessionId":"another-session","tokens":{"total":9}}`)); err != nil {
			return err
		}
		command, err = p.receive()
		if err != nil {
			return err
		}
		if command.Type != "abort" {
			return errors.New("session did not accept a command after sampled identity mismatch")
		}
		if err := p.reply(command, nil); err != nil {
			return err
		}
		return p.expectEOF()
	})

	_, err := s.StatsSnapshot(ctx)
	var dispatched *pi.DispatchError
	require.ErrorAs(t, err, &dispatched)
	assert.True(t, dispatched.Sent)
	assert.ErrorContains(t, err, "missing or changed native session ID")
	select {
	case <-s.Done():
		require.FailNow(t, "identity mismatch closed the sampled session")
	default:
	}
	require.NoError(t, s.Abort(ctx))
}
