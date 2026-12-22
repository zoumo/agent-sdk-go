package lifecycle

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/internal/testsupport/replaytest/conformance"
)

func TestConsumerLifecycleConformance(t *testing.T) {
	root := t.TempDir()
	agent, _, env := conformance.IsolatedCommands(t, root, "codex")
	plan := conformance.WriteConsumerPlan(t, root, "consumer-conformance")
	fixtureDir := conformance.PrepareFixture(t, env, "--plan", plan)

	descriptor := conformance.ReadJSON(t, filepath.Join(fixtureDir, "fixture.json"))
	require.EqualValues(t, 7, descriptor["schemaVersion"])
	require.Equal(t, "codex", descriptor["agentType"])
	require.Equal(t, "plan", conformance.Obj(descriptor["source"])["kind"])
	sourceRoot := conformance.ResolveFixtureReference(t, fixtureDir, conformance.Str(conformance.Obj(descriptor["source"])["path"]))
	require.Contains(t, sourceRoot, filepath.Join(fixtureDir, "source"))
	baselineWorkspace := filepath.Join(conformance.FixtureRuntimeRoot(fixtureDir), "baseline", "workspace")
	require.FileExists(t, filepath.Join(baselineWorkspace, "fixture.txt"))
	require.Equal(t, "external-sdk", conformance.Obj(conformance.Obj(descriptor["routes"])["record"])["executor"])
	require.Equal(t, "consumer", conformance.Obj(conformance.Obj(descriptor["routes"])["record"])["provenance"])
	require.NotContains(t, conformance.Obj(descriptor["routes"]), "verify")
	require.Equal(t, true, conformance.Obj(conformance.Obj(descriptor["routes"])["mock"])["enabled"])
	require.Equal(t, true, conformance.Obj(conformance.Obj(descriptor["routes"])["record"])["enabled"])
	require.NotEqual(t, baselineWorkspace, fixtureRouteWorkspace(fixtureDir, "record"))
	require.NotEqual(t, baselineWorkspace, fixtureRouteWorkspace(fixtureDir, "mock"))
	recordRoute := conformance.Obj(conformance.Obj(descriptor["routes"])["record"])
	recordConnection := conformance.Obj(conformance.Array(recordRoute["connections"])[0])
	require.Equal(t, "main", recordConnection["id"])
	require.NotContains(t, recordConnection, "command")
	require.NotContains(t, recordConnection, "args")

	firstRecord := conformance.RecordConsumer(t, env, fixtureDir, agent, conformance.RequestOne)
	require.Equal(t, "record", firstRecord["command"])
	require.Equal(t, "external-sdk", firstRecord["executor"])
	require.Equal(t, "native-agent", firstRecord["target"])
	require.Equal(t, "consumer", firstRecord["provenance"])
	firstExecution := firstRecord
	firstWorkspace := conformance.ExecutionOverlayPath(t, fixtureDir, firstExecution, "workspace")
	require.DirExists(t, firstWorkspace)
	firstConnection := conformance.ReadJSON(t, filepath.Join(conformance.ExecutionPackageRoot(t, fixtureDir, firstRecord), "executions", conformance.Str(firstRecord["executionId"]), "receipts", "main.result.json"))
	firstMaterial := conformance.Obj(firstConnection["material"])
	agent, err := filepath.EvalSymlinks(agent)
	require.NoError(t, err)
	require.Equal(t, []string{"--cmd", agent, "--"}, conformance.StringsOf(firstExecution["args"]))
	require.NotContains(t, conformance.StringsOf(firstExecution["args"]), "--fixture-dir")
	firstConfig := conformance.ExecutionOverlayPath(t, fixtureDir, firstExecution, "config")
	require.NoError(t, os.WriteFile(filepath.Join(firstWorkspace, "only-first.txt"), []byte("first\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(firstConfig, "sessions", "only-first.txt"), []byte("first\n"), 0o600))

	firstIndex := conformance.MaterialIndex(t, fixtureDir)
	require.Len(t, conformance.Array(firstIndex["materials"]), 1)
	firstCapture := conformance.ArtifactByID(t, fixtureDir, conformance.CurrentMaterialID(t, fixtureDir))
	require.Equal(t, firstCapture["id"], firstConnection["materialId"])
	require.Equal(t, firstCapture["planSHA256"], firstMaterial["planSHA256"])
	require.Equal(t, firstCapture["manifestSHA256"], firstMaterial["manifestSHA256"])
	require.Equal(t, firstCapture["recordingSHA256"], firstMaterial["recordingSHA256"])
	require.Equal(t, "capture", firstCapture["kind"])
	require.Equal(t, "record", firstCapture["action"])
	require.Equal(t, "consumer", firstCapture["provenance"])
	require.NotContains(t, firstCapture, "path")
	firstCaptureRoot := conformance.FixtureMaterialRoot(t, fixtureDir, firstCapture)
	require.Equal(t, firstCapture["planSHA256"], conformance.DigestFile(t, filepath.Join(firstCaptureRoot, "plan.json")))
	require.Equal(t, firstCapture["manifestSHA256"], conformance.DigestFile(t, filepath.Join(firstCaptureRoot, "manifest.json")))
	require.Equal(t, firstCapture["recordingSHA256"], conformance.DigestFile(t, filepath.Join(firstCaptureRoot, "raw", "raw.jsonl")))

	manifest := conformance.ReadJSON(t, filepath.Join(firstCaptureRoot, "manifest.json"))
	require.Equal(t, "consumer", manifest["provenance"])
	require.Equal(t, "captured", manifest["status"])
	require.Equal(t, "complete", manifest["captureStatus"])
	require.Equal(t, "pass", manifest["credentialScan"])
	const history = "history/runtime/config/sessions/conformance-history.jsonl"
	require.Equal(t, conformance.DigestBytes([]byte("{\"type\":\"session_meta\",\"payload\":{\"id\":\"conformance-history\",\"cwd\":\"/synthetic\"}}\n")), conformance.Obj(manifest["files"])[history])

	secondRecord := conformance.RecordConsumer(t, env, fixtureDir, agent, conformance.RequestTwo)
	require.NotEqual(t, firstRecord["executionId"], secondRecord["executionId"])
	secondWorkspace := conformance.ExecutionOverlayPath(t, fixtureDir, secondRecord, "workspace")
	secondHome := conformance.ExecutionOverlayPath(t, fixtureDir, secondRecord, "home")
	secondConfig := conformance.ExecutionOverlayPath(t, fixtureDir, secondRecord, "config")
	secondTmp := conformance.ExecutionOverlayPath(t, fixtureDir, secondRecord, "tmp")
	firstHome := conformance.ExecutionOverlayPath(t, fixtureDir, firstRecord, "home")
	firstTmp := conformance.ExecutionOverlayPath(t, fixtureDir, firstRecord, "tmp")
	firstArtifactRoot := conformance.ExecutionArtifactRoot(t, fixtureDir, firstRecord)
	secondArtifactRoot := conformance.ExecutionArtifactRoot(t, fixtureDir, secondRecord)
	requireDistinct(t,
		firstWorkspace, secondWorkspace,
		firstHome, secondHome,
		firstConfig, secondConfig,
		firstTmp, secondTmp,
		firstArtifactRoot, secondArtifactRoot,
	)
	require.NoFileExists(t, filepath.Join(secondWorkspace, "only-first.txt"))
	require.NoFileExists(t, filepath.Join(secondConfig, "sessions", "only-first.txt"))
	require.FileExists(t, filepath.Join(secondWorkspace, "fixture.txt"))
	require.NoFileExists(t, filepath.Join(baselineWorkspace, "only-first.txt"))

	secondIndex := conformance.MaterialIndex(t, fixtureDir)
	require.Len(t, conformance.Array(secondIndex["materials"]), 2)
	secondCapture := conformance.ArtifactByID(t, fixtureDir, conformance.CurrentMaterialID(t, fixtureDir))
	require.NotEqual(t, firstCapture["id"], secondCapture["id"])
	require.NotContains(t, secondCapture, "path")

	latestMock := conformance.RunPreparedMock(t, env, fixtureDir, "", conformance.RequestTwo)
	require.JSONEq(t, `{"id":2,"result":{"synthetic":true}}`, latestMock.Stdout)
	latestMockExecution := conformance.LatestExecution(t, fixtureDir, "mock")
	require.Equal(t, "consumer", latestMockExecution["provenance"])
	require.Equal(t, secondCapture["id"], conformance.Obj(latestMockExecution["artifact"])["id"])
	latestConnection := conformance.Obj(conformance.Array(latestMockExecution["connections"])[0])
	require.NotContains(t, latestConnection, "command")
	require.NotContains(t, latestConnection, "args")
	require.NotContains(t, latestConnection, "launcher")
	require.NotContains(t, latestConnection, "material")
	require.Equal(t, secondCapture["id"], latestConnection["materialId"])
	require.Equal(t, secondCapture["planSHA256"], latestConnection["planSHA256"])
	require.Equal(t, secondCapture["manifestSHA256"], latestConnection["manifestSHA256"])
	require.Equal(t, secondCapture["recordingSHA256"], latestConnection["recordingSHA256"])
	latestWorkspace := conformance.ExecutionOverlayPath(t, fixtureDir, latestMockExecution, "workspace")
	latestConfig := conformance.ExecutionOverlayPath(t, fixtureDir, latestMockExecution, "config")
	require.NoFileExists(t, filepath.Join(latestWorkspace, "only-first.txt"))
	historyBytes := conformance.ReadFile(t, filepath.Join(latestConfig, "sessions", "conformance-history.jsonl"))
	require.True(t, bytes.Equal([]byte("{\"type\":\"session_meta\",\"payload\":{\"id\":\"conformance-history\",\"cwd\":\"/synthetic\"}}\n"), historyBytes), "unexpected history bytes: %q", historyBytes)

	rejectedOverride := conformance.RunTool(t, env, t.TempDir(), conformance.RequestOne,
		"agent", "mock", "--fixture-dir", fixtureDir, "--recording", conformance.FixtureMaterialRoot(t, fixtureDir, firstCapture))
	require.NotZero(t, rejectedOverride.Code)
	require.Contains(t, rejectedOverride.Stderr, "unsupported native startup argument")
	afterMocks := conformance.MaterialIndex(t, fixtureDir)
	require.Equal(t, secondCapture["id"], conformance.CurrentMaterialID(t, fixtureDir))
	require.Len(t, conformance.Array(afterMocks["materials"]), 2)

	rejected := conformance.RunTool(t, env, t.TempDir(), "", "official", "verify", "--fixture-dir", fixtureDir)
	require.NotZero(t, rejected.Code)
	require.Contains(t, strings.ToLower(rejected.Stderr), "no applicable official verifier")
	for _, row := range conformance.Array(conformance.FixtureIndex(t, fixtureDir)["executions"]) {
		require.NotEqual(t, "verify", conformance.Obj(row)["command"])
	}

	require.NotContains(t, descriptor, "resourceRoot")
	require.NotContains(t, conformance.Obj(conformance.Obj(descriptor["routes"])["mock"]), "workspace")
	require.NotContains(t, descriptor, "finish")
	for _, value := range conformance.Array(conformance.FixtureIndex(t, fixtureDir)["executions"]) {
		require.Equal(t, "passed", conformance.Obj(value)["status"])
	}
	exported := filepath.Join(root, "exported")
	conformance.MustRun(t, env, root, "", "export", "--fixture-dir", fixtureDir, "--output", exported)
	require.NoError(t, os.RemoveAll(fixtureDir))
	require.NoDirExists(t, conformance.FixtureRuntimeRoot(fixtureDir))
	require.FileExists(t, filepath.Join(exported, "manifest.json"))
}

func TestOfficialLifecycleConformance(t *testing.T) {
	root := t.TempDir()
	agent, drivers, env := conformance.IsolatedCommands(t, root, "codex")
	conformance.SetControlledOfficialDriver(t, drivers, "local")
	fixtureDir := conformance.PrepareFixture(t, env, "--agent", "codex", "--case", "conversation.follow-up", "--model", "synthetic-model")
	conformance.RecordControlledOfficial(t, env, fixtureDir, agent)
	execution := conformance.LatestExecution(t, fixtureDir, "record")
	require.Equal(t, "external-sdk", execution["executor"])
	require.Equal(t, "native-agent", execution["target"])
	require.Equal(t, "official", execution["provenance"])
	capture := conformance.LatestCapture(t, fixtureDir)
	require.Equal(t, "capture", capture["kind"])
	require.Equal(t, "official", capture["provenance"])
	captureRoot := conformance.FixtureMaterialRoot(t, fixtureDir, capture)
	conformance.AssertMaterialHashes(t, captureRoot, capture)
	plan := conformance.ReadJSON(t, filepath.Join(captureRoot, "plan.json"))
	require.Equal(t, "SDK-CASE-001", plan["caseId"])
	require.Equal(t, "continuation", plan["driverProfile"])
	require.Equal(t, "personal-skills-v1", plan["recordingIsolation"])
	require.Equal(t, fixtureRouteWorkspace(conformance.ResolvedPath(t, fixtureDir), "record"), plan["project"])
	manifest := conformance.ReadJSON(t, filepath.Join(captureRoot, "manifest.json"))
	require.Equal(t, "capture", manifest["provenance"])
	require.Equal(t, "captured", manifest["status"])
	require.Equal(t, "complete", manifest["captureStatus"])
	require.Equal(t, "pass", manifest["credentialScan"])
	report := conformance.ReadJSON(t, filepath.Join(captureRoot, "report.json"))
	require.Equal(t, "captured", report["status"])
	require.NotContains(t, report, "officialSDK")
	corpus := conformance.NewSyntheticCorpus(t)
	conformance.MustRun(t, env, t.TempDir(), "", "official", "verify", "--fixture-dir", fixtureDir, "--index", corpus.Index, "--behavior", corpus.BehaviorDir, "--archive", corpus.Archive)
	verificationRoot, evidence := conformance.LatestOfficialVerification(t, fixtureDir)
	require.Equal(t, "passed", evidence["status"])
	require.Equal(t, capture["id"], evidence["materialId"])
	require.NotContains(t, evidence, "admission")
	require.Equal(t, conformance.ControlledCodexSDK(), conformance.ReadJSON(t, filepath.Join(verificationRoot, "replay-report.json"))["officialSDK"])
	conformance.AssertFileHashes(t, filepath.Dir(captureRoot), conformance.Obj(evidence["files"]))
	admitted := conformance.AdmissionSummary(t, fixtureDir, verificationRoot)
	require.Equal(t, "admitted", admitted["status"])
	require.FileExists(t, filepath.Join(conformance.Str(admitted["materials"]), "material.json"))
	require.NoFileExists(t, filepath.Join(conformance.Str(admitted["materials"]), "adoption.json"))
	adopted := conformance.Object(nil)
	for _, item := range conformance.Array(conformance.ReadJSON(t, corpus.Index)["cases"]) {
		row := conformance.Obj(item)
		if row["provider"] == "codex" && row["caseId"] == "SDK-CASE-001" {
			adopted = row
		}
	}
	require.NotNil(t, adopted)
	require.Equal(t, "admitted", adopted["adoption"])
	require.Equal(t, "passed", adopted["verification"])
	conformance.RunPreparedMock(t, env, fixtureDir, "", conformancePayload(t, fixtureDir, capture))
	replay := conformance.LatestExecution(t, fixtureDir, "mock")
	require.Equal(t, capture["id"], conformance.Obj(replay["artifact"])["id"])
	require.Equal(t, "official", replay["provenance"])
	rows := conformance.Array(conformance.FixtureIndex(t, fixtureDir)["executions"])
	require.Len(t, rows, 3)
	for _, item := range rows {
		require.Equal(t, "passed", conformance.Obj(item)["status"])
	}
}

func conformancePayload(t *testing.T, fixture string, material conformance.Object) string {
	t.Helper()
	plan := conformance.ReadJSON(t, filepath.Join(conformance.FixtureMaterialRoot(t, fixture, material), "plan.json"))
	encoded, err := json.Marshal(conformance.Object{"id": 1, "method": "conformance", "params": conformance.Object{"cwd": plan["project"]}})
	require.NoError(t, err)
	return string(encoded) + "\n"
}

func TestMultiConnectionBuiltinConformance(t *testing.T) {
	inputs := conformance.BuiltinInputs(t, "codex", "session.disconnect-remote")
	require.Contains(t, inputs, "main")
	require.Contains(t, inputs, "probe")

	root := t.TempDir()
	_, _, env := conformance.IsolatedCommands(t, root, "codex")
	fixtureDir := conformance.PrepareFixture(t, env, "--agent", "codex", "--case", "session.disconnect-remote")

	mainRun, mainResult := conformance.RunAgentResult(t, env, fixtureDir, inputs["main"], "mock", "--connection", "main")
	require.Zero(t, mainRun.Code, mainRun.Stderr)
	execution := conformance.ReadJSON(t, conformance.ResolveFixtureReference(t, conformance.ResultPackageRoot(t, fixtureDir, mainResult), conformance.Str(mainResult["execution"])))
	connections := conformance.Array(execution["connections"])
	require.Len(t, connections, 2)
	receipts := map[string]conformance.Object{}
	for _, value := range connections {
		connection := conformance.Obj(value)
		receipts[conformance.Str(connection["id"])] = connection
	}
	mainReceipt := receipts["main"]
	probeReceipt := receipts["probe"]
	require.NotNil(t, mainReceipt)
	require.NotNil(t, probeReceipt)
	require.Equal(t, "main", mainReceipt["id"])
	require.Equal(t, "probe", probeReceipt["id"])
	require.FileExists(t, conformance.ResolveFixtureReference(t, conformance.ExecutionPackageRoot(t, fixtureDir, execution), conformance.Str(mainReceipt["receipt"])))
	require.FileExists(t, conformance.ResolveFixtureReference(t, conformance.ExecutionPackageRoot(t, fixtureDir, execution), conformance.Str(mainReceipt["processReceipt"])))
	require.NoFileExists(t, conformance.ResolveFixtureReference(t, conformance.ExecutionPackageRoot(t, fixtureDir, execution), conformance.Str(probeReceipt["receipt"])))
	require.NoFileExists(t, conformance.ResolveFixtureReference(t, conformance.ExecutionPackageRoot(t, fixtureDir, execution), conformance.Str(probeReceipt["processReceipt"])))

	openIndex := conformance.FixtureIndex(t, fixtureDir)
	require.Len(t, conformance.Array(openIndex["executions"]), 1)
	require.Equal(t, "open", conformance.Obj(conformance.Array(openIndex["executions"])[0])["status"])

	probeRun, probeResult := conformance.RunAgentResult(t, env, fixtureDir, inputs["probe"], "mock", "--connection", "probe")
	require.Zero(t, probeRun.Code, probeRun.Stderr)
	require.Equal(t, mainResult["executionId"], probeResult["executionId"])
	require.Equal(t, "main", mainResult["connectionId"])
	require.Equal(t, "probe", probeResult["connectionId"])
	require.NotEqual(t, mainResult["result"], probeResult["result"])
	require.FileExists(t, conformance.ResolveFixtureReference(t, conformance.ExecutionPackageRoot(t, fixtureDir, execution), conformance.Str(probeReceipt["receipt"])))
	require.FileExists(t, conformance.ResolveFixtureReference(t, conformance.ExecutionPackageRoot(t, fixtureDir, execution), conformance.Str(probeReceipt["processReceipt"])))
	closedIndex := conformance.FixtureIndex(t, fixtureDir)
	require.Equal(t, "passed", conformance.Obj(conformance.Array(closedIndex["executions"])[0])["status"])

	for _, value := range conformance.Array(conformance.Obj(conformance.Array(closedIndex["executions"])[0])["connections"]) {
		require.Equal(t, "passed", conformance.Obj(value)["status"])
	}
}

func TestPlanSeedHistoryConformance(t *testing.T) {
	inputs := conformance.BuiltinInputs(t, "codex", "history.discover-existing-child")
	root := t.TempDir()
	_, _, env := conformance.IsolatedCommands(t, root, "codex")
	fixtureDir := conformance.PrepareFixture(t, env, "--agent", "codex", "--case", "history.discover-existing-child")

	index := conformance.MaterialIndex(t, fixtureDir)
	require.Len(t, conformance.Array(index["materials"]), 1)
	artifact := conformance.Obj(conformance.Array(index["materials"])[0])
	material := conformance.FixtureMaterialRoot(t, fixtureDir, artifact)
	manifest := conformance.ReadJSON(t, filepath.Join(material, "manifest.json"))
	seedFiles := conformance.Object{}
	for name, digest := range conformance.Obj(manifest["files"]) {
		if strings.HasPrefix(name, "history/seed/") {
			seedFiles[name] = digest
		}
	}
	require.NotEmpty(t, seedFiles)

	conformance.RunPreparedMock(t, env, fixtureDir, "", inputs["main"])
	conformance.RunPreparedMock(t, env, fixtureDir, "probe", inputs["probe"])
	execution := conformance.LatestExecution(t, fixtureDir, "mock")
	historyFiles := conformance.Obj(execution["historyFiles"])
	for name, value := range seedFiles {
		digest := conformance.Str(value)
		require.Equal(t, digest, conformance.DigestFile(t, filepath.Join(material, filepath.FromSlash(name))), name)
		require.NotContains(t, historyFiles, name, "frozen seed closure is not a native startup target")
		require.NoFileExists(t, filepath.Join(conformance.ExecutionOverlayRoot(t, fixtureDir, execution), filepath.FromSlash(name)))
	}
	require.NotEmpty(t, historyFiles)
	conformance.AssertFileHashes(t, conformance.ExecutionOverlayRoot(t, fixtureDir, execution), historyFiles)
}

func TestConformanceDescriptorsAreStableJSON(t *testing.T) {
	root := t.TempDir()
	agent, _, env := conformance.IsolatedCommands(t, root, "codex")
	plan := conformance.WriteConsumerPlan(t, root, "json-descriptors")
	fixtureDir := conformance.PrepareFixture(t, env, "--plan", plan)
	conformance.RecordConsumer(t, env, fixtureDir, agent, conformance.RequestOne)
	conformance.RunPreparedMock(t, env, fixtureDir, "", conformance.RequestOne)

	descriptor := conformance.ReadJSON(t, filepath.Join(fixtureDir, "fixture.json"))
	index := conformance.FixtureIndex(t, fixtureDir)
	require.Equal(t, descriptor["fixtureId"], index["fixtureId"])
	require.Len(t, conformance.Array(index["executions"]), 2)
	for _, value := range conformance.Array(index["executions"]) {
		row := conformance.Obj(value)
		require.Equal(t, row["descriptorSHA256"], conformance.DigestFile(t, filepath.Join(fixtureDir, "packages", conformance.Str(row["materialId"]), "executions", conformance.Str(row["id"]), "execution.json")))
	}
}

func TestPreparedDescriptorsExcludeRuntimeAuthentication(t *testing.T) {
	const secret = "conformance-runtime-secret"
	const fileSecret = "conformance-auth-file-secret"
	root := t.TempDir()
	agent, _, env := conformance.IsolatedCommands(t, root, "codex")
	env = append(env, "OPENAI_API_KEY="+secret)
	require.NoError(t, os.WriteFile(
		filepath.Join(root, "host-config", "auth.json"),
		[]byte(`{"syntheticToken":"`+fileSecret+`"}`+"\n"),
		0o600,
	))
	plan := conformance.WriteConsumerPlan(t, root, "runtime-authentication")
	fixtureDir := conformance.PrepareFixture(t, env, "--plan", plan)

	descriptor := conformance.ReadJSON(t, filepath.Join(fixtureDir, "fixture.json"))
	recordRoute := conformance.Obj(conformance.Obj(descriptor["routes"])["record"])
	require.Contains(t, conformance.Array(recordRoute["runtimeEnv"]), "OPENAI_API_KEY")
	require.NotContains(t, conformance.ReadFile(t, filepath.Join(fixtureDir, "fixture.json")), secret)
	require.NotContains(t, conformance.ReadFile(t, filepath.Join(fixtureDir, "source", "plan.json")), secret)

	record := conformance.RecordConsumer(t, env, fixtureDir, agent, conformance.RequestOne)
	recordHome := conformance.ExecutionOverlayPath(t, fixtureDir, record, "home")
	recordConfig := conformance.ExecutionOverlayPath(t, fixtureDir, record, "config")
	observed := conformance.ReadFile(t, filepath.Join(recordHome, "runtime-secret-observed"))
	require.Equal(t, "matched\n", string(observed))
	require.NoFileExists(t, filepath.Join(recordConfig, "auth.json"))
	require.NotContains(t, conformance.ReadFile(t, filepath.Join(fixtureDir, "packages", conformance.Str(conformance.Obj(record["artifact"])["id"]), "executions", conformance.Str(record["executionId"]), "execution.json")), secret)
	require.NotContains(t, string(conformance.ReadFixtureEvidence(t, fixtureDir)), secret)
	require.NotContains(t, string(conformance.ReadFixtureEvidence(t, fixtureDir)), fileSecret)

	conformance.RunPreparedMock(t, env, fixtureDir, "", conformance.RequestOne)
	require.NotContains(t, string(conformance.ReadFixtureEvidence(t, fixtureDir)), secret)

	exported := filepath.Join(root, "exported")
	conformance.MustRun(t, env, root, "", "export", "--fixture-dir", fixtureDir, "--output", exported)
	require.NotContains(t, string(conformance.ReadAllFiles(t, exported)), secret)
	require.NotContains(t, string(conformance.ReadAllFiles(t, exported)), fileSecret)
	require.NoDirExists(t, filepath.Join(exported, "runtime"))
}

func TestCurrentRejectsUnknownMaterialIdentity(t *testing.T) {
	root := t.TempDir()
	_, _, env := conformance.IsolatedCommands(t, root, "codex")
	fixtureDir := conformance.PrepareFixture(t, env, "--agent", "codex", "--case", "conversation.follow-up")
	current := conformance.ReadJSON(t, filepath.Join(fixtureDir, "current.json"))
	current["materialId"] = "missing-material"
	conformance.WriteJSON(t, filepath.Join(fixtureDir, "current.json"), current)
	index := conformance.ReadFile(t, filepath.Join(fixtureDir, "executions", "index.json"))
	for _, action := range []string{"mock", "verify"} {
		result := conformance.RunTool(t, env, t.TempDir(), "", append(publicAction(action), "--fixture-dir", fixtureDir)...)
		require.NotZero(t, result.Code)
		require.Regexp(t, `^agent-replay: current (legacy inventory|recording sealed hash) differs
$`, result.Stderr)
		require.Equal(t, index, conformance.ReadFile(t, filepath.Join(fixtureDir, "executions", "index.json")))
	}
}

func publicAction(action string) []string {
	if action == "verify" {
		return []string{"official", action}
	}
	return []string{"agent", action}
}

func fixtureRouteWorkspace(fixture, action string) string {
	return filepath.Join(conformance.FixtureRouteRoot(fixture, action), "workspace")
}

func requireDistinct(t *testing.T, values ...string) {
	t.Helper()
	seen := map[string]bool{}
	for _, value := range values {
		require.NotEmpty(t, value)
		require.False(t, seen[value], "duplicate path %s", value)
		seen[value] = true
	}
}
