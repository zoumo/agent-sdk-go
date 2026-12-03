package catalog

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"regexp"
	"slices"
	"strings"
)

// BehaviorRef names one independently executable behavior. Variant is empty
// only for a behavior that has no named variants.
type BehaviorRef struct {
	Case    string `json:"case"`
	Variant string `json:"variant,omitempty"`
}

func (r BehaviorRef) String() string {
	if r.Variant == "" {
		return r.Case
	}
	return r.Case + "[" + r.Variant + "]"
}

type Goal struct {
	ID      string   `json:"id"`
	Title   string   `json:"title"`
	Related []string `json:"related,omitempty"`
}

type Journey struct {
	ID          string        `json:"id"`
	Title       string        `json:"title"`
	Description string        `json:"description,omitempty"`
	Cases       []BehaviorRef `json:"cases"`
}

type Behavior struct {
	Key        string              `json:"key"`
	Goal       string              `json:"goal"`
	Title      string              `json:"title"`
	Assertions map[string]string   `json:"assertions"`
	Executions []BehaviorExecution `json:"executions"`
}

type BehaviorExecution struct {
	Variant        string                     `json:"variant,omitempty"`
	LegacyCase     string                     `json:"legacyCase"`
	Preconditions  string                     `json:"preconditions"`
	PublicPath     []string                   `json:"publicPath"`
	Steps          []string                   `json:"steps"`
	Assertions     map[string]string          `json:"assertions,omitempty"`
	LegacyChecks   map[string][]string        `json:"legacyChecks,omitempty"`
	ProviderChecks map[string][]string        `json:"providerChecks,omitempty"`
	Bindings       map[string]BehaviorBinding `json:"-"`
}

// BehaviorBinding contains the effective baseline execution mode and the
// provider's native setup and protocol requirements. A baseline material is
// a historical candidate, with qualification for its original scope.
type BehaviorBinding struct {
	Binding
	DriverProfile    string
	PublicPath       []string
	Connections      []string
	Native           json.RawMessage
	BaselineMaterial *BehaviorMaterial
}

type BehaviorQualification struct {
	Method      string
	QualifiedAt string
}

type BehaviorMaterial struct {
	Provider         string
	LegacyCase       string
	Path             string
	DescriptorSHA256 string
	PlanSHA256       string
	ManifestSHA256   string
	RecordingSHA256  string
	Verification     string
	Adoption         string
	Qualification    BehaviorQualification
}

type AdmissionItem struct {
	Provider string
	BehaviorRef
}

type Admission struct {
	Version         string
	ContractVersion string
	SHA256          string
	Items           []AdmissionItem
}

type BehaviorSnapshot struct {
	previousAdmissionSHA256        string
	CatalogSHA256                  string     `json:"-"`
	BaselineMaterialManifestSHA256 string     `json:"-"`
	SchemaVersion                  int        `json:"schemaVersion"`
	ContractVersion                string     `json:"contractVersion"`
	BaselineRevision               string     `json:"baselineRevision"`
	Goals                          []Goal     `json:"goals"`
	Journeys                       []Journey  `json:"journeys"`
	Cases                          []Behavior `json:"cases"`
	Admission                      Admission  `json:"-"`
}

const AdmissionFile = "admission-v1.1.json"

type admissionManifest struct {
	SchemaVersion   int    `json:"schemaVersion"`
	Version         string `json:"version"`
	ContractVersion string `json:"contractVersion"`
	Requirements    []struct {
		Providers []string      `json:"providers"`
		Items     []BehaviorRef `json:"items"`
	} `json:"requirements"`
}

type frozenCase struct {
	Case
	Profile string
	Checks  map[string]string
}

var (
	labelPattern    = regexp.MustCompile(`^[a-z][a-z0-9]*(-[a-z0-9]+)*$`)
	versionPattern  = regexp.MustCompile(`^[1-9]\d*\.\d+\.\d+$`)
	digestPattern   = regexp.MustCompile(`^[0-9a-f]{64}$`)
	revisionPattern = regexp.MustCompile(`^[0-9a-f]{40}$`)
)

