package official

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/internal/testsupport/replaytest/conformance"
)

func TestOfficialVerifyInstalledChain(t *testing.T) {
	for _, mode := range []string{"local", "busy", "business-failed", "no-trigger", "early-exit", "wrong-ref", "reuse-ref", "cancel-before", "cancel-during", "startup-failed", "replay-schema-missing", "process-passed-error"} {
		t.Run(mode, func(t *testing.T) {
			agent, drivers, env := conformance.IsolatedCommands(t, t.TempDir(), "codex")
			conformance.SetControlledOfficialDriver(t, drivers, "local")
			fixtureDir := conformance.PrepareFixture(t, env, "--agent", "codex", "--case", "conversation.follow-up", "--model", "synthetic-model")
			conformance.RecordControlledOfficial(t, env, fixtureDir, agent)
			material := conformance.LatestCapture(t, fixtureDir)
			materialRoot := conformance.FixtureMaterialRoot(t, fixtureDir, material)
			before := conformance.ReadAllFiles(t, materialRoot)
			current := conformance.ReadFile(t, filepath.Join(fixtureDir, "current.json"))
			descriptor := conformance.ReadFile(t, filepath.Join(fixtureDir, "fixture.json"))

			if mode == "reuse-ref" {
				conformance.MustRun(t, env, t.TempDir(), "", "official", "verify", "--fixture-dir", fixtureDir)
				priorRoot, prior := conformance.LatestOfficialVerification(t, fixtureDir)
				peer := conformance.ReadJSON(t, filepath.Join(priorRoot, "peers", "main.json"))
				ref := conformance.Obj(conformance.Array(prior["executions"])[0])
				executionRoot := filepath.Join(fixtureDir, "packages", conformance.Str(material["id"]), "executions", conformance.Str(ref["executionId"]))
				started, err := json.Marshal(peer["running"])
				require.NoError(t, err)
				finished, err := json.Marshal(conformance.ReadJSON(t, filepath.Join(executionRoot, "receipts", "main.result.json")))
				require.NoError(t, err)
				notices := filepath.Join(t.TempDir(), "notices.jsonl")
				require.NoError(t, os.WriteFile(notices, append(append(append(started, '\n'), finished...), '\n'), 0o600))
				delete(peer, "running")
				delete(peer, "result")
				process := filepath.Join(t.TempDir(), "process.json")
				conformance.WriteJSON(t, process, peer)
				conformance.WriteJSON(t, filepath.Join(fixtureDir, "reuse-reference.json"), conformance.Object{
					"peer-main.results.jsonl": notices,
					"peer-main.process.json":  process,
				})
			}
			conformance.SetControlledOfficialDriver(t, drivers, mode)
			if mode == "startup-failed" {
				require.NoError(t, os.WriteFile(filepath.Join(drivers, "agent-sdk-testify-codex"), []byte("#!/missing/interpreter\n"), 0o700))
			}
			args := []string{"official", "verify", "--fixture-dir", fixtureDir}
			if mode == "cancel-before" {
				args = append(args, "--timeout", "1s")
			}
			var command conformance.CommandResult
			if mode == "cancel-during" {
				command = cancelOfficialDuringProtocol(t, env, fixtureDir, args...)
			} else {
				command = conformance.RunTool(t, env, t.TempDir(), "", args...)
			}
			if mode == "wrong-ref" {
				require.Equal(t, 1, command.Code, command.Stderr)
				journal := conformance.ReadJSON(t, filepath.Join(fixtureDir, "official.json"))
				require.Equal(t, material["id"], journal["materialId"])
				require.DirExists(t, filepath.Join(fixtureDir, filepath.FromSlash(conformance.Str(journal["staging"]))))
				require.NoDirExists(t, filepath.Join(fixtureDir, filepath.FromSlash(conformance.Str(journal["target"]))))
				require.Equal(t, before, conformance.ReadAllFiles(t, materialRoot))
				require.Equal(t, current, conformance.ReadFile(t, filepath.Join(fixtureDir, "current.json")))
				return
			}
			root, evidence := conformance.LatestOfficialVerification(t, fixtureDir)
			if mode == "local" || mode == "busy" {
				require.Zero(t, command.Code, command.Stderr)
				require.Equal(t, "passed", evidence["status"])
				refs := conformance.Array(evidence["executions"])
				require.Len(t, refs, 1)
				ref := conformance.Obj(refs[0])
				packageRoot := filepath.Join(fixtureDir, "packages", conformance.Str(material["id"]))
				execution := conformance.ReadJSON(t, filepath.Join(packageRoot, "executions", conformance.Str(ref["executionId"]), "execution.json"))
				require.Equal(t, "mock", execution["command"])
				require.Equal(t, material["id"], conformance.Obj(execution["artifact"])["id"])
				require.Equal(t, conformance.DigestFile(t, filepath.Join(packageRoot, "executions", conformance.Str(ref["executionId"]), "execution.json")), ref["executionSHA256"])
				conformance.AssertFileHashes(t, packageRoot, conformance.Obj(evidence["files"]))
				aggregate := conformance.ReadJSON(t, filepath.Join(packageRoot, conformance.Str(ref["path"])))
				conformance.AssertFileHashes(t, packageRoot, conformance.Obj(aggregate["files"]))
				require.Equal(t, aggregate["connections"], ref["connections"])
				executionRoot := filepath.Join(packageRoot, "executions", conformance.Str(ref["executionId"]))
				for _, name := range []string{"prepared-plan.json", "isolation.json"} {
					reference := "executions/" + conformance.Str(ref["executionId"]) + "/" + name
					require.Equal(t, conformance.DigestFile(t, filepath.Join(executionRoot, name)), conformance.Obj(aggregate["files"])[reference])
				}
				isolation := conformance.ReadJSON(t, filepath.Join(executionRoot, "isolation.json"))
				require.Equal(t, "executions/"+conformance.Str(ref["executionId"])+"/execution.json", conformance.Obj(isolation["execution"])["path"])
				require.Equal(t, ref["executionSHA256"], conformance.Obj(isolation["execution"])["sha256"])
				require.Equal(t, "executions/"+conformance.Str(ref["executionId"])+"/prepared-plan.json", conformance.Obj(isolation["preparedPlan"])["path"])
				require.Equal(t, conformance.DigestFile(t, filepath.Join(executionRoot, "prepared-plan.json")), conformance.Obj(isolation["preparedPlan"])["sha256"])
				require.Equal(t, ref["executionId"], isolation["executionId"])
				require.Equal(t, material["id"], isolation["materialId"])
				require.NoFileExists(t, filepath.Join(root, "mock-isolation.json"))
				require.NotContains(t, conformance.Obj(evidence["files"]), "verify/"+filepath.Base(root)+"/mock-isolation.json")
				require.NotEmpty(t, evidence["contracts"])
				files := conformance.Obj(evidence["files"])
				for _, name := range []string{"replay-report.json", "result.json", "driver-result.json", "peers/main.json", "stderr.log", "stdout.log"} {
					require.Contains(t, files, "verify/"+filepath.Base(root)+"/"+name)
				}
				resolvedFixture := conformance.ResolvedPath(t, fixtureDir)
				mockRoute := conformance.FixtureRouteRoot(resolvedFixture, "mock")
				report := conformance.ReadJSON(t, filepath.Join(root, "replay-report.json"))
				host := conformance.Obj(report["host"])
				require.Equal(t, filepath.Join(mockRoute, "home"), host["home"])
				require.Equal(t, filepath.Join(mockRoute, "config"), host["config"])
				require.Equal(t, filepath.Join(mockRoute, "workspace"), host["workspace"])

				require.Equal(t, conformance.ControlledCodexSDK(), report["officialSDK"])
				if mode == "busy" {
					for _, field := range []string{"verifyBefore", "recordBefore", "officialRecordBefore"} {
						require.EqualValues(t, 1, report[field])
					}
					require.Len(t, conformance.Array(conformance.FixtureIndex(t, fixtureDir)["executions"]), 2)
				}
			} else {
				require.Equal(t, 1, command.Code, command.Stderr)
				require.Equal(t, "failed", evidence["status"], command.Stderr)
				if mode == "reuse-ref" {
					require.Contains(t, command.Stderr, "mock does not belong to this verification")
				}
				require.NotEmpty(t, evidence["error"])
			}
			require.Equal(t, before, conformance.ReadAllFiles(t, materialRoot))
			require.Equal(t, current, conformance.ReadFile(t, filepath.Join(fixtureDir, "current.json")))
			require.Equal(t, descriptor, conformance.ReadFile(t, filepath.Join(fixtureDir, "fixture.json")))
			require.NoFileExists(t, filepath.Join(fixtureDir, "official.json"))
			for _, item := range conformance.Array(conformance.FixtureIndex(t, fixtureDir)["executions"]) {
				require.NotEqual(t, "verify", conformance.Obj(item)["command"])
			}
		})
	}
}

