package lifecycle

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"

	"github.com/zoumo/agent-sdk-go/internal/replay/tool"
	"github.com/zoumo/agent-sdk-go/replay/data"
	"github.com/zoumo/agent-sdk-go/replay/internal/catalog"
	"github.com/zoumo/agent-sdk-go/replay/internal/corpus"
	"github.com/zoumo/agent-sdk-go/replay/internal/history"
	"github.com/zoumo/agent-sdk-go/replay/internal/version"
)

// VerifyHistorySeed checks the entire frozen source closure, including added
// files. Native runtime history is intentionally outside this inventory.
func VerifyHistorySeed(fixture *Fixture) error {
	if fixture.HistorySeed == "" {
		return nil
	}
	files, err := history.HashTree(fixture.HistorySeed)
	if err != nil {
		return err
	}
	expected := map[string]string{}
	for name, hash := range fixture.HistorySeedFiles {
		expected[strings.TrimPrefix(name, fixtureSourceSeed+"/")] = hash
	}
	if !reflect.DeepEqual(files, expected) {
		return errors.New("frozen history seed closure differs from fixture source")
	}
	return nil
}

type PrepareOptions struct {
	FixtureDir       string
	Agent            string
	Case             string
	Variant          string
	BaselineCase     string
	Plan             string
	Recording        string
	Model            string
	InitialModel     string
	HistorySeed      string
	ProtocolBytes    int64
	StderrBytes      int64
	MaxFrames        int64
	MaxFrameBytes    int64
	EmbeddedTool     bool
	EmbeddedIdentity *version.EmbeddedIdentity
}

type sourceSpec struct {
	packageRoot string
	material    *corpus.Material
	source      Source
	plan        tool.Object
	planBytes   []byte
	agentType   string
	routes      map[string]bool
}

func resolveSource(o PrepareOptions) (*sourceSpec, error) {
	count := 0
	for _, value := range []string{o.Case, o.BaselineCase, o.Plan, o.Recording} {
		if value != "" {
			count++
		}
	}
	if count != 1 {
		return nil, errors.New("prepare requires exactly one of --case, --baseline-case, --plan or --recording")
	}
	if o.Variant != "" && o.Case == "" {
		return nil, errors.New("--variant requires --case")
	}
	switch {
	case o.Case != "":
		return resolveCase(o)
	case o.BaselineCase != "":
		return resolveBaselineCase(o)
	case o.Plan != "":
		return resolvePlan(o)
	default:
		return resolveRecording(o)
	}
}

func validateAgent(agent string) error {
	_, err := agentProfileFor(agent)
	return err
}

func caseBindings(id string) ([]string, error) {
	var found []string
	for _, provider := range AgentTypes() {
		profile, err := agentProfileFor(provider)
		if err != nil {
			return nil, err
		}
		raw, err := fs.ReadFile(data.Behavior(), profile.binding)
		if err != nil {
			return nil, err
		}
		var binding tool.Object
		if err := json.Unmarshal(raw, &binding); err != nil {
			return nil, err
		}
		if _, ok := tool.Obj(binding["cases"])[id]; ok {
			found = append(found, provider)
		}
	}
	return found, nil
}

func resolveCase(o PrepareOptions) (*sourceSpec, error) {
	selected, err := ResolveBehavior(o.Agent, o.Case, o.Variant)
	if err != nil {
		return nil, err
	}
	return prepareCase(o, selected.Provider, selected.Binding.MaterialID, &selected.BehaviorIdentity)
}

func resolveBaselineCase(o PrepareOptions) (*sourceSpec, error) {
	agent := o.Agent
	if agent == "" {
		bindings, err := caseBindings(o.BaselineCase)
		if err != nil {
			return nil, err
		}
		if len(bindings) != 1 {
			return nil, fmt.Errorf("case %s has %d agent bindings; specify --agent", o.BaselineCase, len(bindings))
		}
		agent = bindings[0]
	}
	return prepareCase(o, agent, o.BaselineCase, nil)
}

func prepareCase(o PrepareOptions, agent, id string, behavior *catalog.BehaviorIdentity) (*sourceSpec, error) {
	if err := validateAgent(agent); err != nil {
		return nil, err
	}
	plan, err := catalog.Load(data.Behavior(), catalog.Selection{Provider: agent, Case: id, Model: o.Model})
	if err != nil {
		return nil, err
	}
	// A declared connection layout can precede the native provider path.
	// Reject an unavailable binding before publishing fixture launchers.
	if _, declared := tool.Obj(plan["scenario"])["recordingConnections"]; declared || behavior != nil {
		if err := catalog.CheckLiveBinding(plan); err != nil {
			return nil, err
		}
	}
	if behavior != nil {
		plan["behavior"] = behavior
	}
	// The connection layout belongs to the recording. Older ACP captures
	// load the child on main and retain the same behavior contract.
	if agent == "antigravity" && id == "SDK-CASE-040" {
		plan["childHistoryConnection"] = "probe"
	}
	if o.InitialModel != "" {
		plan["initialModel"] = o.InitialModel
	}
	raw, err := json.MarshalIndent(plan, "", "  ")
	if err != nil {
		return nil, err
	}
	raw = append(raw, '\n')
	source := Source{
		Kind:          "case",
		ID:            id,
		Behavior:      behavior,
		SHA256:        tool.DigestBytes(raw),
		Provenance:    "official",
		DriverProfile: tool.Str(plan["driverProfile"]),
	}
	return &sourceSpec{source: source, plan: plan, planBytes: raw, agentType: agent, routes: map[string]bool{"record": true, "mock": true}}, nil
}

