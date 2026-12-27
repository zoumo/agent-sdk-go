package record

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/internal/testsupport/replaytest/conformance"
)

func TestRecordQuarantinesEncodedCredentialDiagnostics(t *testing.T) {
	for _, scenario := range []struct {
		provider, input, clean, diagnostic string
		args                               []string
	}{
		{
			provider:   "claude",
			input:      conformance.RequestOne,
			clean:      `{"id":1,"result":{"diagnostic":"received {\"abc\":1,\"headers\":{\"X-Flag\":\"abcd\"}}"}}`,
			diagnostic: `{"id":1,"result":{"diagnostic":"received {\"headers\":{\"X-Flag\":\"abc\"}}"}}`,
			args:       []string{"--input-format", "stream-json", "--output-format", "stream-json"},
		},
		{
			provider:   "pi",
			input:      "{\"type\":\"get_state\"}\n",
			clean:      `{"type":"message_end","message":{"role":"assistant","provider":"example"}}`,
			diagnostic: `{"type":"response","command":"get_state","success":false,"diagnostic":"ex\u0061mple"}`,
			args:       []string{"--mode", "rpc"},
		},
	} {
		t.Run(scenario.provider, func(t *testing.T) {
			root := t.TempDir()
			agent, _, env := conformance.IsolatedCommands(t, root, scenario.provider)
			config := filepath.Join(root, "host-config")
			var checkConfig string
			switch scenario.provider {
			case "claude":
				conformance.WriteJSON(t, filepath.Join(config, "settings.json"), conformance.Object{
					"env": conformance.Object{"ANTHROPIC_CUSTOM_HEADERS": "X-Flag: abc"},
				})
				checkConfig = "test \"$ANTHROPIC_CUSTOM_HEADERS\" = 'X-Flag: abc'\n"
			case "pi":
				env = append(env, "PI_CODING_AGENT_DIR="+config)
				models := `{"providers":{"example":{"apiKey":"example"}}}`
				require.NoError(t, os.WriteFile(filepath.Join(config, "models.json"), []byte(models), 0o600))
				checkConfig = "/usr/bin/grep -Eq '\"apiKey\"[[:space:]]*:[[:space:]]*\"example\"' \"$PI_CODING_AGENT_DIR/models.json\"\n"
			}
			planPath := conformance.WriteConsumerPlan(t, root, "encoded-credential-diagnostic")
			plan := conformance.ReadJSON(t, planPath)
			plan["agentType"] = scenario.provider
			conformance.WriteJSON(t, planPath, plan)
			fixture := conformance.PrepareFixture(t, env, "--plan", planPath)

			run := func(frame string) conformance.CommandResult {
				t.Helper()
				script := "#!/bin/sh\nset -eu\n" + checkConfig + "IFS= read -r frame\n" +
					"printf '%s\\n' " + conformance.ShellQuote(frame) + "\n"
				require.NoError(t, os.WriteFile(agent, []byte(script), 0o700))
				args := append([]string{"agent", "record", "--fixture-dir", fixture, "--cmd", agent, "--"}, scenario.args...)
				result := conformance.RunTool(t, env, root, scenario.input, args...)
				require.Equal(t, frame+"\n", result.Stdout)
				return result
			}

			clean := run(scenario.clean)
			require.Zero(t, clean.Code, clean.Stderr)
			currentPath, indexPath := filepath.Join(fixture, "current.json"), filepath.Join(fixture, "packages", "index.json")
			current, index := conformance.ReadFile(t, currentPath), conformance.ReadFile(t, indexPath)
			material := conformance.FixtureMaterialRootByID(t, fixture, conformance.CurrentMaterialID(t, fixture))
			sealed := conformance.ReadAllFiles(t, material)
			rawPath := filepath.Join("raw", "raw.jsonl")
			exported := exportClaudeCapture(t, env, fixture)
			require.Contains(t, exported[rawPath], scenario.clean)
			require.Equal(t, string(conformance.ReadFile(t, filepath.Join(material, rawPath))), exported[rawPath])

			rejected := run(scenario.diagnostic)
			assert.Equal(t, 1, rejected.Code)
			assert.Contains(t, rejected.Stderr, "capture contains selected credentials; private evidence quarantined")
			assert.NotContains(t, rejected.Stderr, scenario.diagnostic)
			assert.Equal(t, current, conformance.ReadFile(t, currentPath))
			assert.Equal(t, index, conformance.ReadFile(t, indexPath))
			assert.Equal(t, sealed, conformance.ReadAllFiles(t, material))
			published, err := filepath.Glob(filepath.Join(fixture, "packages", "*", "material"))
			require.NoError(t, err)
			assert.Equal(t, []string{material}, published)
			assert.Equal(t, exported, exportClaudeCapture(t, env, fixture))
		})
	}
}
