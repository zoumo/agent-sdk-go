package lifecycle

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/internal/testsupport/replaytest/conformance"
)

func packageHashes(t *testing.T, root string) conformance.Object {
	t.Helper()
	files := conformance.Object{}
	require.NoError(t, filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		files[filepath.ToSlash(rel)] = conformance.DigestFile(t, path)
		return nil
	}))
	return files
}

func TestExportCurrentRoundTrip(t *testing.T) {
	root := t.TempDir()
	agent, _, env := conformance.IsolatedCommands(t, root, "codex")
	fixtureDir := conformance.PrepareFixture(t, env, "--plan", conformance.WriteConsumerPlan(t, root, "export-current"))
	conformance.RecordConsumer(t, env, fixtureDir, agent, conformance.RequestOne)
	old := conformance.LatestCapture(t, fixtureDir)
	conformance.RecordConsumer(t, env, fixtureDir, agent, conformance.RequestTwo)
	current := conformance.LatestCapture(t, fixtureDir)
	require.NotEqual(t, old["id"], current["id"])
	material := conformance.FixtureMaterialRoot(t, fixtureDir, current)
	hashes := packageHashes(t, material)
	require.Contains(t, hashes, "history/runtime/config/sessions/conformance-history.jsonl")
	require.Contains(t, hashes, "raw/raw.jsonl")
	before := conformance.ReadAllFiles(t, fixtureDir)
	output := filepath.Join(root, "export-first")
	conformance.MustRun(t, env, t.TempDir(), "", "export", "--fixture-dir", fixtureDir, "--output", output)
	require.Equal(t, hashes, packageHashes(t, output))
	require.Equal(t, before, conformance.ReadAllFiles(t, fixtureDir))
	metadata := conformance.ReadJSON(t, filepath.Join(output, "material.json"))
	require.Equal(t, current, metadata)
	conformance.AssertMaterialHashes(t, output, metadata)
	for _, name := range []string{"fixture.json", "current.json", "executions", "receipts", "verification.json", "qualification.json", "runtime", "index.json"} {
		require.NoFileExists(t, filepath.Join(output, name))
		require.NoDirExists(t, filepath.Join(output, name))
	}
	require.NoError(t, os.RemoveAll(filepath.Join(fixtureDir, "runtime")))
	before = conformance.ReadAllFiles(t, fixtureDir)
	secondOutput := filepath.Join(root, "export-second")
	conformance.MustRun(t, env, t.TempDir(), "", "export", "--fixture-dir", fixtureDir, "--output", secondOutput)
	require.Equal(t, hashes, packageHashes(t, secondOutput))
	require.Equal(t, before, conformance.ReadAllFiles(t, fixtureDir))
	require.NoError(t, os.RemoveAll(fixtureDir))
	imported := conformance.PrepareFixture(t, env, "--recording", output)
	importedMetadata := conformance.Obj(conformance.Array(conformance.MaterialIndex(t, imported)["materials"])[0])
	require.Equal(t, metadata, importedMetadata)
	importedPath := conformance.FixtureMaterialRoot(t, imported, importedMetadata)
	importedHashes := packageHashes(t, importedPath)
	delete(importedHashes, "material.json")
	delete(hashes, "material.json")
	require.Equal(t, hashes, importedHashes)
	require.NoError(t, os.RemoveAll(output))
	require.NoError(t, os.RemoveAll(secondOutput))
	conformance.RunPreparedMock(t, env, imported, "", conformance.RequestTwo)
	before = conformance.ReadAllFiles(t, imported)
	failed := conformance.RunTool(t, env, t.TempDir(), "", "official", "verify", "--fixture-dir", imported)
	require.NotZero(t, failed.Code)
	require.Contains(t, failed.Stderr, "no applicable official verifier")
	require.Equal(t, before, conformance.ReadAllFiles(t, imported))
}

