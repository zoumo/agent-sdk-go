package conformance

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestRecordingSourceRemainsFixedAcrossRecords(t *testing.T) {
	for _, source := range []string{"consumer", "builtin"} {
		t.Run(source, func(t *testing.T) {
			root := t.TempDir()
			agent, drivers, env := IsolatedCommands(t, root, "codex")
			producer := PrepareFixture(t, env, "--agent", "codex", "--case", "SDK-CASE-001")
			if source == "consumer" {
				producer = PrepareFixture(t, env, "--plan", WriteConsumerPlan(t, root, "recording-source"))
				RecordConsumer(t, env, producer, agent, requestOne)
			}
			initial := artifactByID(t, producer, CurrentMaterialID(t, producer))
			fixtureDir := PrepareFixture(t, env, "--recording", FixtureMaterialRoot(t, producer, initial))
			descriptorPath := filepath.Join(fixtureDir, "fixture.json")
			descriptorBytes := ReadFile(t, descriptorPath)
			descriptor := ReadJSON(t, descriptorPath)
			fixedSource := Obj(descriptor["source"])
			fixedSourceRoot := filepath.Dir(ResolveFixtureReference(t, fixtureDir, Str(fixedSource["path"])))
			sourceBytes := ReadAllFiles(t, fixedSourceRoot)
			require.NoError(t, os.RemoveAll(producer))
			InstallDriver(t, drivers, "codex", "record")
			previous := CurrentMaterialID(t, fixtureDir)
			for _, request := range []string{requestOne, requestTwo} {
				MustRun(t, env, t.TempDir(), request, "agent", "record", "--fixture-dir", fixtureDir, "--cmd", agent, "--", "app-server", "--listen", "stdio://")
				execution := LatestExecution(t, fixtureDir, "record")
				require.Equal(t, fixedSource, Obj(execution["source"]))
				require.NotEqual(t, previous, CurrentMaterialID(t, fixtureDir))
				previous = CurrentMaterialID(t, fixtureDir)
				material := artifactByID(t, fixtureDir, previous)
				materialRoot := FixtureMaterialRoot(t, fixtureDir, material)
				require.Equal(t, previous, material["id"])
				require.NotContains(t, material, "path")
				require.Equal(t, material, ReadJSON(t, filepath.Join(materialRoot, "material.json")))
				AssertMaterialHashes(t, materialRoot, material)
				workspace := executionOverlayPath(t, fixtureDir, execution, "workspace")
				resolvedWorkspace := ResolvedPath(t, workspace)
				require.True(t, strings.HasPrefix(resolvedWorkspace, fixtureRuntimeRoot(ResolvedPath(t, fixtureDir))+string(filepath.Separator)))
				require.True(t, strings.HasPrefix(resolvedWorkspace, ResolvedPath(t, fixtureDir)+string(filepath.Separator)))
				require.Equal(t, sourceBytes, ReadAllFiles(t, fixedSourceRoot))
				require.Equal(t, descriptorBytes, ReadFile(t, descriptorPath))
			}
			require.Len(t, Array(materialIndex(t, fixtureDir)["materials"]), 3)
			require.DirExists(t, fixtureRuntimeRoot(fixtureDir))
			require.FileExists(t, filepath.Join(fixedSourceRoot, "plan.json"))
		})
	}
}

