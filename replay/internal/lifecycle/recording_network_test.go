package lifecycle

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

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
