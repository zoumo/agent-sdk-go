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

type Binding struct {
	Mode   string `json:"mode"`
	Reason string `json:"reason"`
}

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
	MaterialID     string                     `json:"materialId"`
	Preconditions  string                     `json:"preconditions"`
	PublicPath     []string                   `json:"publicPath"`
	Steps          []string                   `json:"steps"`
	Assertions     map[string]string          `json:"assertions,omitempty"`
	DriverChecks   map[string][]string        `json:"driverChecks,omitempty"`
	ProviderChecks map[string][]string        `json:"providerChecks,omitempty"`
	Bindings       map[string]BehaviorBinding `json:"-"`
}

// BehaviorBinding contains the effective baseline execution mode and the
// provider's native setup and protocol requirements. A baseline material is
// a historical candidate, with qualification for its original scope.
type BehaviorBinding struct {
	MaterialID string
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
	MaterialID       string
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

// AdmissionWaiver records a versioned exception to one assertion that cannot
// currently produce its required evidence. It does not change the Required
// items or imply that the exempted assertion passed.
type AdmissionWaiver struct {
	Provider string `json:"provider"`
	BehaviorRef
	Assertion    string `json:"assertion"`
	AgentVersion string `json:"agentVersion"`
	Reason       string `json:"reason"`
	Evidence     string `json:"evidence"`
	RevokeWhen   string `json:"revokeWhen"`
}

// UnmarshalJSON rejects unknown fields in a waiver so a misspelled scope
// cannot silently fall back to a default variant. The surrounding admission
// document may still grow unrelated extension fields.
func (w *AdmissionWaiver) UnmarshalJSON(raw []byte) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return err
	}
	for name := range fields {
		switch name {
		case "provider", "case", "variant", "assertion", "agentVersion", "reason", "evidence", "revokeWhen":
		default:
			return fmt.Errorf("admission waiver has unknown field %q", name)
		}
	}
	type admissionWaiver AdmissionWaiver
	var decoded admissionWaiver
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return err
	}
	*w = AdmissionWaiver(decoded)
	return nil
}

type Admission struct {
	Version         string
	ContractVersion string
	SHA256          string
	Items           []AdmissionItem
	Waivers         []AdmissionWaiver
}

type admissionWaiverKey struct {
	Provider string
	BehaviorRef
	Assertion string
}

type admissionWaiverMaterial struct {
	Provider string `json:"provider"`
	BehaviorRef
	Assertion string                        `json:"assertion"`
	Material  admissionWaiverPinnedMaterial `json:"material"`
}

type admissionWaiverPinnedMaterial struct {
	MaterialID       string                `json:"materialId"`
	Path             string                `json:"path"`
	DescriptorSHA256 string                `json:"descriptorSHA256"`
	PlanSHA256       string                `json:"planSHA256"`
	ManifestSHA256   string                `json:"manifestSHA256"`
	RecordingSHA256  string                `json:"recordingSHA256"`
	Verification     string                `json:"verification"`
	Adoption         string                `json:"adoption"`
	Qualification    BehaviorQualification `json:"qualification"`
}

type BehaviorSnapshot struct {
	CatalogSHA256                  string     `json:"-"`
	BaselineMaterialManifestSHA256 string     `json:"-"`
	SchemaVersion                  int        `json:"schemaVersion"`
	ContractVersion                string     `json:"contractVersion"`
	BaselineRevision               string     `json:"baselineRevision"`
	Goals                          []Goal     `json:"goals"`
	Journeys                       []Journey  `json:"journeys"`
	Cases                          []Behavior `json:"cases"`
	Admission                      Admission  `json:"-"`

	materialIndexed bool
	waiverMaterials map[admissionWaiverKey]BehaviorMaterial
}

const AdmissionFile = "admission-v2.json"

type admissionManifest struct {
	SchemaVersion   int    `json:"schemaVersion"`
	Version         string `json:"version"`
	ContractVersion string `json:"contractVersion"`
	Requirements    []struct {
		Providers []string      `json:"providers"`
		Items     []BehaviorRef `json:"items"`
	} `json:"requirements"`
	Waivers         []AdmissionWaiver         `json:"waivers,omitempty"`
	WaiverMaterials []admissionWaiverMaterial `json:"waiverMaterials,omitempty"`
}