func TestExportOfficialCaptureRoundTrip(t *testing.T) {
	root := t.TempDir()
	agent, drivers, env := conformance.IsolatedCommands(t, root, "codex")
	fixtureDir := conformance.PrepareFixture(t, env, "--agent", "codex", "--case", "conversation.follow-up")
	conformance.InstallDriver(t, drivers, "codex", "record")
	conformance.MustRun(t, env, t.TempDir(), "", "official", "record", "--fixture-dir", fixtureDir, "--cmd", agent, "--", "app-server", "--listen", "stdio://")
	material := conformance.LatestCapture(t, fixtureDir)
	conformance.InstallDriver(t, drivers, "codex", "verify")
	conformance.MustRun(t, env, t.TempDir(), "", "official", "verify", "--fixture-dir", fixtureDir)
	output := filepath.Join(root, "official-export")
	before := conformance.ReadAllFiles(t, fixtureDir)
	conformance.MustRun(t, env, t.TempDir(), "", "export", "--fixture-dir", fixtureDir, "--output", output)
	require.Equal(t, before, conformance.ReadAllFiles(t, fixtureDir))
	require.Equal(t, packageHashes(t, conformance.FixtureMaterialRoot(t, fixtureDir, material)), packageHashes(t, output))
	require.NoError(t, os.RemoveAll(fixtureDir))
	imported := conformance.PrepareFixture(t, env, "--recording", output)
	metadata := conformance.Obj(conformance.Array(conformance.MaterialIndex(t, imported)["materials"])[0])
	require.Equal(t, "official", metadata["provenance"])
	require.Equal(t, material["id"], metadata["id"])
	require.Equal(t, "capture", metadata["kind"])
	require.Equal(t, "record", metadata["action"])
	require.Empty(t, conformance.Array(conformance.FixtureIndex(t, imported)["executions"]))
	// The exported original capture has no transferable verification evidence.
	require.NoFileExists(t, filepath.Join(conformance.FixtureMaterialRoot(t, imported, metadata), "verification.json"))
	// A format 3 core cannot lose its descriptor and masquerade as legacy input.
	require.NoError(t, os.Remove(filepath.Join(output, "material.json")))
	rejected := filepath.Join(root, "missing-descriptor")
	failed := conformance.RunTool(t, env, t.TempDir(), "", "prepare", "--fixture-dir", rejected, "--recording", output)
	require.NotZero(t, failed.Code)
	require.NoFileExists(t, filepath.Join(rejected, "fixture.json"))
	require.NoError(t, os.RemoveAll(output))
	conformance.RunPreparedMock(t, env, imported, "", conformance.ConformanceRequest)
	conformance.MustRun(t, env, t.TempDir(), "", "official", "verify", "--fixture-dir", imported)
	evidence := conformance.ReadJSON(t, filepath.Join(conformance.LatestVerificationRoot(t, imported), "verification.json"))
	require.Equal(t, "passed", evidence["status"])
	require.Equal(t, material["id"], evidence["materialId"])
}

