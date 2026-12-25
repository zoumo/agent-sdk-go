package record

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/internal/testsupport/replaytest/conformance"
)

const (
	preparedClaudeToken = "synthetic-claude-oauth-prepared"
	rotatedClaudeToken  = "synthetic-claude-oauth-rotated"
	claudeOAuthTimeout  = "90s"
)

func writeClaudeOAuthFile(t *testing.T, config string) {
	t.Helper()
	conformance.WriteJSON(t, filepath.Join(config, ".credentials.json"), conformance.Object{
		"claudeAiOauth": conformance.Object{"accessToken": preparedClaudeToken},
	})
}

func installClaudeOAuthCLI(t *testing.T, path, response string, rotate bool) {
	t.Helper()
	script := "#!/bin/sh\nset -eu\n" +
		"credential_file=\"$CLAUDE_CONFIG_DIR/.credentials.json\"\n" +
		"/usr/bin/grep -qF " + preparedClaudeToken + " \"$credential_file\"\n" +
		"if [ \"${1:-}\" = --version ]; then echo synthetic-native; exit 0; fi\n"
	if rotate {
		script += "printf '%s\\n' '{\"claudeAiOauth\":{\"accessToken\":\"" + rotatedClaudeToken + "\"}}' > \"$credential_file\"\n"
	}
	script += "IFS= read -r frame\nprintf '%s\\n' " + conformance.ShellQuote(response) + "\n"
	require.NoError(t, os.WriteFile(path, []byte(script), 0o700))
}

func exportClaudeCapture(t *testing.T, env []string, fixture string) map[string]string {
	t.Helper()
	output := filepath.Join(t.TempDir(), "recording")
	conformance.MustRun(t, env, t.TempDir(), "", "export", "--fixture-dir", fixture, "--output", output)
	files := map[string]string{}
	require.NoError(t, filepath.WalkDir(output, func(path string, entry os.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		relative, err := filepath.Rel(output, path)
		if err != nil {
			return err
		}
		files[relative] = string(conformance.ReadFile(t, path))
		return nil
	}))
	require.Contains(t, files, filepath.Join("raw", "raw.jsonl"))
	return files
}

func TestRecordDistinguishesClaudeShortHeaderFromJSONNumber(t *testing.T) {
	root := t.TempDir()
	agent, _, env := conformance.IsolatedCommands(t, root, "claude")
	conformance.WriteJSON(t, filepath.Join(root, "host-config", "settings.json"), conformance.Object{
		"env": conformance.Object{
			"ANTHROPIC_BASE_URL":       "https://synthetic-gateway.invalid",
			"ANTHROPIC_CUSTOM_HEADERS": "X-Flag: 1",
		},
	})
	planPath := conformance.WriteConsumerPlan(t, root, "claude-short-header")
	plan := conformance.ReadJSON(t, planPath)
	plan["agentType"] = "claude"
	conformance.WriteJSON(t, planPath, plan)
	fixture := conformance.PrepareFixture(t, env, "--plan", planPath)
	run := func(frame string) conformance.CommandResult {
		t.Helper()
		script := "#!/bin/sh\nset -eu\ntest \"$ANTHROPIC_CUSTOM_HEADERS\" = 'X-Flag: 1'\n" +
			"IFS= read -r frame\nprintf '%s\\n' " + conformance.ShellQuote(frame) + "\n"
		require.NoError(t, os.WriteFile(agent, []byte(script), 0o700))
		result := conformance.RunTool(t, env, root, conformance.RequestOne, "agent", "record",
			"--fixture-dir", fixture, "--cmd", agent, "--", "--input-format", "stream-json", "--output-format", "stream-json")
		require.JSONEq(t, frame, result.Stdout)
		return result
	}
	clean := run(`{"id":1,"result":{"count":1}}`)
	require.Zero(t, clean.Code, clean.Stderr)
	current := conformance.CurrentMaterialID(t, fixture)
	rejected := run(`{"id":1,"result":{"diagnostic":"1"}}`)
	assert.NotZero(t, rejected.Code)
	assert.Contains(t, rejected.Stderr, "capture contains selected credentials; private evidence quarantined")
	assert.Equal(t, current, conformance.CurrentMaterialID(t, fixture))
}

