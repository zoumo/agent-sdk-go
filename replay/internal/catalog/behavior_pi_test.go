package catalog

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/zoumo/agent-sdk-go/internal/replay/tool"
)

func TestPiOnlyReusesTheExactAdoptedCapture(t *testing.T) {
	baseline := &BehaviorMaterial{
		Verification: "passed", Adoption: "admitted",
		PlanSHA256: "plan", ManifestSHA256: "manifest", RecordingSHA256: "recording",
	}
	digests := BehaviorMaterialIdentity{
		PlanSHA256: baseline.PlanSHA256, ManifestSHA256: baseline.ManifestSHA256, RecordingSHA256: baseline.RecordingSHA256,
	}
	selected := BehaviorSelection{
		BehaviorIdentity: BehaviorIdentity{BehaviorRef: BehaviorRef{Case: "conversation.append-during-execution"}, Provider: "pi"},
		Admission:        true, Binding: BehaviorBinding{BaselineMaterial: baseline},
	}
	assert.True(t, piAdoptedBehavior(selected, nil, digests))
	modified := digests
	modified.RecordingSHA256 = "another recording"
	assert.False(t, piAdoptedBehavior(selected, nil, modified))
	selected.Case = "conversation.observe-follow-up-receipt"
	assert.False(t, piAdoptedBehavior(selected, nil, digests))
	selected.Case = "session.stop-core"
	assert.False(t, piAdoptedBehavior(selected, nil, digests))
	assert.True(t, piAdoptedBehavior(selected, tool.Object{"piAdmission": true}, digests))

	selected.Case = "history.discover-session-metadata"
	selected.LegacyCase = "SDK-CASE-033"
	selected.Admission = false
	assert.True(t, piAdoptedBehavior(selected, nil, digests))
	assert.False(t, piAdoptedBehavior(selected, nil, modified))
}
