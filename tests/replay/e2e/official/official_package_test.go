package official

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/internal/testsupport/replaytest/conformance"
)

// Synthetic installed peers exercise the production execution/publication seam.
func TestOfficialPackageSettlement(t *testing.T) {
	agent, drivers, env := conformance.IsolatedCommands(t, t.TempDir(), "codex")
	conformance.SetControlledOfficialDriver(t, drivers, "passed")
	fixture := conformance.PrepareFixture(t, env, "--agent", "codex", "--case", "conversation.follow-up", "--model", "synthetic-model")
	recorded := conformance.RunTool(t, env, t.TempDir(), "", "official", "record", "--fixture-dir", fixture, "--cmd", agent, "--", "app-server", "--listen", "stdio://")
	require.Zero(t, recorded.Code, recorded.Stderr)
	require.NoFileExists(t, filepath.Join(fixture, "official.json"))
	material := conformance.LatestCapture(t, fixture)
	packageRoot := filepath.Join(fixture, "packages", conformance.Str(material["id"]))
	core := filepath.Join(packageRoot, "material")
	origin := conformance.ReadJSON(t, filepath.Join(core, "official-origin.json"))
	runID := conformance.Str(origin["runId"])
	recordRoot := filepath.Join(packageRoot, "record", runID)
	record := conformance.ReadJSON(t, filepath.Join(recordRoot, "result.json"))
	require.EqualValues(t, 3, record["schemaVersion"])
	require.Equal(t, "passed", record["status"])
	require.NotContains(t, record, "report")
	require.NotContains(t, record, "business")
	require.FileExists(t, filepath.Join(recordRoot, "driver-result.json"))
	require.NoDirExists(t, filepath.Join(fixture, "runtime", "official", runID, "staging"))
	before := conformance.OfficialInventory(t, core)
	conformance.SetControlledOfficialDriver(t, drivers, "local")
	conformance.MustRun(t, env, t.TempDir(), "", "official", "verify", "--fixture-dir", fixture)
	verifyRoots, err := filepath.Glob(filepath.Join(packageRoot, "verify", "*"))
	require.NoError(t, err)
	require.Len(t, verifyRoots, 1)
	verification := conformance.ReadJSON(t, filepath.Join(verifyRoots[0], "verification.json"))
	require.EqualValues(t, 3, verification["schemaVersion"])
	require.Equal(t, "passed", verification["status"])
	for _, key := range []string{"report", "business", "connections", "sourceFiles", "driverFiles"} {
		require.NotContains(t, verification, key)
	}
	require.Len(t, conformance.Array(verification["executions"]), 1)
	require.Equal(t, before, conformance.OfficialInventory(t, core))
	require.NotEqual(t, record["executionId"], conformance.Obj(conformance.Array(verification["executions"])[0])["executionId"])
	corpus := conformance.NewSyntheticCorpus(t)
	conformance.MustRun(t, env, t.TempDir(), "", "official", "verify", "--fixture-dir", fixture, "--index", corpus.Index, "--behavior", corpus.BehaviorDir, "--archive", corpus.Archive)
	var admitted conformance.Object
	index := conformance.ReadJSON(t, corpus.Index)
	for _, value := range conformance.Array(index["cases"]) {
		entry := conformance.Obj(value)
		if entry["caseId"] == "SDK-CASE-001" && entry["provider"] == "codex" {
			admitted = entry
			break
		}
	}
	require.Equal(t, "admitted", admitted["adoption"])
	recordSDK := conformance.ReadJSON(t, filepath.Join(recordRoot, "report.json"))["officialSDK"]
	require.Equal(t, recordSDK, admitted["officialSDK"])
	require.Equal(t, recordSDK, conformance.ReadJSON(t, filepath.Join(verifyRoots[0], "replay-report.json"))["officialSDK"])
	attempt := filepath.Join(filepath.Dir(corpus.Index), conformance.Str(admitted["materials"]))
	archived := filepath.Join(corpus.Archive, filepath.Base(attempt))
	review := conformance.ReadJSON(t, filepath.Join(archived, "review.json"))
	require.EqualValues(t, 2, review["schemaVersion"])
	require.EqualValues(t, 2, conformance.ReadJSON(t, filepath.Join(archived, "adoption.json"))["schemaVersion"])
	require.Equal(t, conformance.DigestFile(t, filepath.Join(archived, "adoption.json")), admitted["adoptionSHA256"])
	require.Equal(t, conformance.DigestFile(t, filepath.Join(attempt, "material.json")), admitted["materialSHA256"])
	for _, key := range []string{"files", "captureFiles", "replayFiles"} {
		require.NotContains(t, review, key)
	}
	require.Equal(t, before, conformance.OfficialInventory(t, attempt))
	selectedFiles := map[string]string{}
	domains := []string{"material", filepath.Dir(conformance.Str(conformance.Obj(review["record"])["path"])), filepath.Dir(conformance.Str(conformance.Obj(review["verification"])["path"]))}
	for _, value := range conformance.Array(review["executions"]) {
		domains = append(domains, filepath.Dir(conformance.Str(conformance.Obj(value)["path"])))
	}
	for _, domain := range domains {
		for name, hash := range conformance.OfficialInventory(t, filepath.Join(packageRoot, domain)) {
			path := filepath.ToSlash(filepath.Join(domain, name))
			selectedFiles[path] = hash
			require.Equal(t, conformance.ReadFile(t, filepath.Join(packageRoot, path)), conformance.ReadFile(t, filepath.Join(archived, path)), path)
		}
	}
	adoptedFiles := conformance.OfficialInventory(t, archived)
	delete(adoptedFiles, "review.json")
	delete(adoptedFiles, "adoption.json")
	require.Equal(t, selectedFiles, adoptedFiles)
	// Each output domain remains independently hashed even when another domain
	// has a file of the same name. A changed owned file must reject re-import.
	for _, kind := range []string{"record", "verification"} {
		path := filepath.Join(archived, filepath.Dir(conformance.Str(conformance.Obj(review[kind])["path"])), "driver-result.json")
		original := conformance.ReadFile(t, path)
		require.NoError(t, os.WriteFile(path, []byte("{}\n"), 0o600))
		rejected := conformance.RunTool(t, env, t.TempDir(), "", "prepare", "--recording", archived, "--fixture-dir", filepath.Join(t.TempDir(), "rejected"))
		require.NotZero(t, rejected.Code)
		require.Contains(t, strings.ToLower(rejected.Stderr), "hash")
		require.NoError(t, os.WriteFile(path, original, 0o600))
	}
	require.NoDirExists(t, filepath.Join(attempt, "runtime"))
	require.NoFileExists(t, filepath.Join(attempt, "fixture.json"))
	for _, name := range []string{"executions", "record", "verify", "review.json", "adoption.json"} {
		require.NoFileExists(t, filepath.Join(attempt, name))
		require.NoDirExists(t, filepath.Join(attempt, name))
	}
	rawPath := filepath.Join(attempt, "raw", "raw.jsonl")
	raw := conformance.ReadFile(t, rawPath)
	require.NoError(t, os.WriteFile(rawPath, []byte("{}\n"), 0o600))
	rejected := conformance.RunTool(t, env, t.TempDir(), "", "prepare", "--recording", attempt, "--fixture-dir", filepath.Join(t.TempDir(), "changed-core"))
	require.NotZero(t, rejected.Code)
	require.NoError(t, os.WriteFile(rawPath, raw, 0o600))
	imported := conformance.PrepareFixture(t, env, "--recording", attempt)
	importedPackage := filepath.Join(imported, "packages", conformance.Str(material["id"]))
	require.Equal(t, conformance.OfficialInventory(t, attempt), conformance.OfficialInventory(t, filepath.Join(importedPackage, "material")))
	require.Empty(t, conformance.Array(conformance.FixtureIndex(t, imported)["executions"]), "archived executions do not join the new fixture schedule")
	// Corpus publication and export transfer the same original replay core.
	exported := filepath.Join(t.TempDir(), "core")
	conformance.MustRun(t, env, t.TempDir(), "", "export", "--fixture-dir", fixture, "--output", exported)
	require.Equal(t, before, conformance.OfficialInventory(t, exported))
	if target := os.Getenv("TESTIFY_OFFICIAL_INVENTORY"); target != "" {
		require.NoError(t, conformance.WriteJSONFile(target, conformance.OfficialInventory(t, fixture)))
	}
	require.NoError(t, os.RemoveAll(fixture))
	require.NoError(t, os.RemoveAll(attempt))
	require.NoError(t, os.RemoveAll(corpus.Archive))
	conformance.MustRun(t, env, t.TempDir(), "", "official", "verify", "--fixture-dir", imported)
	standalone := conformance.PrepareFixture(t, env, "--recording", exported)
	require.NoError(t, os.RemoveAll(exported))
	plan := conformance.ReadJSON(t, filepath.Join(standalone, "packages", conformance.Str(material["id"]), "material", "plan.json"))
	input, err := json.Marshal(conformance.Object{"id": 1, "method": "conformance", "params": conformance.Object{"cwd": plan["project"]}})
	require.NoError(t, err)
	conformance.RunPreparedMock(t, env, standalone, "", string(input)+"\n")
	conformance.MustRun(t, env, t.TempDir(), "", "official", "verify", "--fixture-dir", standalone)
	secondExport := filepath.Join(t.TempDir(), "reexported-core")
	conformance.MustRun(t, env, t.TempDir(), "", "export", "--fixture-dir", standalone, "--output", secondExport)
	require.Equal(t, before, conformance.OfficialInventory(t, secondExport))
}

