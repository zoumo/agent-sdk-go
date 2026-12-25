package record

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/internal/testsupport/replaytest/conformance"
)

func TestRecordQuarantinesClaudeCustomHeaders(t *testing.T) {
	const firstHeader = "X-Synthetic-Route: route-tenant-44"
	const item = "route-secret:second-89"
	const multiple = firstHeader + "\r\n X-Synthetic-Auth:\t" + item
	const escaped = `quoted-"<route>&\backslash"`
	const escapedHeaders = firstHeader + "\nX-Synthetic-Auth: " + escaped
	for _, scenario := range []struct {
		name, envKey, privateValue, diagnostic string
	}{
		{name: "api-key-control", envKey: "ANTHROPIC_API_KEY", privateValue: "synthetic-api-key-93", diagnostic: "synthetic-api-key-93"},
		{name: "full-header", envKey: "ANTHROPIC_CUSTOM_HEADERS", privateValue: firstHeader, diagnostic: firstHeader},
		{name: "full-multiline", envKey: "ANTHROPIC_CUSTOM_HEADERS", privateValue: multiple, diagnostic: multiple},
		{name: "individual-value", envKey: "ANTHROPIC_CUSTOM_HEADERS", privateValue: multiple, diagnostic: item},
		{name: "json-escaped-value", envKey: "ANTHROPIC_CUSTOM_HEADERS", privateValue: escapedHeaders, diagnostic: escaped},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			root := t.TempDir()
			agent, _, env := conformance.IsolatedCommands(t, root, "claude")
			config := filepath.Join(root, "host-config")
			conformance.WriteJSON(t, filepath.Join(config, "settings.json"), conformance.Object{
				"env": conformance.Object{
					"ANTHROPIC_BASE_URL": "https://synthetic-gateway.invalid",
					scenario.envKey:      scenario.privateValue,
				},
			})
			planPath := conformance.WriteConsumerPlan(t, root, "claude-private-credential-gate")
			plan := conformance.ReadJSON(t, planPath)
			plan["agentType"] = "claude"
			conformance.WriteJSON(t, planPath, plan)
			fixture := conformance.PrepareFixture(t, env, "--plan", planPath)
			env = append(env, "CLAUDE_CONFIG_DIR=do-not-read-host-config", scenario.envKey+"=unselected-runtime-value")
			run := func(diagnostic string) conformance.CommandResult {
				t.Helper()
				encoded, err := json.Marshal(diagnostic)
				require.NoError(t, err)
				response := `{"id":1,"result":{"diagnostic":` + string(encoded) + `}}`
				script := "#!/bin/sh\nset -eu\n" +
					"test \"$" + scenario.envKey + "\" = " + conformance.ShellQuote(scenario.privateValue) + "\n" +
					"IFS= read -r frame\nprintf '%s\\n' " + conformance.ShellQuote(response) + "\n"
				require.NoError(t, os.WriteFile(agent, []byte(script), 0o700))
				result := conformance.RunTool(t, env, root, conformance.RequestOne,
					"agent", "record", "--fixture-dir", fixture, "--cmd", agent, "--",
					"--input-format", "stream-json", "--output-format", "stream-json")
				require.JSONEq(t, response, result.Stdout)
				return result
			}
			const ordinary = "ordinary diagnostic mentions X-Synthetic-Route and X-Synthetic-Auth"
			clean := run(ordinary)
			require.Zero(t, clean.Code, clean.Stderr)
			currentPath := filepath.Join(fixture, "current.json")
			before := conformance.ReadFile(t, currentPath)
			indexPath := filepath.Join(fixture, "packages", "index.json")
			indexBefore := conformance.ReadFile(t, indexPath)
			currentID := conformance.CurrentMaterialID(t, fixture)
			materialRoot := conformance.FixtureMaterialRootByID(t, fixture, currentID)
			sealed := conformance.ReadAllFiles(t, materialRoot)

			rejected := run(scenario.diagnostic)
			after := conformance.ReadFile(t, currentPath)
			published, err := filepath.Glob(filepath.Join(fixture, "packages", "*", "material"))
			require.NoError(t, err)
			encoded, err := json.Marshal(scenario.diagnostic)
			require.NoError(t, err)
			escapedValue := string(encoded[1 : len(encoded)-1])
			t.Logf("record exit=%d, current advanced=%v, published materials=%d", rejected.Code, !bytes.Equal(before, after), len(published))
			assert.NotZero(t, rejected.Code)
			assert.Contains(t, rejected.Stderr, "capture contains selected credentials; private evidence quarantined")
			for _, representation := range []string{scenario.diagnostic, escapedValue} {
				assert.NotContains(t, rejected.Stderr, representation)
				for _, path := range published {
					assert.False(t, bytes.Contains(conformance.ReadAllFiles(t, path), []byte(representation)), "selected credential entered public material")
				}
			}
			assert.Equal(t, before, after)
			assert.Equal(t, indexBefore, conformance.ReadFile(t, indexPath))
			assert.Equal(t, []string{materialRoot}, published)
			require.True(t, bytes.Equal(sealed, conformance.ReadAllFiles(t, materialRoot)), "previous material changed")

			if scenario.name == "full-header" {
				env = append(env, "ANTHROPIC_CUSTOM_HEADERS=X-Synthetic-Auth: "+ordinary)
				replayed := conformance.RunPreparedMock(t, env, fixture, "", conformance.RequestOne)
				require.JSONEq(t, clean.Stdout, replayed.Stdout)
			}
		})
	}
}
