package lifecycle

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/internal/replay/tool"
	"github.com/zoumo/agent-sdk-go/replay/internal/corpus"
)

func TestPrepareDeclaresRecordProxyEnvironmentWithoutPersistingValues(t *testing.T) {
	proxyValues := map[string]string{
		"HTTP_PROXY":  "http://synthetic-http.invalid",
		"HTTPS_PROXY": "http://synthetic-https.invalid",
		"ALL_PROXY":   "socks5://synthetic-all.invalid",
		"NO_PROXY":    ".synthetic.invalid",
		"http_proxy":  "http://synthetic-http-lower.invalid",
		"https_proxy": "http://synthetic-https-lower.invalid",
		"all_proxy":   "socks5://synthetic-all-lower.invalid",
		"no_proxy":    ".synthetic-lower.invalid",
	}
	for name, value := range proxyValues {
		t.Setenv(name, value)
	}

	fixtureDir := filepath.Join(t.TempDir(), "fixture")
	fixture, err := Prepare(PrepareOptions{
		FixtureDir: fixtureDir,
		Agent:      "antigravity",
		Case:       "session.resume-with-context",
		Model:      "gemini-helium",
		AuthMode:   corpus.AntigravityAuthOfficialLogin,
	})
	require.NoError(t, err)
	for _, name := range recordingProxyEnvironmentNames {
		require.Contains(t, fixture.Routes["record"].RuntimeEnv, name)
	}

	_, statErr := os.Stat(filepath.Join(fixture.ResourceRoot, privateEnvironmentName))
	require.ErrorIs(t, statErr, os.ErrNotExist)
	descriptor, err := os.ReadFile(FixturePath(fixtureDir))
	require.NoError(t, err)
	for _, value := range proxyValues {
		require.NotContains(t, string(descriptor), value)
	}
}

func TestRecordRuntimeEnvironmentPassesCurrentProxyValues(t *testing.T) {
	proxyValues := map[string]string{
		"HTTP_PROXY":  "http://synthetic-http.invalid",
		"HTTPS_PROXY": "http://synthetic-https.invalid",
		"ALL_PROXY":   "socks5://synthetic-all.invalid",
		"NO_PROXY":    ".synthetic.invalid",
		"http_proxy":  "http://synthetic-http-lower.invalid",
		"https_proxy": "http://synthetic-https-lower.invalid",
		"all_proxy":   "socks5://synthetic-all-lower.invalid",
		"no_proxy":    ".synthetic-lower.invalid",
	}
	for name, value := range proxyValues {
		t.Setenv(name, value)
	}
	t.Setenv("UNRELATED_RECORDING_ENV", "must-not-pass")

	fixture := &Fixture{
		AgentType: "antigravity",
		Routes: map[string]Route{
			"record": {RuntimeEnv: recordingRuntimeEnvironmentNames(nil)},
			"mock":   {RuntimeEnv: recordingRuntimeEnvironmentNames(nil)},
		},
	}
	root := t.TempDir()
	recordEnv, err := executionRuntimeEnvironment(fixture, "record", root)
	require.NoError(t, err)
	for name, value := range proxyValues {
		require.Equal(t, value, recordEnv[name])
	}
	require.NotContains(t, recordEnv, "UNRELATED_RECORDING_ENV")

	mockEnv, err := executionRuntimeEnvironment(fixture, "mock", root)
	require.NoError(t, err)
	for name := range proxyValues {
		require.NotContains(t, mockEnv, name)
	}
}

func TestPrivateEnvironmentDropsRecordingProxyValues(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, writePrivateEnvironment(root, map[string]string{
		"HTTP_PROXY":       "http://synthetic-http.invalid",
		"http_proxy":       "http://synthetic-http-lower.invalid",
		"ALL_PROXY":        "socks5://synthetic-all.invalid",
		"no_proxy":         ".synthetic.invalid",
		"SYNTHETIC_SECRET": "synthetic-kept",
	}))
	var persisted map[string]string
	require.NoError(t, tool.ReadJSON(filepath.Join(root, privateEnvironmentName), &persisted))
	require.Equal(t, map[string]string{"SYNTHETIC_SECRET": "synthetic-kept"}, persisted)

	emptyRoot := t.TempDir()
	require.NoError(t, writePrivateEnvironment(emptyRoot, map[string]string{"HTTPS_PROXY": "http://synthetic.invalid"}))
	_, err := os.Stat(filepath.Join(emptyRoot, privateEnvironmentName))
	require.ErrorIs(t, err, os.ErrNotExist)
}