func TestOfficialPackageFailureOwnership(t *testing.T) {
	for _, mode := range []string{"no-trigger", "core-failed", "business-failed", "lost-notice", "partial-notice"} {
		t.Run(mode, func(t *testing.T) {
			agent, drivers, env := conformance.IsolatedCommands(t, t.TempDir(), "codex")
			driverMode := mode
			if mode == "core-failed" {
				driverMode = "local"
			}
			conformance.SetControlledOfficialDriver(t, drivers, driverMode)
			fixture := conformance.PrepareFixture(t, env, "--agent", "codex", "--case", "conversation.follow-up", "--model", "synthetic-model")
			prior := conformance.ReadFile(t, filepath.Join(fixture, "current.json"))
			args := []string{"official", "record", "--fixture-dir", fixture, "--cmd", agent, "--", "app-server", "--listen", "stdio://"}
			if mode == "core-failed" {
				conformance.WriteExecutable(t, agent, os.Executable, "conformance-agent", "--conformance-fault", "publication", fixture)
			}
			failed := conformance.RunTool(t, env, t.TempDir(), "", args...)
			t.Logf("fault=%s exit=%d stderr=%s", mode, failed.Code, failed.Stderr)
			if target := os.Getenv("TESTIFY_OFFICIAL_FAULTS"); target != "" {
				defer func() {
					require.NoError(t, os.MkdirAll(target, 0o700))
					require.NoError(t, conformance.WriteJSONFile(filepath.Join(target, mode+".json"), conformance.Object{"exitCode": failed.Code, "stderr": failed.Stderr, "files": conformance.OfficialInventory(t, fixture)}))
				}()
			}
			require.Equal(t, 1, failed.Code, failed.Stderr)
			switch mode {
			case "no-trigger":
				require.Equal(t, prior, conformance.ReadFile(t, filepath.Join(fixture, "current.json")))
				require.NoFileExists(t, filepath.Join(fixture, "official.json"))
				roots, err := filepath.Glob(filepath.Join(fixture, "failures", "official-record", "*"))
				require.NoError(t, err)
				require.Len(t, roots, 1)
				result := conformance.ReadJSON(t, filepath.Join(roots[0], "result.json"))
				require.Equal(t, "failed", result["status"])
				require.NotContains(t, result, "materialId")
			case "lost-notice", "partial-notice":
				journal := conformance.ReadJSON(t, filepath.Join(fixture, "official.json"))
				require.NotEmpty(t, journal["executionId"])
				require.NotEmpty(t, journal["materialId"])
				require.DirExists(t, filepath.Join(fixture, filepath.FromSlash(conformance.Str(journal["staging"]))))
				require.NoDirExists(t, filepath.Join(fixture, filepath.FromSlash(conformance.Str(journal["target"]))))
				require.Equal(t, journal["materialId"], conformance.ReadJSON(t, filepath.Join(fixture, "current.json"))["materialId"])
			default:
				require.NoFileExists(t, filepath.Join(fixture, "official.json"))
				paths, err := filepath.Glob(filepath.Join(fixture, "packages", "*", "record", "*", "result.json"))
				require.NoError(t, err)
				paths = conformance.OwnOfficialEvidence(t, fixture, paths)
				require.Len(t, paths, 1)
				result := conformance.ReadJSON(t, paths[0])
				require.Equal(t, "failed", result["status"])
				require.NotEmpty(t, result["materialId"])
				switch mode {
				case "core-failed":
					require.Equal(t, prior, conformance.ReadFile(t, filepath.Join(fixture, "current.json")))
				default:
					require.Equal(t, true, result["publicationCommitted"])
					require.Equal(t, result["materialId"], conformance.ReadJSON(t, filepath.Join(fixture, "current.json"))["materialId"])
				}
			}
		})
	}
}

