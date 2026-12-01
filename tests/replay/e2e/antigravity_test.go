package conformance

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestAntigravityOfficialReplay(t *testing.T) {
	_, err := exec.LookPath("node")
	require.NoError(t, err, "the official Antigravity driver requires Node.js")
	driver, err := filepath.Abs(filepath.Join("..", "..", "..", "replay", "drivers", "antigravity", "javascript", "cli.mjs"))
	require.NoError(t, err)

	for _, caseID := range []string{"SDK-CASE-001", "SDK-CASE-010", "SDK-CASE-011", "SDK-CASE-013", "SDK-CASE-030"} {
		t.Run(caseID, func(t *testing.T) {
			_, drivers, env := isolatedCommands(t, t.TempDir(), "antigravity")
			require.NoError(t, os.Symlink(driver, filepath.Join(drivers, "agent-sdk-testify-antigravity")))
			fixture := prepareFixture(t, env, "--agent", "antigravity", "--case", caseID)
			mustRun(t, env, t.TempDir(), "", "official", "verify", "--fixture-dir", fixture)
			root, verification := latestOfficialVerification(t, fixture)
			report := readJSON(t, filepath.Join(root, "replay-report.json"))
			require.Equal(t, "passed", report["status"])
			require.NotEmpty(t, report["sessionId"])
			connections := []string{"main"}
			if caseID == "SDK-CASE-001" {
				connections = append(connections, "probe")
				require.Equal(t, report["sessionId"], report["resumedSessionId"])
			}
			executions := array(verification["executions"])
			require.Len(t, executions, 1)
			ref := obj(executions[0])
			dir := filepath.Join(fixture, "packages", str(verification["materialId"]), "executions", str(ref["executionId"]), "receipts")
			for _, id := range connections {
				receipt := readJSON(t, filepath.Join(dir, id+".json"))
				require.Equal(t, "passed", receipt["status"], id)
				require.Equal(t, true, receipt["fullConsumption"], id)
				require.Equal(t, true, receipt["clientEOF"], id)
				require.Equal(t, true, receipt["cleanupComplete"], id)
				require.Equal(t, false, receipt["nativeLaunched"], id)
				process := readJSON(t, filepath.Join(dir, id+".process.json"))
				require.EqualValues(t, 0, process["exitCode"], id)
			}
		})
	}
}
