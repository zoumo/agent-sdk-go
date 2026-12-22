package simulate

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/replay"
)

func TestRegressionEvidence(t *testing.T) {
	t.Run("granted permissions survive a failed turn", func(t *testing.T) {
		requested := map[string]any{"network": map[string]any{"enabled": true}}
		params := map[string]any{"threadId": "root", "turnId": "target", "permissions": requested}
		result := map[string]any{"scope": "turn", "permissions": requested}
		turn := map[string]any{"id": "target", "status": "failed"}
		trace := nativeTrace{
			{1, "s2c", map[string]any{"method": "item/permissions/requestApproval", "id": 7, "params": params}},
			{2, "c2s", map[string]any{"id": 7, "result": result}},
			{3, "s2c", map[string]any{"method": "turn/completed", "params": map[string]any{"threadId": "root", "turn": turn}}},
		}
		selected := replay.BehaviorSelection{BehaviorIdentity: replay.BehaviorIdentity{BehaviorRef: replay.BehaviorRef{Case: "decision.grant-extra-permissions", Variant: "turn"}}}
		var o observations
		trace.permissions(&o, selected)
		require.Len(t, o.assertions, 3)
		require.Contains(t, o.assertions[2].Observation, "status=failed")
		turn["id"] = "other"
		o.assertions = nil
		trace.permissions(&o, selected)
		require.Len(t, o.assertions, 2)
		result["permissions"] = map[string]any{"fileSystem": true}
		o.assertions = nil
		trace.permissions(&o, selected)
		require.Len(t, o.assertions, 1)
	})

	t.Run("questions require offered values and the requesting turn", func(t *testing.T) {
		question := map[string]any{"id": "color", "options": []any{map[string]any{"label": "Blue"}}}
		request := map[string]any{"threadId": "root", "turnId": "one", "questions": []any{question}}
		choice := map[string]any{"answers": []any{"Red"}}
		answer := map[string]any{"answers": map[string]any{"color": choice}}
		trace := nativeTrace{
			{1, "s2c", map[string]any{"method": "item/tool/requestUserInput", "id": 1, "params": request}},
			{2, "s2c", map[string]any{"method": "turn/started", "params": map[string]any{"threadId": "child", "turn": map[string]any{"id": "two"}}}},
			{3, "c2s", map[string]any{"id": 1, "result": answer}},
		}
		check := func(want int) {
			t.Helper()
			var o observations
			trace.questions(&o, replay.BehaviorSelection{}, false)
			require.Len(t, o.assertions, want)
		}
		check(1)
		choice["answers"] = []any{"Blue"}
		for _, pair := range [][2]string{{"child", "two"}, {"root", "one"}} {
			thread, turn := pair[0], pair[1]
			message := map[string]any{"threadId": thread, "turnId": turn, "item": map[string]any{"type": "agentMessage", "text": "Blue"}}
			done := map[string]any{"threadId": thread, "turn": map[string]any{"id": turn, "status": "completed"}}
			trace = append(trace, nativeRecord{len(trace) + 1, "s2c", map[string]any{"method": "item/completed", "params": message}}, nativeRecord{len(trace) + 2, "s2c", map[string]any{"method": "turn/completed", "params": done}})
			if thread == "child" {
				check(2)
			} else {
				check(3)
			}
		}
	})
	t.Run("later child turns preserve earlier overlap", func(t *testing.T) {
		var trace nativeTrace
		add := func(thread, turn, phase string) {
			params := map[string]any{"threadId": thread, "turn": map[string]any{"id": turn, "status": phase}}
			trace = append(trace, nativeRecord{len(trace) + 1, "s2c", map[string]any{"method": "turn/" + phase, "params": params}})
		}
		add("a", "first", "started")
		add("b", "other", "started")
		add("a", "wrong", "completed")
		add("b", "other", "completed")
		var o observations
		parents := map[string]string{"a": "root", "b": "root"}
		trace.childTiming(&o, parents, false, nil)
		require.Empty(t, o.assertions)
		add("a", "first", "completed")
		add("a", "later", "started")
		add("a", "later", "completed")
		trace.childTiming(&o, parents, false, nil)
		require.Len(t, o.assertions, 1)
		require.Equal(t, "overlap", o.assertions[0].ID)
	})
}
