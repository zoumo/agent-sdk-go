package mock

import (
	"bufio"
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/internal/testsupport/replaytest/conformance"
)

func TestClaudeHistoryMockCompletesWithoutNativeSessionFinalization(t *testing.T) {
	for _, caseID := range []string{"delegation.observe-child", "delegation.observe-parallel-children", "delegation.observe-background-child", "delegation.select-detail-delivery", "delegation.observe-inherited-model", "history.discover-session-metadata", "history.read-saved-child", "history.browse-saved-records"} {
		t.Run(caseID, func(t *testing.T) {
			t.Parallel()
			_, _, env := conformance.IsolatedCommands(t, t.TempDir(), "claude")
			fixtureDir := conformance.PrepareFixture(t, env, "--agent", "claude", "--case", caseID)
			material := conformance.FixtureMaterialRoot(t, fixtureDir, conformance.Obj(conformance.Array(conformance.MaterialIndex(t, fixtureDir)["materials"])[0]))
			original := conformance.ReadAllFiles(t, material)
			input := conformance.BuiltinInputs(t, "claude", caseID)["main"]
			conformance.MustRun(t, env, t.TempDir(), input, "agent", "mock", "--fixture-dir", fixtureDir)
			execution := conformance.LatestExecution(t, fixtureDir, "mock")
			source := conformance.Object{}
			for _, value := range conformance.Array(conformance.ReadJSON(t, filepath.Join(material, "plan.json"))["historyBindings"]) {
				binding := conformance.Obj(value)
				source[conformance.Str(binding["nativeTarget"])] = binding["sha256"]
			}
			require.NotEmpty(t, source)
			bindings := conformance.Obj(execution["historyFiles"])
			require.Greater(t, len(bindings), len(source))
			for name, digest := range source {
				require.Equal(t, digest, bindings[name])
			}
			conformance.AssertFileHashes(t, conformance.ExecutionOverlayRoot(t, fixtureDir, execution), bindings)
			require.Equal(t, "passed", conformance.ConnectionStatus(t, fixtureDir, execution, "main"))
			require.Equal(t, original, conformance.ReadAllFiles(t, material))
			require.NoFileExists(t, filepath.Join(fixtureDir, "finish.json"))
			runtime := conformance.FixtureRuntimeRoot(fixtureDir)
			require.Equal(t, filepath.Join(conformance.ResolvedPath(t, fixtureDir), "runtime"), conformance.ResolvedPath(t, runtime))
			require.NoError(t, os.RemoveAll(fixtureDir))
			require.NoDirExists(t, runtime)
		})
	}
}

func TestMockRejectsHistoryDriftBeforePublishingActionSuccess(t *testing.T) {
	for _, target := range []string{"source", "derived"} {
		t.Run(target, func(t *testing.T) {
			_, _, env := conformance.IsolatedCommands(t, t.TempDir(), "claude")
			material := conformance.SyntheticReplayMaterial(t, "claude", `{"version":1,"provenance":"synthetic","frames":[{"ordinal":1,"direction":"s2c","channel":"protocol","epoch":1,"wire":{}}]}`)
			plan := conformance.ReadJSON(t, filepath.Join(material, "plan.json"))
			plan["project"] = "/synthetic/project"
			conformance.WriteJSON(t, filepath.Join(material, "plan.json"), plan)
			const history = "config/projects/-synthetic-project/history.jsonl"
			require.NoError(t, os.MkdirAll(filepath.Join(material, "config", "projects", "-synthetic-project"), 0o700))
			content := []byte("{\"cwd\":\"/synthetic/project\",\"id\":\"keep\"}\n")
			require.NoError(t, os.WriteFile(filepath.Join(material, history), content, 0o600))
			manifest := conformance.ReadJSON(t, filepath.Join(material, "manifest.json"))
			manifest["planSHA256"] = conformance.DigestFile(t, filepath.Join(material, "plan.json"))
			manifest["savedFiles"] = conformance.Object{history: conformance.DigestBytes(content)}
			conformance.WriteJSON(t, filepath.Join(material, "manifest.json"), manifest)
			fixtureDir := conformance.PrepareFixture(t, env, "--recording", material)
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, os.Getenv("AGENT_REPLAY_BIN"), "agent", "mock", "--fixture-dir", fixtureDir)
			cmd.Env = env
			stdin, err := cmd.StdinPipe()
			require.NoError(t, err)
			t.Cleanup(func() { _ = stdin.Close() })
			stdout, err := cmd.StdoutPipe()
			require.NoError(t, err)
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			require.NoError(t, cmd.Start())
			t.Cleanup(func() { _ = cmd.Process.Kill() })
			line, err := bufio.NewReader(stdout).ReadString('\n')
			require.NoError(t, err)
			require.Equal(t, "{}\n", line)
			execution := conformance.LatestExecution(t, fixtureDir, "mock")
			name := history
			if target == "derived" {
				name = ""
				for candidate := range conformance.Obj(execution["historyFiles"]) {
					if candidate != history {
						name = candidate
					}
				}
				require.NotEmpty(t, name)
			}
			require.NoError(t, os.WriteFile(filepath.Join(conformance.ExecutionOverlayRoot(t, fixtureDir, execution), name), []byte("changed\n"), 0o600))
			require.NoError(t, stdin.Close())
			require.Error(t, cmd.Wait())
			require.Contains(t, stderr.String(), "history hash mismatch")
			require.Equal(t, "failed", conformance.ConnectionStatus(t, fixtureDir, execution, "main"))
			connection := conformance.Obj(conformance.Array(execution["connections"])[0])
			receipt := conformance.ReadJSON(t, conformance.ResolveFixtureReference(t, conformance.ExecutionPackageRoot(t, fixtureDir, execution), conformance.Str(connection["receipt"])))
			require.Equal(t, "failed", receipt["status"])
			require.Equal(t, true, receipt["fullConsumption"])
			require.Equal(t, true, receipt["clientEOF"])
			require.Equal(t, true, receipt["cleanupComplete"])
			require.Equal(t, "internal", receipt["failureClass"])
			require.Contains(t, receipt["error"], "history hash mismatch")
			process := conformance.ReadJSON(t, conformance.ResolveFixtureReference(t, conformance.ExecutionPackageRoot(t, fixtureDir, execution), conformance.Str(connection["processReceipt"])))
			require.Equal(t, "failed", process["status"])
			require.EqualValues(t, 1, process["exitCode"])
			require.Equal(t, "internal", process["failureClass"])
			require.Contains(t, process["error"], "history hash mismatch")
			result := conformance.ReadJSON(t, filepath.Join(conformance.ExecutionPackageRoot(t, fixtureDir, execution), "executions", conformance.Str(execution["executionId"]), "receipts", "main.result.json"))
			require.Equal(t, "failed", result["status"])
			require.Equal(t, "internal", result["failureClass"])
			require.Contains(t, result["error"], "history hash mismatch")
			var indexed conformance.Object
			for _, value := range conformance.Array(conformance.FixtureIndex(t, fixtureDir)["executions"]) {
				if row := conformance.Obj(value); conformance.Str(row["id"]) == conformance.Str(execution["executionId"]) {
					indexed = row
					break
				}
			}
			require.NotEmpty(t, indexed)
			require.Equal(t, "failed", indexed["status"])
			require.Equal(t, "failed", conformance.Obj(conformance.Array(indexed["connections"])[0])["status"])
			require.Equal(t, content, conformance.ReadFile(t, filepath.Join(material, history)))
		})
	}
}
