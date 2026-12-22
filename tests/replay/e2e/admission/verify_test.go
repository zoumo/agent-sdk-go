package admission

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/internal/testsupport/replaytest/conformance"
)

func TestVerifyCurrentEvidenceAndAdmissionRetry(t *testing.T) {
	root := t.TempDir()
	agent, drivers, env := conformance.IsolatedCommands(t, root, "codex")
	fixtureDir := conformance.PrepareFixture(t, env, "--agent", "codex", "--case", "conversation.follow-up")
	conformance.InstallDriver(t, drivers, "codex", "record")
	conformance.MustRun(t, env, t.TempDir(), "", "official", "record", "--fixture-dir", fixtureDir, "--cmd", agent, "--", "app-server", "--listen", "stdio://")
	material := conformance.LatestCapture(t, fixtureDir)
	current := conformance.ReadFile(t, filepath.Join(fixtureDir, "current.json"))
	materialRoot := conformance.FixtureMaterialRoot(t, fixtureDir, material)
	materialBytes := conformance.ReadAllFiles(t, materialRoot)
	corpus := conformance.NewSyntheticCorpus(t)
	index := conformance.ReadFile(t, corpus.Index)
	conformance.InstallDriver(t, drivers, "codex", "verify")
	descriptor := conformance.ReadJSON(t, filepath.Join(fixtureDir, "fixture.json"))
	sourcePlan := conformance.ResolveFixtureReference(t, fixtureDir, conformance.Str(conformance.Obj(descriptor["source"])["path"]))
	sourceBytes := conformance.ReadFile(t, sourcePlan)
	require.NoError(t, os.Remove(sourcePlan))
	conformance.MustRun(t, env, t.TempDir(), "", "official", "verify", "--fixture-dir", fixtureDir)
	require.NoError(t, os.WriteFile(sourcePlan, sourceBytes, 0o600))
	evidenceRoot, evidence := conformance.LatestOfficialVerification(t, fixtureDir)
	require.Equal(t, "passed", evidence["status"])
	require.NotContains(t, evidence, "admission")
	require.NoFileExists(t, filepath.Join(evidenceRoot, "admission-summary.json"))
	require.Equal(t, index, conformance.ReadFile(t, corpus.Index))
	require.Equal(t, material["id"], evidence["materialId"])
	require.Equal(t, "material/material.json", conformance.Obj(evidence["material"])["path"])
	require.Equal(t, conformance.DigestFile(t, filepath.Join(materialRoot, "material.json")), conformance.Obj(evidence["material"])["sha256"])
	require.Equal(t, descriptor["fixtureId"], evidence["fixtureId"])
	refs := conformance.Array(evidence["executions"])
	require.Len(t, refs, 1)
	ref := conformance.Obj(refs[0])
	require.Equal(t, conformance.DigestFile(t, filepath.Join(filepath.Dir(materialRoot), "executions", conformance.Str(ref["executionId"]), "execution.json")), ref["executionSHA256"])
	files := conformance.Obj(conformance.ReadJSON(t, filepath.Join(materialRoot, "manifest.json"))["files"])
	require.Contains(t, files, "history/runtime/config/sessions/conformance-history.jsonl")
	conformance.AssertFileHashes(t, materialRoot, files)
	conformance.AssertFileHashes(t, filepath.Dir(materialRoot), conformance.Obj(evidence["files"]))
	require.NotEmpty(t, conformance.Obj(evidence["tool"])["sha256"])
	require.NotEmpty(t, conformance.Obj(evidence["driver"])["sha256"])
	require.Equal(t, conformance.ControlledCodexSDK(), conformance.ReadJSON(t, filepath.Join(evidenceRoot, "replay-report.json"))["officialSDK"])
	require.NotEmpty(t, evidence["contracts"])
	// The index lock fails adoption after successful verification and archival.
	lock := strings.TrimSuffix(corpus.Index, filepath.Ext(corpus.Index)) + ".lock"
	require.NoError(t, os.WriteFile(lock, nil, 0o600))
	args := []string{"official", "verify", "--fixture-dir", fixtureDir, "--index", corpus.Index, "--behavior", corpus.BehaviorDir, "--archive", corpus.Archive}
	failed := conformance.RunTool(t, env, t.TempDir(), "", args...)
	require.NotZero(t, failed.Code)
	failedRoot := conformance.LatestVerificationRoot(t, fixtureDir)
	require.Equal(t, "passed", conformance.ReadJSON(t, filepath.Join(failedRoot, "verification.json"))["status"])
	require.Equal(t, "rejected", conformance.AdmissionSummary(t, fixtureDir, failedRoot)["status"])
	failedBytes := conformance.ReadAllFiles(t, failedRoot)
	require.Equal(t, index, conformance.ReadFile(t, corpus.Index))
	require.Equal(t, current, conformance.ReadFile(t, filepath.Join(fixtureDir, "current.json")))
	require.Equal(t, materialBytes, conformance.ReadAllFiles(t, materialRoot))
	require.NoError(t, os.Remove(lock))
	conformance.MustRun(t, env, t.TempDir(), "", args...)
	admitted := conformance.AdmissionSummary(t, fixtureDir, conformance.LatestVerificationRoot(t, fixtureDir))
	require.Equal(t, "admitted", admitted["status"])
	adopted := conformance.ReadAllFiles(t, conformance.Str(admitted["materials"]))
	// A failed replacement also keeps the old index and admitted bytes intact.
	admittedIndex := conformance.ReadFile(t, corpus.Index)
	require.NoError(t, os.WriteFile(lock, nil, 0o600))
	failed = conformance.RunTool(t, env, t.TempDir(), "", args...)
	require.NotZero(t, failed.Code)
	require.Equal(t, admittedIndex, conformance.ReadFile(t, corpus.Index))
	require.Equal(t, adopted, conformance.ReadAllFiles(t, conformance.Str(admitted["materials"])))
	require.NoError(t, os.Remove(lock))
	conformance.MustRun(t, env, t.TempDir(), "", args...)
	retried := conformance.AdmissionSummary(t, fixtureDir, conformance.LatestVerificationRoot(t, fixtureDir))
	require.Equal(t, "admitted", retried["status"])
	require.DirExists(t, conformance.Str(retried["materials"]))
	require.Equal(t, failedBytes, conformance.ReadAllFiles(t, failedRoot))
	require.Equal(t, current, conformance.ReadFile(t, filepath.Join(fixtureDir, "current.json")))
	require.Equal(t, materialBytes, conformance.ReadAllFiles(t, materialRoot))
}