func TestOfficialVerifyExportAndConnections(t *testing.T) {
	for _, caseID := range []string{"conversation.follow-up", "session.disconnect-remote"} {
		t.Run(caseID, func(t *testing.T) {
			agent, drivers, env := conformance.IsolatedCommands(t, t.TempDir(), "codex")
			conformance.SetControlledOfficialDriver(t, drivers, "local")
			fixtureDir := conformance.PrepareFixture(t, env, "--agent", "codex", "--case", caseID, "--model", "synthetic-model")
			conformance.RecordControlledOfficial(t, env, fixtureDir, agent)
			conformance.MustRun(t, env, t.TempDir(), "", "official", "verify", "--fixture-dir", fixtureDir)
			_, first := conformance.LatestOfficialVerification(t, fixtureDir)
			expected := 1
			if caseID == "session.disconnect-remote" {
				expected = 2
			}
			require.Len(t, conformance.Array(conformance.Obj(conformance.Array(first["executions"])[0])["connections"]), expected)
			exported := filepath.Join(t.TempDir(), "exported")
			conformance.MustRun(t, env, t.TempDir(), "", "export", "--fixture-dir", fixtureDir, "--output", exported)
			imported := conformance.PrepareFixture(t, env, "--recording", exported)
			// Removing the fixture also removes its protocol environment.
			// Neither default verification nor drivers can rely on the old fixture.
			require.NoError(t, os.RemoveAll(fixtureDir))
			conformance.MustRun(t, env, t.TempDir(), "", "official", "verify", "--fixture-dir", imported)
			root, evidence := conformance.LatestOfficialVerification(t, imported)
			require.Equal(t, "passed", evidence["status"])
			ref := conformance.Obj(conformance.Array(evidence["executions"])[0])
			require.Len(t, conformance.Array(ref["connections"]), expected)
			packageRoot := filepath.Join(imported, "packages", conformance.Str(evidence["materialId"]))
			conformance.AssertFileHashes(t, packageRoot, conformance.Obj(evidence["files"]))
			for _, item := range conformance.Array(ref["connections"]) {
				connectionID := conformance.Str(conformance.Obj(item)["id"])
				peer := conformance.ReadJSON(t, filepath.Join(root, "peers", connectionID+".json"))
				durable := conformance.ReadJSON(t, filepath.Join(packageRoot, conformance.Str(conformance.Obj(peer["result"])["path"])))
				require.Equal(t, evidence["materialId"], durable["materialId"])
				require.Equal(t, peer["pid"], durable["processId"])
			}
			corpus := conformance.NewSyntheticCorpus(t)
			oldIndex := conformance.ReadFile(t, corpus.Index)
			failed := conformance.RunTool(t, env, t.TempDir(), "", "official", "verify", "--fixture-dir", imported, "--index", corpus.Index, "--behavior", corpus.BehaviorDir, "--archive", corpus.Archive)
			require.Equal(t, 1, failed.Code)
			rejectedRoot, verified := conformance.LatestOfficialVerification(t, imported)
			require.Equal(t, "passed", verified["status"])
			require.NotContains(t, verified, "error")
			require.Equal(t, "rejected", conformance.AdmissionSummary(t, imported, rejectedRoot)["status"])
			require.Equal(t, oldIndex, conformance.ReadFile(t, corpus.Index))
		})
	}
}

