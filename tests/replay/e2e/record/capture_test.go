package record

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/internal/testsupport/replaytest/conformance"
)

func TestRecordingSourceRemainsFixedAcrossRecords(t *testing.T) {
	for _, source := range []string{"consumer", "builtin"} {
		t.Run(source, func(t *testing.T) {
			root := t.TempDir()
			agent, drivers, env := conformance.IsolatedCommands(t, root, "codex")
			producer := conformance.PrepareFixture(t, env, "--agent", "codex", "--case", "conversation.follow-up")
			if source == "consumer" {
				producer = conformance.PrepareFixture(t, env, "--plan", conformance.WriteConsumerPlan(t, root, "recording-source"))
				conformance.RecordConsumer(t, env, producer, agent, conformance.RequestOne)
			}
			initial := conformance.ArtifactByID(t, producer, conformance.CurrentMaterialID(t, producer))
			fixtureDir := conformance.PrepareFixture(t, env, "--recording", conformance.FixtureMaterialRoot(t, producer, initial))
			descriptorPath := filepath.Join(fixtureDir, "fixture.json")
			descriptorBytes := conformance.ReadFile(t, descriptorPath)
			descriptor := conformance.ReadJSON(t, descriptorPath)
			fixedSource := conformance.Obj(descriptor["source"])
			fixedSourceRoot := filepath.Dir(conformance.ResolveFixtureReference(t, fixtureDir, conformance.Str(fixedSource["path"])))
			sourceBytes := conformance.ReadAllFiles(t, fixedSourceRoot)
			require.NoError(t, os.RemoveAll(producer))
			conformance.InstallDriver(t, drivers, "codex", "record")
			previous := conformance.CurrentMaterialID(t, fixtureDir)
			for _, request := range []string{conformance.RequestOne, conformance.RequestTwo} {
				conformance.MustRun(t, env, t.TempDir(), request, "agent", "record", "--fixture-dir", fixtureDir, "--cmd", agent, "--", "app-server", "--listen", "stdio://")
				execution := conformance.LatestExecution(t, fixtureDir, "record")
				require.Equal(t, fixedSource, conformance.Obj(execution["source"]))
				require.NotEqual(t, previous, conformance.CurrentMaterialID(t, fixtureDir))
				previous = conformance.CurrentMaterialID(t, fixtureDir)
				material := conformance.ArtifactByID(t, fixtureDir, previous)
				materialRoot := conformance.FixtureMaterialRoot(t, fixtureDir, material)
				require.Equal(t, previous, material["id"])
				require.NotContains(t, material, "path")
				require.Equal(t, material, conformance.ReadJSON(t, filepath.Join(materialRoot, "material.json")))
				conformance.AssertMaterialHashes(t, materialRoot, material)
				workspace := conformance.ExecutionOverlayPath(t, fixtureDir, execution, "workspace")
				resolvedWorkspace := conformance.ResolvedPath(t, workspace)
				require.True(t, strings.HasPrefix(resolvedWorkspace, conformance.FixtureRuntimeRoot(conformance.ResolvedPath(t, fixtureDir))+string(filepath.Separator)))
				require.True(t, strings.HasPrefix(resolvedWorkspace, conformance.ResolvedPath(t, fixtureDir)+string(filepath.Separator)))
				require.Equal(t, sourceBytes, conformance.ReadAllFiles(t, fixedSourceRoot))
				require.Equal(t, descriptorBytes, conformance.ReadFile(t, descriptorPath))
			}
			require.Len(t, conformance.Array(conformance.MaterialIndex(t, fixtureDir)["materials"]), 3)
			require.DirExists(t, conformance.FixtureRuntimeRoot(fixtureDir))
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
			agent, _, env := conformance.IsolatedCommands(t, root, "codex")
			fixtureDir := conformance.PrepareFixture(t, env, "--plan", conformance.WriteConsumerPlan(t, root, "publication-failure"))
			conformance.RecordConsumer(t, env, fixtureDir, agent, conformance.RequestOne)
			t.Cleanup(func() { _ = os.Chmod(fixtureDir, 0o700) })
			current := conformance.ReadFile(t, filepath.Join(fixtureDir, "current.json"))
			registry := conformance.ReadFile(t, filepath.Join(fixtureDir, "packages", "index.json"))
			old := conformance.LatestCapture(t, fixtureDir)
			oldBytes := conformance.ReadAllFiles(t, conformance.FixtureMaterialRoot(t, fixtureDir, old))
			faultAgent := filepath.Join(root, "fault-agent")
			conformance.WriteExecutable(t, faultAgent, os.Executable, "conformance-agent", "--conformance-fault", fault, fixtureDir)
			failed := conformance.RunTool(t, env, t.TempDir(), conformance.RequestTwo, "agent", "record", "--fixture-dir", fixtureDir, "--cmd", faultAgent, "--", "app-server", "--listen", "stdio://")
			require.NotZero(t, failed.Code)
			if fault == "cleanup" {
				require.NotEqual(t, current, conformance.ReadFile(t, filepath.Join(fixtureDir, "current.json")))
			} else {
				require.Equal(t, current, conformance.ReadFile(t, filepath.Join(fixtureDir, "current.json")))
			}
			switch fault {
			case "current":
				require.NoError(t, os.Chmod(fixtureDir, 0o700))
				materials := conformance.Array(conformance.MaterialIndex(t, fixtureDir)["materials"])
				require.Len(t, materials, 2)
				unpublished := conformance.Obj(materials[1])
				require.NotEqual(t, unpublished["id"], conformance.CurrentMaterialID(t, fixtureDir))
				conformance.AssertMaterialHashes(t, conformance.FixtureMaterialRoot(t, fixtureDir, unpublished), unpublished)
			case "publication":
				require.Equal(t, registry, conformance.ReadFile(t, filepath.Join(fixtureDir, "packages", "index.json")))
			}
			require.Equal(t, oldBytes, conformance.ReadAllFiles(t, conformance.FixtureMaterialRoot(t, fixtureDir, old)))
			execution := conformance.LatestExecution(t, fixtureDir, "record")
			artifactRoot := conformance.ExecutionArtifactRoot(t, fixtureDir, execution)
			receipt := conformance.ReadJSON(t, filepath.Join(artifactRoot, "raw", "transport.json"))
			require.Equal(t, "complete", receipt["captureStatus"])
			require.Equal(t, true, receipt["cleanupComplete"])
			require.FileExists(t, filepath.Join(artifactRoot, "raw", "raw.jsonl"))
			rows := conformance.Array(conformance.FixtureIndex(t, fixtureDir)["executions"])
			require.Len(t, rows, 2)
			status := "failed"
			if fault == "cleanup" {
				status = "passed"
			}
			require.Equal(t, status, conformance.Obj(rows[1])["status"])
			failure := conformance.ReadJSON(t, filepath.Join(conformance.ExecutionPackageRoot(t, fixtureDir, execution), "executions", conformance.Str(execution["executionId"]), "receipts", "main.result.json"))
			require.Equal(t, fault == "cleanup", failure["publicationCommitted"])
			require.Equal(t, "failed", failure["status"])
			require.NotEmpty(t, failure["error"])
			if fault == "cleanup" {
				require.NoError(t, os.Remove(filepath.Join(conformance.FixtureRouteRoot(fixtureDir, "record"), "workspace")))
			}
			request := conformance.RequestOne
			if fault == "cleanup" {
				request = conformance.RequestTwo
			}
			conformance.RunPreparedMock(t, env, fixtureDir, "", request)
		})
	}
}

