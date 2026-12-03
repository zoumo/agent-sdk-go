package catalog

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
)

// BehaviorIdentity identifies the contract used for a selection. LegacyCase
// identifies the driver plan and never changes a frozen material's identity.
type BehaviorIdentity struct {
	BehaviorRef
	Provider        string `json:"provider"`
	LegacyCase      string `json:"legacyCase"`
	ContractVersion string `json:"contractVersion"`
	AdmissionSHA256 string `json:"admissionSHA256"`
}

// BehaviorSelection carries the effective contract, binding and requirements.
type BehaviorSelection struct {
	previousAdmissionSHA256 string
	BehaviorIdentity
	Title            string            `json:"title"`
	Goal             Goal              `json:"goal"`
	AdmissionVersion string            `json:"admissionVersion"`
	Admission        bool              `json:"admission"`
	Assertions       map[string]string `json:"assertions"`
	ProviderChecks   []string          `json:"providerChecks,omitempty"`
	Binding          BehaviorBinding   `json:"binding"`
	LegacySplit      bool              `json:"legacySplit"`
}

// MatchesRecordedBehavior accepts this behavior's frozen identity from the
// current or previous admission manifest. The admission requirement for the
// current run is still evaluated against the current selection.
func (s BehaviorSelection) MatchesRecordedBehavior(recorded BehaviorIdentity) bool {
	if recorded == s.BehaviorIdentity {
		return true
	}
	if s.Case == "decision.cancel-command" || s.previousAdmissionSHA256 == "" || recorded.AdmissionSHA256 != s.previousAdmissionSHA256 {
		return false
	}
	recorded.AdmissionSHA256 = s.AdmissionSHA256
	return recorded == s.BehaviorIdentity
}

func (s *BehaviorSnapshot) Resolve(provider, selector, variant string) (BehaviorSelection, error) {
	key, bracket, qualified := strings.Cut(selector, "[")
	if qualified {
		if variant != "" {
			return BehaviorSelection{}, errors.New("specify a variant in the case selector or separately")
		}
		variant = strings.TrimSuffix(bracket, "]")
		if !strings.HasSuffix(bracket, "]") || !labelPattern.MatchString(variant) {
			return BehaviorSelection{}, fmt.Errorf("invalid case selector %q: use case[variant]", selector)
		}
	} else if variant != "" && !labelPattern.MatchString(variant) {
		return BehaviorSelection{}, fmt.Errorf("invalid variant %q", variant)
	}
	legacy := strings.HasPrefix(key, "SDK-CASE-")
	if legacy && variant != "" {
		return BehaviorSelection{}, fmt.Errorf("qualify a behavior key with variant %q", variant)
	}
	var candidates []BehaviorRef
	for _, behavior := range s.Cases {
		for _, execution := range behavior.Executions {
			if (legacy && execution.LegacyCase == key) || (!legacy && behavior.Key == key) {
				candidates = append(candidates, BehaviorRef{Case: behavior.Key, Variant: execution.Variant})
			}
		}
	}
	if len(candidates) == 0 {
		return BehaviorSelection{}, fmt.Errorf("unknown behavior or legacy case %q", key)
	}
	if legacy && len(candidates) == 1 {
		variant = candidates[0].Variant
	}
	var choices []string
	for _, candidate := range candidates {
		choices = append(choices, candidate.String())
		if candidate.Variant == variant && (!legacy || len(candidates) == 1) {
			return s.selectBehavior(provider, candidate)
		}
	}
	slices.Sort(choices)
	if variant != "" {
		return BehaviorSelection{}, fmt.Errorf("unknown variant %q for %s; select %s", variant, key, strings.Join(choices, ", "))
	}
	return BehaviorSelection{}, fmt.Errorf("case %q requires a qualified selection; select %s", key, strings.Join(choices, ", "))
}

func (s *BehaviorSnapshot) selectBehavior(provider string, ref BehaviorRef) (BehaviorSelection, error) {
	for _, behavior := range s.Cases {
		if behavior.Key != ref.Case {
			continue
		}
		for _, execution := range behavior.Executions {
			if execution.Variant != ref.Variant {
				continue
			}
			return s.selection(provider, ref, behavior, execution)
		}
	}
	return BehaviorSelection{}, fmt.Errorf("unknown behavior %s", ref)
}

func (s *BehaviorSnapshot) selection(provider string, ref BehaviorRef, behavior Behavior, execution BehaviorExecution) (BehaviorSelection, error) {
	if provider == "" {
		var providers []string
		for name, binding := range execution.Bindings {
			if binding.Mode == "live-selected-path" {
				providers = append(providers, name)
			}
		}
		if len(providers) != 1 {
			slices.Sort(providers)
			return BehaviorSelection{}, fmt.Errorf("case %s has %d live provider bindings (%s); specify --agent", ref, len(providers), strings.Join(providers, ", "))
		}
		provider = providers[0]
	}
	binding, ok := execution.Bindings[provider]
	if !ok {
		return BehaviorSelection{}, fmt.Errorf("case %s has no binding for provider %q", ref, provider)
	}
	result := BehaviorSelection{
		previousAdmissionSHA256: s.previousAdmissionSHA256,
		BehaviorIdentity: BehaviorIdentity{
			BehaviorRef: ref, Provider: provider, LegacyCase: execution.LegacyCase,
			ContractVersion: s.ContractVersion, AdmissionSHA256: s.Admission.SHA256,
		},
		Title: behavior.Title, AdmissionVersion: s.Admission.Version,
		Assertions: maps.Clone(behavior.Assertions), Binding: binding,
		ProviderChecks: slices.Clone(execution.ProviderChecks[provider]),
	}
	if result.Assertions == nil {
		result.Assertions = make(map[string]string, len(execution.Assertions))
	}
	maps.Copy(result.Assertions, execution.Assertions)
	for _, goal := range s.Goals {
		if goal.ID == behavior.Goal {
			result.Goal = goal
			break
		}
	}
	result.Admission = slices.Contains(s.Admission.Items, AdmissionItem{Provider: provider, BehaviorRef: ref})
	for _, other := range s.Cases {
		for _, alternative := range other.Executions {
			if alternative.LegacyCase == execution.LegacyCase && (other.Key != ref.Case || alternative.Variant != ref.Variant) {
				result.LegacySplit = true
			}
		}
	}
	return result, nil
}