func TestOfficialVerifyDoesNotTransferEvidence(t *testing.T) {
	agent, drivers, env := conformance.IsolatedCommands(t, t.TempDir(), "codex")
	conformance.SetControlledOfficialDriver(t, drivers, "local")
	fixtureDir := conformance.PrepareFixture(t, env, "--agent", "codex", "--case", "conversation.follow-up", "--model", "synthetic-model")
	conformance.RecordControlledOfficial(t, env, fixtureDir, agent)
	conformance.MustRun(t, env, t.TempDir(), "", "official", "verify", "--fixture-dir", fixtureDir)
	oldRoot, old := conformance.LatestOfficialVerification(t, fixtureDir)
	oldBytes := conformance.ReadAllFiles(t, oldRoot)
	oldMaterial := old["materialId"]
	conformance.RecordControlledOfficial(t, env, fixtureDir, agent)
	material := conformance.LatestCapture(t, fixtureDir)
	require.NotEqual(t, oldMaterial, material["id"])
	require.NoFileExists(t, filepath.Join(conformance.FixtureMaterialRoot(t, fixtureDir, material), "verification.json"))
	require.Equal(t, oldBytes, conformance.ReadAllFiles(t, oldRoot))
	conformance.SetControlledOfficialDriver(t, drivers, "no-trigger")
	failed := conformance.RunTool(t, env, t.TempDir(), "", "official", "verify", "--fixture-dir", fixtureDir)
	require.Equal(t, 1, failed.Code)
	_, current := conformance.LatestOfficialVerification(t, fixtureDir)
	require.Equal(t, "failed", current["status"])
	require.Equal(t, material["id"], current["materialId"])
	require.Equal(t, oldBytes, conformance.ReadAllFiles(t, oldRoot))
}