func TestExportRejectsTargetsAndTampering(t *testing.T) {
	root := t.TempDir()
	_, _, env := conformance.IsolatedCommands(t, root, "codex")
	fixtureDir := conformance.PrepareFixture(t, env, "--agent", "codex", "--case", "conversation.follow-up")
	alias := filepath.Join(root, "fixture-alias")
	require.NoError(t, os.Symlink(fixtureDir, alias))
	existing := filepath.Join(root, "existing")
	require.NoError(t, os.Mkdir(existing, 0o700))
	file := filepath.Join(root, "file")
	require.NoError(t, os.WriteFile(file, []byte("preserve\n"), 0o600))
	link := filepath.Join(root, "dangling")
	require.NoError(t, os.Symlink(filepath.Join(root, "absent"), link))
	before := conformance.ReadAllFiles(t, fixtureDir)
	for _, target := range []string{fixtureDir, filepath.Join(fixtureDir, "export"), filepath.Join(alias, "export"), existing, file, link, "relative", filepath.Join(root, "missing-parent", "export")} {
		failed := conformance.RunTool(t, env, t.TempDir(), "", "export", "--fixture-dir", fixtureDir, "--output", target)
		require.NotZero(t, failed.Code, target)
		require.Equal(t, before, conformance.ReadAllFiles(t, fixtureDir))
	}
	require.Equal(t, []byte("preserve\n"), conformance.ReadFile(t, file))
	entries, err := os.ReadDir(existing)
	require.NoError(t, err)
	require.Empty(t, entries)
	material := conformance.FixtureMaterialRoot(t, fixtureDir, conformance.Obj(conformance.Array(conformance.MaterialIndex(t, fixtureDir)["materials"])[0]))
	for _, name := range []string{"raw/raw.jsonl", "material.json", "unbound.txt"} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(material, filepath.FromSlash(name))
			original, err := os.ReadFile(path)
			require.True(t, err == nil || os.IsNotExist(err))
			require.NoError(t, os.WriteFile(path, []byte("tampered\n"), 0o600))
			before := conformance.ReadAllFiles(t, fixtureDir)
			output := filepath.Join(root, "failed-export")
			failed := conformance.RunTool(t, env, t.TempDir(), "", "export", "--fixture-dir", fixtureDir, "--output", output)
			require.NotZero(t, failed.Code)
			require.NoDirExists(t, output)
			require.Equal(t, before, conformance.ReadAllFiles(t, fixtureDir))
			if err == nil {
				require.NoError(t, os.WriteFile(path, original, 0o600))
			} else {
				require.NoError(t, os.Remove(path))
			}
		})
	}
	output := filepath.Join(root, "valid-export")
	conformance.MustRun(t, env, t.TempDir(), "", "export", "--fixture-dir", fixtureDir, "--output", output)
	exported := conformance.ReadAllFiles(t, output)
	failed := conformance.RunTool(t, env, t.TempDir(), "", "export", "--fixture-dir", fixtureDir, "--output", output)
	require.NotZero(t, failed.Code)
	require.Equal(t, exported, conformance.ReadAllFiles(t, output))
	// A changed exported payload cannot be re-imported.
	require.NoError(t, os.WriteFile(filepath.Join(output, "raw", "stderr.raw"), []byte("changed\n"), 0o600))
	failed = conformance.RunTool(t, env, t.TempDir(), "", "prepare", "--fixture-dir", filepath.Join(root, "bad-import"), "--recording", output)
	require.NotZero(t, failed.Code)
	stages, err := filepath.Glob(filepath.Join(root, ".agent-sdk-testify-export-*"))
	require.NoError(t, err)
	require.Empty(t, stages)
}

func TestExportNoCurrentAndCLISelection(t *testing.T) {
	root := t.TempDir()
	_, _, env := conformance.IsolatedCommands(t, root, "codex")
	fixtureDir := conformance.PrepareFixture(t, env, "--plan", conformance.WriteConsumerPlan(t, root, "no-export"))
	before := conformance.ReadAllFiles(t, fixtureDir)
	output := filepath.Join(root, "export")
	failed := conformance.RunTool(t, env, t.TempDir(), "", "export", "--fixture-dir", fixtureDir, "--output", output)
	require.NotZero(t, failed.Code)
	require.Contains(t, failed.Stderr, "no current recording")
	for _, extra := range [][]string{{"--recording", root}, {"--case", "conversation.follow-up"}, {"--plan", root}, {"--agent", "codex"}, {"unexpected"}} {
		args := append([]string{"export", "--fixture-dir", fixtureDir, "--output", output}, extra...)
		failed = conformance.RunTool(t, env, t.TempDir(), "", args...)
		require.Equal(t, 1, failed.Code, failed.Stderr)
	}
	require.Equal(t, before, conformance.ReadAllFiles(t, fixtureDir))
	require.NoDirExists(t, output)
}