func TestRecordCleanupAndPublicationFailuresKeepCurrent(t *testing.T) {
	for _, fault := range []string{"cleanup", "publication", "current"} {
		t.Run(fault, func(t *testing.T) {
			if fault == "current" && os.Geteuid() == 0 {
				t.Skip("current rename fault requires permission enforcement")
			}
			root := t.TempDir()
			agent, _, env := IsolatedCommands(t, root, "codex")
			fixtureDir := PrepareFixture(t, env, "--plan", WriteConsumerPlan(t, root, "publication-failure"))
			RecordConsumer(t, env, fixtureDir, agent, requestOne)
			t.Cleanup(func() { _ = os.Chmod(fixtureDir, 0o700) })
			current := ReadFile(t, filepath.Join(fixtureDir, "current.json"))
			registry := ReadFile(t, filepath.Join(fixtureDir, "packages", "index.json"))
			old := LatestCapture(t, fixtureDir)
			oldBytes := ReadAllFiles(t, FixtureMaterialRoot(t, fixtureDir, old))
			faultAgent := filepath.Join(root, "fault-agent")
			WriteExecutable(t, faultAgent, os.Executable, "conformance-agent", "--conformance-fault", fault, fixtureDir)
			failed := RunTool(t, env, t.TempDir(), requestTwo, "agent", "record", "--fixture-dir", fixtureDir, "--cmd", faultAgent, "--", "app-server", "--listen", "stdio://")
			require.NotZero(t, failed.Code)
			if fault == "cleanup" {
				require.NotEqual(t, current, ReadFile(t, filepath.Join(fixtureDir, "current.json")))
			} else {
				require.Equal(t, current, ReadFile(t, filepath.Join(fixtureDir, "current.json")))
			}
			switch fault {
			case "current":
				require.NoError(t, os.Chmod(fixtureDir, 0o700))
				materials := Array(materialIndex(t, fixtureDir)["materials"])
				require.Len(t, materials, 2)
				unpublished := Obj(materials[1])
				require.NotEqual(t, unpublished["id"], CurrentMaterialID(t, fixtureDir))
				AssertMaterialHashes(t, FixtureMaterialRoot(t, fixtureDir, unpublished), unpublished)
			case "publication":
				require.Equal(t, registry, ReadFile(t, filepath.Join(fixtureDir, "packages", "index.json")))
			}
			require.Equal(t, oldBytes, ReadAllFiles(t, FixtureMaterialRoot(t, fixtureDir, old)))
			execution := LatestExecution(t, fixtureDir, "record")
			artifactRoot := executionArtifactRoot(t, fixtureDir, execution)
			receipt := ReadJSON(t, filepath.Join(artifactRoot, "raw", "transport.json"))
			require.Equal(t, "complete", receipt["captureStatus"])
			require.Equal(t, true, receipt["cleanupComplete"])
			require.FileExists(t, filepath.Join(artifactRoot, "raw", "raw.jsonl"))
			rows := Array(FixtureIndex(t, fixtureDir)["executions"])
			require.Len(t, rows, 2)
			status := "failed"
			if fault == "cleanup" {
				status = "passed"
			}
			require.Equal(t, status, Obj(rows[1])["status"])
			failure := ReadJSON(t, filepath.Join(executionPackageRoot(t, fixtureDir, execution), "executions", Str(execution["executionId"]), "receipts", "main.result.json"))
			require.Equal(t, fault == "cleanup", failure["publicationCommitted"])
			require.Equal(t, "failed", failure["status"])
			require.NotEmpty(t, failure["error"])
			if fault == "cleanup" {
				require.NoError(t, os.Remove(filepath.Join(FixtureRouteRoot(fixtureDir, "record"), "workspace")))
			}
			request := requestOne
			if fault == "cleanup" {
				request = requestTwo
			}
			RunPreparedMock(t, env, fixtureDir, "", request)
		})
	}
}

func TestNewRecordDoesNotInheritVerification(t *testing.T) {
	root := t.TempDir()
	agent, drivers, env := IsolatedCommands(t, root, "codex")
	fixtureDir := PrepareFixture(t, env, "--agent", "codex", "--case", "SDK-CASE-001")
	InstallDriver(t, drivers, "codex", "record")
	MustRun(t, env, t.TempDir(), "", "official", "record", "--fixture-dir", fixtureDir, "--cmd", agent, "--", "app-server", "--listen", "stdio://")
	old := LatestCapture(t, fixtureDir)
	oldBytes := ReadAllFiles(t, FixtureMaterialRoot(t, fixtureDir, old))
	InstallDriver(t, drivers, "codex", "verify")
	MustRun(t, env, t.TempDir(), "", "official", "verify", "--fixture-dir", fixtureDir)
	evidenceRoot, verification := LatestOfficialVerification(t, fixtureDir)
	evidence := ReadAllFiles(t, evidenceRoot)
	require.Equal(t, old["id"], verification["materialId"])
	InstallDriver(t, drivers, "codex", "record")
	MustRun(t, env, t.TempDir(), "", "official", "record", "--fixture-dir", fixtureDir, "--cmd", agent, "--", "app-server", "--listen", "stdio://")
	material := LatestCapture(t, fixtureDir)
	require.NotEqual(t, old["id"], material["id"])
	require.NotContains(t, material, "verification")
	require.NoFileExists(t, filepath.Join(FixtureMaterialRoot(t, fixtureDir, material), "verification.json"))
	require.Equal(t, oldBytes, ReadAllFiles(t, FixtureMaterialRoot(t, fixtureDir, old)))
	require.Equal(t, evidence, ReadAllFiles(t, evidenceRoot))
}

