package lifecycle_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/internal/replay/tool"
	. "github.com/zoumo/agent-sdk-go/replay/internal/lifecycle"
)

func TestLoadPlanRejectsChangedRecordingSource(t *testing.T) {
	root := t.TempDir()
	plan := []byte("{\"provider\":\"codex\",\"caseId\":\"synthetic\"}\n")
	manifest := []byte("{\"captureStatus\":\"complete\"}\n")
	require.NoError(t, os.WriteFile(filepath.Join(root, "plan.json"), plan, 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(root, "manifest.json"), manifest, 0o600))
	fixture := &Fixture{
		Source: Source{
			Kind:   "recording",
			Path:   filepath.Join(root, "plan.json"),
			SHA256: tool.DigestBytes(plan),
		},
	}
	_, err := LoadPlan(fixture)
	require.NoError(t, err)

	require.NoError(t, os.WriteFile(filepath.Join(root, "plan.json"), []byte("{}\n"), 0o600))
	_, err = LoadPlan(fixture)
	require.ErrorContains(t, err, "fixture source changed after prepare")
}