func TestConfiguredClaudeProxyIsNotPersistedAndAmbientApplies(t *testing.T) {
	source := filepath.Join(t.TempDir(), "claude")
	require.NoError(t, os.Mkdir(source, 0o700))
	require.NoError(t, tool.WriteJSON(filepath.Join(source, "settings.json"), tool.Object{
		"env": tool.Object{"HTTPS_PROXY": "http://configured-proxy.invalid"},
	}))
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CLAUDE_CONFIG_DIR", source)
	t.Setenv("HTTPS_PROXY", "http://ambient-proxy.invalid")

	fixture, err := Prepare(PrepareOptions{
		FixtureDir: filepath.Join(t.TempDir(), "fixture"),
		Agent:      "claude",
		Case:       "history.discover-session-metadata",
	})
	require.NoError(t, err)
	env, err := RecordEnvironment(fixture)
	require.NoError(t, err)
	require.Equal(t, "http://ambient-proxy.invalid", env["HTTPS_PROXY"])

	private, err := readPrivateEnvironment(fixture.ResourceRoot)
	require.NoError(t, err)
	require.NotContains(t, private, "HTTPS_PROXY")
	_, statErr := os.Stat(filepath.Join(fixture.ResourceRoot, "runtime.selected-proxy.private.json"))
	require.ErrorIs(t, statErr, os.ErrNotExist)
	settings, err := os.ReadFile(filepath.Join(fixture.Config, "settings.json"))
	require.NoError(t, err)
	require.NotContains(t, string(settings), "http://configured-proxy.invalid")
	descriptor, err := os.ReadFile(FixturePath(fixture.dir))
	require.NoError(t, err)
	require.NotContains(t, string(descriptor), "http://ambient-proxy.invalid")
	require.NotContains(t, string(descriptor), "http://configured-proxy.invalid")
}

func TestLegacyFixtureUsesCurrentProxyAllowlistOnlyDuringRecording(t *testing.T) {
	for _, name := range recordingProxyEnvironmentNames {
		t.Setenv(name, "http://current.invalid/"+name)
	}
	t.Setenv("UNRELATED_RECORDING_ENV", "must-not-pass")
	root := t.TempDir()
	fixture := &Fixture{
		AgentType:    "antigravity",
		ResourceRoot: root,
		Routes:       map[string]Route{"record": {RuntimeEnv: []string{"SYNTHETIC_PRIVATE_VALUE"}}},
	}
	require.NoError(t, writePrivateEnvironment(root, map[string]string{
		"SYNTHETIC_PRIVATE_VALUE": "synthetic",
		"UNRELATED_RECORDING_ENV": "unlisted-private",
	}))
	stable, err := RecordEnvironment(fixture)
	require.NoError(t, err)
	overlay, err := executionRuntimeEnvironment(fixture, "record", root)
	require.NoError(t, err)
	for _, env := range []map[string]string{stable, overlay} {
		for _, name := range recordingProxyEnvironmentNames {
			require.Equal(t, "http://current.invalid/"+name, env[name])
		}
		require.Equal(t, "synthetic", env["SYNTHETIC_PRIVATE_VALUE"])
		require.NotContains(t, env, "UNRELATED_RECORDING_ENV")
	}
	for _, action := range []string{"mock", "replay"} {
		env, err := executionRuntimeEnvironment(fixture, action, root)
		require.NoError(t, err)
		for _, name := range recordingProxyEnvironmentNames {
			require.NotContains(t, env, name)
		}
	}
}

func TestRuntimeEnvironmentIgnoresPersistedProxyWhenCurrentEnvironmentAbsent(t *testing.T) {
	const absentProxy = "HTTPS_PROXY"
	t.Setenv(absentProxy, "")
	require.NoError(t, os.Unsetenv(absentProxy))

	env := map[string]string{}
	applyRuntimeEnvironment("antigravity", env, []string{absentProxy, "SYNTHETIC_PRIVATE_VALUE"}, map[string]string{
		absentProxy:               "http://stale-proxy.invalid",
		"SYNTHETIC_PRIVATE_VALUE": "from-private",
	})
	require.NotContains(t, env, absentProxy)
	require.Equal(t, "from-private", env["SYNTHETIC_PRIVATE_VALUE"])
}
