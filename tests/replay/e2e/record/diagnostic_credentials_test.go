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
		provider, input, clean string
		normal, diagnostics    []string
		args                   []string
	}{
		{
			provider: "claude",
			input:    conformance.RequestOne,
			clean:    `{"id":1,"result":{"diagnostic":"received {\"id\":1,\"headers\":{\"X-Flag\":\"idx\"}}"}}`,
			normal: []string{
				`{"id":1,"result":{"diagnostic":"id[0]"}}`,
				`{"id":1,"result":{"diagnostic":"id[1]"}}`,
				`{"id":1,"result":{"diagnostic":"id[\"id\"]"}}`,
				`{"id":1,"result":{"diagnostic":"received {\"headers\":{\"X-Flag\":[\"idx\",{\"label\":\"id\"}]}}"}}`,
			},
			diagnostics: []string{
				`{"id":1,"result":{"diagnostic":"received {\"headers\":{\"X-Flag\":\"id\"}}"}}`,
				`{"id":1,"result":{"diagnostic":"received {\"headers\":{\"X-Flag\":[\"id\"]}}"}}`,
				`{"id":1,"result":{"diagnostic":"received {\"message\":\"X-Flag: \\u0069d\"}"}}`,
			},
			args: []string{"--input-format", "stream-json", "--output-format", "stream-json"},
		},
		{
			provider: "pi",
			input:    "{\"type\":\"get_state\"}\n",
			clean:    `{"type":"message_end","message":{"role":"assistant","provider":"example"}}`,
			normal: []string{
				`{"type":"message_end","message":{"role":"assistant","provider":"ex\u0061mple"}}`,
			},
			diagnostics: []string{
				`{"type":"response","command":"get_state","success":false,"diagnostic":"ex\u0061mple"}`,
				`{"type":"message_end","message":{"role":"assistant","provider":"ex\u0061mple","diagnostic":"example"}}`,
				`{"type":"message_end","message":{"role":"assistant","provider":"ex\u0061mple","diagnostic":"ex\u0061mple"}}`,
			},
			args: []string{"--mode", "rpc"},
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
					"env": conformance.Object{"ANTHROPIC_CUSTOM_HEADERS": "X-Flag: id"},
				})
				checkConfig = "test \"$ANTHROPIC_CUSTOM_HEADERS\" = 'X-Flag: id'\n"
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

			run := func(t *testing.T, frame string) conformance.CommandResult {
				t.Helper()
				script := "#!/bin/sh\nset -eu\n" + checkConfig + "IFS= read -r frame\n" +
					"printf '%s\\n' " + conformance.ShellQuote(frame) + "\n"
				require.NoError(t, os.WriteFile(agent, []byte(script), 0o700))
				args := append([]string{"agent", "record", "--fixture-dir", fixture, "--cmd", agent, "--"}, scenario.args...)
				result := conformance.RunTool(t, env, root, scenario.input, args...)
				require.Equal(t, frame+"\n", result.Stdout)
				return result
			}

			rawPath := filepath.Join("raw", "raw.jsonl")
			requireCleanAndExport := func(t *testing.T, frame string) {
				t.Helper()
				clean := run(t, frame)
				require.Zero(t, clean.Code, clean.Stderr)
				material := conformance.FixtureMaterialRootByID(t, fixture, conformance.CurrentMaterialID(t, fixture))
				raw := exportClaudeCapture(t, env, fixture)[rawPath]
				require.Contains(t, raw, frame)
				require.Equal(t, string(conformance.ReadFile(t, filepath.Join(material, rawPath))), raw)
			}
			requireCleanAndExport(t, scenario.clean)
			for _, frame := range scenario.normal {
				t.Run("normal", func(t *testing.T) {
					requireCleanAndExport(t, frame)
				})
			}
			currentPath, indexPath := filepath.Join(fixture, "current.json"), filepath.Join(fixture, "packages", "index.json")
			current, index := conformance.ReadFile(t, currentPath), conformance.ReadFile(t, indexPath)
			materials, err := filepath.Glob(filepath.Join(fixture, "packages", "*", "material"))
			require.NoError(t, err)
			sealed := make(map[string][]byte, len(materials))
			for _, material := range materials {
				sealed[material] = conformance.ReadAllFiles(t, material)
			}
			exported := exportClaudeCapture(t, env, fixture)

			for _, diagnostic := range scenario.diagnostics {
				t.Run("quarantine", func(t *testing.T) {
					rejected := run(t, diagnostic)
					assert.Equal(t, 1, rejected.Code)
					assert.Contains(t, rejected.Stderr, "capture contains selected credentials; private evidence quarantined")
					assert.NotContains(t, rejected.Stderr, diagnostic)
					assert.Equal(t, current, conformance.ReadFile(t, currentPath))
					assert.Equal(t, index, conformance.ReadFile(t, indexPath))
					published, err := filepath.Glob(filepath.Join(fixture, "packages", "*", "material"))
					require.NoError(t, err)
					assert.Equal(t, materials, published)
					for material, content := range sealed {
						assert.Equal(t, content, conformance.ReadAllFiles(t, material))
					}
					assert.Equal(t, exported, exportClaudeCapture(t, env, fixture))
				})
			}
		})
	}
}
