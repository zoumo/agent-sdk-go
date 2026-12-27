package lifecycle

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestPiAndAntigravityMockAndVerifyIgnoreAuthentication(t *testing.T) {
	for _, provider := range []string{"pi", "antigravity"} {
		t.Run(provider, func(t *testing.T) {
			root := t.TempDir()
			t.Setenv("HOME", filepath.Join(root, "host"))
			t.Setenv("PI_CODING_AGENT_DIR", "would-fail-host-discovery")
			t.Setenv("GEMINI_API_KEY", "synthetic-host-key")
			t.Setenv("OPENAI_API_KEY", "synthetic-host-openai-key")
			t.Setenv("GOOGLE_GEMINI_BASE_URL", "https://host.invalid")
			t.Setenv("HTTPS_PROXY", "http://host-proxy.invalid")
			require.NoError(t, os.Mkdir(filepath.Join(root, privateEnvironmentName), 0o700))
			require.NoError(t, os.MkdirAll(filepath.Join(root, "private-config", "auth.json"), 0o700))
			known := Route{RuntimeEnv: []string{"GEMINI_API_KEY", "OPENAI_API_KEY", "GOOGLE_GEMINI_BASE_URL", "HTTPS_PROXY"}}
			fixture := &Fixture{
				AgentType: provider, ResourceRoot: root, Routes: map[string]Route{"mock": known, "replay": known, "record": known},
			}
			_, err := RecordEnvironment(fixture)
			require.Error(t, err)
			for _, action := range []string{"mock", "replay", "verify"} {
				overlay := t.TempDir()
				require.NoError(t, prepareExecutionAuthentication(fixture, action, overlay))
				env, err := executionRuntimeEnvironment(fixture, action, overlay)
				require.NoError(t, err)
				require.Equal(t, filepath.Join(overlay, "home"), env["HOME"])
				for _, name := range known.RuntimeEnv {
					require.NotContains(t, env, name)
				}
				require.NoFileExists(t, filepath.Join(overlay, "config", "auth.json"))
				require.NoFileExists(t, filepath.Join(overlay, "config", "models.json"))
			}
		})
	}
}

func TestPreparePiRejectsUnsafeSourceBeforePublishing(t *testing.T) {
	source := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(source, "auth.json"), []byte("synthetic auth"), 0o600))
	require.NoError(t, os.Mkdir(filepath.Join(source, "models.json"), 0o700))
	t.Setenv("PI_CODING_AGENT_DIR", source)
	destination := filepath.Join(t.TempDir(), "fixture")
	_, err := Prepare(PrepareOptions{
		Agent: "pi", Case: "conversation.follow-up", FixtureDir: destination,
	})
	require.ErrorContains(t, err, "regular file")
	require.NoDirExists(t, destination)
	staging, err := filepath.Glob(filepath.Join(filepath.Dir(destination), ".agent-sdk-testify-prepare-*"))
	require.NoError(t, err)
	require.Len(t, staging, 1)
	require.Contains(t, filepath.Base(staging[0]), "-prepare-failed-")
	require.NoDirExists(t, staging[0])
}
