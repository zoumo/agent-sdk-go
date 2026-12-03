package official

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/internal/replay/tool"
	"github.com/zoumo/agent-sdk-go/replay/internal/catalog"
)

func TestPiOfficialEvidenceRequiresTheSelectedTransport(t *testing.T) {
	selected := &catalog.BehaviorSelection{
		BehaviorIdentity: catalog.BehaviorIdentity{
			Provider:    "pi",
			BehaviorRef: catalog.BehaviorRef{Case: "tools.call-external-mcp", Variant: "streamable-http"},
		},
		Assertions: map[string]string{"tool-call": "called", "tool-result": "returned", "execution-result": "used"},
	}
	report := tool.Object{
		"mcp":      tool.Object{"transport": "stdio", "call": "fixture-call", "token": "returned fixture token"},
		"receipts": []any{tool.Object{"reply": "returned fixture token"}},
	}
	_, err := officialBehaviorAssertions(selected, report, "execution-id")
	require.ErrorContains(t, err, "wrong transport")
	tool.Obj(report["mcp"])["transport"] = "http"
	assertions, err := officialBehaviorAssertions(selected, report, "execution-id")
	require.NoError(t, err)
	require.Len(t, assertions, 3)
	require.Equal(t, "replay-report.json#/receipts/0", assertions[0].Observation)
}

func TestPiOfficialEvidenceSeparatesTheOpenAndResumeInstruction(t *testing.T) {
	report := tool.Object{"additionalSystemPrompt": tool.Object{"open": "CEDAR_OPEN_045"}}
	selected := &catalog.BehaviorSelection{
		BehaviorIdentity: catalog.BehaviorIdentity{Provider: "pi"},
	}
	selected.Case = "config.append-system-instruction-at-open"
	selected.Assertions = map[string]string{"open-instruction": "used the Open instruction"}
	assertions, err := officialBehaviorAssertions(selected, report, "execution-id")
	require.NoError(t, err)
	require.Len(t, assertions, 1)
	selected.Case = "config.replace-system-instruction-at-resume"
	selected.Assertions = map[string]string{"resume-instruction": "used the Resume instruction", "same-session": "kept the ID"}
	_, err = officialBehaviorAssertions(selected, report, "execution-id")
	require.ErrorContains(t, err, "lacks resume-instruction")
}