func TestOfficialCoreSealsBeforeParentReport(t *testing.T) {
	agent, drivers, env := conformance.IsolatedCommands(t, t.TempDir(), "codex")
	conformance.SetControlledOfficialDriver(t, drivers, "hold-after")
	fixture := conformance.PrepareFixture(t, env, "--agent", "codex", "--case", "conversation.follow-up", "--model", "synthetic-model")
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Getenv("AGENT_REPLAY_BIN"), "official", "record", "--fixture-dir", fixture, "--cmd", agent, "--", "app-server", "--listen", "stdio://")
	cmd.Env = env
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	require.NoError(t, cmd.Start())
	t.Cleanup(func() { _ = cmd.Process.Kill() })
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	var journal conformance.Object
	require.Eventually(t, func() bool {
		if conformance.ReadJSONFile(filepath.Join(fixture, "official.json"), &journal) != nil {
			return false
		}
		_, err := os.Stat(filepath.Join(fixture, filepath.FromSlash(conformance.Str(journal["staging"])), "checkpoint.json"))
		return err == nil
	}, 10*time.Second, 10*time.Millisecond)
	current := conformance.ReadFile(t, filepath.Join(fixture, "current.json"))
	core := filepath.Join(fixture, "packages", conformance.Str(journal["materialId"]), "material")
	before := conformance.OfficialInventory(t, core)
	require.Contains(t, before, "material.json")
	require.NoFileExists(t, filepath.Join(fixture, filepath.FromSlash(conformance.Str(journal["staging"])), "report.json"))
	require.NoError(t, cmd.Process.Signal(syscall.SIGTERM))
	require.Error(t, <-done, stderr.String())
	require.Equal(t, current, conformance.ReadFile(t, filepath.Join(fixture, "current.json")))
	require.Equal(t, before, conformance.OfficialInventory(t, core))
	result := conformance.ReadJSON(t, filepath.Join(fixture, filepath.FromSlash(conformance.Str(journal["target"])), "result.json"))
	require.Equal(t, "failed", result["status"])
	require.Equal(t, true, result["publicationCommitted"])
	require.NoFileExists(t, filepath.Join(fixture, "official.json"))
	if target := os.Getenv("TESTIFY_OFFICIAL_FAULTS"); target != "" {
		require.NoError(t, os.MkdirAll(target, 0o700))
		require.NoError(t, conformance.WriteJSONFile(filepath.Join(target, "post-commit-parent-failure.json"), conformance.Object{"exitCode": cmd.ProcessState.ExitCode(), "files": conformance.OfficialInventory(t, fixture), "coreBefore": before, "coreAfter": conformance.OfficialInventory(t, core)}))
	}
}
