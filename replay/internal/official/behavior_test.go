package official

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/internal/replay/tool"
	"github.com/zoumo/agent-sdk-go/replay/internal/catalog"
)

func TestOfficialProofDoesNotClaimSDKOnlyObservations(t *testing.T) {
	for _, provider := range []string{"claude", "antigravity", "pi", "codex"} {
		t.Run(provider, func(t *testing.T) {
			selected := &catalog.BehaviorSelection{
				BehaviorIdentity: catalog.BehaviorIdentity{
					Provider: provider, BehaviorRef: catalog.BehaviorRef{Case: "tools.call-external-mcp", Variant: "stdio"},
				},
				Assertions: map[string]string{"tool-call": "called", "tool-result": "returned", "execution-result": "used"},
			}
			report := tool.Object{
				"mcp": tool.Object{"transport": "stdio", "request": "request", "marker": "marker", "call": "call", "token": "token"},
				"receipts": []any{
					tool.Object{"external-mcp": tool.Object{"transport": "stdio"}, "mcp-tool-call": "call"},
					tool.Object{"mcp-tool-result": "result"},
					tool.Object{"turn/completed": "done"},
				},
				"turns": []any{"done"},
			}
			proof, err := officialBehaviorAssertions(selected, report, "run")
			require.NoError(t, err)
			require.True(t, coversSelectedBehavior(selected, proof))
			selected.Assertions["sdk-only"] = "observed in the unified SDK stream"
			partial, err := officialBehaviorAssertions(selected, report, "run")
			require.NoError(t, err)
			require.Equal(t, proof, partial)
			require.False(t, coversSelectedBehavior(selected, partial))
			delete(selected.Assertions, "tool-call")
			require.False(t, coversSelectedBehavior(selected, partial), "equal counts with different IDs")
			_, err = officialBehaviorAssertions(selected, tool.Object{}, "run")
			require.Error(t, err)
		})
	}
}

func TestClaudeMissingDriverReceiptFailsEvenWhenSDKDoesNotRequireIt(t *testing.T) {
	selected := catalog.BehaviorSelection{Assertions: map[string]string{"tool-call": "called"}}
	selected.Case = "tools.use-file-tool"
	report := tool.Object{"receipts": []any{tool.Object{"tool-decision": tool.Object{"name": "Write"}}}}
	_, err := claudeBehaviorAssertions(selected, report, "run")
	require.ErrorContains(t, err, "fixture-file-result")
}

func TestClaudeNativeFailureDoesNotProveSDKDelivery(t *testing.T) {
	selected := &catalog.BehaviorSelection{Assertions: map[string]string{"execution-failure": "SDK failure delivery"}}
	selected.Provider = "claude"
	selected.Case = "session.execution-failure"
	failure := tool.Object{
		"sessionId": "session", "submission": "input", "toolUseId": "read", "resultId": "result",
		"subtype": "error_max_turns", "terminalReason": "max_turns", "isError": true,
	}
	receipt := tool.Object{"execution-failure": failure}
	report := tool.Object{
		"inputs": float64(1), "results": float64(1),
		"receipts": []any{tool.Object{"peer-process": "main"}, receipt},
	}
	proof, err := officialBehaviorAssertions(selected, report, "run")
	require.NoError(t, err)
	require.Empty(t, proof)
	require.False(t, coversSelectedBehavior(selected, proof))

	for key, invalid := range map[string]any{
		"sessionId": "", "submission": " ", "toolUseId": nil, "resultId": nil,
		"subtype": "success", "terminalReason": "interrupted", "isError": false,
	} {
		t.Run(key, func(t *testing.T) {
			original := failure[key]
			failure[key] = invalid
			_, err := officialBehaviorAssertions(selected, report, "run")
			failure[key] = original
			require.Error(t, err)
		})
	}
	report["results"] = float64(2)
	require.Error(t, validateClaudeExecutionFailure(report))
	report["results"] = float64(1)
	report["receipts"] = []any{receipt, receipt}
	require.Error(t, validateClaudeExecutionFailure(report))
	report["receipts"] = []any{tool.Object{"interrupted-result": failure}}
	require.Error(t, validateClaudeExecutionFailure(report))
}