type driverDefinition struct {
	StoryID   string  `json:"storyId"`
	Profile   string  `json:"driverProfile"`
	Execution Binding `json:"execution"`
	Expect    struct {
		Checks map[string]string `json:"checks"`
	} `json:"expect"`
}

var (
	labelPattern    = regexp.MustCompile(`^[a-z][a-z0-9]*(-[a-z0-9]+)*$`)
	versionPattern  = regexp.MustCompile(`^[1-9]\d*\.\d+\.\d+$`)
	digestPattern   = regexp.MustCompile(`^[0-9a-f]{64}$`)
	revisionPattern = regexp.MustCompile(`^[0-9a-f]{40}$`)
)

func ReadBehaviors(source fs.FS, providers []string, materials []BehaviorMaterial) (*BehaviorSnapshot, error) {
	baseline, bindings, err := readDrivers(source, providers)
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
	var waiverMaterials []admissionWaiverMaterial
	snapshot.Admission, waiverMaterials, err = readAdmission(source, snapshot.ContractVersion, executions, providers)
	if err != nil {
		return nil, err
	}
	snapshot.materialIndexed = materials != nil
	snapshot.waiverMaterials = make(map[admissionWaiverKey]BehaviorMaterial, len(waiverMaterials))
	for _, pinned := range waiverMaterials {
		key := admissionWaiverKey{Provider: pinned.Provider, BehaviorRef: pinned.BehaviorRef, Assertion: pinned.Assertion}
		if _, duplicate := snapshot.waiverMaterials[key]; duplicate {
			return nil, fmt.Errorf("duplicate pinned material %s/%s/%s", key.Provider, key.BehaviorRef, key.Assertion)
		}
		snapshot.waiverMaterials[key] = pinned.material()
	}
	if err := snapshot.validateAdmissionWaivers(); err != nil {
		return nil, err
	}
	return &snapshot, nil
}

func (s *BehaviorSnapshot) validate(
	baseline map[string]driverDefinition,
	bindings map[string]map[string]json.RawMessage,
	materials map[string]map[string]BehaviorMaterial,
) (map[BehaviorRef]bool, error) {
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
	executions := map[BehaviorRef]bool{}
	driverChecks := map[string]map[string]bool{}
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

			driver, exists := baseline[run.MaterialID]
			if !exists {
				return nil, fmt.Errorf("behavior %s references unknown driver material %q", ref, run.MaterialID)
			}
			covered := driverChecks[run.MaterialID]
			if covered == nil {
				covered = map[string]bool{}
				driverChecks[run.MaterialID] = covered
			}
			if err := validateExecution(behavior, run, driver, covered); err != nil {
				return nil, fmt.Errorf("behavior %s: %w", ref, err)
			}
			if err := bindExecution(run, driver, bindings, materials); err != nil {
				return nil, fmt.Errorf("behavior %s: %w", ref, err)
			}
			executions[ref] = true
		}
	}
	for id, c := range baseline {
		covered := driverChecks[id]
		if covered == nil {
			return nil, fmt.Errorf("driver material %s has no behavior", id)
		}
		for check := range c.Expect.Checks {
			if !covered[check] {
				return nil, fmt.Errorf("driver material %s loses assertion %q", id, check)
			}
		}
	}
	return executions, s.validateNavigation(goals, cases, executions)
}

func validateExecution(behavior *Behavior, run *BehaviorExecution, driver driverDefinition, covered map[string]bool) error {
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
	for id, targets := range run.DriverChecks {
		if _, exists := driver.Expect.Checks[id]; !exists || len(targets) == 0 {
			return fmt.Errorf("invalid driver assertion reference %s/%s", run.MaterialID, id)
		}
		seen := map[string]bool{}
		for _, target := range targets {
			if _, exists := assertions[target]; !exists || seen[target] {
				return fmt.Errorf("unknown or duplicate assertion %q for driver assertion %q", target, id)
			}
			seen[target] = true
		}
		covered[id] = true
	}
	return nil
}