func TestRecordingRecordUsesProtocolPrerequisites(t *testing.T) {
	for _, fault := range []string{"missing-driver-binding", "source-history-drift"} {
		t.Run(fault, func(t *testing.T) {
			root := t.TempDir()
			agent, _, env := IsolatedCommands(t, root, "codex")
			sourceArgs := []string{"--plan", WriteConsumerPlan(t, root, "record-prerequisites")}
			if fault == "source-history-drift" {
				seedFixture := PrepareFixture(t, env, "--agent", "codex", "--case", "SDK-CASE-018")
				sourceArgs = append(sourceArgs, "--history-seed", fixtureMaterialRootByID(t, seedFixture, CurrentMaterialID(t, seedFixture)))
			}
			producer := PrepareFixture(t, env, sourceArgs...)
			RecordConsumer(t, env, producer, agent, requestOne)
			material := FixtureMaterialRoot(t, producer, LatestCapture(t, producer))
			if fault == "missing-driver-binding" {
				legacy := syntheticReplayMaterial(t, "codex", "{\"ordinal\":1,\"direction\":\"c2s\",\"channel\":\"protocol\",\"epoch\":1,\"wire\":{\"id\":1,\"method\":\"ping\"}}\n")
				planPath := filepath.Join(legacy, "plan.json")
				plan := ReadJSON(t, planPath)
				plan["driverProfile"] = "no-such-official-driver"
				WriteJSON(t, planPath, plan)
				manifestPath := filepath.Join(legacy, "manifest.json")
				manifest := ReadJSON(t, manifestPath)
				manifest["planSHA256"] = DigestFile(t, planPath)
				manifest["provenance"] = "synthetic"
				WriteJSON(t, manifestPath, manifest)
				material = legacy
			}
			fixtureDir := PrepareFixture(t, env, "--recording", material)
			if fault == "missing-driver-binding" {
				result, reference := runAgentResult(t, env, fixtureDir, requestTwo, "record", "--cmd", agent, "--", "app-server", "--listen", "stdio://")
				require.Zero(t, result.Code, result.Stderr)
				require.Equal(t, "passed", reference["status"])
				require.Equal(t, "external", Obj(reference["material"])["provenance"])
				return
			}
			if fault == "source-history-drift" {
				descriptor := ReadJSON(t, filepath.Join(fixtureDir, "fixture.json"))
				var historyPath string
				for name := range Obj(descriptor["historySeedFiles"]) {
					if strings.Contains(name, "/config/") && strings.HasSuffix(name, ".jsonl") {
						historyPath = name
						break
					}
				}
				require.NotEmpty(t, historyPath)
				require.NoError(t, os.WriteFile(ResolveFixtureReference(t, fixtureDir, historyPath), []byte("changed\n"), 0o600))
			}
			index := ReadFile(t, filepath.Join(fixtureDir, "executions", "index.json"))
			current := ReadFile(t, filepath.Join(fixtureDir, "current.json"))
			result := RunTool(t, env, t.TempDir(), requestTwo, "agent", "record", "--fixture-dir", fixtureDir, "--cmd", agent, "--", "app-server", "--listen", "stdio://")
			require.NotZero(t, result.Code)
			require.Equal(t, index, ReadFile(t, filepath.Join(fixtureDir, "executions", "index.json")))
			require.Equal(t, current, ReadFile(t, filepath.Join(fixtureDir, "current.json")))
			entries, err := os.ReadDir(filepath.Join(fixtureDir, "executions"))
			require.NoError(t, err)
			require.Len(t, entries, 1)
		})
	}
}
