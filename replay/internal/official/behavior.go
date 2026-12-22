package official

import (
	"errors"

	"github.com/zoumo/agent-sdk-go/internal/replay/tool"
	"github.com/zoumo/agent-sdk-go/replay/data"
	"github.com/zoumo/agent-sdk-go/replay/internal/catalog"
	"github.com/zoumo/agent-sdk-go/replay/internal/lifecycle"
)

func verifyBehavior(fixture *lifecycle.Fixture, plan tool.Object, descriptorSHA256 string) (*catalog.BehaviorSelection, error) {
	// The fixture selects the behavior. Current material owns the frozen plan.
	identity := fixture.Source.Behavior
	if identity == nil {
		// Imported official captures may carry their original behavior. Older
		// frozen packages keep their original verifier identity.
		var err error
		identity, err = catalog.PlanBehavior(plan)
		if err != nil {
			return nil, err
		}
		if identity == nil {
			return nil, nil
		}
	}
	selected, err := lifecycle.ResolveBehavior(fixture.AgentType, identity.Case, identity.Variant)
	if err != nil {
		return nil, err
	}
	if !selected.MatchesRecordedBehavior(*identity) {
		return nil, errors.New("official material belongs to a different behavior contract")
	}
	if err := catalog.CheckBehaviorCandidate(data.Behavior(), selected, plan, descriptorSHA256); err != nil {
		return nil, err
	}
	return &selected, nil
}

func officialBehaviorAssertions(selected *catalog.BehaviorSelection, report tool.Object, executionID string) ([]catalog.BehaviorAssertion, error) {
	if selected == nil {
		return nil, nil
	}
	switch selected.Provider {
	case "claude":
		return claudeBehaviorAssertions(*selected, report, executionID)
	case "antigravity":
		return antigravityOfficialAssertions(*selected, report, executionID)
	case "pi":
		return piOfficialAssertions(selected, report, executionID)
	case "codex":
		return codexBehaviorAssertions(selected, report, executionID)
	default:
		return nil, nil
	}
}

// Official receipts prove only the observations available to the native
// driver. SDK-only checks remain unverified until simulation observes them.
func coversSelectedBehavior(selected *catalog.BehaviorSelection, assertions []catalog.BehaviorAssertion) bool {
	if selected == nil || len(selected.Assertions) == 0 {
		return false
	}
	seen := make(map[string]bool, len(assertions))
	for _, assertion := range assertions {
		if seen[assertion.ID] || assertion.ExecutionID == "" || assertion.ExecutionID != assertions[0].ExecutionID || assertion.Observation == "" {
			return false
		}
		seen[assertion.ID] = true
	}
	for id := range selected.Assertions {
		if !seen[id] {
			return false
		}
	}
	return true
}
