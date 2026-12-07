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
		`{"sessionId":"native-1","tokens":{"total":7},"cost":"bad","contextUsage":{"tokens":null,"contextWindow":100}}`,
		`{"sessionId":"native-1","tokens":{"total":8},"cost":-1,"contextUsage":{"tokens":5,"contextWindow":-1,"percent":101}}`,
		`{"sessionId":"native-1","tokens":{"total":1e100},"contextUsage":{"tokens":1e100}}`,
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
	assert.Equal(t, int64(42), *noWindow.ContextUsage.Tokens)
	assert.Zero(t, noWindow.ContextUsage.ContextWindow)
	require.NotNil(t, noWindow.ContextUsage.Percent)
	assert.InDelta(t, 50, *noWindow.ContextUsage.Percent, 0)
	assert.Equal(t, int64(99), *noWindow.TokensTotal)
	assert.Nil(t, noWindow.Cost)

	missing, err := s.StatsSnapshot(ctx)
	require.NoError(t, err)
	assert.Nil(t, missing.ContextUsage)
	assert.Nil(t, missing.TokensTotal)
	assert.Nil(t, missing.Cost)

	badCost, err := s.StatsSnapshot(ctx)
	require.NoError(t, err)
	require.NotNil(t, badCost.ContextUsage)
	assert.Nil(t, badCost.ContextUsage.Tokens)
	assert.Equal(t, int64(100), badCost.ContextUsage.ContextWindow)
	assert.Equal(t, int64(7), *badCost.TokensTotal)
	assert.Nil(t, badCost.Cost)

	invalidValues, err := s.StatsSnapshot(ctx)
	require.NoError(t, err)
	require.NotNil(t, invalidValues.ContextUsage)
	assert.Equal(t, int64(5), *invalidValues.ContextUsage.Tokens)
	assert.Zero(t, invalidValues.ContextUsage.ContextWindow)
	assert.Nil(t, invalidValues.ContextUsage.Percent)
	assert.Equal(t, int64(8), *invalidValues.TokensTotal)
	assert.Nil(t, invalidValues.Cost)

	overflow, err := s.StatsSnapshot(ctx)
	require.NoError(t, err)
	require.NotNil(t, overflow.ContextUsage)
	assert.Nil(t, overflow.ContextUsage.Tokens)
	assert.Nil(t, overflow.TokensTotal)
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
