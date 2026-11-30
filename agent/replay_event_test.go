package agent_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
)

func TestReplayEventJSON(t *testing.T) {
	history := validEvent("saved-item", agent.AgentMessage{
		MessageID: "saved-item", Content: []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: "saved"}}},
	})
	history.Replay = &agent.ReplaySource{NativeRecordID: "record", NativeParentID: "parent", Native: json.RawMessage(`{"id":"record","n":9007199254740993}`)}
	history.Meta = map[string]any{"timeSource": "import_observation"}
	completed := validEvent("", agent.ReplayCompletedPayload{Verification: "fixed boundary", Meta: map[string]any{"atomic": false}})
	for _, event := range []agent.Event{history, completed} {
		encoded, err := json.Marshal(event)
		require.NoError(t, err)
		require.Contains(t, string(encoded), `"type":"`+string(event.Type())+`"`)
		var decoded agent.Event
		require.NoError(t, json.Unmarshal(encoded, &decoded))
		require.Equal(t, event, decoded)
	}
	history.Replay.NativeRecordID = ""
	require.Error(t, history.Validate())
	completed.Replay = history.Replay
	require.Error(t, completed.Validate())
	completed.Replay = nil
	completed.ItemID = "item"
	require.Error(t, completed.Validate())
}