func bindExecution(
	run *BehaviorExecution,
	driver driverDefinition,
	bindings map[string]map[string]json.RawMessage,
	materials map[string]map[string]BehaviorMaterial,
) error {
	for provider, checks := range run.ProviderChecks {
		if _, exists := bindings[provider]; !exists || !nonemptyLines(checks) {
			return fmt.Errorf("invalid provider checks for %q", provider)
		}
	}
	run.Bindings = make(map[string]BehaviorBinding, len(bindings))
	for provider := range bindings {
		native := bindings[provider][run.MaterialID]
		var details struct {
			Execution   *Binding `json:"execution"`
			Connections []string `json:"recordingConnections"`
		}
		if err := json.Unmarshal(native, &details); err != nil {
			return fmt.Errorf("invalid native binding for %s: %w", provider, err)
		}
		if len(details.Connections) == 0 {
			details.Connections = []string{"main"}
		}
		binding := driver.Execution
		if details.Execution != nil {
			binding = *details.Execution
		}
		switch binding.Mode {
		case "live-selected-path", "planned", "unsupported":
		default:
			return fmt.Errorf("unknown binding mode %q for %s", binding.Mode, provider)
		}
		effective := BehaviorBinding{
			MaterialID: run.MaterialID,
			Binding:    binding, DriverProfile: driver.Profile, Connections: details.Connections,
			Native: slices.Clone(native),
		}
		if material, exists := materials[provider][run.MaterialID]; exists {
			effective.BaselineMaterial = &material
		}
		switch provider {
		case "claude":
			effective.PublicPath = claudeBehaviorPath(run.MaterialID, slices.Clone(run.PublicPath))
		case "pi":
			bindPiBehavior(run.MaterialID, run, &effective)
		}
		run.Bindings[provider] = effective
	}
	return nil
}

func (s *BehaviorSnapshot) validateNavigation(goals map[string]int, cases map[string]string, executions map[BehaviorRef]bool) error {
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
	source fs.FS, version string, executions map[BehaviorRef]bool, providers []string,
) (Admission, []admissionWaiverMaterial, error) {
	var manifest admissionManifest
	digest, err := readBehaviorJSON(source, AdmissionFile, &manifest)
	if err != nil {
		return Admission{}, nil, err
	}
	if manifest.SchemaVersion != 1 || !versionPattern.MatchString(manifest.Version) || manifest.ContractVersion != version {
		return Admission{}, nil, errors.New("invalid admission version or incompatible behavior contract")
	}
	result := Admission{
		Version: manifest.Version, ContractVersion: manifest.ContractVersion, SHA256: digest,
		Waivers: slices.Clone(manifest.Waivers),
	}
	seen := map[AdmissionItem]bool{}
	for _, group := range manifest.Requirements {
		if len(group.Providers) == 0 || len(group.Items) == 0 {
			return Admission{}, nil, fmt.Errorf("admission %s has an empty requirement group", manifest.Version)
		}
		for _, provider := range group.Providers {
			if !slices.Contains(providers, provider) {
				return Admission{}, nil, fmt.Errorf("admission %s references unknown provider %q", manifest.Version, provider)
			}
			for _, ref := range group.Items {
				item := AdmissionItem{Provider: provider, BehaviorRef: ref}
				if _, exists := executions[ref]; !exists {
					return Admission{}, nil, fmt.Errorf("admission %s references unknown execution %s", manifest.Version, ref)
				}
				if seen[item] {
					return Admission{}, nil, fmt.Errorf("admission %s includes duplicate item %s/%s", manifest.Version, provider, ref)
				}
				seen[item] = true
				result.Items = append(result.Items, item)
			}
		}
	}
	return result, slices.Clone(manifest.WaiverMaterials), nil
}