func TestRecordQuarantinesClaudeOAuthFileAcrossRotation(t *testing.T) {
	for _, scenario := range []struct{ name, token string }{
		{name: "prepared", token: preparedClaudeToken},
		{name: "rotated", token: rotatedClaudeToken},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			token := scenario.token
			root := t.TempDir()
			agent, _, env := conformance.IsolatedCommands(t, root, "claude")
			writeClaudeOAuthFile(t, filepath.Join(root, "host-config"))
			planPath := conformance.WriteConsumerPlan(t, root, "claude-oauth-file")
			plan := conformance.ReadJSON(t, planPath)
			plan["agentType"] = "claude"
			conformance.WriteJSON(t, planPath, plan)
			fixture := conformance.PrepareFixture(t, env, "--plan", planPath)
			run := func(frame string, rotate bool) conformance.CommandResult {
				t.Helper()
				installClaudeOAuthCLI(t, agent, frame, rotate)
				result := conformance.RunTool(t, env, root, conformance.RequestOne, "agent", "record",
					"--fixture-dir", fixture, "--cmd", agent, "--", "--input-format", "stream-json", "--output-format", "stream-json")
				require.JSONEq(t, frame, result.Stdout)
				return result
			}
			clean := run(`{"id":1,"result":{"diagnostic":"ordinary"}}`, false)
			require.Zero(t, clean.Code, clean.Stderr)
			current := filepath.Join(fixture, "current.json")
			index := filepath.Join(fixture, "packages", "index.json")
			currentBefore := conformance.ReadFile(t, current)
			indexBefore := conformance.ReadFile(t, index)
			materialRoot := conformance.FixtureMaterialRootByID(t, fixture, conformance.CurrentMaterialID(t, fixture))
			sealed := conformance.ReadAllFiles(t, materialRoot)
			exportBefore := exportClaudeCapture(t, env, fixture)

			rejected := run(`{"id":1,"result":{"diagnostic":"`+token+`"}}`, true)
			assert.NotZero(t, rejected.Code)
			assert.Contains(t, rejected.Stderr, "capture contains selected credentials; private evidence quarantined")
			assert.NotContains(t, rejected.Stderr, token)
			assert.Equal(t, currentBefore, conformance.ReadFile(t, current))
			assert.Equal(t, indexBefore, conformance.ReadFile(t, index))
			assert.Equal(t, sealed, conformance.ReadAllFiles(t, materialRoot))
			exported := exportClaudeCapture(t, env, fixture)
			assert.Equal(t, exportBefore, exported)
			for path, contents := range exported {
				assert.NotContains(t, contents, token, "selected OAuth token entered %s", path)
			}
		})
	}
}

func TestOfficialRecordQuarantinesClaudeOAuthFile(t *testing.T) {
	for _, scenario := range []struct {
		name, driver, native string
		duringCapture        bool
	}{
		{name: "native-capture", native: `{"id":1,"result":{"diagnostic":"` + rotatedClaudeToken + `"}}`, duringCapture: true},
		{name: "driver-report-prepared", driver: preparedClaudeToken, native: `{"id":1,"result":{}}`},
		{name: "driver-report-rotated", driver: rotatedClaudeToken, native: `{"id":1,"result":{}}`},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			fixture := recordProcessWithConfig(t, "claude", "passed", "", func(config string) {
				writeClaudeOAuthFile(t, config)
			})
			installClaudeOAuthCLI(t, fixture.cli, `{"id":1,"result":{"diagnostic":"clean"}}`, false)
			output, err := fixture.command(t, claudeOAuthTimeout).CombinedOutput()
			require.NoError(t, err, "%s", output)
			current := filepath.Join(fixture.fixtureDir, "current.json")
			index := filepath.Join(fixture.fixtureDir, "packages", "index.json")
			currentBefore := conformance.ReadFile(t, current)
			indexBefore := conformance.ReadFile(t, index)
			exportBefore := exportClaudeCapture(t, fixture.env, fixture.fixtureDir)
			if !scenario.duringCapture {
				driver := filepath.Join(fixture.bin, "agent-sdk-testify-claude")
				conformance.WriteExecutable(t, driver, os.Executable, "record-driver-substitute", "credential-report:"+scenario.driver)
			}
			installClaudeOAuthCLI(t, fixture.cli, scenario.native, true)
			output, err = fixture.command(t, claudeOAuthTimeout).CombinedOutput()
			assert.Error(t, err)
			assert.NotContains(t, string(output), preparedClaudeToken)
			assert.NotContains(t, string(output), rotatedClaudeToken)
			exported := exportClaudeCapture(t, fixture.env, fixture.fixtureDir)
			if scenario.duringCapture {
				assert.Equal(t, currentBefore, conformance.ReadFile(t, current))
				assert.Equal(t, indexBefore, conformance.ReadFile(t, index))
				assert.Equal(t, exportBefore, exported)
				logs, err := filepath.Glob(filepath.Join(fixture.fixtureDir, "packages", "*", "record", "*", "stderr.log"))
				require.NoError(t, err)
				var stderr bytes.Buffer
				for _, log := range logs {
					stderr.Write(conformance.ReadFile(t, log))
				}
				assert.Contains(t, stderr.String(), "capture contains selected credentials; private evidence quarantined")
				assert.NotContains(t, stderr.String(), rotatedClaudeToken)
			} else {
				assert.Contains(t, string(output), "capture contains selected credentials; private evidence quarantined")
				packageDir := filepath.Dir(fixture.recordRoot(t))
				published := conformance.ReadAllFiles(t, packageDir)
				assert.False(t, bytes.Contains(published, []byte(preparedClaudeToken)), "prepared token entered official evidence")
				assert.False(t, bytes.Contains(published, []byte(rotatedClaudeToken)), "rotated token entered official evidence")
				quarantined, err := filepath.Glob(filepath.Join(fixture.fixtureDir, "runtime", "official", "*", "quarantined", "report.json"))
				require.NoError(t, err)
				require.Len(t, quarantined, 1)
				assert.Equal(t, scenario.driver, conformance.ReadJSON(t, quarantined[0])["diagnostic"])
			}
			for path, contents := range exported {
				assert.NotContains(t, contents, preparedClaudeToken, "prepared token entered %s", path)
				assert.NotContains(t, contents, rotatedClaudeToken, "rotated token entered %s", path)
			}
			scratch, err := filepath.Glob(filepath.Join(fixture.fixtureDir, "runtime", "official", "*", "claude-credentials"))
			require.NoError(t, err)
			assert.Empty(t, scratch)
		})
	}
}
