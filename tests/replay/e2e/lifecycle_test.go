package conformance

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestConsumerLifecycleConformance(t *testing.T) {
	root := t.TempDir()
	agent, _, env := IsolatedCommands(t, root, "codex")
	plan := WriteConsumerPlan(t, root, "consumer-conformance")
	fixtureDir := PrepareFixture(t, env, "--plan", plan)

	descriptor := ReadJSON(t, filepath.Join(fixtureDir, "fixture.json"))
	require.EqualValues(t, 7, descriptor["schemaVersion"])
	require.Equal(t, "codex", descriptor["agentType"])
	require.Equal(t, "plan", Obj(descriptor["source"])["kind"])
	sourceRoot := ResolveFixtureReference(t, fixtureDir, Str(Obj(descriptor["source"])["path"]))
	require.Contains(t, sourceRoot, filepath.Join(fixtureDir, "source"))
	baselineWorkspace := filepath.Join(fixtureRuntimeRoot(fixtureDir), "baseline", "workspace")
	require.FileExists(t, filepath.Join(baselineWorkspace, "fixture.txt"))
	require.Equal(t, "external-sdk", Obj(Obj(descriptor["routes"])["record"])["executor"])
	require.Equal(t, "consumer", Obj(Obj(descriptor["routes"])["record"])["provenance"])
	require.NotContains(t, Obj(descriptor["routes"]), "verify")
	require.Equal(t, true, Obj(Obj(descriptor["routes"])["mock"])["enabled"])
	require.Equal(t, true, Obj(Obj(descriptor["routes"])["record"])["enabled"])
	require.NotEqual(t, baselineWorkspace, fixtureRouteWorkspace(fixtureDir, "record"))
	require.NotEqual(t, baselineWorkspace, fixtureRouteWorkspace(fixtureDir, "mock"))
	recordRoute := Obj(Obj(descriptor["routes"])["record"])
	recordConnection := Obj(Array(recordRoute["connections"])[0])
	require.Equal(t, "main", recordConnection["id"])
	require.NotContains(t, recordConnection, "command")
	require.NotContains(t, recordConnection, "args")

	firstRecord := RecordConsumer(t, env, fixtureDir, agent, requestOne)
	require.Equal(t, "record", firstRecord["command"])
	require.Equal(t, "external-sdk", firstRecord["executor"])
	require.Equal(t, "native-agent", firstRecord["target"])
	require.Equal(t, "consumer", firstRecord["provenance"])
	firstExecution := firstRecord
	firstWorkspace := executionOverlayPath(t, fixtureDir, firstExecution, "workspace")
	require.DirExists(t, firstWorkspace)
	firstConnection := ReadJSON(t, filepath.Join(executionPackageRoot(t, fixtureDir, firstRecord), "executions", Str(firstRecord["executionId"]), "receipts", "main.result.json"))
	firstMaterial := Obj(firstConnection["material"])
	agent, err := filepath.EvalSymlinks(agent)
	require.NoError(t, err)
	require.Equal(t, []string{"--cmd", agent, "--"}, StringsOf(firstExecution["args"]))
	require.NotContains(t, StringsOf(firstExecution["args"]), "--fixture-dir")
	firstConfig := executionOverlayPath(t, fixtureDir, firstExecution, "config")
	require.NoError(t, os.WriteFile(filepath.Join(firstWorkspace, "only-first.txt"), []byte("first\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(firstConfig, "sessions", "only-first.txt"), []byte("first\n"), 0o600))

	firstIndex := materialIndex(t, fixtureDir)
	require.Len(t, Array(firstIndex["materials"]), 1)
	firstCapture := artifactByID(t, fixtureDir, CurrentMaterialID(t, fixtureDir))
	require.Equal(t, firstCapture["id"], firstConnection["materialId"])
	require.Equal(t, firstCapture["planSHA256"], firstMaterial["planSHA256"])
	require.Equal(t, firstCapture["manifestSHA256"], firstMaterial["manifestSHA256"])
	require.Equal(t, firstCapture["recordingSHA256"], firstMaterial["recordingSHA256"])
	require.Equal(t, "capture", firstCapture["kind"])
	require.Equal(t, "record", firstCapture["action"])
	require.Equal(t, "consumer", firstCapture["provenance"])
	require.NotContains(t, firstCapture, "path")
	firstCaptureRoot := FixtureMaterialRoot(t, fixtureDir, firstCapture)
	require.Equal(t, firstCapture["planSHA256"], DigestFile(t, filepath.Join(firstCaptureRoot, "plan.json")))
	require.Equal(t, firstCapture["manifestSHA256"], DigestFile(t, filepath.Join(firstCaptureRoot, "manifest.json")))
	require.Equal(t, firstCapture["recordingSHA256"], DigestFile(t, filepath.Join(firstCaptureRoot, "raw", "raw.jsonl")))

	manifest := ReadJSON(t, filepath.Join(firstCaptureRoot, "manifest.json"))
	require.Equal(t, "consumer", manifest["provenance"])
	require.Equal(t, "captured", manifest["status"])
	require.Equal(t, "complete", manifest["captureStatus"])
	require.Equal(t, "pass", manifest["credentialScan"])
	const history = "history/runtime/config/sessions/conformance-history.jsonl"
	require.Equal(t, digestBytes([]byte("{\"type\":\"session_meta\",\"payload\":{\"id\":\"conformance-history\",\"cwd\":\"/synthetic\"}}\n")), Obj(manifest["files"])[history])

	secondRecord := RecordConsumer(t, env, fixtureDir, agent, requestTwo)
	require.NotEqual(t, firstRecord["executionId"], secondRecord["executionId"])
	secondWorkspace := executionOverlayPath(t, fixtureDir, secondRecord, "workspace")
	secondHome := executionOverlayPath(t, fixtureDir, secondRecord, "home")
	secondConfig := executionOverlayPath(t, fixtureDir, secondRecord, "config")
	secondTmp := executionOverlayPath(t, fixtureDir, secondRecord, "tmp")
	firstHome := executionOverlayPath(t, fixtureDir, firstRecord, "home")
	firstTmp := executionOverlayPath(t, fixtureDir, firstRecord, "tmp")
	firstArtifactRoot := executionArtifactRoot(t, fixtureDir, firstRecord)
	secondArtifactRoot := executionArtifactRoot(t, fixtureDir, secondRecord)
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

	secondIndex := materialIndex(t, fixtureDir)
	require.Len(t, Array(secondIndex["materials"]), 2)
	secondCapture := artifactByID(t, fixtureDir, CurrentMaterialID(t, fixtureDir))
	require.NotEqual(t, firstCapture["id"], secondCapture["id"])
	require.NotContains(t, secondCapture, "path")

	latestMock := RunPreparedMock(t, env, fixtureDir, "", requestTwo)
	require.JSONEq(t, `{"id":2,"result":{"synthetic":true}}`, latestMock.Stdout)
	latestMockExecution := LatestExecution(t, fixtureDir, "mock")
	require.Equal(t, "consumer", latestMockExecution["provenance"])
	require.Equal(t, secondCapture["id"], Obj(latestMockExecution["artifact"])["id"])
	latestConnection := Obj(Array(latestMockExecution["connections"])[0])
	require.NotContains(t, latestConnection, "command")
	require.NotContains(t, latestConnection, "args")
	require.NotContains(t, latestConnection, "launcher")
	require.NotContains(t, latestConnection, "material")
	require.Equal(t, secondCapture["id"], latestConnection["materialId"])
	require.Equal(t, secondCapture["planSHA256"], latestConnection["planSHA256"])
	require.Equal(t, secondCapture["manifestSHA256"], latestConnection["manifestSHA256"])
	require.Equal(t, secondCapture["recordingSHA256"], latestConnection["recordingSHA256"])
	latestWorkspace := executionOverlayPath(t, fixtureDir, latestMockExecution, "workspace")
	latestConfig := executionOverlayPath(t, fixtureDir, latestMockExecution, "config")
	require.NoFileExists(t, filepath.Join(latestWorkspace, "only-first.txt"))
	historyBytes := ReadFile(t, filepath.Join(latestConfig, "sessions", "conformance-history.jsonl"))
	require.True(t, bytes.Equal([]byte("{\"type\":\"session_meta\",\"payload\":{\"id\":\"conformance-history\",\"cwd\":\"/synthetic\"}}\n"), historyBytes), "unexpected history bytes: %q", historyBytes)

	rejectedOverride := RunTool(t, env, t.TempDir(), requestOne,
		"agent", "mock", "--fixture-dir", fixtureDir, "--recording", FixtureMaterialRoot(t, fixtureDir, firstCapture))
	require.NotZero(t, rejectedOverride.Code)
	require.Contains(t, rejectedOverride.Stderr, "unsupported native startup argument")
	afterMocks := materialIndex(t, fixtureDir)
	require.Equal(t, secondCapture["id"], CurrentMaterialID(t, fixtureDir))
	require.Len(t, Array(afterMocks["materials"]), 2)

	rejected := RunTool(t, env, t.TempDir(), "", "official", "verify", "--fixture-dir", fixtureDir)
	require.NotZero(t, rejected.Code)
	require.Contains(t, strings.ToLower(rejected.Stderr), "no applicable official verifier")
	for _, row := range Array(FixtureIndex(t, fixtureDir)["executions"]) {
		require.NotEqual(t, "verify", Obj(row)["command"])
	}

	require.NotContains(t, descriptor, "resourceRoot")
	require.NotContains(t, Obj(Obj(descriptor["routes"])["mock"]), "workspace")
	require.NotContains(t, descriptor, "finish")
	for _, value := range Array(FixtureIndex(t, fixtureDir)["executions"]) {
		require.Equal(t, "passed", Obj(value)["status"])
	}
	exported := filepath.Join(root, "exported")
	MustRun(t, env, root, "", "export", "--fixture-dir", fixtureDir, "--output", exported)
	require.NoError(t, os.RemoveAll(fixtureDir))
	require.NoDirExists(t, fixtureRuntimeRoot(fixtureDir))
	require.FileExists(t, filepath.Join(exported, "manifest.json"))
}

func TestOfficialLifecycleConformance(t *testing.T) {
	root := t.TempDir()
	agent, drivers, env := IsolatedCommands(t, root, "codex")
	SetControlledOfficialDriver(t, drivers, "local")
	fixtureDir := PrepareFixture(t, env, "--agent", "codex", "--case", "SDK-CASE-001", "--model", "synthetic-model")
	RecordControlledOfficial(t, env, fixtureDir, agent)
	execution := LatestExecution(t, fixtureDir, "record")
	require.Equal(t, "external-sdk", execution["executor"])
	require.Equal(t, "native-agent", execution["target"])
	require.Equal(t, "official", execution["provenance"])
	capture := LatestCapture(t, fixtureDir)
	require.Equal(t, "capture", capture["kind"])
	require.Equal(t, "official", capture["provenance"])
	captureRoot := FixtureMaterialRoot(t, fixtureDir, capture)
	AssertMaterialHashes(t, captureRoot, capture)
	plan := ReadJSON(t, filepath.Join(captureRoot, "plan.json"))
	require.Equal(t, "SDK-CASE-001", plan["caseId"])
	require.Equal(t, "continuation", plan["driverProfile"])
	require.Equal(t, "personal-skills-v1", plan["recordingIsolation"])
	require.Equal(t, fixtureRouteWorkspace(ResolvedPath(t, fixtureDir), "record"), plan["project"])
	manifest := ReadJSON(t, filepath.Join(captureRoot, "manifest.json"))
	require.Equal(t, "capture", manifest["provenance"])
	require.Equal(t, "captured", manifest["status"])
	require.Equal(t, "complete", manifest["captureStatus"])
	require.Equal(t, "pass", manifest["credentialScan"])
	report := ReadJSON(t, filepath.Join(captureRoot, "report.json"))
	require.Equal(t, "captured", report["status"])
	require.NotContains(t, report, "officialSDK")
	corpus := NewSyntheticCorpus(t)
	MustRun(t, env, t.TempDir(), "", "official", "verify", "--fixture-dir", fixtureDir, "--index", corpus.Index, "--scenarios", corpus.Scenarios, "--archive", corpus.Archive)
	verificationRoot, evidence := LatestOfficialVerification(t, fixtureDir)
	require.Equal(t, "passed", evidence["status"])
	require.Equal(t, capture["id"], evidence["materialId"])
	require.NotContains(t, evidence, "admission")
	require.Equal(t, ControlledCodexSDK(), ReadJSON(t, filepath.Join(verificationRoot, "replay-report.json"))["officialSDK"])
	AssertFileHashes(t, filepath.Dir(captureRoot), Obj(evidence["files"]))
	admitted := AdmissionSummary(t, fixtureDir, verificationRoot)
	require.Equal(t, "admitted", admitted["status"])
	require.FileExists(t, filepath.Join(Str(admitted["materials"]), "material.json"))
	require.NoFileExists(t, filepath.Join(Str(admitted["materials"]), "adoption.json"))
	adopted := Object(nil)
	for _, item := range Array(ReadJSON(t, corpus.Index)["cases"]) {
		row := Obj(item)
		if row["provider"] == "codex" && row["caseId"] == "SDK-CASE-001" {
			adopted = row
		}
	}
	require.NotNil(t, adopted)
	require.Equal(t, "admitted", adopted["adoption"])
	require.Equal(t, "passed", adopted["verification"])
	RunPreparedMock(t, env, fixtureDir, "", conformancePayload(t, fixtureDir, capture))
	replay := LatestExecution(t, fixtureDir, "mock")
	require.Equal(t, capture["id"], Obj(replay["artifact"])["id"])
	require.Equal(t, "official", replay["provenance"])
	rows := Array(FixtureIndex(t, fixtureDir)["executions"])
	require.Len(t, rows, 3)
	for _, item := range rows {
		require.Equal(t, "passed", Obj(item)["status"])
	}
}

func conformancePayload(t *testing.T, fixture string, material Object) string {
	t.Helper()
	plan := ReadJSON(t, filepath.Join(FixtureMaterialRoot(t, fixture, material), "plan.json"))
	encoded, err := json.Marshal(Object{"id": 1, "method": "conformance", "params": Object{"cwd": plan["project"]}})
	require.NoError(t, err)
	return string(encoded) + "\n"
}

func TestMultiConnectionBuiltinConformance(t *testing.T) {
	inputs := builtinInputs(t, "codex", "SDK-CASE-032")
	require.Contains(t, inputs, "main")
	require.Contains(t, inputs, "probe")

	root := t.TempDir()
	_, _, env := IsolatedCommands(t, root, "codex")
	fixtureDir := PrepareFixture(t, env, "--agent", "codex", "--case", "SDK-CASE-032")

	mainRun, mainResult := runAgentResult(t, env, fixtureDir, inputs["main"], "mock", "--connection", "main")
	require.Zero(t, mainRun.Code, mainRun.Stderr)
	execution := ReadJSON(t, ResolveFixtureReference(t, resultPackageRoot(t, fixtureDir, mainResult), Str(mainResult["execution"])))
	connections := Array(execution["connections"])
	require.Len(t, connections, 2)
	receipts := map[string]Object{}
	for _, value := range connections {
		connection := Obj(value)
		receipts[Str(connection["id"])] = connection
	}
	mainReceipt := receipts["main"]
	probeReceipt := receipts["probe"]
	require.NotNil(t, mainReceipt)
	require.NotNil(t, probeReceipt)
	require.Equal(t, "main", mainReceipt["id"])
	require.Equal(t, "probe", probeReceipt["id"])
	require.FileExists(t, ResolveFixtureReference(t, executionPackageRoot(t, fixtureDir, execution), Str(mainReceipt["receipt"])))
	require.FileExists(t, ResolveFixtureReference(t, executionPackageRoot(t, fixtureDir, execution), Str(mainReceipt["processReceipt"])))
	require.NoFileExists(t, ResolveFixtureReference(t, executionPackageRoot(t, fixtureDir, execution), Str(probeReceipt["receipt"])))
	require.NoFileExists(t, ResolveFixtureReference(t, executionPackageRoot(t, fixtureDir, execution), Str(probeReceipt["processReceipt"])))

	openIndex := FixtureIndex(t, fixtureDir)
	require.Len(t, Array(openIndex["executions"]), 1)
	require.Equal(t, "open", Obj(Array(openIndex["executions"])[0])["status"])

	probeRun, probeResult := runAgentResult(t, env, fixtureDir, inputs["probe"], "mock", "--connection", "probe")
	require.Zero(t, probeRun.Code, probeRun.Stderr)
	require.Equal(t, mainResult["executionId"], probeResult["executionId"])
	require.Equal(t, "main", mainResult["connectionId"])
	require.Equal(t, "probe", probeResult["connectionId"])
	require.NotEqual(t, mainResult["result"], probeResult["result"])
	require.FileExists(t, ResolveFixtureReference(t, executionPackageRoot(t, fixtureDir, execution), Str(probeReceipt["receipt"])))
	require.FileExists(t, ResolveFixtureReference(t, executionPackageRoot(t, fixtureDir, execution), Str(probeReceipt["processReceipt"])))
	closedIndex := FixtureIndex(t, fixtureDir)
	require.Equal(t, "passed", Obj(Array(closedIndex["executions"])[0])["status"])

	for _, value := range Array(Obj(Array(closedIndex["executions"])[0])["connections"]) {
		require.Equal(t, "passed", Obj(value)["status"])
	}
}

func TestPlanSeedHistoryConformance(t *testing.T) {
	inputs := builtinInputs(t, "codex", "SDK-CASE-035")
	root := t.TempDir()
	_, _, env := IsolatedCommands(t, root, "codex")
	fixtureDir := PrepareFixture(t, env, "--agent", "codex", "--case", "SDK-CASE-035")

	index := materialIndex(t, fixtureDir)
	require.Len(t, Array(index["materials"]), 1)
	artifact := Obj(Array(index["materials"])[0])
	material := FixtureMaterialRoot(t, fixtureDir, artifact)
	manifest := ReadJSON(t, filepath.Join(material, "manifest.json"))
	seedFiles := Object{}
	for name, digest := range Obj(manifest["files"]) {
		if strings.HasPrefix(name, "history/seed/") {
			seedFiles[name] = digest
		}
	}
	require.NotEmpty(t, seedFiles)

	RunPreparedMock(t, env, fixtureDir, "", inputs["main"])
	RunPreparedMock(t, env, fixtureDir, "probe", inputs["probe"])
	execution := LatestExecution(t, fixtureDir, "mock")
	historyFiles := Obj(execution["historyFiles"])
	for name, value := range seedFiles {
		digest := Str(value)
		require.Equal(t, digest, DigestFile(t, filepath.Join(material, filepath.FromSlash(name))), name)
		require.NotContains(t, historyFiles, name, "frozen seed closure is not a native startup target")
		require.NoFileExists(t, filepath.Join(executionOverlayRoot(t, fixtureDir, execution), filepath.FromSlash(name)))
	}
	require.NotEmpty(t, historyFiles)
	AssertFileHashes(t, executionOverlayRoot(t, fixtureDir, execution), historyFiles)
}

func TestMockJoinInputConformance(t *testing.T) {
	inputs := builtinInputs(t, "codex", "SDK-CASE-032")
	root := t.TempDir()
	_, _, env := IsolatedCommands(t, root, "codex")

	t.Run("timeout nanoseconds", func(t *testing.T) {
		fixtureDir := PrepareFixture(t, env, "--agent", "codex", "--case", "SDK-CASE-032")
		main := RunTool(t, env, t.TempDir(), inputs["main"],
			"agent", "mock", "--fixture-dir", fixtureDir, "--timeout", "1.000",
			"--", "app-server", "--listen", "stdio://",
		)
		require.Zero(t, main.Code, main.Stderr)

		probe := RunTool(t, env, t.TempDir(), inputs["probe"],
			"agent", "mock", "--fixture-dir", fixtureDir, "--connection", "probe", "--timeout", "1.000001",
			"--", "app-server", "--listen", "stdio://",
		)
		require.NotZero(t, probe.Code)
		require.Contains(t, probe.Stderr, "timeout differs")
		execution := LatestExecution(t, fixtureDir, "mock")
		require.Equal(t, "pending", connectionStatus(t, fixtureDir, execution, "probe"))
	})

	t.Run("progress descriptor", func(t *testing.T) {
		fixtureDir := PrepareFixture(t, env, "--agent", "codex", "--case", "SDK-CASE-032")
		notification, err := os.CreateTemp(t.TempDir(), "progress")
		require.NoError(t, err)
		defer notification.Close()
		main := runToolWithFiles(t, env, t.TempDir(), inputs["main"], []*os.File{notification},
			"agent", "mock", "--fixture-dir", fixtureDir, "--progress-fd", "3",
			"--", "app-server", "--listen", "stdio://",
		)
		require.Zero(t, main.Code, main.Stderr)

		probe := RunTool(t, env, t.TempDir(), inputs["probe"],
			"agent", "mock", "--fixture-dir", fixtureDir, "--connection", "probe",
			"--", "app-server", "--listen", "stdio://",
		)
		require.NotZero(t, probe.Code)
		require.Contains(t, probe.Stderr, "progress descriptor differs")
		execution := LatestExecution(t, fixtureDir, "mock")
		require.Equal(t, "pending", connectionStatus(t, fixtureDir, execution, "probe"))
	})
}

func TestStrictReplayFailureRetainsEvidence(t *testing.T) {
	t.Run("strict replay failure", func(t *testing.T) {
		root := t.TempDir()
		agent, _, env := IsolatedCommands(t, root, "codex")
		plan := WriteConsumerPlan(t, root, "strict-replay-failure")
		fixtureDir := PrepareFixture(t, env, "--plan", plan)
		RecordConsumer(t, env, fixtureDir, agent, requestOne)

		mock := RunTool(t, env, t.TempDir(), `{"id":99,"method":"wrong"}`+"\n",
			"agent", "mock", "--fixture-dir", fixtureDir, "--", "app-server", "--listen", "stdio://",
		)
		require.NotZero(t, mock.Code)
		execution := LatestExecution(t, fixtureDir, "mock")
		connection := Obj(Array(execution["connections"])[0])
		receipt := ResolveFixtureReference(t, executionPackageRoot(t, fixtureDir, execution), Str(connection["receipt"]))
		processReceipt := ResolveFixtureReference(t, executionPackageRoot(t, fixtureDir, execution), Str(connection["processReceipt"]))
		require.FileExists(t, receipt)
		require.FileExists(t, processReceipt)
		require.Equal(t, "failed", connectionStatus(t, fixtureDir, execution, "main"))
		require.Equal(t, "failed", ReadJSON(t, receipt)["status"])
	})
}

func TestConformanceDescriptorsAreStableJSON(t *testing.T) {
	root := t.TempDir()
	agent, _, env := IsolatedCommands(t, root, "codex")
	plan := WriteConsumerPlan(t, root, "json-descriptors")
	fixtureDir := PrepareFixture(t, env, "--plan", plan)
	RecordConsumer(t, env, fixtureDir, agent, requestOne)
	RunPreparedMock(t, env, fixtureDir, "", requestOne)

	descriptor := ReadJSON(t, filepath.Join(fixtureDir, "fixture.json"))
	index := FixtureIndex(t, fixtureDir)
	require.Equal(t, descriptor["fixtureId"], index["fixtureId"])
	require.Len(t, Array(index["executions"]), 2)
	for _, value := range Array(index["executions"]) {
		row := Obj(value)
		require.Equal(t, row["descriptorSHA256"], DigestFile(t, filepath.Join(fixtureDir, "packages", Str(row["materialId"]), "executions", Str(row["id"]), "execution.json")))
	}
}

func TestPreparedDescriptorsExcludeRuntimeAuthentication(t *testing.T) {
	const secret = "conformance-runtime-secret"
	const fileSecret = "conformance-auth-file-secret"
	root := t.TempDir()
	agent, _, env := IsolatedCommands(t, root, "codex")
	env = append(env, "OPENAI_API_KEY="+secret)
	require.NoError(t, os.WriteFile(
		filepath.Join(root, "host-config", "auth.json"),
		[]byte(`{"syntheticToken":"`+fileSecret+`"}`+"\n"),
		0o600,
	))
	plan := WriteConsumerPlan(t, root, "runtime-authentication")
	fixtureDir := PrepareFixture(t, env, "--plan", plan)

	descriptor := ReadJSON(t, filepath.Join(fixtureDir, "fixture.json"))
	recordRoute := Obj(Obj(descriptor["routes"])["record"])
	require.Contains(t, Array(recordRoute["runtimeEnv"]), "OPENAI_API_KEY")
	require.NotContains(t, ReadFile(t, filepath.Join(fixtureDir, "fixture.json")), secret)
	require.NotContains(t, ReadFile(t, filepath.Join(fixtureDir, "source", "plan.json")), secret)

	record := RecordConsumer(t, env, fixtureDir, agent, requestOne)
	recordHome := executionOverlayPath(t, fixtureDir, record, "home")
	recordConfig := executionOverlayPath(t, fixtureDir, record, "config")
	observed := ReadFile(t, filepath.Join(recordHome, "runtime-secret-observed"))
	require.Equal(t, "matched\n", string(observed))
	require.NoFileExists(t, filepath.Join(recordConfig, "auth.json"))
	require.NotContains(t, ReadFile(t, filepath.Join(fixtureDir, "packages", Str(Obj(record["artifact"])["id"]), "executions", Str(record["executionId"]), "execution.json")), secret)
	require.NotContains(t, string(readFixtureEvidence(t, fixtureDir)), secret)
	require.NotContains(t, string(readFixtureEvidence(t, fixtureDir)), fileSecret)

	RunPreparedMock(t, env, fixtureDir, "", requestOne)
	require.NotContains(t, string(readFixtureEvidence(t, fixtureDir)), secret)

	exported := filepath.Join(root, "exported")
	MustRun(t, env, root, "", "export", "--fixture-dir", fixtureDir, "--output", exported)
	require.NotContains(t, string(ReadAllFiles(t, exported)), secret)
	require.NotContains(t, string(ReadAllFiles(t, exported)), fileSecret)
	require.NoDirExists(t, filepath.Join(exported, "runtime"))
}

func TestPreparedMockRejectsIgnoredInputsBeforeClaim(t *testing.T) {
	root := t.TempDir()
	_, _, env := IsolatedCommands(t, root, "codex")
	for _, test := range []struct {
		name string
		args []string
		want string
	}{
		{
			name: "agent",
			args: []string{"--agent", "claude"},
			want: "unsupported native startup argument",
		},
		{
			name: "report",
			args: []string{"--report", filepath.Join(t.TempDir(), "prepared-report.json")},
			want: "unsupported native startup argument",
		},
		{
			name: "json",
			args: []string{"--json"},
			want: "unsupported native startup argument",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			plan := WriteConsumerPlan(t, root, "reject-"+test.name)
			fixtureDir := PrepareFixture(t, env, "--plan", plan)
			args := append([]string{"agent", "mock", "--fixture-dir", fixtureDir}, test.args...)
			args = append(args, "--", "app-server", "--listen", "stdio://")
			result := RunTool(t, env, t.TempDir(), requestOne, args...)
			require.NotZero(t, result.Code)
			require.Contains(t, result.Stderr, test.want)
			require.Empty(t, Array(FixtureIndex(t, fixtureDir)["executions"]))
		})
	}
}

func TestMockRequiresFixtureBeforeLegacyReport(t *testing.T) {
	root := t.TempDir()
	_, _, env := IsolatedCommands(t, root, "codex")
	reportPath := filepath.Join(t.TempDir(), "managed-version-report.json")
	result := RunTool(t, env, t.TempDir(), "",
		"agent", "mock", "--agent", "codex", "--case", "SDK-CASE-001", "--report", reportPath,
		"--", "--version",
	)
	require.NotZero(t, result.Code)
	require.Contains(t, result.Stderr, "mock requires --fixture-dir")
	require.NoFileExists(t, reportPath)
}

func TestCurrentRejectsUnknownMaterialIdentity(t *testing.T) {
	root := t.TempDir()
	_, _, env := IsolatedCommands(t, root, "codex")
	fixtureDir := PrepareFixture(t, env, "--agent", "codex", "--case", "SDK-CASE-001")
	current := ReadJSON(t, filepath.Join(fixtureDir, "current.json"))
	current["materialId"] = "missing-material"
	WriteJSON(t, filepath.Join(fixtureDir, "current.json"), current)
	index := ReadFile(t, filepath.Join(fixtureDir, "executions", "index.json"))
	for _, action := range []string{"mock", "verify"} {
		result := RunTool(t, env, t.TempDir(), "", append(publicAction(action), "--fixture-dir", fixtureDir)...)
		require.NotZero(t, result.Code)
		require.Regexp(t, `^agent-replay: current (legacy inventory|recording sealed hash) differs
$`, result.Stderr)
		require.Equal(t, index, ReadFile(t, filepath.Join(fixtureDir, "executions", "index.json")))
	}
}

func TestFailedRecordKeepsLatestPublishedCapture(t *testing.T) {
	root := t.TempDir()
	agent, _, env := IsolatedCommands(t, root, "codex")
	plan := WriteConsumerPlan(t, root, "failed-record")
	fixtureDir := PrepareFixture(t, env, "--plan", plan)
	RecordConsumer(t, env, fixtureDir, agent, requestOne)

	before := materialIndex(t, fixtureDir)
	require.Len(t, Array(before["materials"]), 1)
	latest := CurrentMaterialID(t, fixtureDir)

	failed := RunTool(t, env, t.TempDir(), requestTwo,
		"agent", "record", "--fixture-dir", fixtureDir, "--cmd", "/usr/bin/false", "--",
		"app-server", "--listen", "stdio://",
	)
	require.NotZero(t, failed.Code)
	after := materialIndex(t, fixtureDir)
	require.Equal(t, latest, CurrentMaterialID(t, fixtureDir))
	require.Len(t, Array(after["materials"]), 1)

	require.Equal(t, "failed", Obj(Array(FixtureIndex(t, fixtureDir)["executions"])[1])["status"])
}