func TestVerifyPrerequisitesBeforeExecution(t *testing.T) {
	for _, fault := range []string{"external", "claimed-official", "wrong-story", "wrong-binding", "unsupported", "no-driver"} {
		t.Run(fault, func(t *testing.T) {
			root := t.TempDir()
			agent, drivers, env := conformance.IsolatedCommands(t, root, "codex")
			producer := conformance.PrepareFixture(t, env, "--agent", "codex", "--case", "conversation.follow-up")
			conformance.InstallDriver(t, drivers, "codex", "record")
			conformance.MustRun(t, env, t.TempDir(), "", "official", "record", "--fixture-dir", producer, "--cmd", agent, "--", "app-server", "--listen", "stdio://")
			material := conformance.FixtureMaterialRoot(t, producer, conformance.LatestCapture(t, producer))
			require.NoError(t, os.Remove(filepath.Join(material, "material.json")))
			require.NoError(t, os.Remove(filepath.Join(material, "official-origin.json")))
			require.NoError(t, os.RemoveAll(filepath.Join(material, "origin")))
			planPath, manifestPath := filepath.Join(material, "plan.json"), filepath.Join(material, "manifest.json")
			plan, manifest := conformance.ReadJSON(t, planPath), conformance.ReadJSON(t, manifestPath)
			// Build an explicit legacy synthetic input, so catalog and driver
			// preconditions are reached without corrupting a format 3 core.
			delete(manifest, "materialFormatVersion")
			manifest["files"] = conformance.ReadJSON(t, filepath.Join(material, "raw", "manifest.json"))["files"]
			conformance.WriteJSON(t, filepath.Join(material, "result.json"), conformance.Object{"status": "passed"})
			conformance.WriteJSON(t, filepath.Join(material, "summary.json"), conformance.Object{"status": "passed"})
			if fault != "external" {
				manifest["provenance"] = "official"
			}
			switch fault {
			case "claimed-official":
				plan["caseId"] = "consumer-defined"
			case "wrong-story":
				plan["storyId"] = "SDK-US-008"
			case "wrong-binding":
				conformance.Obj(plan["scenario"])["prompts"] = []string{"altered prompt"}
			case "unsupported":
				delete(plan, "behavior")
				plan["caseId"] = "SDK-CASE-003"
				plan["driverProfile"] = "structured-input"
			}
			conformance.WriteJSON(t, planPath, plan)
			manifest["planSHA256"] = conformance.DigestFile(t, planPath)
			conformance.WriteJSON(t, manifestPath, manifest)
			fixtureDir := conformance.PrepareFixture(t, env, "--recording", material)
			conformance.InstallDriver(t, drivers, "codex", "verify")
			if fault == "no-driver" {
				require.NoError(t, os.Remove(filepath.Join(drivers, "agent-sdk-testify-codex")))
				env[0] = "PATH=/usr/bin:/bin"
			}
			require.NoError(t, os.RemoveAll(producer))
			before := conformance.ReadAllFiles(t, fixtureDir)
			failed := conformance.RunTool(t, env, t.TempDir(), "", "official", "verify", "--fixture-dir", fixtureDir)
			require.NotZero(t, failed.Code)
			if fault == "unsupported" {
				require.Contains(t, failed.Stderr, "official case binding is unsupported")
			}
			require.Empty(t, conformance.Array(conformance.FixtureIndex(t, fixtureDir)["executions"]))
			require.Equal(t, before, conformance.ReadAllFiles(t, fixtureDir))
			entries, err := os.ReadDir(filepath.Join(fixtureDir, "executions"))
			require.NoError(t, err)
			require.Len(t, entries, 1)
		})
	}
}

