package catalog

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/internal/replay/tool"
	"github.com/zoumo/agent-sdk-go/replay/data"
	"github.com/zoumo/agent-sdk-go/replay/internal/builtin"
)

func TestUnavailableVerifierReportsCapabilityAndReason(t *testing.T) {
	for _, mode := range []string{"unsupported", "planned"} {
		t.Run(mode, func(t *testing.T) {
			bound := tool.Object{"scenario": tool.Object{
				"mode": mode, "reason": "document input is unavailable on this path",
			}}
			err := CheckVerifierPlan(bound, bound)
			require.EqualError(t, err, "official case binding is "+mode+": document input is unavailable on this path")
		})
	}
}

func TestRevisedAcceptanceChecksPreserveFrozenRecordingPlans(t *testing.T) {
	for _, id := range []string{"SDK-CASE-005", "SDK-CASE-027", "SDK-CASE-031", "SDK-CASE-033", "SDK-CASE-041"} {
		t.Run(id, func(t *testing.T) {
			material, _, err := builtin.Select("codex", id)
			require.NoError(t, err)
			var recorded tool.Object
			require.NoError(t, json.Unmarshal(material.Plan, &recorded))
			bound, err := Load(data.Scenarios(), Selection{
				Provider: material.Provider,
				Case:     material.CaseID,
				Model:    tool.Str(recorded["model"]),
			})
			require.NoError(t, err)
			require.NoError(t, CheckVerifierPlan(recorded, bound))
		})
	}
}
