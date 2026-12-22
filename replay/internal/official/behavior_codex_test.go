package official

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/internal/replay/tool"
	"github.com/zoumo/agent-sdk-go/replay/internal/catalog"
)

func TestCodexResumeProof(t *testing.T) {
	selected := &catalog.BehaviorSelection{Assertions: map[string]string{
		"same-session": "resumed", "continuation-result": "answered",
	}}
	selected.Provider = "codex"
	selected.Case = "session.resume-with-context"
	result := tool.Object{"thread": tool.Object{"id": "saved"}}
	start := tool.Object{"thread/start": tool.Object{"result": result}}
	resume := func(id string) tool.Object {
		return tool.Object{"thread/resume": tool.Object{
			"params": tool.Object{"threadId": id}, "result": result,
		}}
	}
	completed := func(id string) tool.Object {
		return tool.Object{"turn/completed": tool.Object{
			"threadId": "saved", "turn": tool.Object{"id": id, "status": "completed"},
		}}
	}
	first, second := completed("setup"), completed("answer")
	attach := resume("saved")
	report := tool.Object{"receipts": []any{start, first, attach, second}}
	proof, err := officialBehaviorAssertions(selected, report, "run")
	require.NoError(t, err)
	require.True(t, coversSelectedBehavior(selected, proof))
	require.Equal(t, "replay-report.json#/receipts/2/thread/resume", proof[0].Observation)
	require.Equal(t, "replay-report.json#/receipts/3/turn/completed", proof[1].Observation)

	selected.Assertions["resume-config"] = "SDK observes the resumed configuration"
	partial, err := officialBehaviorAssertions(selected, report, "run")
	require.NoError(t, err)
	require.Equal(t, proof, partial)
	require.False(t, coversSelectedBehavior(selected, partial))

	for name, receipts := range map[string][]any{
		"missing resume":       {start, first, second},
		"missing continuation": {start, first, attach},
		"wrong thread":         {start, first, resume("other"), second},
		"reused setup":         {start, first, attach, first},
		"premature completion": {start, first, second, attach},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := officialBehaviorAssertions(selected, tool.Object{"receipts": receipts}, "run")
			require.Error(t, err)
		})
	}
}
