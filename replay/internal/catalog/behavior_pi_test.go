package catalog

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/zoumo/agent-sdk-go/internal/replay/tool"
)

func TestPiOnlyReusesTheExactAdoptedCapture(t *testing.T) {
	baseline := &BehaviorMaterial{
		Verification: "passed", Adoption: "admitted", DescriptorSHA256: "descriptor",
	}
	selected := BehaviorSelection{
		BehaviorIdentity: BehaviorIdentity{BehaviorRef: BehaviorRef{Case: "conversation.append-during-execution"}, Provider: "pi"},
		Admission:        true, Binding: BehaviorBinding{BaselineMaterial: baseline},
	}
	assert.True(t, reusePiBaseline(selected, nil, baseline.DescriptorSHA256))
	assert.False(t, reusePiBaseline(selected, nil, "another descriptor"))
	assert.False(t, reusePiBaseline(selected, nil, ""))
	selected.Case = "conversation.observe-follow-up-receipt"
	assert.False(t, reusePiBaseline(selected, nil, baseline.DescriptorSHA256))
	selected.Case = "session.stop-core"
	assert.False(t, reusePiBaseline(selected, nil, baseline.DescriptorSHA256))
	assert.True(t, reusePiBaseline(selected, tool.Object{"piAdmission": true}, baseline.DescriptorSHA256))

	selected.Case = "history.discover-session-metadata"
	selected.Binding.MaterialID = "SDK-CASE-033"
	selected.Admission = false
	assert.True(t, reusePiBaseline(selected, nil, baseline.DescriptorSHA256))
	assert.False(t, reusePiBaseline(selected, nil, "another descriptor"))
}