func ReadBehaviors(source, frozen fs.FS, providers []string, materials []BehaviorMaterial) (*BehaviorSnapshot, error) {
	baseline, bindings, err := readFrozenCases(frozen, providers)
	if err != nil {
		return nil, err
	}
	baselineMaterials, err := indexBehaviorMaterials(materials, baseline, providers)
	if err != nil {
		return nil, err
	}
	var snapshot BehaviorSnapshot
	snapshot.CatalogSHA256, err = readBehaviorJSON(source, "catalog.json", &snapshot)
	if err != nil {
		return nil, err
	}
	executions, err := snapshot.validate(baseline, bindings, baselineMaterials)
	if err != nil {
		return nil, err
	}
	snapshot.Admission, err = readAdmission(source, snapshot.ContractVersion, executions, baseline, providers)
	if err != nil {
		return nil, err
	}
	var previous admissionManifest
	snapshot.previousAdmissionSHA256, err = readBehaviorJSON(source, "admission-v1.json", &previous)
	if err != nil {
		return nil, err
	}
	if previous.SchemaVersion != 1 || previous.Version != "1.0.0" || previous.ContractVersion != snapshot.ContractVersion {
		return nil, errors.New("invalid historical admission manifest")
	}
	return &snapshot, nil
}

func (s *BehaviorSnapshot) validate(
	baseline map[string]frozenCase,
	bindings map[string]map[string]json.RawMessage,
	materials map[string]map[string]BehaviorMaterial,
) (map[BehaviorRef]string, error) {
	if s.SchemaVersion != 1 || !versionPattern.MatchString(s.ContractVersion) || !revisionPattern.MatchString(s.BaselineRevision) {
		return nil, errors.New("invalid behavior catalog version or baseline revision")
	}
	goals := map[string]int{}
	for _, goal := range s.Goals {
		if _, exists := goals[goal.ID]; exists || !labelPattern.MatchString(goal.ID) || strings.TrimSpace(goal.Title) == "" {
			return nil, fmt.Errorf("invalid or duplicate goal %q", goal.ID)
		}
		goals[goal.ID] = 0
	}
	if len(goals) == 0 || len(s.Cases) == 0 {
		return nil, errors.New("behavior catalog has no goals or cases")
	}

	cases := map[string]string{}
	executions := map[BehaviorRef]string{}
	legacyChecks := map[string]map[string]bool{}
	for i := range s.Cases {
		behavior := &s.Cases[i]
		domain, name, ok := strings.Cut(behavior.Key, ".")
		if _, exists := cases[behavior.Key]; exists || !ok || !labelPattern.MatchString(domain) || !labelPattern.MatchString(name) {
			return nil, fmt.Errorf("invalid or duplicate behavior key %q", behavior.Key)
		}
		if _, exists := goals[behavior.Goal]; !exists || strings.TrimSpace(behavior.Title) == "" || len(behavior.Executions) == 0 {
			return nil, fmt.Errorf("behavior %s has no valid goal, title or execution", behavior.Key)
		}
		cases[behavior.Key] = behavior.Goal
		goals[behavior.Goal]++
		for j := range behavior.Executions {
			run := &behavior.Executions[j]
			ref := BehaviorRef{Case: behavior.Key, Variant: run.Variant}
			if _, exists := executions[ref]; exists || (run.Variant == "" && len(behavior.Executions) != 1) ||
				(run.Variant != "" && !labelPattern.MatchString(run.Variant)) {
				return nil, fmt.Errorf("invalid or duplicate execution %s", ref)
			}
			old, exists := baseline[run.LegacyCase]
			if !exists {
				return nil, fmt.Errorf("behavior %s references unknown legacy case %q", ref, run.LegacyCase)
			}
			covered := legacyChecks[run.LegacyCase]
			if covered == nil {
				covered = map[string]bool{}
				legacyChecks[run.LegacyCase] = covered
			}
			if err := validateExecution(behavior, run, old, covered); err != nil {
				return nil, fmt.Errorf("behavior %s: %w", ref, err)
			}
			if err := bindExecution(run, old, bindings, materials); err != nil {
				return nil, fmt.Errorf("behavior %s: %w", ref, err)
			}
			executions[ref] = run.LegacyCase
		}
	}
	for id, c := range baseline {
		covered := legacyChecks[id]
		if covered == nil {
			return nil, fmt.Errorf("legacy case %s has no behavior", id)
		}
		for check := range c.Checks {
			if !covered[check] {
				return nil, fmt.Errorf("legacy case %s loses assertion %q", id, check)
			}
		}
	}
	return executions, s.validateNavigation(goals, cases, executions)
}

