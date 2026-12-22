package conformance

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func LatestOfficialVerification(t *testing.T, fixtureDir string) (string, Object) {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join(fixtureDir, "packages", "*", "verify", "*", "verification.json"))
	require.NoError(t, err)
	paths = OwnOfficialEvidence(t, fixtureDir, paths)
	require.NotEmpty(t, paths)
	var latest Object
	var root string
	for _, path := range paths {
		evidence := ReadJSON(t, path)
		if root == "" || Str(evidence["completedAt"]) > Str(latest["completedAt"]) {
			root, latest = filepath.Dir(path), evidence
		}
	}
	return root, latest
}

func AdmissionSummary(t *testing.T, fixture, root string) Object {
	t.Helper()
	return ReadJSON(t, filepath.Join(fixture, "runtime", "official", filepath.Base(root), "admission-summary.json"))
}

func SetControlledOfficialDriver(t *testing.T, drivers, mode string) {
	t.Helper()
	WriteExecutable(t, filepath.Join(drivers, "agent-sdk-testify-codex"), os.Executable, "conformance-official-driver", mode, os.Getenv("AGENT_REPLAY_BIN"))
}

func RecordControlledOfficial(t *testing.T, env []string, fixtureDir, agent string) {
	t.Helper()
	MustRun(t, env, t.TempDir(), "", "official", "record", "--fixture-dir", fixtureDir, "--cmd", agent, "--", "app-server", "--listen", "stdio://")
}
