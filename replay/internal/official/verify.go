package official

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"time"

	"github.com/zoumo/agent-sdk-go/internal/replay/tool"
	"github.com/zoumo/agent-sdk-go/replay/data"
	"github.com/zoumo/agent-sdk-go/replay/internal/catalog"
	"github.com/zoumo/agent-sdk-go/replay/internal/corpus"
	"github.com/zoumo/agent-sdk-go/replay/internal/lifecycle"
	"github.com/zoumo/agent-sdk-go/replay/internal/version"
)

type VerifyOptions struct {
	FixtureDir  string
	Timeout     time.Duration
	Index       string
	BehaviorDir string
	Archive     string
}

// Verify owns the SDK driver, not an execution or a protocol environment.
func Verify(ctx context.Context, o VerifyOptions) (runErr error) {
	if !filepath.IsAbs(o.FixtureDir) {
		return errors.New("official verify requires absolute --fixture-dir")
	}
	if o.Timeout < 0 {
		return errors.New("timeout must be nonnegative")
	}
	if o.Index == "" && (o.BehaviorDir != "" || o.Archive != "") {
		return errors.New("behavior and archive require index")
	}
	c := corpus.Corpus{Index: o.Index, BehaviorDir: o.BehaviorDir, Archive: o.Archive}
	if c.Index != "" {
		if c.Archive == "" {
			var err error
			c.Archive, err = corpus.DefaultArchive()
			if err != nil {
				return err
			}
		}
		if err := c.Normalize(); err != nil {
			return err
		}
	}
	if o.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, o.Timeout)
		defer cancel()
	}
	fixture, err := lifecycle.OpenFixture(o.FixtureDir)
	if err != nil {
		return err
	}
	var activity *lifecycle.OfficialRun
	settled := false
	evidence := tool.Object{"schemaVersion": 3, "fixtureId": fixture.FixtureID, "mode": "verify", "pipeline": "public-agent-mock", "status": "failed", "cleanupComplete": true, "startedAt": time.Now().UTC().Format(time.RFC3339Nano)}
	defer func() {
		if activity == nil || settled {
			return
		}
		evidence["completedAt"] = time.Now().UTC().Format(time.RFC3339Nano)
		if runErr == nil {
			evidence["status"] = "passed"
		} else {
			evidence["error"] = runErr.Error()
		}
		runErr = errors.Join(runErr, activity.Complete(evidence))
	}()

	material, present, err := lifecycle.CurrentArtifact(o.FixtureDir, fixture)
	if err != nil {
		return err
	}
	if !present {
		if behavior := fixture.Source.Behavior; behavior != nil {
			return fmt.Errorf("no material for %s/%s; record the selected behavior or prepare an existing recording path", behavior.Provider, behavior.BehaviorRef)
		}
		return errors.New("fixture has no current recording")
	}
	if material.Provenance != "official" && material.Provenance != "builtin" {
		return errors.New("material has no applicable official verifier: provenance must be official or builtin")
	}
	evidence["materialId"] = material.ID
	materialHash := material.LegacyInventorySHA256
	if materialHash == "" {
		materialHash, err = tool.FileDigest(filepath.Join(material.Path, "material.json"))
		if err != nil {
			return err
		}
	}
	evidence["material"] = tool.Object{"path": "material/material.json", "sha256": materialHash}
	evidence["manifestSHA256"] = material.ManifestSHA256
	before, err := corpus.Inventory(material.Path, false)
	if err != nil {
		return err
	}
	if err := corpus.ValidateVerificationSource(*material, before); err != nil {
		return err
	}
	var plan tool.Object
	if err := tool.ReadJSON(filepath.Join(material.Path, "plan.json"), &plan); err != nil {
		return err
	}
	selected, err := verifyBehavior(fixture, plan, materialHash)
	if err != nil {
		return err
	}
	if selected != nil {
		evidence["behavior"] = selected.BehaviorIdentity
		evidence["behaviorStatus"] = "unverified"
	}
	if err := corpus.ValidatePiExtensionPlan(plan); err != nil {
		return err
	}
	bound, err := catalog.ResolveVerifierPlan(data.Behavior(), catalog.Selection{
		Provider: fixture.AgentType,
		Case:     tool.Str(plan["caseId"]),
		Model:    tool.Str(plan["model"]),
	}, plan)
	if err != nil {
		return err
	}
	evidence["case"], evidence["provider"], evidence["binding"] = plan["caseId"], fixture.AgentType, bound
	contracts := tool.Object{}
	for _, name := range []string{"catalog.json", "drivers.json", "bindings/" + fixture.AgentType + ".json"} {
		content, err := fs.ReadFile(data.Behavior(), name)
		if err != nil {
			return err
		}
		contracts[name] = tool.DigestBytes(content)
	}
	evidence["contracts"] = contracts
	driver, err := ResolveDriver(fixture.AgentType)
	if err != nil {
		return err
	}
	driverHash, err := tool.FileDigest(driver)
	if err != nil {
		return err
	}
	evidence["driver"] = tool.Object{"path": driver, "sha256": driverHash}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	toolHash, err := tool.FileDigest(self)
	if err != nil {
		return err
	}
	evidence["tool"] = tool.Object{"version": version.String(), "sha256": toolHash}
	// Preconditions do not create orchestration facts. Registration then pins the
	// exact preflight input against concurrent record before a driver can start.
	activity, err = lifecycle.BeginOfficial(o.FixtureDir, "verify")
	if err != nil {
		return err
	}
	o.FixtureDir, fixture = activity.FixtureDir, activity.Fixture
	evidence["id"] = activity.ID
	pinned, err := lifecycle.LatestArtifact(o.FixtureDir, fixture)
	if err != nil {
		return err
	}
	if !reflect.DeepEqual(material, pinned) {
		return errors.New("current recording changed before verification")
	}
	inventory, err := corpus.Inventory(material.Path, false)
	if err != nil {
		return err
	}
	if !reflect.DeepEqual(before, inventory) {
		return errors.New("material changed before verification")
	}
	var index lifecycle.Index
	if err := tool.ReadJSON(lifecycle.IndexPath(o.FixtureDir), &index); err != nil {
		return err
	}
	previous := map[string]bool{}
	for _, execution := range index.Executions {
		previous[execution.ID] = true
	}
	root := activity.Dir
	route := fixture.Routes["mock"]
	env := route.Env
	seedRoot := filepath.Dir(route.Workspace)
	if corpus.SelfSeededChildren(plan) || (plan["driverProfile"] == "existing-children" && tool.Obj(plan["historySeed"])["materialPlan"] != nil) {
		seedRoot = material.Path
	}
	runtime := newDriverRuntime(root, route.Workspace, env["HOME"], env[driverConfigKey[fixture.AgentType]], filepath.Join(material.Path, "raw"), env["TMPDIR"], seedRoot, true)
	if err := bindRecordedWorkspace(runtime, *material, fixture.AgentType); err != nil {
		return err
	}
	if material.FormatVersion == 3 && fixture.AgentType == "codex" &&
		tool.Obj(plan["behavior"])["case"] == "decision.allow-file-write" {
		// The approval fixture records the physical workspace so the native
		// sandbox scopes the write to that directory.
		if err := bindSealedWorkspace(runtime, *material); err != nil {
			return err
		}
	}
	private := filepath.Join(fixture.ResourceRoot, "official", activity.ID)
	peers := make(map[string]tool.Command, len(material.Connections))
	for _, id := range material.Connections {
		args := []string{"agent", "mock", "--fixture-dir", o.FixtureDir, "--connection", id}
		if o.Timeout > 0 {
			args = append(args, "--timeout", fmt.Sprint(o.Timeout.Seconds()))
		}
		peers[id] = tool.Command{Command: self, Args: args}
	}
	run, driverErr := runDriver(ctx, driverRunOptions{
		Activity:   activity,
		Driver:     driver,
		Env:        env,
		Workspace:  route.Workspace,
		Root:       root,
		PrivateDir: private,
		Material:   plan,
		Runtime:    runtime,
		Peers:      peers,
		ReportFile: "replay-report.json",
		Inspect: func(outcome, report tool.Object, priorErr error) error {
			var inspectErr error
			inspectErr = errors.Join(inspectErr, validateBusinessEvidence(fixture.AgentType, plan, bound, outcome, report))
			refs, refErr := mockReferences(o.FixtureDir, fixture, root, material.Connections, *material, previous)
			if refErr == nil {
				evidence["executions"], refErr = executionReferences(o.FixtureDir, material.ID, refs)
			}
			inspectErr = errors.Join(inspectErr, refErr)
			after, err := corpus.Inventory(material.Path, false)
			inspectErr = errors.Join(inspectErr, err)
			if !reflect.DeepEqual(before, after) {
				inspectErr = errors.Join(inspectErr, errors.New("material changed during verification"))
			}
			inspectErr = errors.Join(inspectErr, activity.RestoreMockRoute())
			if errors.Join(priorErr, inspectErr) == nil && len(refs) > 0 {
				executionID := tool.Str(refs[0]["executionId"])
				assertions, err := officialBehaviorAssertions(selected, report, executionID)
				if len(assertions) > 0 {
					evidence["behaviorAssertions"] = assertions
				}
				if selected != nil && selected.Provider == "pi" && selected.Case == "session.stop-core" {
					evidence["behaviorError"] = "Pi's official RPC client can verify native session and process closure. Core.Stop is checked by the Go SDK simulation."
				}
				inspectErr = errors.Join(inspectErr, err)
			}
			return inspectErr
		},
	})
	runErr = driverErr
	if run == nil {
		return runErr
	}
	if run.ProcessGroupFailed {
		evidence["cleanupComplete"] = false
	}
	processResult := tool.Object{"schemaVersion": 3, "id": activity.ID, "fixtureId": fixture.FixtureID, "materialId": material.ID, "driverProcess": run.Process}
	if err := tool.WriteJSON(filepath.Join(activity.Dir, "result.json"), processResult); err != nil {
		return errors.Join(runErr, err)
	}
	evidence["completedAt"] = time.Now().UTC().Format(time.RFC3339Nano)
	if runErr == nil {
		evidence["status"] = "passed"
		if assertions, ok := evidence["behaviorAssertions"].([]catalog.BehaviorAssertion); ok && selected != nil && len(assertions) == len(selected.Assertions) {
			evidence["behaviorStatus"] = "passed"
		}
	} else {
		evidence["error"] = runErr.Error()
	}
	settleErr := activity.Complete(evidence)
	settled = true
	runErr = errors.Join(runErr, settleErr)
	if c.Index != "" && settleErr == nil {
		return admitVerified(material.Path, tool.Object{"output": activity.Dir}, runErr, c)
	}

	return runErr
}

func validateBusinessEvidence(agent string, plan, bound, outcome, report tool.Object) error {
	sdk := tool.Obj(report["officialSDK"])
	if outcome["status"] != "passed" || report["status"] != "passed" || report["branchStatus"] != "passed" || report["captureStatus"] != "complete" || len(tool.Array(report["gaps"])) != 0 || report["caseId"] != plan["caseId"] || report["storyId"] != bound["storyId"] || report["provider"] != agent || !corpus.DriverSDKIdentity(agent, tool.Str(plan["caseId"]), sdk) || !corpus.SDKOutcomeMatches(sdk, outcome) || !corpus.PiAdmissionSDKIdentity(plan, sdk) {
		return errors.New("official SDK business evidence is absent, failed or untriggered")
	}
	return nil
}