// Legacy source evidence remains subject to the same qualification and atomic
// archive/index replacement path. No new origin fields are invented for it.
func TestOfficialVerifyLegacyAdmission(t *testing.T) {
	agent, drivers, env := conformance.IsolatedCommands(t, t.TempDir(), "codex")
	fixtureDir := conformance.PrepareFixture(t, env, "--agent", "codex", "--case", "conversation.follow-up")
	conformance.InstallDriver(t, drivers, "codex", "record")
	conformance.MustRun(t, env, t.TempDir(), "", "official", "record", "--fixture-dir", fixtureDir, "--cmd", agent, "--", "app-server", "--listen", "stdio://")
	conformance.InstallDriver(t, drivers, "codex", "verify")
	corpus := conformance.NewSyntheticCorpus(t)
	before := conformance.ReadFile(t, corpus.Index)
	lock := strings.TrimSuffix(corpus.Index, filepath.Ext(corpus.Index)) + ".lock"
	require.NoError(t, os.WriteFile(lock, nil, 0o600))
	args := []string{"official", "verify", "--fixture-dir", fixtureDir, "--index", corpus.Index, "--behavior", corpus.BehaviorDir, "--archive", corpus.Archive}
	failed := conformance.RunTool(t, env, t.TempDir(), "", args...)
	require.Equal(t, 1, failed.Code)
	failedRoot, evidence := conformance.LatestOfficialVerification(t, fixtureDir)
	require.Equal(t, "passed", evidence["status"])
	require.Equal(t, "rejected", conformance.AdmissionSummary(t, fixtureDir, failedRoot)["status"])
	require.Equal(t, before, conformance.ReadFile(t, corpus.Index))
	failedBytes := conformance.ReadAllFiles(t, failedRoot)
	require.NoError(t, os.Remove(lock))
	conformance.MustRun(t, env, t.TempDir(), "", args...)
	adoptedRoot, _ := conformance.LatestOfficialVerification(t, fixtureDir)
	admitted := conformance.AdmissionSummary(t, fixtureDir, adoptedRoot)
	require.Equal(t, "admitted", admitted["status"])
	require.DirExists(t, conformance.Str(admitted["materials"]))
	require.Equal(t, failedBytes, conformance.ReadAllFiles(t, failedRoot))
}

