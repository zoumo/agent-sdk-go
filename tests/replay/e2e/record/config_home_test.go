package record

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/internal/testsupport/replaytest/conformance"
)

func TestRecordPreparedPiAndAntigravityConfiguration(t *testing.T) {
	for _, scenario := range []struct {
		provider, endpointVar, keyVar, request, response, checks string
		args                                                     []string
	}{
		{
			provider: "pi", endpointVar: "OPENAI_BASE_URL", keyVar: "OPENAI_API_KEY",
			args:     []string{"--mode", "rpc"},
			request:  `{"id":"1","type":"get_state"}`,
			response: `{"id":"1","type":"response","command":"get_state","success":true,"data":{"sessionId":"synthetic"}}`,
			checks: `test -f "$PI_CODING_AGENT_DIR/auth.json"
test -f "$PI_CODING_AGENT_DIR/models.json"
test "$(/bin/cat "$PI_CODING_AGENT_DIR/auth.json")" = '{"openai":{"type":"api_key","key":"private-pi-auth"}}'
test "$(/bin/cat "$PI_CODING_AGENT_DIR/models.json")" = '{"providers":{"recording":{"baseUrl":"https://pi-model.invalid","apiKey":"private-pi-model"}}}'
for name in settings.json extensions sessions; do test ! -e "$PI_CODING_AGENT_DIR/$name"; done
printf '%s' '{"openai":{"type":"api_key","key":"private-overlay-update"}}' > "$PI_CODING_AGENT_DIR/auth.json"
`,
		},
		{
			provider: "antigravity", endpointVar: "GOOGLE_GEMINI_BASE_URL", keyVar: "GEMINI_API_KEY",
			args:     []string{"acp", "--stdio"},
			request:  `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":1}}`,
			response: `{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":1,"agentCapabilities":{}}}`,
			checks:   `test ! -e "$HOME/.gemini/antigravity-cli/settings.json"` + "\n",
		},
	} {
		t.Run(scenario.provider, func(t *testing.T) {
			root := t.TempDir()
			agent, _, env := conformance.IsolatedCommands(t, root, scenario.provider)
			home := filepath.Join(root, "host-home")
			source := filepath.Join(home, ".pi", "agent")
			require.NoError(t, os.MkdirAll(source, 0o700))
			inputs := map[string]string{
				"auth.json":     `{"openai":{"type":"api_key","key":"private-pi-auth"}}`,
				"models.json":   `{"providers":{"recording":{"baseUrl":"https://pi-model.invalid","apiKey":"private-pi-model"}}}`,
				"settings.json": "private-pi-settings", "extensions/native.js": "private-pi-extension",
				"sessions/native.jsonl": "private-pi-session",
			}
			for name, content := range inputs {
				path := filepath.Join(source, name)
				require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
				require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
			}
			agySettings := filepath.Join(home, ".gemini", "antigravity-cli", "settings.json")
			require.NoError(t, os.MkdirAll(filepath.Dir(agySettings), 0o700))
			require.NoError(t, os.WriteFile(agySettings, []byte("private-agy-settings"), 0o600))
			plan := conformance.WriteConsumerPlan(t, root, "synthetic-prepared-config")
			value := conformance.ReadJSON(t, plan)
			value["agentType"] = scenario.provider
			conformance.WriteJSON(t, plan, value)
			env = append(env, "HOME="+home, "PI_CODING_AGENT_DIR="+source)
			const endpoint, key = "https://prepare-endpoint.invalid", "private-prepare-key"
			const prepareProxy, runtimeProxy = "http://prepare-proxy.invalid", "http://runtime-proxy.invalid"
			fixture := conformance.PrepareFixture(t, append(env, scenario.endpointVar+"="+endpoint,
				scenario.keyVar+"="+key, "HTTPS_PROXY="+prepareProxy), "--plan", plan)
			config := conformance.ResolvedPath(t, filepath.Join(fixture, "runtime", "routes", "record", "config"))
			require.Equal(t, filepath.Join(conformance.ResolvedPath(t, fixture), "runtime", "templates", "record", "config"), config)
			require.NoFileExists(t, filepath.Join(config, "models.json"))
			require.NoFileExists(t, filepath.Join(config, "auth.json"))
			for _, name := range []string{"auth.json", "models.json"} {
				path := filepath.Join(fixture, "runtime", "private-config", name)
				if scenario.provider == "pi" {
					require.Equal(t, inputs[name], string(conformance.ReadFile(t, path)))
					info, err := os.Stat(path)
					require.NoError(t, err)
					require.Equal(t, os.FileMode(0o600), info.Mode().Perm())
				} else {
					require.NoFileExists(t, path)
				}
			}
			script := "#!/bin/sh\nset -eu\n" +
				"test -d \"$HOME\"; test \"$HOME\" != " + conformance.ShellQuote(home) + "\n" +
				"test \"$XDG_CONFIG_HOME\" = \"$HOME/.config\"\n" +
				"test \"$" + scenario.endpointVar + "\" = " + conformance.ShellQuote(endpoint) + "\n" +
				"test \"$" + scenario.keyVar + "\" = " + conformance.ShellQuote(key) + "\n" +
				"test \"$HTTPS_PROXY\" = " + conformance.ShellQuote(runtimeProxy) + "\n" +
				scenario.checks + "IFS= read -r frame\nprintf '%s\\n' " + conformance.ShellQuote(scenario.response) + "\n"
			require.NoError(t, os.WriteFile(agent, []byte(script), 0o700))
			env = append(env, "PI_CODING_AGENT_DIR=invalid-relative-source", scenario.endpointVar+"=https://changed.invalid",
				scenario.keyVar+"=unmatched-runtime-key", "HTTPS_PROXY="+runtimeProxy)
			recordArgs := append([]string{"--cmd", agent, "--"}, scenario.args...)
			capture, record := conformance.RunAgentResult(t, env, fixture, scenario.request+"\n", "record", recordArgs...)
			require.Zero(t, capture.Code, capture.Stderr)
			require.Equal(t, "passed", record["status"])
			require.JSONEq(t, scenario.response, capture.Stdout)

			for name, content := range inputs {
				require.Equal(t, content, string(conformance.ReadFile(t, filepath.Join(source, name))))
			}
			if scenario.provider == "pi" {
				path := filepath.Join(fixture, "runtime", "private-config", "auth.json")
				require.Equal(t, inputs["auth.json"], string(conformance.ReadFile(t, path)))
			}
			require.Equal(t, "private-agy-settings", string(conformance.ReadFile(t, agySettings)))
			evidence := string(conformance.ReadFixtureEvidence(t, fixture))
			for _, secret := range []string{
				endpoint, key, prepareProxy, runtimeProxy,
				"private-pi-auth", "private-pi-model", "private-pi-settings", "private-agy-settings", "unmatched-runtime-key", "private-overlay-update",
			} {
				require.NotContains(t, evidence, secret)
			}
			require.NoError(t, os.Remove(filepath.Join(fixture, "runtime", "runtime.env.private.json")))
			mockArgs := append([]string{"--"}, scenario.args...)
			replayed, mock := conformance.RunAgentResult(t, env, fixture, scenario.request+"\n", "mock", mockArgs...)
			require.Zero(t, replayed.Code, replayed.Stderr)
			require.Equal(t, "passed", mock["status"])
			require.JSONEq(t, capture.Stdout, replayed.Stdout)
		})
	}
}
