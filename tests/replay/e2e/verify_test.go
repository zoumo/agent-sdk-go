package conformance

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestVerifyCurrentEvidenceAndAdmissionRetry(t *testing.T) {
	root := t.TempDir()
	agent, drivers, env := IsolatedCommands(t, root, "codex")
	fixtureDir := PrepareFixture(t, env, "--agent", "codex", "--case", "SDK-CASE-001")
	InstallDriver(t, drivers, "codex", "record")
	MustRun(t, env, t.TempDir(), "", "official", "record", "--fixture-dir", fixtureDir, "--cmd", agent, "--", "app-server", "--listen", "stdio://")
	material := LatestCapture(t, fixtureDir)
	current := ReadFile(t, filepath.Join(fixtureDir, "current.json"))
	materialRoot := FixtureMaterialRoot(t, fixtureDir, material)
	materialBytes := ReadAllFiles(t, materialRoot)
	corpus := NewSyntheticCorpus(t)
	index := ReadFile(t, corpus.Index)
	InstallDriver(t, drivers, "codex", "verify")
	descriptor := ReadJSON(t, filepath.Join(fixtureDir, "fixture.json"))
	sourcePlan := ResolveFixtureReference(t, fixtureDir, Str(Obj(descriptor["source"])["path"]))
	sourceBytes := ReadFile(t, sourcePlan)
	require.NoError(t, os.Remove(sourcePlan))
	MustRun(t, env, t.TempDir(), "", "official", "verify", "--fixture-dir", fixtureDir)
	require.NoError(t, os.WriteFile(sourcePlan, sourceBytes, 0o600))
	evidenceRoot, evidence := LatestOfficialVerification(t, fixtureDir)
	require.Equal(t, "passed", evidence["status"])
	require.NotContains(t, evidence, "admission")
	require.NoFileExists(t, filepath.Join(evidenceRoot, "admission-summary.json"))
	require.Equal(t, index, ReadFile(t, corpus.Index))
	require.Equal(t, material["id"], evidence["materialId"])
	require.Equal(t, "material/material.json", Obj(evidence["material"])["path"])
	require.Equal(t, DigestFile(t, filepath.Join(materialRoot, "material.json")), Obj(evidence["material"])["sha256"])
	require.Equal(t, descriptor["fixtureId"], evidence["fixtureId"])
	refs := Array(evidence["executions"])
	require.Len(t, refs, 1)
	ref := Obj(refs[0])
	require.Equal(t, DigestFile(t, filepath.Join(filepath.Dir(materialRoot), "executions", Str(ref["executionId"]), "execution.json")), ref["executionSHA256"])
	files := Obj(ReadJSON(t, filepath.Join(materialRoot, "manifest.json"))["files"])
	require.Contains(t, files, "history/runtime/config/sessions/conformance-history.jsonl")
	AssertFileHashes(t, materialRoot, files)
	AssertFileHashes(t, filepath.Dir(materialRoot), Obj(evidence["files"]))
	require.NotEmpty(t, Obj(evidence["tool"])["sha256"])
	require.NotEmpty(t, Obj(evidence["driver"])["sha256"])
	require.Equal(t, ControlledCodexSDK(), ReadJSON(t, filepath.Join(evidenceRoot, "replay-report.json"))["officialSDK"])
	require.NotEmpty(t, evidence["contracts"])
	// The index lock fails adoption after successful verification and archival.
	lock := strings.TrimSuffix(corpus.Index, filepath.Ext(corpus.Index)) + ".lock"
	require.NoError(t, os.WriteFile(lock, nil, 0o600))
	args := []string{"official", "verify", "--fixture-dir", fixtureDir, "--index", corpus.Index, "--scenarios", corpus.Scenarios, "--archive", corpus.Archive}
	failed := RunTool(t, env, t.TempDir(), "", args...)
	require.NotZero(t, failed.Code)
	failedRoot := latestVerificationRoot(t, fixtureDir)
	require.Equal(t, "passed", ReadJSON(t, filepath.Join(failedRoot, "verification.json"))["status"])
	require.Equal(t, "rejected", AdmissionSummary(t, fixtureDir, failedRoot)["status"])
	failedBytes := ReadAllFiles(t, failedRoot)
	require.Equal(t, index, ReadFile(t, corpus.Index))
	require.Equal(t, current, ReadFile(t, filepath.Join(fixtureDir, "current.json")))
	require.Equal(t, materialBytes, ReadAllFiles(t, materialRoot))
	require.NoError(t, os.Remove(lock))
	MustRun(t, env, t.TempDir(), "", args...)
	admitted := AdmissionSummary(t, fixtureDir, latestVerificationRoot(t, fixtureDir))
	require.Equal(t, "admitted", admitted["status"])
	adopted := ReadAllFiles(t, Str(admitted["materials"]))
	// A failed replacement also keeps the old index and admitted bytes intact.
	admittedIndex := ReadFile(t, corpus.Index)
	require.NoError(t, os.WriteFile(lock, nil, 0o600))
	failed = RunTool(t, env, t.TempDir(), "", args...)
	require.NotZero(t, failed.Code)
	require.Equal(t, admittedIndex, ReadFile(t, corpus.Index))
	require.Equal(t, adopted, ReadAllFiles(t, Str(admitted["materials"])))
	require.NoError(t, os.Remove(lock))
	MustRun(t, env, t.TempDir(), "", args...)
	retried := AdmissionSummary(t, fixtureDir, latestVerificationRoot(t, fixtureDir))
	require.Equal(t, "admitted", retried["status"])
	require.DirExists(t, Str(retried["materials"]))
	require.Equal(t, failedBytes, ReadAllFiles(t, failedRoot))
	require.Equal(t, current, ReadFile(t, filepath.Join(fixtureDir, "current.json")))
	require.Equal(t, materialBytes, ReadAllFiles(t, materialRoot))
}

