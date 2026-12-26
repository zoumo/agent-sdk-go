package agentopencode_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent/opencode"
	"github.com/zoumo/agent-sdk-go/client/opencode"
	"github.com/zoumo/agent-sdk-go/processenv"
)

func probeLaunchConfig(t *testing.T) {
	t.Helper()
	home := os.Getenv("HOME")
	require.Equal(t, filepath.Join(home, ".config"), os.Getenv("XDG_CONFIG_HOME"))
	require.Equal(t, filepath.Join(home, ".local", "share"), os.Getenv("XDG_DATA_HOME"))
	for _, name := range []string{"OPENCODE_CONFIG_DIR", "OPENCODE_CONFIG", "OPENCODE_CONFIG_CONTENT", "OPENCODE_DB", "OPENCODE_MODEL_TEST_TOKEN", "OPENCODE_TEST_UNRELATED", "HTTPS_PROXY"} {
		require.Empty(t, os.Getenv(name), name)
	}
	var config struct {
		Model     string
		Providers map[string]struct {
			Settings struct {
				BaseURL string
				APIKey  string
			}
			Headers map[string]string
		}
	}
	configPath := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "opencode", "opencode.json")
	data, err := os.ReadFile(configPath)
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(data, &config))
	require.Equal(t, "openai/test-model", config.Model)
	provider := config.Providers["openai"]

	dataDir := filepath.Join(os.Getenv("XDG_DATA_HOME"), "opencode")
	entries, err := os.ReadDir(dataDir)
	if !os.IsNotExist(err) {
		require.NoError(t, err)
		require.Len(t, entries, 1)
		require.Equal(t, "auth.json", entries[0].Name())
	}
	key := provider.Settings.APIKey
	if len(entries) > 0 {
		authPath := filepath.Join(dataDir, "auth.json")
		keyData, err := os.ReadFile(authPath)
		require.NoError(t, err)
		info, err := os.Stat(authPath)
		require.NoError(t, err)
		if runtime.GOOS != "windows" {
			require.Equal(t, os.FileMode(0o600), info.Mode().Perm())
		}
		var keys map[string]struct{ Type, Key string }
		require.NoError(t, json.Unmarshal(keyData, &keys))
		require.Len(t, keys, 1)
		require.Equal(t, "api", keys["openai"].Type)
		require.Empty(t, key)
		key = keys["openai"].Key
	}
	endpoint := provider.Settings.BaseURL
	if endpoint == "" {
		endpoint = os.Getenv("SDK_OPENCODE_PROBE_DEFAULT")
	}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, endpoint+"/models", http.NoBody)
	require.NoError(t, err)
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	for name, value := range provider.Headers {
		req.Header.Set(name, value)
	}
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusNoContent, resp.StatusCode)
}