func TestOfficialVerifyPrerequisites(t *testing.T) {
	for _, fault := range []string{"no-current", "consumer", "no-driver"} {
		t.Run(fault, func(t *testing.T) {
			agent, drivers, env := conformance.IsolatedCommands(t, t.TempDir(), "codex")
			conformance.SetControlledOfficialDriver(t, drivers, "local")
			var fixtureDir string
			if fault == "no-driver" {
				fixtureDir = conformance.PrepareFixture(t, env, "--agent", "codex", "--case", "conversation.follow-up", "--model", "synthetic-model")
				conformance.RecordControlledOfficial(t, env, fixtureDir, agent)
				require.NoError(t, os.Remove(filepath.Join(drivers, "agent-sdk-testify-codex")))
				env[0] = "PATH=/usr/bin:/bin"
			} else {
				fixtureDir = conformance.PrepareFixture(t, env, "--plan", conformance.WriteConsumerPlan(t, t.TempDir(), "consumer-verify"))
				if fault == "consumer" {
					conformance.RecordConsumer(t, env, fixtureDir, agent, conformance.ConformanceRequest)
				}
			}
			before := conformance.ReadAllFiles(t, fixtureDir)
			failed := conformance.RunTool(t, env, t.TempDir(), "", "official", "verify", "--fixture-dir", fixtureDir)
			require.Equal(t, 1, failed.Code)
			require.NotEmpty(t, failed.Stderr)
			require.Equal(t, before, conformance.ReadAllFiles(t, fixtureDir))
			require.NoFileExists(t, filepath.Join(fixtureDir, "official-active.json"))
			require.NoFileExists(t, filepath.Join(fixtureDir, "verifications", "index.json"))
		})
	}
}