func validateExecution(behavior *Behavior, run *BehaviorExecution, old frozenCase, covered map[string]bool) error {
	if strings.TrimSpace(run.Preconditions) == "" || !nonemptyLines(run.Steps) || !nonemptyLines(run.PublicPath) {
		return errors.New("missing preconditions, steps or public path")
	}
	assertions := maps.Clone(behavior.Assertions)
	if assertions == nil {
		assertions = map[string]string{}
	}
	for id, text := range run.Assertions {
		if _, exists := assertions[id]; exists {
			return fmt.Errorf("variant duplicates shared assertion %q", id)
		}
		assertions[id] = text
	}
	if len(assertions) == 0 {
		return errors.New("missing assertions")
	}
	for id, text := range assertions {
		if !labelPattern.MatchString(id) || strings.TrimSpace(text) == "" {
			return fmt.Errorf("invalid assertion %q", id)
		}
	}
	for id, targets := range run.LegacyChecks {
		if _, exists := old.Checks[id]; !exists || len(targets) == 0 {
			return fmt.Errorf("invalid legacy assertion reference %s/%s", run.LegacyCase, id)
		}
		seen := map[string]bool{}
		for _, target := range targets {
			if _, exists := assertions[target]; !exists || seen[target] {
				return fmt.Errorf("unknown or duplicate assertion %q for legacy assertion %q", target, id)
			}
			seen[target] = true
		}
		covered[id] = true
	}
	return nil
}

func bindExecution(
	run *BehaviorExecution,
	old frozenCase,
	bindings map[string]map[string]json.RawMessage,
	materials map[string]map[string]BehaviorMaterial,
) error {
	for provider, checks := range run.ProviderChecks {
		if _, exists := old.Bindings[provider]; !exists || !nonemptyLines(checks) {
			return fmt.Errorf("invalid provider checks for %q", provider)
		}
	}
	run.Bindings = make(map[string]BehaviorBinding, len(old.Bindings))
	for provider, binding := range old.Bindings {
		native := bindings[provider][old.ID]
		var details struct {
			Connections []string `json:"recordingConnections"`
		}
		if err := json.Unmarshal(native, &details); err != nil {
			return fmt.Errorf("invalid native binding for %s: %w", provider, err)
		}
		if len(details.Connections) == 0 {
			details.Connections = []string{"main"}
		}
		effective := BehaviorBinding{
			Binding: binding, DriverProfile: old.Profile, Connections: details.Connections,
			Native: slices.Clone(native),
		}
		if material, exists := materials[provider][old.ID]; exists {
			effective.BaselineMaterial = &material
		}
		switch provider {
		case "claude":
			effective.PublicPath = claudeBehaviorPath(old.ID, slices.Clone(run.PublicPath))
		case "pi":
			bindPiBehavior(old.ID, run, &effective)
		}
		run.Bindings[provider] = effective
	}
	return nil
}

func (s *BehaviorSnapshot) validateNavigation(goals map[string]int, cases map[string]string, executions map[BehaviorRef]string) error {
	for _, goal := range s.Goals {
		if goals[goal.ID] == 0 {
			return fmt.Errorf("goal %s has no primary behaviors", goal.ID)
		}
		seen := map[string]bool{}
		for _, key := range goal.Related {
			owner, exists := cases[key]
			if !exists || owner == goal.ID || seen[key] {
				return fmt.Errorf("goal %s has invalid related behavior %q", goal.ID, key)
			}
			seen[key] = true
		}
	}
	journeys := map[string]bool{}
	for _, journey := range s.Journeys {
		if journeys[journey.ID] || !labelPattern.MatchString(journey.ID) || strings.TrimSpace(journey.Title) == "" || len(journey.Cases) < 2 {
			return fmt.Errorf("invalid or duplicate journey %q", journey.ID)
		}
		journeys[journey.ID] = true
		for _, ref := range journey.Cases {
			if _, exists := executions[ref]; !exists {
				return fmt.Errorf("journey %s references unknown execution %s", journey.ID, ref)
			}
		}
	}
	return nil
}

