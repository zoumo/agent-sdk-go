package official

import (
	"errors"
	"fmt"

	"github.com/zoumo/agent-sdk-go/internal/replay/tool"
	"github.com/zoumo/agent-sdk-go/replay/data"
	"github.com/zoumo/agent-sdk-go/replay/internal/catalog"
	"github.com/zoumo/agent-sdk-go/replay/internal/lifecycle"
)

func verifyBehavior(fixture *lifecycle.Fixture, plan tool.Object, descriptorSHA256 string) (*catalog.BehaviorSelection, error) {
	identity := fixture.Source.Behavior
	if identity != nil {
		if _, err := lifecycle.LoadPlan(fixture); err != nil {
			return nil, err
		}
	} else {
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
	if *identity != selected.BehaviorIdentity {
		return nil, errors.New("official material belongs to a different behavior contract or admission manifest")
	}
	if err := catalog.CheckBehaviorCandidate(data.Scenarios(), selected, plan, descriptorSHA256); err != nil {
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
		if selected.Case != "tools.call-external-mcp" {
			return nil, nil
		}
	default:
		return nil, nil
	}
	var assertions []catalog.BehaviorAssertion
	for _, check := range []struct{ id, receipt string }{
		{"tool-call", "mcp-tool-call"}, {"tool-result", "mcp-tool-result"}, {"execution-result", "turn/completed"},
	} {
		observed := false
		for index, receipt := range tool.Array(report["receipts"]) {
			if tool.Obj(receipt)[check.receipt] != nil {
				assertions = append(assertions, catalog.BehaviorAssertion{
					ID: check.id, ExecutionID: executionID,
					Observation: fmt.Sprintf("replay-report.json#/receipts/%d", index),
				})
				observed = true
				break
			}
		}
		if !observed {
			return assertions, fmt.Errorf("official evidence lacks receipt for %s", check.id)
		}
	}
	return assertions, nil
}
