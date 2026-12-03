package catalog

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"

	"github.com/zoumo/agent-sdk-go/internal/replay/tool"
)

var ErrHistoricalBehaviorMaterial = errors.New("frozen material lacks the selected behavior contract")

func PlanBehavior(plan tool.Object) (*BehaviorIdentity, error) {
	value, present := plan["behavior"]
	if !present {
		return nil, nil
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	var identity BehaviorIdentity
	if err := json.Unmarshal(raw, &identity); err != nil {
		return nil, fmt.Errorf("decode frozen behavior identity: %w", err)
	}
	if identity.Case == "" || identity.LegacyCase == "" || identity.Provider == "" ||
		!versionPattern.MatchString(identity.ContractVersion) || !digestPattern.MatchString(identity.AdmissionSHA256) {
		return nil, errors.New("invalid frozen behavior identity")
	}
	return &identity, nil
}

// CheckBehaviorMaterial binds the selected contract to immutable plan bytes.
// A legacy candidate can serve a unique successor with the current driver
// contract. A provider may also replay an explicitly supported full split flow.
func CheckBehaviorMaterial(scenarios fs.FS, selected BehaviorSelection, plan tool.Object) error {
	if plan["caseId"] != selected.LegacyCase || plan["provider"] != selected.Provider {
		return fmt.Errorf("material does not match %s/%s (%s)", selected.Provider, selected.BehaviorRef, selected.LegacyCase)
	}
	frozen, err := PlanBehavior(plan)
	if err != nil {
		return err
	}
	if frozen != nil && !selected.MatchesRecordedBehavior(*frozen) && !codexSharedBehaviorCapture(selected, *frozen) {
		return fmt.Errorf("material behavior differs from selected %s/%s", selected.Provider, selected.BehaviorRef)
	}
	selection := Selection{Provider: selected.Provider, Case: selected.LegacyCase, Model: tool.Str(plan["model"])}
	if frozen == nil && antigravityCompleteHistoricalFlow(selected) {
		if _, err := ResolveVerifierPlan(scenarios, selection, plan); err != nil {
			return fmt.Errorf("%w: %s: %w", ErrHistoricalBehaviorMaterial, selected.BehaviorRef, err)
		}
		return nil
	}
	if frozen == nil && selected.LegacySplit && !codexFrozenSplitCandidate(selected, plan) {
		return fmt.Errorf("%w: %s/%s shares %s with other behaviors", ErrHistoricalBehaviorMaterial,
			selected.Provider, selected.BehaviorRef, selected.LegacyCase)
	}
	bound, err := Load(scenarios, selection)
	if err != nil {
		return err
	}
	if err := CheckVerifierPlan(plan, bound); err != nil {
		if frozen == nil && selected.Provider == "codex" && selected.Case == "conversation.append-during-execution" {
			// The earlier plan also sends the whole second input. Its public
			// SDK verifier additionally consumes the native reply.
			_, legacyErr := ResolveVerifierPlan(scenarios, selection, plan)
			if legacyErr == nil {
				return nil
			}
		}
		if frozen == nil {
			return fmt.Errorf("%w: %s: %w", ErrHistoricalBehaviorMaterial, selected.BehaviorRef, err)
		}
		return err
	}
	return nil
}

// CheckBehaviorCandidate also permits a provider's audited, adopted baseline
// material. The descriptor binds every original byte, including secondary
// connections. The selected behavior still needs independent current evidence.
func CheckBehaviorCandidate(scenarios fs.FS, selected BehaviorSelection, plan tool.Object, descriptorSHA256 string) error {
	err := CheckBehaviorMaterial(scenarios, selected, plan)
	if err == nil {
		return nil
	}
	frozen, identityErr := PlanBehavior(plan)
	if identityErr != nil {
		return err
	}
	canReuse := reuseClaudeBaseline(selected, frozen, descriptorSHA256) ||
		(frozen == nil && reusePiBaseline(selected, plan, descriptorSHA256))
	if !canReuse || (frozen == nil && !errors.Is(err, ErrHistoricalBehaviorMaterial)) {
		return err
	}
	_, err = ResolveVerifierPlan(scenarios, Selection{
		Provider: selected.Provider, Case: selected.LegacyCase, Model: tool.Str(plan["model"]),
	}, plan)
	return err
}
