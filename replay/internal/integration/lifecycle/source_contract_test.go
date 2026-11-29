package lifecycle_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	. "github.com/zoumo/agent-sdk-go/replay/internal/lifecycle"
)

func TestPlanAndRecordingRejectIgnoredModelSelection(t *testing.T) {
	root := t.TempDir()
	plan := filepath.Join(root, "plan.json")
	require.NoError(t, os.WriteFile(plan, []byte(`{"version":1,"agentType":"codex","caseId":"synthetic","driverProfile":"consumer","project":"/synthetic/project"}`+"\n"), 0o600))

	_, err := Prepare(PrepareOptions{
		FixtureDir: filepath.Join(root, "plan-fixture"),
		Plan:       plan,
		Model:      "ignored",
	})
	require.ErrorContains(t, err, "model belongs to the consumer plan")

	_, err = Prepare(PrepareOptions{
		FixtureDir: filepath.Join(root, "recording-fixture"),
		Recording:  filepath.Join(root, "recording"),
		Model:      "ignored",
	})
	require.ErrorContains(t, err, "model selection belongs to the recording source")
}
