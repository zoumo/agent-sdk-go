package opencode_test

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/client/opencode"
)

func configSource(t *testing.T) (string, string) {
	t.Helper()
	source, temp := t.TempDir(), t.TempDir()
	t.Setenv("HOME", source)
	t.Setenv("USERPROFILE", source)
	t.Setenv("TMPDIR", temp)
	t.Setenv("TMP", temp)
	t.Setenv("TEMP", temp)
	for _, name := range []string{"OPENCODE_CONFIG_DIR", "XDG_CONFIG_HOME", "XDG_DATA_HOME", "OPENCODE_CONFIG", "OPENCODE_CONFIG_CONTENT", "OPENCODE_DB"} {
		t.Setenv(name, "")
	}
	return source, temp
}

func sourceFile(t *testing.T, root, name, data string) string {
	t.Helper()
	path := filepath.Join(root, filepath.FromSlash(name))
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	require.NoError(t, os.WriteFile(path, []byte(data), 0o644))
	return path
}

func independentHome(t *testing.T) string {
	t.Helper()
	home, err := opencode.PrepareIndependentConfigHome()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, os.RemoveAll(home)) })
	return home
}

func TestPrepareIndependentConfigHome(t *testing.T) {
	source, _ := configSource(t)
	unused := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", unused)
	t.Setenv("OPENCODE_CONFIG_DIR", source)
	t.Setenv("MODEL_TOKEN", `fake"quoted\value`)
	const config = `{
	  "model":"gateway/model/x",
	  "providers":{"gateway":{
	    "package":"@ai-sdk/openai-compatible",
	    "settings":{"baseURL":"https://old.invalid/v1","apiKey":"old-token"},
	    "headers":{"X-API-Key":"old-header"},
	    "models":{"model/x":{"name":"Model", "capabilities":{"tools":true},"limit":{"context":4096}}}
	  }},
	  "plugins":["fake-plugin"],"permissions":{"*":"allow"},"mcp":{"outside":{}}
	}`
	const overlay = `{
	  /* JSONC comments and trailing commas are accepted. */
	  "providers":{"gateway":{"settings":{"baseURL":"https://explicit.invalid/v1",},},}, // overlay
	}`
	original := sourceFile(t, source, "opencode.json", config)
	sourceFile(t, source, "opencode.jsonc", overlay)
	sourceFile(t, unused, "opencode/opencode.json", "not read")
	t.Setenv("OPENCODE_CONFIG", sourceFile(t, t.TempDir(), "external.json", `{"providers":{"gateway":{"settings":{"baseURL":"https://final.invalid/v1"}}}}`))
	t.Setenv("OPENCODE_CONFIG_CONTENT", `{"providers":{"gateway":{"settings":{"apiKey":"{env:MODEL_TOKEN}"}}}}`)
	before := os.Environ()
	home := independentHome(t)
	path := filepath.Join(home, ".config", "opencode", "opencode.json")
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	require.JSONEq(t, `{"model":"gateway/model/x","providers":{"gateway":{"package":"@ai-sdk/openai-compatible","settings":{"baseURL":"https://final.invalid/v1","apiKey":"fake\"quoted\\value"},"models":{"model/x":{"name":"Model","capabilities":{"tools":true},"limit":{"context":4096}}}}}}`, string(data))
	require.Equal(t, before, os.Environ())
	after, err := os.ReadFile(original)
	require.NoError(t, err)
	require.True(t, bytes.Equal([]byte(config), after), "source config changed")
	if runtime.GOOS != "windows" {
		for _, dir := range []string{home, filepath.Join(home, ".config"), filepath.Dir(path)} {
			info, err := os.Stat(dir)
			require.NoError(t, err)
			require.Equal(t, os.FileMode(0o700), info.Mode().Perm())
		}
		info, err := os.Stat(path)
		require.NoError(t, err)
		require.Equal(t, os.FileMode(0o600), info.Mode().Perm())
	}
}

func TestIndependentConfigHomeConcurrent(t *testing.T) {
	source, _ := configSource(t)
	empty := independentHome(t)
	entries, err := os.ReadDir(empty)
	require.NoError(t, err)
	require.Empty(t, entries)
	sourceFile(t, source, ".config/opencode/opencode.json", `{"model":"openai/model"}`)
	const count = 8
	paths, failures := make([]string, count), make([]error, count)
	var pending sync.WaitGroup
	for index := range count {
		pending.Go(func() { paths[index], failures[index] = opencode.PrepareIndependentConfigHome() })
	}
	pending.Wait()
	unique := make(map[string]bool)
	for index, path := range paths {
		if path != "" {
			t.Cleanup(func() { require.NoError(t, os.RemoveAll(path)) })
		}
		require.NoError(t, failures[index])
		require.False(t, unique[path])
		unique[path] = true
	}
	require.NoError(t, os.RemoveAll(paths[0]))
	for _, path := range paths[1:] {
		require.FileExists(t, filepath.Join(path, ".config", "opencode", "opencode.json"))
	}
}

func TestIndependentConfigHomeRollback(t *testing.T) {
	for _, kind := range []string{"linked-auth", "linked-parent-directory", "non-regular-auth", "invalid-auth", "ambiguous-endpoint"} {
		t.Run(kind, func(t *testing.T) {
			source, temp := configSource(t)
			sourceFile(t, source, ".config/opencode/opencode.json", `{"model":"openai/model"}`)
			authDir := filepath.Join(source, ".local", "share", "opencode")
			switch kind {
			case "linked-auth":
				target := sourceFile(t, t.TempDir(), "auth.json", `{"openai":{"type":"api","key":"outside"}}`)
				require.NoError(t, os.MkdirAll(authDir, 0o700))
				if err := os.Symlink(target, filepath.Join(authDir, "auth.json")); err != nil {
					t.Skipf("symlink unavailable: %v", err)
				}
			case "linked-parent-directory":
				external := t.TempDir()
				sourceFile(t, external, "share/opencode/auth.json", `{"openai":{"type":"api","key":"outside"}}`)
				if err := os.Symlink(external, filepath.Join(source, ".local")); err != nil {
					t.Skipf("symlink unavailable: %v", err)
				}
			case "non-regular-auth":
				require.NoError(t, os.MkdirAll(filepath.Join(authDir, "auth.json"), 0o700))
			case "invalid-auth":
				sourceFile(t, authDir, "auth.json", "not JSON")
			case "ambiguous-endpoint":
				t.Setenv("OPENCODE_CONFIG_CONTENT", `{"providers":{"openai":{"settings":{"baseURL":"https://initial.invalid","apiKey":"fake-first"},"settings":{"baseURL":"https://other.invalid"}}}}`)
			}
			home, err := opencode.PrepareIndependentConfigHome()
			require.Error(t, err)
			require.Empty(t, home)
			entries, err := os.ReadDir(temp)
			require.NoError(t, err)
			require.Empty(t, entries)
		})
	}
}

func TestIndependentConfigHomeXDGConfig(t *testing.T) {
	configSource(t)
	root := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", root)
	sourceFile(t, root, "opencode/opencode.jsonc", `{"model":"other/model", /* ignored */ "instructions":["{file:/do-not-read}"],}`)
	home := independentHome(t)
	data, err := os.ReadFile(filepath.Join(home, ".config", "opencode", "opencode.json"))
	require.NoError(t, err)
	require.JSONEq(t, `{"model":"other/model"}`, string(data))
}