// The SDK substitute is synthetic; this proves adoption plumbing and evidence
// requirements, never a live Agent or official SDK business pass.
func TestOfficialVerifyNewCaptureAdmission(t *testing.T) {
	for _, fault := range []string{"complete", "wrong-source-hash", "wrong-record-case", "wrong-record-sdk", "missing-isolation", "changed-isolation", "missing-business", "business-failed", "wrong-record-reference", "changed-native-plan", "missing-parent-scan", "credential-leak", "missing-preparation-binding"} {
		t.Run(fault, func(t *testing.T) {
			t.Parallel()
			agent, drivers, env := conformance.IsolatedCommands(t, t.TempDir(), "codex")
			conformance.SetControlledOfficialDriver(t, drivers, "local")
			if fault == "business-failed" {
				conformance.SetControlledOfficialDriver(t, drivers, "business-failed")
			}
			if fault == "credential-leak" {
				env = append(env, "OPENAI_API_KEY=synthetic-selected-credential")
				conformance.SetControlledOfficialDriver(t, drivers, "credential-leak")
			}
			fixtureDir := conformance.PrepareFixture(t, env, "--agent", "codex", "--case", "conversation.follow-up", "--model", "synthetic-model")
			recorded := conformance.RunTool(t, env, t.TempDir(), "", "official", "record", "--fixture-dir", fixtureDir, "--cmd", agent, "--", "app-server", "--listen", "stdio://")
			if fault == "business-failed" || fault == "credential-leak" {
				require.Equal(t, 1, recorded.Code)
			} else {
				require.Zero(t, recorded.Code, recorded.Stderr)
			}
			material := conformance.LatestCapture(t, fixtureDir)
			materialRoot := conformance.FixtureMaterialRoot(t, fixtureDir, material)
			original := conformance.ReadAllFiles(t, materialRoot)
			sourceReport := conformance.ReadJSON(t, filepath.Join(materialRoot, "report.json"))
			require.Equal(t, "captured", sourceReport["status"])
			require.NoFileExists(t, filepath.Join(materialRoot, "summary.json"))
			require.NoFileExists(t, filepath.Join(materialRoot, "result.json"))
			execution := conformance.LatestExecution(t, fixtureDir, "record")
			packageRoot := filepath.Dir(materialRoot)
			executionRoot := filepath.Join(packageRoot, "executions", conformance.Str(execution["executionId"]))
			isolation := filepath.Join(executionRoot, "isolation.json")
			origin := conformance.ReadJSON(t, filepath.Join(materialRoot, "official-origin.json"))
			recordRoot := filepath.Join(packageRoot, "record", conformance.Str(origin["runId"]))
			switch fault {
			case "missing-isolation":
				require.NoError(t, os.Remove(isolation))
			case "changed-isolation":
				receipt := conformance.ReadJSON(t, isolation)
				conformance.Obj(receipt["environment"])["HOME"] = "/external-personal-home"
				conformance.WriteJSON(t, isolation, receipt)
			case "missing-preparation-binding":
				receipt := conformance.ReadJSON(t, isolation)
				delete(receipt, "preparedPlan")
				conformance.WriteJSON(t, isolation, receipt)
			case "wrong-record-sdk":
				// Keep the record domain inventory valid so admission reaches the SDK comparison.
				reportPath := filepath.Join(recordRoot, "report.json")
				report := conformance.ReadJSON(t, reportPath)
				report["officialSDK"] = conformance.Object{"package": "openai-codex", "version": "0.0.0.dev0"}
				conformance.WriteJSON(t, reportPath, report)
				driverResult := filepath.Join(recordRoot, "driver-result.json")
				outcome := conformance.ReadJSON(t, driverResult)
				outcome["sdk"] = report["officialSDK"]
				conformance.WriteJSON(t, driverResult, outcome)
				result := conformance.ReadJSON(t, filepath.Join(recordRoot, "result.json"))
				for _, file := range []string{reportPath, driverResult} {
					conformance.Obj(result["files"])["record/"+conformance.Str(origin["runId"])+"/"+filepath.Base(file)] = conformance.DigestFile(t, file)
				}
				conformance.WriteJSON(t, filepath.Join(recordRoot, "result.json"), result)
			case "wrong-source-hash", "wrong-record-case":
				result := conformance.ReadJSON(t, filepath.Join(recordRoot, "result.json"))
				if fault == "wrong-source-hash" {
					result["sourcePlanSHA256"] = result["planSHA256"]
				} else {
					result["case"] = "SDK-CASE-002"
				}
				conformance.WriteJSON(t, filepath.Join(recordRoot, "result.json"), result)
			case "missing-parent-scan":
				result := conformance.ReadJSON(t, filepath.Join(recordRoot, "result.json"))
				delete(result, "credentialScan")
				conformance.WriteJSON(t, filepath.Join(recordRoot, "result.json"), result)
			case "missing-business":
				require.NoError(t, os.Remove(filepath.Join(recordRoot, "report.json")))
			case "wrong-record-reference":
				result := conformance.ReadJSON(t, filepath.Join(recordRoot, "result.json"))
				conformance.Obj(conformance.Array(result["executions"])[0])["executionId"] = "unrelated-capture"
				conformance.WriteJSON(t, filepath.Join(recordRoot, "result.json"), result)
			case "changed-native-plan":
				runtimePlan := filepath.Join(executionRoot, "prepared-plan.json")
				plan := conformance.ReadJSON(t, runtimePlan)
				plan["args"] = []string{"app-server", "--profile", "personal"}
				conformance.WriteJSON(t, runtimePlan, plan)
			}
			conformance.SetControlledOfficialDriver(t, drivers, "local")
			corpus := conformance.NewSyntheticCorpus(t)
			oldIndex := conformance.ReadFile(t, corpus.Index)
			args := []string{"official", "verify", "--fixture-dir", fixtureDir, "--index", corpus.Index, "--behavior", corpus.BehaviorDir, "--archive", corpus.Archive}
			result := conformance.RunTool(t, env, t.TempDir(), "", args...)
			root, verification := conformance.LatestOfficialVerification(t, fixtureDir)
			require.Equal(t, "passed", verification["status"])
			require.NotContains(t, verification, "error")
			admission := conformance.AdmissionSummary(t, fixtureDir, root)
			if fault == "complete" {
				require.Zero(t, result.Code, result.Stderr)
				require.Equal(t, "admitted", admission["status"])
				conformance.AssertFileHashes(t, packageRoot, conformance.Obj(verification["files"]))
				adopted := conformance.Str(admission["materials"])
				require.Equal(t, conformance.ReadFile(t, filepath.Join(materialRoot, "report.json")), conformance.ReadFile(t, filepath.Join(adopted, "report.json")))
				require.Equal(t, conformance.ReadFile(t, filepath.Join(materialRoot, "source-plan.json")), conformance.ReadFile(t, filepath.Join(adopted, "source-plan.json")))
				require.NoDirExists(t, filepath.Join(adopted, "executions"))
				require.FileExists(t, filepath.Join(corpus.Archive, filepath.Base(adopted), "executions", conformance.Str(execution["executionId"]), "isolation.json"))
				require.NotEqual(t, oldIndex, conformance.ReadFile(t, corpus.Index))
				// Replacement checks the previous publication's bound replay core;
				// the new candidate still needs complete official qualification.
				conformance.MustRun(t, env, t.TempDir(), "", args...)
				retriedRoot, _ := conformance.LatestOfficialVerification(t, fixtureDir)
				require.Equal(t, "admitted", conformance.AdmissionSummary(t, fixtureDir, retriedRoot)["status"])
			} else {
				require.Equal(t, 1, result.Code, result.Stderr)
				require.Equal(t, "rejected", admission["status"])
				require.NotEmpty(t, admission["error"])
				require.Equal(t, oldIndex, conformance.ReadFile(t, corpus.Index))
			}
			require.Equal(t, original, conformance.ReadAllFiles(t, materialRoot))
			require.Equal(t, material["id"], verification["materialId"])
		})
	}
}