func (s *BehaviorSnapshot) validateAdmissionWaivers() error {
	seen := map[AdmissionItem]string{}
	usedPins := map[admissionWaiverKey]bool{}
	for _, waiver := range s.Admission.Waivers {
		key := AdmissionItem{
			Provider:    waiver.Provider,
			BehaviorRef: BehaviorRef{Case: waiver.Case, Variant: waiver.Variant},
		}
		if strings.TrimSpace(waiver.Case) == "" || strings.TrimSpace(waiver.Assertion) == "" ||
			!versionPattern.MatchString(waiver.AgentVersion) || !nonemptyString(waiver.Reason) ||
			!nonemptyString(waiver.Evidence) || !nonemptyString(waiver.RevokeWhen) {
			return fmt.Errorf("admission waiver %s/%s/%s has incomplete or invalid metadata", waiver.Provider, waiver.BehaviorRef, waiver.Assertion)
		}
		if previous, duplicate := seen[key]; duplicate {
			return fmt.Errorf("admission waiver %s/%s duplicates assertion %q with %q", waiver.Provider, waiver.BehaviorRef, previous, waiver.Assertion)
		}
		selection, err := s.Resolve(waiver.Provider, waiver.Case, waiver.Variant)
		if err != nil {
			return fmt.Errorf("admission waiver %s/%s/%s: %w", waiver.Provider, waiver.BehaviorRef, waiver.Assertion, err)
		}
		if !selection.Admission || !slices.Contains(s.Admission.Items, key) {
			return fmt.Errorf("admission waiver %s/%s/%s does not target a Required execution", waiver.Provider, waiver.BehaviorRef, waiver.Assertion)
		}
		if _, exists := selection.Assertions[waiver.Assertion]; !exists {
			return fmt.Errorf("admission waiver %s/%s references unknown assertion %q", waiver.Provider, waiver.BehaviorRef, waiver.Assertion)
		}
		if !admissionWaiverHasSupportedScope(selection) {
			return fmt.Errorf("admission waiver %s/%s/%s only applies to a single-assertion planned execution without candidate material or one assertion of a multi-assertion live-selected-path execution with admitted material", waiver.Provider, waiver.BehaviorRef, waiver.Assertion)
		}
		pinKey := admissionWaiverKey{Provider: waiver.Provider, BehaviorRef: waiver.BehaviorRef, Assertion: waiver.Assertion}
		pinned, hasPin := s.waiverMaterials[pinKey]
		if admissionWaiverUsesPlannedExecution(selection) {
			if hasPin {
				return fmt.Errorf("admission waiver %s/%s/%s has a material pin but targets a planned execution", waiver.Provider, waiver.BehaviorRef, waiver.Assertion)
			}
		} else {
			if !hasPin {
				return fmt.Errorf("admission waiver %s/%s/%s requires a pinned baseline material", waiver.Provider, waiver.BehaviorRef, waiver.Assertion)
			}
			if err := validatePinnedMaterial(waiver, pinned, selection.Binding.MaterialID, selection.Binding.BaselineMaterial, s.materialIndexed); err != nil {
				return err
			}
			usedPins[pinKey] = true
		}
		seen[key] = waiver.Assertion
	}
	for key := range s.waiverMaterials {
		if !usedPins[key] {
			return fmt.Errorf("pinned material %s/%s/%s does not target a material-backed admission waiver", key.Provider, key.BehaviorRef, key.Assertion)
		}
	}
	return nil
}

func admissionWaiverHasSupportedScope(selection BehaviorSelection) bool {
	if admissionWaiverUsesPlannedExecution(selection) {
		return true
	}
	if len(selection.Assertions) < 2 || selection.Binding.Mode != "live-selected-path" {
		return false
	}
	material := selection.Binding.BaselineMaterial
	// Catalog-only readers may validate policy before loading a material index.
	// When indexed, the supporting material must already be verified and admitted.
	return material == nil || (material.Verification == "passed" && material.Adoption == "admitted")
}

func admissionWaiverUsesPlannedExecution(selection BehaviorSelection) bool {
	return len(selection.Assertions) == 1 && selection.Binding.Mode == "planned" && selection.Binding.BaselineMaterial == nil
}

func validatePinnedMaterial(
	waiver AdmissionWaiver, pinned BehaviorMaterial, expectedID string, indexed *BehaviorMaterial, materialIndexed bool,
) error {
	if pinned.Provider != waiver.Provider || pinned.MaterialID == "" || pinned.MaterialID != expectedID || !fs.ValidPath(pinned.Path) ||
		!strings.HasPrefix(pinned.Path, pinned.Provider+"/") || !strings.Contains(pinned.Path, "/"+pinned.MaterialID+"/") ||
		!digestPattern.MatchString(pinned.DescriptorSHA256) || !digestPattern.MatchString(pinned.PlanSHA256) ||
		!digestPattern.MatchString(pinned.ManifestSHA256) || !digestPattern.MatchString(pinned.RecordingSHA256) ||
		pinned.Verification != "passed" || pinned.Adoption != "admitted" ||
		!nonemptyString(pinned.Qualification.Method) || !nonemptyString(pinned.Qualification.QualifiedAt) {
		return fmt.Errorf("admission waiver %s/%s/%s has an invalid pinned baseline material", waiver.Provider, waiver.BehaviorRef, waiver.Assertion)
	}
	if !materialIndexed {
		return nil
	}
	if indexed == nil || *indexed != pinned {
		return fmt.Errorf("admission waiver %s/%s/%s pinned baseline material does not match the indexed material", waiver.Provider, waiver.BehaviorRef, waiver.Assertion)
	}
	return nil
}