func resolvePlan(o PrepareOptions) (*sourceSpec, error) {
	if !filepath.IsAbs(o.Plan) {
		return nil, errors.New("--plan must be an absolute path")
	}
	path, err := filepath.EvalSymlinks(o.Plan)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("consumer plan must be a regular file")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var plan tool.Object
	if err := json.Unmarshal(raw, &plan); err != nil {
		return nil, err
	}
	if err := catalog.CheckConsumerPlan(plan); err != nil {
		return nil, err
	}
	agent := tool.Str(plan["agentType"])
	if o.Agent != "" && o.Agent != agent {
		return nil, errors.New("--agent differs from plan agentType")
	}
	if o.Model != "" {
		return nil, errors.New("--model belongs to the consumer plan")
	}
	if o.InitialModel != "" {
		return nil, errors.New("initial model belongs to official case recordings")
	}
	source := Source{
		Kind:          "plan",
		ID:            tool.Str(plan["caseId"]),
		Path:          path,
		SHA256:        tool.DigestBytes(raw),
		Provenance:    "consumer",
		DriverProfile: "consumer",
	}
	return &sourceSpec{source: source, plan: plan, planBytes: raw, agentType: agent, routes: map[string]bool{"record": true, "mock": true}}, nil
}

func resolveRecording(o PrepareOptions) (*sourceSpec, error) {
	if !filepath.IsAbs(o.Recording) {
		return nil, errors.New("--recording must be an absolute path")
	}
	if o.Model != "" || o.InitialModel != "" {
		return nil, errors.New("model selection belongs to the recording source")
	}
	path, err := filepath.EvalSymlinks(o.Recording)
	if err != nil {
		return nil, err
	}
	core, complete, err := corpus.RecordingRoot(path)
	if err != nil {
		return nil, err
	}
	packageRoot := ""
	if complete {
		packageRoot = path
	}
	path = core
	if err := corpus.VerifyMaterials(path, true); err != nil {
		return nil, err
	}
	// Fixture/export packages may carry a complete payload inventory in
	// addition to the legacy protocol manifest. The current root is the only
	// file-access base; a stored legacy path remains evidence in the bytes.
	imported, err := corpus.ReadMaterialDescriptor(path)
	if err != nil {
		return nil, err
	}
	var plan tool.Object
	if err := tool.ReadJSON(filepath.Join(path, "plan.json"), &plan); err != nil {
		return nil, err
	}
	var manifest tool.Object
	if err := tool.ReadJSON(filepath.Join(path, "manifest.json"), &manifest); err != nil {
		return nil, err
	}
	var rawManifest tool.Object
	if err := tool.ReadJSON(filepath.Join(path, "raw", "manifest.json"), &rawManifest); err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	agent, err := corpus.RecordingAgentType(plan, manifest, rawManifest)
	if err != nil {
		return nil, err
	}
	if o.Agent != "" && o.Agent != agent {
		return nil, errors.New("--agent differs from recording agent type")
	}
	provenance, err := corpus.SelectionProvenance(plan, manifest)
	if err != nil {
		return nil, err
	}
	if imported != nil {
		if imported.ID == "" || (imported.Kind != "material" && imported.Kind != "capture") {
			return nil, errors.New("invalid imported material identity")
		}
		// Capture manifests retain their original provenance. Only complete
		// metadata can carry the official identity of a fixture-produced capture.
		provenance = imported.Provenance
	}
	planHash, err := tool.FileDigest(filepath.Join(path, "plan.json"))
	if err != nil {
		return nil, err
	}
	manifestHash, err := tool.FileDigest(filepath.Join(path, "manifest.json"))
	if err != nil {
		return nil, err
	}
	sourceHash := tool.DigestBytes([]byte(planHash + "\n" + manifestHash + "\n"))
	source := Source{
		Kind:          "recording",
		ID:            tool.Str(plan["caseId"]),
		Path:          path,
		SHA256:        sourceHash,
		Provenance:    provenance,
		DriverProfile: tool.Str(plan["driverProfile"]),
	}
	return &sourceSpec{packageRoot: packageRoot, material: imported, source: source, plan: plan, agentType: agent, routes: map[string]bool{"record": recordingExecutor(plan, agent, provenance) != "", "mock": true}}, nil
}

func planProtocolCwd(plan tool.Object, workspace string) string {
	agentType := tool.Str(plan["provider"])
	if agentType == "" {
		agentType = tool.Str(plan["agentType"])
	}
	if profile, ok := agentProfiles[agentType]; ok {
		return profile.protocolCWD(plan, workspace)
	}
	return workspace
}

func planModel(plan tool.Object) string {
	return tool.Str(plan["model"])
}

// Recording uses its saved protocol plan, independent of an official SDK binding.
func recordingExecutor(plan tool.Object, agent, provenance string) string {
	if provenance == "consumer" && catalog.CheckConsumerPlan(plan) != nil {
		return ""
	}
	if agent == "codex" && !filepath.IsAbs(tool.Str(plan["project"])) {
		return ""
	}
	return "external-sdk"
}