func TestOfficialVerifyRemoteAdmissionRequiresNativeEvidence(t *testing.T) {
	_, drivers, env := conformance.IsolatedCommands(t, t.TempDir(), "codex")
	conformance.SetControlledOfficialDriver(t, drivers, "local")
	fixtureDir := conformance.PrepareFixture(t, env, "--agent", "codex", "--case", "conversation.follow-up", "--model", "synthetic-model")
	remote := conformance.NewControlledRemote(t)
	args := append([]string{"official", "record", "--fixture-dir", fixtureDir}, remote.Args("/success")...)
	conformance.MustRun(t, env, t.TempDir(), "", args...)
	corpus := conformance.NewSyntheticCorpus(t)
	before := conformance.ReadFile(t, corpus.Index)
	result := conformance.RunTool(t, env, t.TempDir(), "", "official", "verify", "--fixture-dir", fixtureDir, "--index", corpus.Index, "--behavior", corpus.BehaviorDir, "--archive", corpus.Archive)
	require.Equal(t, 1, result.Code, result.Stderr)
	root, verification := conformance.LatestOfficialVerification(t, fixtureDir)
	require.Equal(t, "passed", verification["status"])
	admission := conformance.AdmissionSummary(t, fixtureDir, root)
	require.Equal(t, "rejected", admission["status"])
	require.Contains(t, conformance.Str(admission["error"]), "native preparation")
	require.Equal(t, before, conformance.ReadFile(t, corpus.Index))
	remote.AssertAlive(t)
}

// Migrated from the retired official engine: protocol receipts, process facts,
// unsupported/untriggered business and malformed driver output remain failures.
func TestOfficialDriverFailureMatrixRetainsEvidence(t *testing.T) {
	for _, mode := range []string{"crash", "bad-result", "wrong-hash"} {
		t.Run(mode, func(t *testing.T) {
			agent, drivers, env := conformance.IsolatedCommands(t, t.TempDir(), "codex")
			conformance.SetControlledOfficialDriver(t, drivers, "local")
			fixtureDir := conformance.PrepareFixture(t, env, "--agent", "codex", "--case", "conversation.follow-up", "--model", "synthetic-model")
			conformance.RecordControlledOfficial(t, env, fixtureDir, agent)
			material := conformance.LatestCapture(t, fixtureDir)
			original := conformance.ReadAllFiles(t, conformance.FixtureMaterialRoot(t, fixtureDir, material))
			conformance.SetControlledOfficialDriver(t, drivers, mode)
			failed := conformance.RunTool(t, env, t.TempDir(), "", "official", "verify", "--fixture-dir", fixtureDir)
			require.Equal(t, 1, failed.Code)
			failedRoot, evidence := conformance.LatestOfficialVerification(t, fixtureDir)
			require.Equal(t, "failed", evidence["status"])
			require.NotEmpty(t, evidence["error"])
			before := conformance.ReadAllFiles(t, failedRoot)
			conformance.SetControlledOfficialDriver(t, drivers, "local")
			conformance.MustRun(t, env, t.TempDir(), "", "official", "verify", "--fixture-dir", fixtureDir)
			successRoot, success := conformance.LatestOfficialVerification(t, fixtureDir)
			require.NotEqual(t, failedRoot, successRoot)
			require.Equal(t, "passed", success["status"])
			require.Equal(t, before, conformance.ReadAllFiles(t, failedRoot))
			require.Equal(t, original, conformance.ReadAllFiles(t, conformance.FixtureMaterialRoot(t, fixtureDir, material)))
		})
	}
}
