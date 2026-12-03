package simulate

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/replay"
)

func TestPiSplitsEvidenceFromTheSameDeliveries(t *testing.T) {
	data := `{"type":"unrelated"}
{"type":"pi.behavior.assertion","assertion":"open-instruction","detail":"first turn returned the Open marker"}
{"type":"pi.behavior.assertion","assertion":"same-session","detail":"original session"}
{"type":"pi.behavior.assertion","assertion":"resume-instruction","detail":"second turn returned the Resume marker"}`
	for _, row := range []struct {
		name     string
		required map[string]string
		want     []replay.BehaviorAssertion
	}{
		{"open", map[string]string{"open-instruction": "must use Open marker"}, []replay.BehaviorAssertion{
			{ID: "open-instruction", ExecutionID: "one-execution", Observation: "sdk/deliveries.jsonl#record=2"},
		}},
		{"resume", map[string]string{"resume-instruction": "must use Resume marker", "same-session": "must keep native ID"}, []replay.BehaviorAssertion{
			{ID: "same-session", ExecutionID: "one-execution", Observation: "sdk/deliveries.jsonl#record=3"},
			{ID: "resume-instruction", ExecutionID: "one-execution", Observation: "sdk/deliveries.jsonl#record=4"},
		}},
	} {
		t.Run(row.name, func(t *testing.T) {
			got, err := readPiBehavior(replay.BehaviorSelection{Assertions: row.required}, "one-execution", json.NewDecoder(strings.NewReader(data)))
			require.NoError(t, err)
			require.Equal(t, row.want, got)
		})
	}
}
