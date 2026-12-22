package record

import (
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/replay/internal/corpus"
	"github.com/zoumo/agent-sdk-go/replay/internal/lifecycle"
)

func TestLoopbackModelFailure(t *testing.T) {
	for _, provider := range []string{"codex", "pi"} {
		t.Run(provider, func(t *testing.T) {
			execution := lifecycle.Execution{Config: t.TempDir()}
			fixture, err := startModelFailureFixture(t.Context(), execution, provider)
			require.NoError(t, err)
			t.Cleanup(func() {
				require.NoError(t, fixture.close())
				require.NoFileExists(t, fixture.config)
			})
			config, err := os.ReadFile(fixture.config)
			require.NoError(t, err)
			endpoint := regexp.MustCompile(`http://127\.0\.0\.1:\d+/v1`).FindString(string(config))
			require.NotEmpty(t, endpoint)
			path, key := "/responses", "input"
			if provider == "pi" {
				path, key = "/chat/completions", "messages"
			}
			body := `{"model":"` + corpus.ModelFailureModel + `","stream":true,"` + key +
				`":[{"role":"user","content":[{"text":"` + corpus.ModelFailurePrompt + `"}]}]}`
			client := &http.Client{Transport: &http.Transport{}}
			t.Cleanup(client.CloseIdleConnections)
			post := func(path string) string {
				req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, endpoint+path, strings.NewReader(body))
				require.NoError(t, err)
				req.Header.Set("Content-Type", "application/json")
				resp, err := client.Do(req)
				require.NoError(t, err)
				defer resp.Body.Close()
				require.Equal(t, http.StatusBadRequest, resp.StatusCode)
				payload, err := io.ReadAll(resp.Body)
				require.NoError(t, err)
				return string(payload)
			}
			require.Error(t, fixture.verify())
			require.Contains(t, post(path), corpus.ModelFailureMarker)
			require.NoError(t, fixture.verify())
			require.NotContains(t, post(path), corpus.ModelFailureMarker)
			require.Error(t, fixture.verify())
		})
	}
}

func TestLoopbackEnvironmentOnlyUsesPreparedRuntime(t *testing.T) {
	root := t.TempDir()
	execution := lifecycle.Execution{
		Home: filepath.Join(root, "home"), Config: filepath.Join(root, "config"), Tmp: filepath.Join(root, "tmp"),
		RuntimeEnv: map[string]string{"PATH": "/bin", "HTTP_PROXY": "external", "OPENAI_API_KEY": "external", "HOME": "external"},
	}
	env := loopbackEnvironment(execution)
	require.Equal(t, execution.Home, env["HOME"])
	require.Equal(t, execution.Config, env["CODEX_HOME"])
	require.Equal(t, execution.Config, env["PI_CODING_AGENT_DIR"])
	require.Equal(t, "/bin", env["PATH"])
	require.NotContains(t, env, "HTTP_PROXY")
	require.NotContains(t, env, "OPENAI_API_KEY")
}
