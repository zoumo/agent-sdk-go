package official

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/internal/testsupport/replaytest/conformance"
)

func TestOfficialRecordInstalledChain(t *testing.T) {
	for _, mode := range []string{
		"local", "busy", "business-failed", "incomplete-capture", "python-sdk",
		"no-trigger", "wrong-ref", "process-not-started",
		"cancel-before", "cancel-during", "startup-failed",
	} {
		t.Run(mode, func(t *testing.T) {
			root := t.TempDir()
			agent, drivers, env := conformance.IsolatedCommands(t, root, "codex")
			// The driver is explicitly synthetic. No official SDK is installed.
			conformance.WriteExecutable(t, filepath.Join(drivers, "agent-sdk-testify-codex"), os.Executable, "conformance-official-driver", mode, os.Getenv("AGENT_REPLAY_BIN"))
			if mode == "startup-failed" {
				require.NoError(t, os.WriteFile(filepath.Join(drivers, "agent-sdk-testify-codex"), []byte("#!/missing/interpreter\n"), 0o700))
			}
			fixtureDir := conformance.PrepareFixture(t, env, "--agent", "codex", "--case", "conversation.follow-up", "--model", "synthetic-model")
			source := conformance.Obj(conformance.ReadJSON(t, filepath.Join(fixtureDir, "fixture.json"))["source"])
			sourcePath := conformance.ResolveFixtureReference(t, fixtureDir, conformance.Str(source["path"]))
			sourceBytes := conformance.ReadFile(t, sourcePath)
			previous := conformance.CurrentMaterialID(t, fixtureDir)
			args := []string{"official", "record", "--fixture-dir", fixtureDir}
			if mode == "cancel-before" {
				args = append(args, "--timeout", "1s")
			}
			args = append(args, "--cmd", agent, "--", "app-server", "--listen", "stdio://")
			var command conformance.CommandResult
			if mode == "cancel-during" {
				command = cancelOfficialDuringProtocol(t, env, fixtureDir, args...)
			} else {
				command = conformance.RunTool(t, env, t.TempDir(), "", args...)
			}
			if mode == "wrong-ref" {
				require.Equal(t, 1, command.Code, command.Stderr)
				journal := conformance.ReadJSON(t, filepath.Join(fixtureDir, "official.json"))
				require.NotEmpty(t, journal["materialId"])
				require.NotEmpty(t, journal["executionId"])
				require.DirExists(t, filepath.Join(fixtureDir, filepath.FromSlash(conformance.Str(journal["staging"]))))
				require.NoDirExists(t, filepath.Join(fixtureDir, filepath.FromSlash(conformance.Str(journal["target"]))))
				require.Equal(t, journal["materialId"], conformance.CurrentMaterialID(t, fixtureDir))
				require.Equal(t, sourceBytes, conformance.ReadFile(t, sourcePath))
				return
			}
			result := officialRunResult(t, fixtureDir)
			if mode == "local" || mode == "busy" {
				require.Zero(t, command.Code, command.Stderr)
				require.Equal(t, "passed", result["status"])
			} else {
				require.Equal(t, 1, command.Code, command.Stderr)
				require.Equal(t, "failed", result["status"])
			}
			if mode == "process-not-started" {
				require.Contains(t, command.Stderr, "protocol process failed or was not reaped")
			}
			require.Equal(t, sourceBytes, conformance.ReadFile(t, sourcePath))
			require.NoFileExists(t, filepath.Join(fixtureDir, "official.json"))
			if mode == "no-trigger" || mode == "cancel-before" || mode == "startup-failed" {
				require.Empty(t, conformance.Array(conformance.FixtureIndex(t, fixtureDir)["executions"]))
				require.Equal(t, previous, conformance.CurrentMaterialID(t, fixtureDir))
				return
			}
			require.Len(t, conformance.Array(conformance.FixtureIndex(t, fixtureDir)["executions"]), 1)
			if mode == "cancel-during" {
				require.Equal(t, previous, conformance.CurrentMaterialID(t, fixtureDir))
				return
			}
			material := conformance.LatestCapture(t, fixtureDir)
			require.NotEqual(t, previous, material["id"])
			require.Equal(t, "official", material["provenance"])
			materialRoot := conformance.FixtureMaterialRoot(t, fixtureDir, material)
			require.NotEmpty(t, conformance.ReadJSON(t, filepath.Join(materialRoot, "official-origin.json"))["runId"])
			require.Equal(t, sourceBytes, conformance.ReadFile(t, filepath.Join(materialRoot, "source-plan.json")))
			conformance.AssertMaterialHashes(t, materialRoot, material)
			require.Equal(t, "captured", conformance.ReadJSON(t, filepath.Join(materialRoot, "report.json"))["status"])
			require.NoFileExists(t, filepath.Join(materialRoot, "result.json"))
			if mode == "local" {
				recordRoot := filepath.Join(fixtureDir, "packages", conformance.Str(material["id"]), "record", conformance.Str(result["id"]))
				require.Equal(t, true, conformance.ReadJSON(t, filepath.Join(recordRoot, "report.json"))["hostRetainedExecution"])
				plan := conformance.ReadJSON(t, filepath.Join(materialRoot, "plan.json"))
				payload, marshalErr := json.Marshal(conformance.Object{"id": 1, "method": "conformance", "params": conformance.Object{"cwd": plan["project"]}})
				require.NoError(t, marshalErr)
				replayed := conformance.RunPreparedMock(t, env, fixtureDir, "main", string(payload)+"\n")
				require.Contains(t, replayed.Stdout, `"synthetic":true`)
				exported := filepath.Join(t.TempDir(), "exported")
				conformance.MustRun(t, env, t.TempDir(), "", "export", "--fixture-dir", fixtureDir, "--output", exported)
				originalProof := conformance.ReadFile(t, filepath.Join(exported, "official-origin.json"))
				// Removing the original fixture makes hidden old-fixture lookups fail.
				require.NoError(t, os.RemoveAll(fixtureDir))
				imported := conformance.PrepareFixture(t, env, "--recording", exported)
				importedMaterial := conformance.LatestCapture(t, imported)
				require.Equal(t, originalProof, conformance.ReadFile(t, filepath.Join(conformance.FixtureMaterialRoot(t, imported, importedMaterial), "official-origin.json")))
				require.Equal(t, "official", importedMaterial["provenance"])
				replayed = conformance.RunPreparedMock(t, env, imported, "main", string(payload)+"\n")
				require.Contains(t, replayed.Stdout, `"synthetic":true`)
			}
		})
	}
}