func TestLaunchWithIndependentConfig(t *testing.T) {
	for _, scenario := range []struct {
		name, config, overlay, db, wantAuth, wantHeader string
		noLegacy, switched, explicitDB                  bool
	}{
		{name: "legacy-only", wantAuth: "Bearer fake-legacy"},
		{name: "migrated-after-rotation", db: "opencode.db"},
		{name: "migrated-after-logout", db: "opencode-custom.db"},
		{name: "db-only", db: "opencode.db", noLegacy: true},
		{name: "external-db", explicitDB: true},
		{
			name: "explicit-auth-with-db", db: "opencode.db",
			config:   `{"settings":{"baseURL":%q,"apiKey":"{env:OPENCODE_MODEL_TEST_TOKEN}"},"headers":{"x-model-token":"explicit-header"}}`,
			wantAuth: "Bearer fake-explicit", wantHeader: "explicit-header",
		},
		{
			name: "same-endpoint", config: `{"settings":{"baseURL":%q,"apiKey":"fake-first"}}`,
			overlay: `{"settings":{"baseURL":%q}}`, wantAuth: "Bearer fake-first",
		},
		{
			name: "changed-endpoint", config: `{"settings":{"baseURL":%q,"apiKey":"fake-first"},"headers":{"x-model-token":"first-header"}}`,
			overlay: `{"settings":{"baseURL":%q}}`, switched: true,
		},
		{
			name: "changed-endpoint-with-key", config: `{"settings":{"baseURL":%q},"env":["OPENCODE_MODEL_TEST_TOKEN"]}`,
			overlay: `{"settings":{"baseURL":%q,"apiKey":"fake-next"}}`, switched: true, wantAuth: "Bearer fake-next",
		},
		{name: "declared-provider-env", config: `{"settings":{"baseURL":%q},"env":["OPENCODE_MODEL_TEST_TOKEN"]}`, wantAuth: "Bearer fake-explicit"},
		{name: "unsupported-model-route", config: `{"settings":{"baseURL":%q,"apiKey":"fake-first"},"models":{"test-model":{"settings":{"baseURL":"https://not-imported.invalid"}}}}`},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			t.Setenv("OPENCODE_MODEL_TEST_TOKEN", "fake-explicit")
			t.Setenv("OPENCODE_TEST_UNRELATED", "fake-unrelated")
			t.Setenv("HTTPS_PROXY", "http://127.0.0.1:1")
			t.Setenv("OPENCODE_CONFIG", "")
			t.Setenv("OPENCODE_CONFIG_CONTENT", "")
			t.Setenv("OPENCODE_DB", "")
			source := t.TempDir()
			t.Setenv("OPENCODE_CONFIG_DIR", source)
			dataRoot := t.TempDir()
			t.Setenv("XDG_DATA_HOME", dataRoot)
			dataDir := filepath.Join(dataRoot, "opencode")
			require.NoError(t, os.Mkdir(dataDir, 0o700))
			authPath := filepath.Join(dataDir, "auth.json")
			const auth = `{"openai":{"type":"api","key":"fake-legacy","metadata":{"unrelated":"private"}},"other":{"type":"api","key":"fake-unbound"},"anthropic":{"type":"oauth","access":"not-copied"},"https://example.invalid":{"type":"wellknown","key":"NOT_IMPORTED","token":"not-copied"}}`
			if !scenario.noLegacy {
				require.NoError(t, os.WriteFile(authPath, []byte(auth), 0o600))
			}
			const dbMarker = "synthetic DB; this must not be parsed or copied"
			var dbPath string
			if scenario.explicitDB {
				t.Setenv("OPENCODE_DB", filepath.Join(t.TempDir(), "source.sqlite"))
			} else if scenario.db != "" {
				dbPath = filepath.Join(dataDir, scenario.db)
				require.NoError(t, os.WriteFile(dbPath, []byte(dbMarker), 0o600))
			}
			type request struct{ route, path, auth, header string }
			seen := make(chan request, 3)
			modelServer := func(route string) *httptest.Server {
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					seen <- request{route, r.URL.Path, r.Header.Get("Authorization"), r.Header.Get("X-Model-Token")}
					w.WriteHeader(http.StatusNoContent)
				}))
				t.Cleanup(server.Close)
				return server
			}
			initial, final := modelServer("initial"), modelServer("final")
			initialURL := initial.URL + "/v1"
			config := `{"model":"openai/test-model"}`
			if scenario.config != "" {
				config = fmt.Sprintf(`{"model":"openai/test-model","providers":{"openai":%s}}`, fmt.Sprintf(scenario.config, initialURL))
			}
			require.NoError(t, os.WriteFile(filepath.Join(source, "opencode.json"), []byte(config), 0o600))
			if scenario.overlay != "" {
				target := initialURL
				if scenario.switched {
					target = final.URL + "/v1"
				}
				t.Setenv("OPENCODE_CONFIG_CONTENT", fmt.Sprintf(`{"providers":{"openai":%s}}`, fmt.Sprintf(scenario.overlay, target)))
			}
			home, err := opencode.PrepareIndependentConfigHome()
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, os.RemoveAll(home)) })
			bin, err := os.Executable()
			require.NoError(t, err)
			env := []string{
				"HOME=" + home, "XDG_CONFIG_HOME=" + filepath.Join(home, ".config"), "XDG_DATA_HOME=" + filepath.Join(home, ".local", "share"),
				"SDK_OPENCODE_PEER=config", "SDK_OPENCODE_PROBE_DEFAULT=" + initialURL, "GORACE=atexit_sleep_ms=0",
			}
			if runtime.GOOS == "windows" {
				env = append(env, "SYSTEMROOT="+os.Getenv("SYSTEMROOT"))
			}
			core := agentopencode.New(agentopencode.Config{Launch: &agentopencode.LaunchOptions{
				Executable: bin, Dir: t.TempDir(), Args: []string{"-test.run=^TestLaunchPeer$", "--"}, Env: processenv.Complete(env),
			}})
			t.Cleanup(func() { _ = core.Stop(t.Context()) })
			_, err = core.Start(t.Context())
			require.NoError(t, err)
			require.NoError(t, core.Stop(t.Context()))
			route := "initial"
			if scenario.switched {
				route = "final"
			}
			require.Len(t, seen, 1)
			require.Equal(t, request{route, "/v1/models", scenario.wantAuth, scenario.wantHeader}, <-seen)
			if !scenario.noLegacy {
				after, err := os.ReadFile(authPath)
				require.NoError(t, err)
				require.True(t, bytes.Equal([]byte(auth), after), "source auth changed")
			}
			if dbPath != "" {
				after, err := os.ReadFile(dbPath)
				require.NoError(t, err)
				require.Equal(t, dbMarker, string(after))
			}
		})
	}
}

func TestConnectDoesNotPrepareIndependentConfig(t *testing.T) {
	t.Setenv("OPENCODE_CONFIG_DIR", "invalid-relative-source")
	start(t)
}
