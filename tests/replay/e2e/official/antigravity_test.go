package official

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/internal/testsupport/replaytest/conformance"
)

func TestAntigravityOfficialRecordContinuation(t *testing.T) {
	driver := conformance.ReplayPath(t, "drivers/antigravity/javascript/cli.mjs")
	for _, mode := range []string{"model-rejected", "success"} {
		t.Run(mode, func(t *testing.T) {
			agent, drivers, env := conformance.IsolatedCommands(t, t.TempDir(), "antigravity")
			conformance.WriteExecutable(t, agent, os.Executable, "conformance-acp-agent", mode)
			require.NoError(t, os.Symlink(driver, filepath.Join(drivers, "agent-sdk-testify-antigravity")))
			fixture := conformance.PrepareFixture(t, env, "--agent", "antigravity", "--case", "conversation.follow-up", "--model", "gemini-4-neon")
			currentPath := filepath.Join(fixture, "current.json")
			materialsPath := filepath.Join(fixture, "packages", "index.json")
			previous := conformance.ReadFile(t, currentPath)
			previousMaterials := conformance.ReadFile(t, materialsPath)

			command := conformance.RunTool(t, env, t.TempDir(), "", "official", "record", "--fixture-dir", fixture, "--cmd", agent, "--", "acp", "--stdio")
			t.Logf("record exit=%d stderr=%s", command.Code, command.Stderr)
			executions := conformance.Array(conformance.FixtureIndex(t, fixture)["executions"])
			require.Len(t, executions, 1)
			indexed := conformance.Obj(executions[0])
			t.Logf("execution status=%v connections=%v", indexed["status"], indexed["connections"])
			result := officialRunResult(t, fixture)
			require.NoFileExists(t, filepath.Join(fixture, "official.json"))
			require.Equal(t, true, result["cleanupComplete"])
			require.Equal(t, indexed["id"], result["executionId"])
			pkg := filepath.Join(fixture, "packages", conformance.Str(result["materialId"]))
			run := filepath.Join(pkg, "record", conformance.Str(result["id"]))
			execution := filepath.Join(pkg, "executions", conformance.Str(indexed["id"]))
			aggregate := conformance.ReadJSON(t, filepath.Join(execution, "result.json"))
			require.Equal(t, indexed["connections"], aggregate["connections"])
			main := conformance.ReadJSON(t, filepath.Join(execution, "receipts", "main.result.json"))
			require.Equal(t, "passed", main["status"])
			require.Equal(t, "open", main["executionStatus"])
			require.Equal(t, true, conformance.ReadJSON(t, filepath.Join(run, "peers", "main.json"))["reaped"])
			report := conformance.ReadJSON(t, filepath.Join(run, "report.json"))

			if mode == "model-rejected" {
				require.Equal(t, 1, command.Code, command.Stderr)
				require.Equal(t, "failed", result["status"])
				require.Equal(t, "failed", indexed["status"])
				require.Equal(t, "failed", aggregate["status"])
				require.Equal(t, false, aggregate["publicationCommitted"])
				require.Equal(t, false, result["publicationCommitted"])
				require.Equal(t, []any{conformance.Object{"id": "main", "status": "passed"}, conformance.Object{"id": "probe", "status": "not-started"}}, aggregate["connections"])
				require.NoFileExists(t, filepath.Join(execution, "receipts", "probe.result.json"))
				require.NoFileExists(t, filepath.Join(run, "peers", "probe.json"))
				require.NoDirExists(t, filepath.Join(pkg, "material"))
				require.Equal(t, previous, conformance.ReadFile(t, currentPath))
				require.Equal(t, previousMaterials, conformance.ReadFile(t, materialsPath))
				require.Contains(t, conformance.Array(report["gaps"]), "ACP request failed with code -32602")
			} else {
				require.Zero(t, command.Code, command.Stderr)
				require.Equal(t, "passed", result["status"])
				require.Equal(t, "passed", indexed["status"])
				require.Equal(t, true, result["publicationCommitted"])
				require.Equal(t, []any{conformance.Object{"id": "main", "status": "passed"}, conformance.Object{"id": "probe", "status": "passed"}}, aggregate["connections"])
				require.Equal(t, result["materialId"], conformance.CurrentMaterialID(t, fixture))
				require.Equal(t, report["sessionId"], report["resumedSessionId"])
			}
			conformance.MustRun(t, env, t.TempDir(), "", "official", "verify", "--fixture-dir", fixture)
			_, verified := conformance.LatestOfficialVerification(t, fixture)
			require.Equal(t, conformance.CurrentMaterialID(t, fixture), verified["materialId"])
			require.Equal(t, "passed", verified["status"])
			require.Equal(t, true, verified["cleanupComplete"])
		})
	}
}

func TestAntigravityOfficialReplay(t *testing.T) {
	_, err := exec.LookPath("node")
	require.NoError(t, err, "the official Antigravity driver requires Node.js")
	driver := conformance.ReplayPath(t, "drivers/antigravity/javascript/cli.mjs")

	for _, caseID := range []string{
		"conversation.follow-up", "conversation.append-during-execution", "tools.answer-application-tool", "decision.allow-command", "decision.deny-command",
		"decision.answer-question[single-choice]", "session.interrupt-after-progress", "session.close-and-release", "session.stop-core", "decision.approve-mcp-tool[root]",
	} {
		t.Run(caseID, func(t *testing.T) {
			_, drivers, env := conformance.IsolatedCommands(t, t.TempDir(), "antigravity")
			require.NoError(t, os.Symlink(driver, filepath.Join(drivers, "agent-sdk-testify-antigravity")))
			fixture := conformance.PrepareFixture(t, env, "--agent", "antigravity", "--case", caseID)
			require.NoError(t, os.Mkdir(filepath.Join(fixture, "runtime", "runtime.env.private.json"), 0o700))
			env = append(env, "GEMINI_API_KEY=synthetic-unusable-key", "GOOGLE_GEMINI_BASE_URL=https://unusable.invalid")
			conformance.MustRun(t, env, t.TempDir(), "", "official", "verify", "--fixture-dir", fixture)
			root, verification := conformance.LatestOfficialVerification(t, fixture)
			report := conformance.ReadJSON(t, filepath.Join(root, "replay-report.json"))
			require.Equal(t, "passed", report["status"])
			require.NotEmpty(t, report["sessionId"])
			connections := []string{"main"}
			if caseID == "conversation.follow-up" {
				connections = append(connections, "probe")
				require.Equal(t, report["sessionId"], report["resumedSessionId"])
			}
			executions := conformance.Array(verification["executions"])
			require.Len(t, executions, 1)
			ref := conformance.Obj(executions[0])
			dir := filepath.Join(fixture, "packages", conformance.Str(verification["materialId"]), "executions", conformance.Str(ref["executionId"]), "receipts")
			for _, id := range connections {
				receipt := conformance.ReadJSON(t, filepath.Join(dir, id+".json"))
				require.Equal(t, "passed", receipt["status"], id)
				require.Equal(t, true, receipt["fullConsumption"], id)
				require.Equal(t, true, receipt["clientEOF"], id)
				require.Equal(t, true, receipt["cleanupComplete"], id)
				require.Equal(t, false, receipt["nativeLaunched"], id)
				process := conformance.ReadJSON(t, filepath.Join(dir, id+".process.json"))
				require.EqualValues(t, 0, process["exitCode"], id)
			}
		})
	}
}