func (p admissionWaiverMaterial) material() BehaviorMaterial {
	return BehaviorMaterial{
		Provider:         p.Provider,
		MaterialID:       p.Material.MaterialID,
		Path:             p.Material.Path,
		DescriptorSHA256: p.Material.DescriptorSHA256,
		PlanSHA256:       p.Material.PlanSHA256,
		ManifestSHA256:   p.Material.ManifestSHA256,
		RecordingSHA256:  p.Material.RecordingSHA256,
		Verification:     p.Material.Verification,
		Adoption:         p.Material.Adoption,
		Qualification:    p.Material.Qualification,
	}
}

// AdmissionWaiverMaterial returns the versioned material identity approved for
// a partial admission waiver. The returned value is detached from the snapshot.
func AdmissionWaiverMaterial(snapshot *BehaviorSnapshot, waiver AdmissionWaiver) (BehaviorMaterial, bool) {
	key := admissionWaiverKey{Provider: waiver.Provider, BehaviorRef: waiver.BehaviorRef, Assertion: waiver.Assertion}
	pinned, ok := snapshot.waiverMaterials[key]
	return pinned, ok
}

func nonemptyString(value string) bool {
	return strings.TrimSpace(value) != ""
}

func readDrivers(source fs.FS, providers []string) (map[string]driverDefinition, map[string]map[string]json.RawMessage, error) {
	var drivers map[string]driverDefinition
	if err := readCatalogJSON(source, "drivers.json", &drivers); err != nil {
		return nil, nil, err
	}
	for id, driver := range drivers {
		if id == "" || driver.StoryID == "" || driver.Profile == "" {
			return nil, nil, fmt.Errorf("invalid behavior driver %q", id)
		}
	}
	bindings := make(map[string]map[string]json.RawMessage, len(providers))
	for _, provider := range providers {
		var document struct {
			Provider string                     `json:"provider"`
			Cases    map[string]json.RawMessage `json:"cases"`
		}
		if err := readCatalogJSON(source, "bindings/"+provider+".json", &document); err != nil {
			return nil, nil, err
		}
		if document.Provider != provider || len(document.Cases) != len(drivers) {
			return nil, nil, fmt.Errorf("invalid provider or binding count for %s", provider)
		}
		for id := range drivers {
			if raw := document.Cases[id]; len(raw) == 0 || string(raw) == "null" {
				return nil, nil, fmt.Errorf("missing binding for %s/%s", provider, id)
			}
		}
		bindings[provider] = document.Cases
	}
	return drivers, bindings, nil
}

func indexBehaviorMaterials(
	materials []BehaviorMaterial, baseline map[string]driverDefinition, providers []string,
) (map[string]map[string]BehaviorMaterial, error) {
	byProvider := map[string]map[string]BehaviorMaterial{}
	for _, provider := range providers {
		byProvider[provider] = map[string]BehaviorMaterial{}
	}
	for _, material := range materials {
		rows, providerExists := byProvider[material.Provider]
		_, caseExists := baseline[material.MaterialID]
		_, duplicate := rows[material.MaterialID]
		if !providerExists || !caseExists || duplicate ||
			!fs.ValidPath(material.Path) || !strings.HasPrefix(material.Path, material.Provider+"/") ||
			!strings.Contains(material.Path, "/"+material.MaterialID+"/") ||
			!digestPattern.MatchString(material.DescriptorSHA256) || !digestPattern.MatchString(material.PlanSHA256) ||
			!digestPattern.MatchString(material.ManifestSHA256) || !digestPattern.MatchString(material.RecordingSHA256) {
			return nil, fmt.Errorf("invalid or duplicate baseline material %s/%s", material.Provider, material.MaterialID)
		}
		rows[material.MaterialID] = material
	}
	return byProvider, nil
}

func readBehaviorJSON(source fs.FS, name string, value any) (string, error) {
	raw, err := fs.ReadFile(source, name)
	if err != nil {
		return "", err
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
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

func readCatalogJSON(source fs.FS, path string, target any) error {
	raw, err := fs.ReadFile(source, path)
	if err == nil {
		err = json.Unmarshal(raw, target)
	}
	if err != nil {
		return fmt.Errorf("case catalog %s: %w", path, err)
	}
	return nil
}