func TestOfficialRecordExistingRemote(t *testing.T) {
	for _, target := range []string{"single", "multi", "owned"} {
		caseID := "conversation.follow-up"
		if target != "single" {
			caseID = "session.disconnect-remote"
		}
		t.Run(target, func(t *testing.T) {
			root := t.TempDir()
			agent, drivers, env := conformance.IsolatedCommands(t, root, "codex")
			conformance.WriteExecutable(t, filepath.Join(drivers, "agent-sdk-testify-codex"), os.Executable, "conformance-official-driver", "remote", os.Getenv("AGENT_REPLAY_BIN"))
			fixtureDir := conformance.PrepareFixture(t, env, "--agent", "codex", "--case", caseID, "--model", "synthetic-model")
			previous := conformance.CurrentMaterialID(t, fixtureDir)
			remote := conformance.NewControlledRemote(t)
			args := append([]string{"official", "record", "--fixture-dir", fixtureDir}, remote.Args("/success")...)
			if target == "owned" {
				args = []string{"official", "record", "--fixture-dir", fixtureDir, "--cmd", agent, "--", "app-server", "--listen", "stdio://"}
			}
			command := conformance.RunTool(t, env, t.TempDir(), "", args...)
			require.Zero(t, command.Code, command.Stderr)
			result := officialRunResult(t, fixtureDir)
			require.Equal(t, "passed", result["status"])
			material := conformance.LatestCapture(t, fixtureDir)
			connections := conformance.StringsOf(material["connections"])
			refs := conformance.Array(result["executions"])
			require.Len(t, refs, 1)
			require.Len(t, conformance.Array(conformance.Obj(refs[0])["connections"]), len(connections))
			if len(connections) > 1 {
				recordRoot := filepath.Join(fixtureDir, "packages", conformance.Str(material["id"]), "record", conformance.Str(result["id"]))
				report := conformance.ReadJSON(t, filepath.Join(recordRoot, "report.json"))
				require.Equal(t, previous, report["currentAfterMain"])
				require.Equal(t, false, report["mainResultHasMaterial"])
				materialRoot := conformance.FixtureMaterialRoot(t, fixtureDir, material)
				require.FileExists(t, filepath.Join(materialRoot, "remote-probe", "raw", "raw.jsonl"))
				require.Contains(t, conformance.Obj(conformance.ReadJSON(t, filepath.Join(materialRoot, "manifest.json"))["files"]), "remote-probe/raw/raw.jsonl")
			}
			require.NotContains(t, string(conformance.ReadAllFiles(t, fixtureDir)), remote.Token)
			require.Len(t, conformance.Array(conformance.FixtureIndex(t, fixtureDir)["executions"]), 1)
			remote.AssertAlive(t)
			if target == "owned" {
				require.Equal(t, true, conformance.Obj(result["remoteService"])["owned"])
				require.Equal(t, true, conformance.Obj(result["remoteService"])["cleanupComplete"])
			}
		})
	}
}