func TestNewRecordDoesNotInheritVerification(t *testing.T) {
	root := t.TempDir()
	agent, drivers, env := conformance.IsolatedCommands(t, root, "codex")
	fixtureDir := conformance.PrepareFixture(t, env, "--agent", "codex", "--case", "conversation.follow-up")
	conformance.InstallDriver(t, drivers, "codex", "record")
	conformance.MustRun(t, env, t.TempDir(), "", "official", "record", "--fixture-dir", fixtureDir, "--cmd", agent, "--", "app-server", "--listen", "stdio://")
	old := conformance.LatestCapture(t, fixtureDir)
	oldBytes := conformance.ReadAllFiles(t, conformance.FixtureMaterialRoot(t, fixtureDir, old))
	conformance.InstallDriver(t, drivers, "codex", "verify")
	conformance.MustRun(t, env, t.TempDir(), "", "official", "verify", "--fixture-dir", fixtureDir)
	evidenceRoot, verification := conformance.LatestOfficialVerification(t, fixtureDir)
	evidence := conformance.ReadAllFiles(t, evidenceRoot)
	require.Equal(t, old["id"], verification["materialId"])
	conformance.InstallDriver(t, drivers, "codex", "record")
	conformance.MustRun(t, env, t.TempDir(), "", "official", "record", "--fixture-dir", fixtureDir, "--cmd", agent, "--", "app-server", "--listen", "stdio://")
	material := conformance.LatestCapture(t, fixtureDir)
	require.NotEqual(t, old["id"], material["id"])
	require.NotContains(t, material, "verification")
	require.NoFileExists(t, filepath.Join(conformance.FixtureMaterialRoot(t, fixtureDir, material), "verification.json"))
	require.Equal(t, oldBytes, conformance.ReadAllFiles(t, conformance.FixtureMaterialRoot(t, fixtureDir, old)))
	require.Equal(t, evidence, conformance.ReadAllFiles(t, evidenceRoot))
}

