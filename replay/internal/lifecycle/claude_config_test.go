package lifecycle

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/internal/confighome"
)

func TestClaudePreparedConfigKeepsSelectedConnectionInRecordOnly(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the controlled CLI uses /bin/sh")
	}
	source := t.TempDir()
	settings := `{"model":"synthetic-model","env":{"ANTHROPIC_BASE_URL":"https://selected.invalid","ANTHROPIC_API_KEY":"selected-key","ANTHROPIC_CUSTOM_HEADERS":"X-Fake: selected-header","HTTPS_PROXY":"http://saved.invalid","HOME":"/outside","NODE_OPTIONS":"forbidden"},"hooks":{}}`
	credentials := `{"accessToken":"synthetic-private-file"}`
	require.NoError(t, os.WriteFile(filepath.Join(source, "settings.json"), []byte(settings), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(source, ".credentials.json"), []byte(credentials), 0o600))
	for name, value := range map[string]string{
		"CLAUDE_CONFIG_DIR": source, "ANTHROPIC_BASE_URL": "https://parent.invalid",
		"ANTHROPIC_API_KEY": "parent-key", "ANTHROPIC_AUTH_TOKEN": "parent-token",
		"CLAUDE_CODE_OAUTH_TOKEN": "parent-oauth", "ANTHROPIC_CUSTOM_HEADERS": "X-Fake: parent",
		"HTTPS_PROXY": "http://preparation.invalid", "NODE_OPTIONS": "forbidden-parent",
	} {
		t.Setenv(name, value)
	}
	dir := filepath.Join(t.TempDir(), "fixture")
	fixture, err := Prepare(PrepareOptions{
		FixtureDir: dir,
		Agent:      "claude",
		Case:       "history.discover-session-metadata",
	})
	require.NoError(t, err)
	require.NotEmpty(t, fixture.Routes["record"].Env["CLAUDE_CONFIG_DIR"])
	for _, action := range []string{"record", "mock"} {
		routeConfig := fixture.Routes[action].Env["CLAUDE_CONFIG_DIR"]
		require.Equal(t, filepath.Join(RouteRoot(fixture.dir, action), "config"), routeConfig)
		target, err := filepath.EvalSymlinks(routeConfig)
		require.NoError(t, err)
		require.Equal(t, filepath.Join(TemplateRoot(fixture.dir, action), "config"), target)
	}
	recordConfig := filepath.Join(TemplateRoot(fixture.dir, "record"), "config")
	visible, err := os.ReadFile(filepath.Join(recordConfig, "settings.json"))
	require.NoError(t, err)
	require.JSONEq(t, `{"model":"synthetic-model"}`, string(visible))
	require.NoFileExists(t, filepath.Join(recordConfig, ".credentials.json"))
	privateFile := filepath.Join(fixture.ResourceRoot, "private-config", ".credentials.json")
	private, err := os.ReadFile(privateFile)
	require.NoError(t, err)
	require.Equal(t, credentials, string(private))
	for _, path := range []string{privateFile, filepath.Join(fixture.ResourceRoot, privateEnvironmentName)} {
		info, err := os.Stat(path)
		require.NoError(t, err)
		require.Equal(t, os.FileMode(0o600), info.Mode().Perm())
	}
	descriptor, err := os.ReadFile(FixturePath(fixture.dir))
	require.NoError(t, err)
	for _, secret := range []string{"selected-key", "selected.invalid", "selected-header", "parent-key", "synthetic-private-file", "http://preparation.invalid", "http://saved.invalid"} {
		require.NotContains(t, string(descriptor), secret)
	}

	t.Setenv("CLAUDE_CONFIG_DIR", "would-fail-host-discovery")
	t.Setenv("ANTHROPIC_BASE_URL", "https://changed.invalid")
	t.Setenv("ANTHROPIC_API_KEY", "changed-key")
	t.Setenv("HTTPS_PROXY", "http://runtime.invalid")
	stable, err := RecordEnvironment(fixture)
	require.NoError(t, err)
	require.Equal(t, "https://selected.invalid", stable["ANTHROPIC_BASE_URL"])
	require.Equal(t, "selected-key", stable["ANTHROPIC_API_KEY"])
	require.Equal(t, "X-Fake: selected-header", stable["ANTHROPIC_CUSTOM_HEADERS"])

	agent := filepath.Join(t.TempDir(), "fake-claude")
	require.NoError(t, os.WriteFile(agent, []byte(`#!/bin/sh
printf '%s\n' "$ANTHROPIC_BASE_URL" "$ANTHROPIC_API_KEY" "$ANTHROPIC_AUTH_TOKEN" "$CLAUDE_CODE_OAUTH_TOKEN" "$ANTHROPIC_CUSTOM_HEADERS" "$NODE_OPTIONS" "$HTTPS_PROXY"
if [ -f "$CLAUDE_CONFIG_DIR/.credentials.json" ]; then
  /bin/cat "$CLAUDE_CONFIG_DIR/.credentials.json"
fi
`), 0o700))
	for _, action := range []string{"record", "mock", "verify"} {
		root := t.TempDir()
		require.NoError(t, prepareExecutionAuthentication(fixture, action, root))
		env, err := executionRuntimeEnvironment(fixture, action, root)
		require.NoError(t, err)
		cmd := exec.CommandContext(t.Context(), agent)
		cmd.Env = confighome.Entries(env)
		got, err := cmd.Output()
		require.NoError(t, err)
		if action == "record" {
			require.Equal(t, "https://selected.invalid\nselected-key\n\n\nX-Fake: selected-header\n\nhttp://runtime.invalid\n"+credentials, string(got))
			require.NoError(t, os.WriteFile(filepath.Join(root, "config", ".credentials.json"), []byte("execution-only update"), 0o600))
		} else {
			require.Equal(t, "\n\n\n\n\n\n\n", string(got))
		}
	}
	unchanged, err := os.ReadFile(privateFile)
	require.NoError(t, err)
	require.Equal(t, credentials, string(unchanged))
	original, err := os.ReadFile(filepath.Join(source, "settings.json"))
	require.NoError(t, err)
	require.Equal(t, settings, string(original))
}