func TestVerifyPrerequisitesBeforeExecution(t *testing.T) {
	for _, fault := range []string{"external", "claimed-official", "wrong-story", "wrong-binding", "unsupported", "no-driver"} {
		t.Run(fault, func(t *testing.T) {
			root := t.TempDir()
			agent, drivers, env := IsolatedCommands(t, root, "codex")
			producer := PrepareFixture(t, env, "--agent", "codex", "--case", "SDK-CASE-001")
			InstallDriver(t, drivers, "codex", "record")
			MustRun(t, env, t.TempDir(), "", "official", "record", "--fixture-dir", producer, "--cmd", agent, "--", "app-server", "--listen", "stdio://")
			material := FixtureMaterialRoot(t, producer, LatestCapture(t, producer))
			require.NoError(t, os.Remove(filepath.Join(material, "material.json")))
			require.NoError(t, os.Remove(filepath.Join(material, "official-origin.json")))
			require.NoError(t, os.RemoveAll(filepath.Join(material, "origin")))
			planPath, manifestPath := filepath.Join(material, "plan.json"), filepath.Join(material, "manifest.json")
			plan, manifest := ReadJSON(t, planPath), ReadJSON(t, manifestPath)
			// Build an explicit legacy synthetic input, so catalog and driver
			// preconditions are reached without corrupting a format 3 core.
			delete(manifest, "materialFormatVersion")
			manifest["files"] = ReadJSON(t, filepath.Join(material, "raw", "manifest.json"))["files"]
			WriteJSON(t, filepath.Join(material, "result.json"), Object{"status": "passed"})
			WriteJSON(t, filepath.Join(material, "summary.json"), Object{"status": "passed"})
			if fault != "external" {
				manifest["provenance"] = "official"
			}
			switch fault {
			case "claimed-official":
				plan["caseId"] = "consumer-defined"
			case "wrong-story":
				plan["storyId"] = "SDK-US-008"
			case "wrong-binding":
				Obj(plan["scenario"])["prompts"] = []string{"altered prompt"}
			case "unsupported":
				delete(plan, "behavior")
				plan["caseId"] = "SDK-CASE-003"
				plan["driverProfile"] = "structured-input"
			}
			WriteJSON(t, planPath, plan)
			manifest["planSHA256"] = DigestFile(t, planPath)
			WriteJSON(t, manifestPath, manifest)
			fixtureDir := PrepareFixture(t, env, "--recording", material)
			InstallDriver(t, drivers, "codex", "verify")
			if fault == "no-driver" {
				require.NoError(t, os.Remove(filepath.Join(drivers, "agent-sdk-testify-codex")))
				env[0] = "PATH=/usr/bin:/bin"
			}
			require.NoError(t, os.RemoveAll(producer))
			before := ReadAllFiles(t, fixtureDir)
			failed := RunTool(t, env, t.TempDir(), "", "official", "verify", "--fixture-dir", fixtureDir)
			require.NotZero(t, failed.Code)
			if fault == "unsupported" {
				require.Contains(t, failed.Stderr, "official case binding is unsupported")
			}
			require.Empty(t, Array(FixtureIndex(t, fixtureDir)["executions"]))
			require.Equal(t, before, ReadAllFiles(t, fixtureDir))
			entries, err := os.ReadDir(filepath.Join(fixtureDir, "executions"))
			require.NoError(t, err)
			require.Len(t, entries, 1)
		})
	}
}

func TestVerifyCleanupFailureCannotBeAdopted(t *testing.T) {
	root := t.TempDir()
	agent, drivers, env := IsolatedCommands(t, root, "codex")
	fixtureDir := PrepareFixture(t, env, "--agent", "codex", "--case", "SDK-CASE-001")
	InstallDriver(t, drivers, "codex", "record")
	MustRun(t, env, t.TempDir(), "", "official", "record", "--fixture-dir", fixtureDir, "--cmd", agent, "--", "app-server", "--listen", "stdio://")
	current := ReadFile(t, filepath.Join(fixtureDir, "current.json"))
	corpus := NewSyntheticCorpus(t)
	index := ReadFile(t, corpus.Index)
	InstallDriver(t, drivers, "codex", "verify-cleanup-failure")
	result := RunTool(t, env, t.TempDir(), "", "official", "verify", "--fixture-dir", fixtureDir, "--index", corpus.Index, "--scenarios", corpus.Scenarios, "--archive", corpus.Archive)
	require.NotZero(t, result.Code)
	evidenceRoot := latestVerificationRoot(t, fixtureDir)
	evidence := ReadJSON(t, filepath.Join(evidenceRoot, "verification.json"))
	require.Equal(t, "failed", evidence["status"])
	require.NotEmpty(t, evidence["error"])
	require.Equal(t, "rejected", AdmissionSummary(t, fixtureDir, evidenceRoot)["status"])
	require.Equal(t, index, ReadFile(t, corpus.Index))
	require.Equal(t, current, ReadFile(t, filepath.Join(fixtureDir, "current.json")))
	require.NoFileExists(t, filepath.Join(evidenceRoot, "qualification.json"))
	require.NoError(t, os.Remove(filepath.Join(FixtureRouteRoot(fixtureDir, "mock"), "workspace")))
}