func TestRecordingRecordUsesProtocolPrerequisites(t *testing.T) {
	for _, fault := range []string{"missing-driver-binding", "source-history-drift"} {
		t.Run(fault, func(t *testing.T) {
			root := t.TempDir()
			agent, _, env := conformance.IsolatedCommands(t, root, "codex")
			sourceArgs := []string{"--plan", conformance.WriteConsumerPlan(t, root, "record-prerequisites")}
			if fault == "source-history-drift" {
				seedFixture := conformance.PrepareFixture(t, env, "--agent", "codex", "--case", "delegation.observe-parallel-children")
				sourceArgs = append(sourceArgs, "--history-seed", conformance.FixtureMaterialRootByID(t, seedFixture, conformance.CurrentMaterialID(t, seedFixture)))
			}
			producer := conformance.PrepareFixture(t, env, sourceArgs...)
			conformance.RecordConsumer(t, env, producer, agent, conformance.RequestOne)
			material := conformance.FixtureMaterialRoot(t, producer, conformance.LatestCapture(t, producer))
			if fault == "missing-driver-binding" {
				legacy := conformance.SyntheticReplayMaterial(t, "codex", "{\"ordinal\":1,\"direction\":\"c2s\",\"channel\":\"protocol\",\"epoch\":1,\"wire\":{\"id\":1,\"method\":\"ping\"}}\n")
				planPath := filepath.Join(legacy, "plan.json")
				plan := conformance.ReadJSON(t, planPath)
				plan["driverProfile"] = "no-such-official-driver"
				conformance.WriteJSON(t, planPath, plan)
				manifestPath := filepath.Join(legacy, "manifest.json")
				manifest := conformance.ReadJSON(t, manifestPath)
				manifest["planSHA256"] = conformance.DigestFile(t, planPath)
				manifest["provenance"] = "synthetic"
				conformance.WriteJSON(t, manifestPath, manifest)
				material = legacy
			}
			fixtureDir := conformance.PrepareFixture(t, env, "--recording", material)
			if fault == "missing-driver-binding" {
				result, reference := conformance.RunAgentResult(t, env, fixtureDir, conformance.RequestTwo, "record", "--cmd", agent, "--", "app-server", "--listen", "stdio://")
				require.Zero(t, result.Code, result.Stderr)
				require.Equal(t, "passed", reference["status"])
				require.Equal(t, "external", conformance.Obj(reference["material"])["provenance"])
				return
			}
			if fault == "source-history-drift" {
				descriptor := conformance.ReadJSON(t, filepath.Join(fixtureDir, "fixture.json"))
				var historyPath string
				for name := range conformance.Obj(descriptor["historySeedFiles"]) {
					if strings.Contains(name, "/config/") && strings.HasSuffix(name, ".jsonl") {
						historyPath = name
						break
					}
				}
				require.NotEmpty(t, historyPath)
				require.NoError(t, os.WriteFile(conformance.ResolveFixtureReference(t, fixtureDir, historyPath), []byte("changed\n"), 0o600))
			}
			index := conformance.ReadFile(t, filepath.Join(fixtureDir, "executions", "index.json"))
			current := conformance.ReadFile(t, filepath.Join(fixtureDir, "current.json"))
			result := conformance.RunTool(t, env, t.TempDir(), conformance.RequestTwo, "agent", "record", "--fixture-dir", fixtureDir, "--cmd", agent, "--", "app-server", "--listen", "stdio://")
			require.NotZero(t, result.Code)
			require.Equal(t, index, conformance.ReadFile(t, filepath.Join(fixtureDir, "executions", "index.json")))
			require.Equal(t, current, conformance.ReadFile(t, filepath.Join(fixtureDir, "current.json")))
			entries, err := os.ReadDir(filepath.Join(fixtureDir, "executions"))
			require.NoError(t, err)
			require.Len(t, entries, 1)
		})
	}
}

func TestFailedRecordKeepsLatestPublishedCapture(t *testing.T) {
	root := t.TempDir()
	agent, _, env := conformance.IsolatedCommands(t, root, "codex")
	plan := conformance.WriteConsumerPlan(t, root, "failed-record")
	fixtureDir := conformance.PrepareFixture(t, env, "--plan", plan)
	conformance.RecordConsumer(t, env, fixtureDir, agent, conformance.RequestOne)

	before := conformance.MaterialIndex(t, fixtureDir)
	require.Len(t, conformance.Array(before["materials"]), 1)
	latest := conformance.CurrentMaterialID(t, fixtureDir)

	failed := conformance.RunTool(t, env, t.TempDir(), conformance.RequestTwo,
		"agent", "record", "--fixture-dir", fixtureDir, "--cmd", "/usr/bin/false", "--",
		"app-server", "--listen", "stdio://",
	)
	require.NotZero(t, failed.Code)
	after := conformance.MaterialIndex(t, fixtureDir)
	require.Equal(t, latest, conformance.CurrentMaterialID(t, fixtureDir))
	require.Len(t, conformance.Array(after["materials"]), 1)

	require.Equal(t, "failed", conformance.Obj(conformance.Array(conformance.FixtureIndex(t, fixtureDir)["executions"])[1])["status"])
}