func TestVerifyCleanupFailureCannotBeAdopted(t *testing.T) {
	root := t.TempDir()
	agent, drivers, env := conformance.IsolatedCommands(t, root, "codex")
	fixtureDir := conformance.PrepareFixture(t, env, "--agent", "codex", "--case", "conversation.follow-up")
	conformance.InstallDriver(t, drivers, "codex", "record")
	conformance.MustRun(t, env, t.TempDir(), "", "official", "record", "--fixture-dir", fixtureDir, "--cmd", agent, "--", "app-server", "--listen", "stdio://")
	current := conformance.ReadFile(t, filepath.Join(fixtureDir, "current.json"))
	corpus := conformance.NewSyntheticCorpus(t)
	index := conformance.ReadFile(t, corpus.Index)
	conformance.InstallDriver(t, drivers, "codex", "verify-cleanup-failure")
	result := conformance.RunTool(t, env, t.TempDir(), "", "official", "verify", "--fixture-dir", fixtureDir, "--index", corpus.Index, "--behavior", corpus.BehaviorDir, "--archive", corpus.Archive)
	require.NotZero(t, result.Code)
	evidenceRoot := conformance.LatestVerificationRoot(t, fixtureDir)
	evidence := conformance.ReadJSON(t, filepath.Join(evidenceRoot, "verification.json"))
	require.Equal(t, "failed", evidence["status"])
	require.NotEmpty(t, evidence["error"])
	require.Equal(t, "rejected", conformance.AdmissionSummary(t, fixtureDir, evidenceRoot)["status"])
	require.Equal(t, index, conformance.ReadFile(t, corpus.Index))
	require.Equal(t, current, conformance.ReadFile(t, filepath.Join(fixtureDir, "current.json")))
	require.NoFileExists(t, filepath.Join(evidenceRoot, "qualification.json"))
	require.NoError(t, os.Remove(filepath.Join(conformance.FixtureRouteRoot(fixtureDir, "mock"), "workspace")))
}