func TestExportBuiltinRoundTrip(t *testing.T) {
	for _, provider := range []string{"codex", "claude"} {
		for _, caseID := range []string{"conversation.follow-up", "conversation.inject-context-while-idle", "conversation.inject-context-during-execution"} {
			t.Run(provider+"/"+caseID, func(t *testing.T) {
				t.Parallel()
				root := t.TempDir()
				_, _, env := conformance.IsolatedCommands(t, root, provider)
				fixtureDir := conformance.PrepareFixture(t, env, "--agent", provider, "--case", caseID)
				material := conformance.Obj(conformance.Array(conformance.MaterialIndex(t, fixtureDir)["materials"])[0])
				require.NotEmpty(t, material["originSHA256"])
				require.Equal(t, conformance.DigestFile(t, filepath.Join(conformance.FixtureMaterialRoot(t, fixtureDir, material), "official-origin.json")), material["originSHA256"])
				output := filepath.Join(root, "builtin-export")
				before := conformance.ReadAllFiles(t, fixtureDir)
				conformance.MustRun(t, env, t.TempDir(), "", "export", "--fixture-dir", fixtureDir, "--output", output)
				require.Equal(t, before, conformance.ReadAllFiles(t, fixtureDir))
				require.Equal(t, packageHashes(t, conformance.FixtureMaterialRoot(t, fixtureDir, material)), packageHashes(t, output))
				imported := conformance.PrepareFixture(t, env, "--recording", output)
				metadata := conformance.Obj(conformance.Array(conformance.MaterialIndex(t, imported)["materials"])[0])
				if _, err := os.Stat(filepath.Join(output, "material.json")); os.IsNotExist(err) {
					require.Equal(t, "external", metadata["provenance"])
					require.NotEqual(t, material["id"], metadata["id"], "descriptorless legacy material receives a new local identity")
					require.Empty(t, metadata["officialOrigin"])
				} else {
					require.NoError(t, err)
					require.Equal(t, material, metadata)
				}
				require.Equal(t, packageHashes(t, output), packageHashes(t, conformance.FixtureMaterialRoot(t, imported, metadata)))
				require.NoError(t, os.RemoveAll(fixtureDir))
				require.NoError(t, os.RemoveAll(output))
				conformance.MustRun(t, env, t.TempDir(), conformance.BuiltinInputs(t, provider, caseID)["main"], "agent", "mock", "--fixture-dir", imported)
			})
		}
	}
}

func TestExportBusyLeavesFixtureAndTargetUntouched(t *testing.T) {
	root := t.TempDir()
	_, _, env := conformance.IsolatedCommands(t, root, "codex")
	fixtureDir := conformance.PrepareFixture(t, env, "--agent", "codex", "--case", "conversation.follow-up")
	file, err := os.OpenFile(filepath.Join(fixtureDir, "locks", "action.lock"), os.O_RDWR, 0)
	require.NoError(t, err)
	t.Cleanup(func() { _ = file.Close() })
	require.NoError(t, syscall.Flock(int(file.Fd()), syscall.LOCK_SH|syscall.LOCK_NB))
	before := conformance.ReadAllFiles(t, fixtureDir)
	output := filepath.Join(root, "busy-export")
	failed := conformance.RunTool(t, env, t.TempDir(), "", "export", "--fixture-dir", fixtureDir, "--output", output)
	require.NotZero(t, failed.Code)
	require.Contains(t, failed.Stderr, "fixture action busy")
	require.Equal(t, before, conformance.ReadAllFiles(t, fixtureDir))
	require.NoDirExists(t, output)
	require.NoError(t, syscall.Flock(int(file.Fd()), syscall.LOCK_UN))
	conformance.MustRun(t, env, t.TempDir(), "", "export", "--fixture-dir", fixtureDir, "--output", output)
	require.Equal(t, before, conformance.ReadAllFiles(t, fixtureDir))
}
