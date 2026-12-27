package record

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/internal/testsupport/replaytest/conformance"
)

const (
	preparedFileToken = "synthetic-record-initial-file-value"
	rotatedFileToken  = "synthetic-record-refreshed-file-value"
	piRefreshToken    = "synthetic-private-pi-refresh-value"
	piAPIKey          = "synthetic-private-pi-auth-key"
)

func recordingAuthFiles(t *testing.T, root, provider string, env []string) ([]string, string, string, string, []string) {
	t.Helper()
	source := filepath.Join(root, "host-config")
	config, args := "CODEX_HOME", []string{"app-server", "--listen", "stdio://"}
	initial := "{\"tokens\":{\"access_token\":\"" + preparedFileToken + "\"}}"
	rotated := "{\"tokens\":{\"access_token\":\"" + rotatedFileToken + "\"}}"
	if provider == "pi" {
		env = append(env, "PI_CODING_AGENT_DIR="+source)
		config, args = "PI_CODING_AGENT_DIR", []string{"--mode", "rpc"}
		initial = "{\"synthetic\":{\"type\":\"oauth\",\"access\":\"" + preparedFileToken + "\",\"refresh\":\"" + piRefreshToken +
			"\"},\"fallback\":{\"type\":\"api_key\",\"key\":\"" + piAPIKey + "\"}}"
		rotated = "{\"synthetic\":{\"type\":\"oauth\",\"access\":\"" + rotatedFileToken + "\"}}"
	}
	auth := filepath.Join(source, "auth.json")
	require.NoError(t, os.WriteFile(auth, []byte(initial), 0o600))
	return env, auth, initial, "test \"$(/bin/cat \"$" + config + "/auth.json\")\" = " + conformance.ShellQuote(initial) + "\n" +
		"printf '%s' " + conformance.ShellQuote(rotated) + " > \"$" + config + "/auth.json\"\n", args
}

func TestRecordQuarantinesRotatingFileCredentials(t *testing.T) {
	for _, provider := range []string{"codex", "pi"} {
		t.Run(provider, func(t *testing.T) {
			root := t.TempDir()
			agent, _, env := conformance.IsolatedCommands(t, root, provider)
			env, auth, initial, rotate, args := recordingAuthFiles(t, root, provider, env)
			planPath := conformance.WriteConsumerPlan(t, root, "synthetic-rotating-auth")
			plan := conformance.ReadJSON(t, planPath)
			plan["agentType"] = provider
			conformance.WriteJSON(t, planPath, plan)
			fixture := conformance.PrepareFixture(t, env, "--plan", planPath)
			run := func(diagnostic string) conformance.CommandResult {
				t.Helper()
				frame := "{\"id\":1,\"result\":{\"diagnostic\":\"" + diagnostic + "\"}}"
				script := "#!/bin/sh\nset -eu\nIFS= read -r frame\n" + rotate +
					"printf '%s\\n' " + conformance.ShellQuote(frame) + "\n"
				require.NoError(t, os.WriteFile(agent, []byte(script), 0o700))
				native := append([]string{"agent", "record", "--fixture-dir", fixture, "--cmd", agent, "--"}, args...)
				result := conformance.RunTool(t, env, root, conformance.RequestOne, native...)
				require.JSONEq(t, frame, result.Stdout)
				return result
			}
			clean := run("ordinary")
			require.Zero(t, clean.Code, clean.Stderr)
			currentPath := filepath.Join(fixture, "current.json")
			indexPath := filepath.Join(fixture, "packages", "index.json")
			current, index := conformance.ReadFile(t, currentPath), conformance.ReadFile(t, indexPath)
			core := conformance.FixtureMaterialRootByID(t, fixture, conformance.CurrentMaterialID(t, fixture))
			frozen := conformance.ReadAllFiles(t, core)
			before := exportClaudeCapture(t, env, fixture)

			for _, scenario := range []struct{ name, value string }{
				{"prepared", preparedFileToken},
				{"rotated", rotatedFileToken},
			} {
				t.Run(scenario.name, func(t *testing.T) {
					rejected := run(scenario.value)
					t.Logf("record exit=%d", rejected.Code)
					assert.Equal(t, 1, rejected.Code)
					assert.Contains(t, rejected.Stderr, "capture contains selected credentials; private evidence quarantined")
					assert.NotContains(t, rejected.Stderr, scenario.value)
					assert.Equal(t, current, conformance.ReadFile(t, currentPath))
					assert.Equal(t, index, conformance.ReadFile(t, indexPath))
					assert.Equal(t, frozen, conformance.ReadAllFiles(t, core))
					assert.Equal(t, before, exportClaudeCapture(t, env, fixture))
					assert.Equal(t, initial, string(conformance.ReadFile(t, auth)))
					assert.Equal(t, initial, string(conformance.ReadFile(t, filepath.Join(fixture, "runtime", "private-config", "auth.json"))))
				})
			}
		})
	}
}
