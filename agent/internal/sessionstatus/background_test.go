package sessionstatus

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
)

func TestBackgroundCancellationAuthority(t *testing.T) {
	for _, invalid := range []string{`null`, `[]`, `1`, `"x"`, `{} {}`, `{"x":1,"x":2}`} {
		_, err := agent.NewBackgroundCancel(json.RawMessage(invalid))
		require.Error(t, err, invalid)
	}
	native, err := agent.NewBackgroundCancel(json.RawMessage(`{"taskId":"native"}`))
	require.NoError(t, err)
	task := agent.BackgroundWork{Type: agent.BackgroundToolCall, ToolCallID: "tool", Cancel: native}
	list := []agent.BackgroundWork{task}
	var a, b Background
	for _, ledger := range []*Background{&a, &b} {
		payload, err := ledger.Update(agent.StateIdle, list)
		require.NoError(t, err)
		require.NotNil(t, payload)
	}
	capability := a.Snapshot(agent.StateIdle).Background[0].Cancel
	encoded, err := json.Marshal(capability)
	require.NoError(t, err)
	var replayed agent.BackgroundCancel
	require.NoError(t, json.Unmarshal(encoded, &replayed))
	resolved, err := a.Resolve(&replayed)
	require.NoError(t, err)
	assert.True(t, native.Equal(resolved))
	assert.Len(t, a.Snapshot(agent.StateIdle).Background, 1)
	_, err = b.Resolve(&replayed)
	require.Error(t, err)

	var object map[string]string
	require.NoError(t, replayed.Decode(&object))
	object["taskId"] = "other"
	tampered, err := json.Marshal(object)
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(tampered, &replayed))
	_, err = a.Resolve(&replayed)
	require.Error(t, err)

	a.Invalidate()
	assert.Empty(t, a.Snapshot(agent.StateUnknown).Background)
	_, err = a.Resolve(capability)
	require.Error(t, err)

	changed, err := a.Replace(list)
	require.NoError(t, err)
	assert.True(t, changed)
	_, err = a.Resolve(capability)
	require.Equal(t, agent.ErrorFailedPrecondition, agent.CodeOf(err))
	current := a.Snapshot(agent.StateIdle).Background
	require.Len(t, current, 1)
	resolved, err = a.Resolve(current[0].Cancel)
	require.NoError(t, err)
	assert.True(t, native.Equal(resolved))

	task.TerminalID = "second-reference"
	_, err = a.Replace([]agent.BackgroundWork{task})
	require.Error(t, err)
}