func readAdmission(
	source fs.FS, version string, executions map[BehaviorRef]string, baseline map[string]frozenCase, providers []string,
) (Admission, error) {
	var manifest admissionManifest
	digest, err := readBehaviorJSON(source, AdmissionFile, &manifest)
	if err != nil {
		return Admission{}, err
	}
	if manifest.SchemaVersion != 1 || manifest.Version != "1.1.0" || manifest.ContractVersion != version {
		return Admission{}, errors.New("invalid admission version or incompatible behavior contract")
	}
	result := Admission{Version: manifest.Version, ContractVersion: manifest.ContractVersion, SHA256: digest}
	expected := map[AdmissionItem]bool{}
	for ref, id := range executions {
		if baseline[id].Tier == "admission" {
			for _, provider := range providers {
				expected[AdmissionItem{Provider: provider, BehaviorRef: ref}] = true
			}
		}
	}
	delete(expected, AdmissionItem{Provider: "codex", BehaviorRef: BehaviorRef{Case: "decision.deny-command"}})
	expected[AdmissionItem{Provider: "codex", BehaviorRef: BehaviorRef{Case: "decision.cancel-command"}}] = true
	seen := map[AdmissionItem]bool{}
	for _, group := range manifest.Requirements {
		if len(group.Providers) == 0 || len(group.Items) == 0 {
			return Admission{}, fmt.Errorf("admission %s has an empty requirement group", manifest.Version)
		}
		for _, provider := range group.Providers {
			if !slices.Contains(providers, provider) {
				return Admission{}, fmt.Errorf("admission %s references unknown provider %q", manifest.Version, provider)
			}
			for _, ref := range group.Items {
				item := AdmissionItem{Provider: provider, BehaviorRef: ref}
				if _, exists := executions[ref]; !exists {
					return Admission{}, fmt.Errorf("admission %s references unknown execution %s", manifest.Version, ref)
				}
				if !expected[item] || seen[item] {
					return Admission{}, fmt.Errorf("admission %s includes unexpected or duplicate item %s/%s", manifest.Version, provider, ref)
				}
				seen[item] = true
				result.Items = append(result.Items, item)
			}
		}
	}
	for item := range expected {
		if !seen[item] {
			return Admission{}, fmt.Errorf("admission %s omits required item %s/%s", manifest.Version, item.Provider, item.BehaviorRef)
		}
	}
	return result, nil
}

func readFrozenCases(source fs.FS, providers []string) (map[string]frozenCase, map[string]map[string]json.RawMessage, error) {
	cases, err := Cases(source, providers)
	if err != nil {
		return nil, nil, err
	}
	frozen := make(map[string]frozenCase, len(cases))
	for _, c := range cases {
		frozen[c.ID] = frozenCase{Case: c}
	}
	var index struct {
		Stories []string `json:"stories"`
	}
	if err := readCatalogJSON(source, "index.json", &index); err != nil {
		return nil, nil, err
	}
	for _, storyID := range index.Stories {
		var story struct {
			Cases []struct {
				ID      string `json:"id"`
				Profile string `json:"driverProfile"`
				Expect  struct {
					Checks map[string]string `json:"checks"`
				} `json:"expect"`
			} `json:"cases"`
		}
		if err := readCatalogJSON(source, storyID+".json", &story); err != nil {
			return nil, nil, err
		}
		for _, c := range story.Cases {
			old := frozen[c.ID]
			old.Profile, old.Checks = c.Profile, c.Expect.Checks
			frozen[c.ID] = old
		}
	}
	bindings := make(map[string]map[string]json.RawMessage, len(providers))
	for _, provider := range providers {
		var document struct {
			Cases map[string]json.RawMessage `json:"cases"`
		}
		if err := readCatalogJSON(source, "bindings/"+provider+".json", &document); err != nil {
			return nil, nil, err
		}
		bindings[provider] = document.Cases
	}
	return frozen, bindings, nil
}

func indexBehaviorMaterials(
	materials []BehaviorMaterial, baseline map[string]frozenCase, providers []string,
) (map[string]map[string]BehaviorMaterial, error) {
	byProvider := map[string]map[string]BehaviorMaterial{}
	for _, provider := range providers {
		byProvider[provider] = map[string]BehaviorMaterial{}
	}
	for _, material := range materials {
		rows, providerExists := byProvider[material.Provider]
		_, caseExists := baseline[material.LegacyCase]
		_, duplicate := rows[material.LegacyCase]
		if !providerExists || !caseExists || duplicate ||
			!fs.ValidPath(material.Path) || !strings.HasPrefix(material.Path, material.Provider+"/") ||
			!strings.Contains(material.Path, "/"+material.LegacyCase+"/") ||
			!digestPattern.MatchString(material.DescriptorSHA256) || !digestPattern.MatchString(material.PlanSHA256) ||
			!digestPattern.MatchString(material.ManifestSHA256) || !digestPattern.MatchString(material.RecordingSHA256) {
			return nil, fmt.Errorf("invalid or duplicate baseline material %s/%s", material.Provider, material.LegacyCase)
		}
		rows[material.LegacyCase] = material
	}
	return byProvider, nil
}

func readBehaviorJSON(source fs.FS, name string, value any) (string, error) {
	raw, err := fs.ReadFile(source, name)
	if err != nil {
		return "", err
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(value); err != nil {
		return "", fmt.Errorf("behavior catalog %s: %w", name, err)
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return "", fmt.Errorf("behavior catalog %s has trailing data", name)
	}
	hash := sha256.Sum256(raw)
	return hex.EncodeToString(hash[:]), nil
}

func nonemptyLines(lines []string) bool {
	if len(lines) == 0 {
		return false
	}
	for _, line := range lines {
		if strings.TrimSpace(line) == "" {
			return false
		}
	}
	return true
}
