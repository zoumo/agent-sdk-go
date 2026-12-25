package record

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pelletier/go-toml/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/internal/testsupport/replaytest/conformance"
)

func TestOfficialRecordQuarantinesCodexDriverReport(t *testing.T) {
	const header, envKey = "X-Synthetic-Auth", "SDK_TEST_CODEX_REPORT_HEADER"
	const secret = `synthetic-<tenant>&"\path`
	for _, scenario := range []struct {
		name, source    string
		blockQuarantine bool
	}{
		{name: "inline", source: "http_headers"},
		{name: "dynamic", source: "env_http_headers"},
		{name: "quarantine-fails-closed", source: "http_headers", blockQuarantine: true},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			root := t.TempDir()
			agent, bin, env := conformance.IsolatedCommands(t, root, "codex")
			value := secret
			var peerCheck string
			if scenario.source == "env_http_headers" {
				value = envKey
				env = append(env, envKey+"="+secret)
				peerCheck = "test \"$" + envKey + "\" = " + conformance.ShellQuote(secret)
			} else {
				line, err := toml.Marshal(map[string]string{header: secret})
				require.NoError(t, err)
				peerCheck = "/usr/bin/grep -Fq -- " + conformance.ShellQuote(strings.TrimSpace(string(line))) + " \"$CODEX_HOME/config.toml\""
			}
			config, err := toml.Marshal(conformance.Object{
				"model_provider": "synthetic",
				"model_providers": conformance.Object{
					"synthetic": conformance.Object{
						"name":          "synthetic",
						"base_url":      "https://synthetic-gateway.invalid",
						scenario.source: map[string]string{header: value},
					},
				},
			})
			require.NoError(t, err)
			require.NoError(t, os.WriteFile(filepath.Join(root, "host-config", "config.toml"), config, 0o600))
			script := "#!/bin/sh\nset -eu\nif [ \"$" + "{1:-}\" = --version ]; then echo synthetic-native; exit 0; fi\n" +
				peerCheck + "\nIFS= read -r frame\nprintf '%s\\n' " + conformance.ShellQuote(`{"id":1,"result":{"diagnostic":"clean native core"}}`) + "\n"
			require.NoError(t, os.WriteFile(agent, []byte(script), 0o700))
			fixtureDir := conformance.PrepareFixture(t, env, "--agent", "codex", "--case", "conversation.follow-up")
			fixture := &preparedRecord{fixtureDir: fixtureDir, cli: agent, env: env, provider: "codex"}
			release := filepath.Join(root, "release-report")
			mode := "credential-report:" + secret
			if scenario.blockQuarantine {
				mode = "blocked-quarantine:" + mode
			}
			conformance.WriteExecutable(t, filepath.Join(bin, "agent-sdk-testify-codex"), os.Executable,
				"record-driver-substitute", mode, "--release-report", release)

			cmd := fixture.command(t, "90s")
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			require.NoError(t, cmd.Start())
			defer func() {
				if cmd.ProcessState == nil {
					_ = cmd.Process.Kill()
					_ = cmd.Wait()
				}
			}()
			journalPath := filepath.Join(fixtureDir, "official.json")
			var journal conformance.Object
			require.Eventually(t, func() bool {
				_, err := os.Stat(release + ".ready")
				return err == nil
			}, 45*time.Second, 20*time.Millisecond)
			require.NoError(t, conformance.ReadJSONFile(journalPath, &journal))
			staging := filepath.Join(fixtureDir, filepath.FromSlash(conformance.Str(journal["staging"])))
			require.NoFileExists(t, filepath.Join(staging, "report.json"), "driver report must follow clean core sealing")
			currentPath := filepath.Join(fixtureDir, "current.json")
			indexPath := filepath.Join(fixtureDir, "packages", "index.json")
			current, index := conformance.ReadFile(t, currentPath), conformance.ReadFile(t, indexPath)
			material := conformance.CurrentMaterialID(t, fixtureDir)
			require.Equal(t, material, journal["materialId"])
			core := conformance.FixtureMaterialRootByID(t, fixtureDir, material)
			frozen := codexHeaderEvidence(t, core)
			require.Contains(t, frozen[filepath.Join("raw", "raw.jsonl")], "clean native core")
			export := func(name string) map[string]string {
				t.Helper()
				output := filepath.Join(root, name)
				conformance.MustRun(t, env, root, "", "export", "--fixture-dir", fixtureDir, "--output", output)
				return codexHeaderEvidence(t, output)
			}
			before := export("export-before")
			require.Contains(t, before, filepath.Join("raw", "raw.jsonl"))
			require.NoError(t, os.WriteFile(release, nil, 0o600))
			var exit *exec.ExitError
			require.ErrorAs(t, cmd.Wait(), &exit, stderr.String())
			assert.Equal(t, 1, exit.ExitCode())

			after := export("export-after")
			assert.Equal(t, before, after)
			assert.Equal(t, frozen, codexHeaderEvidence(t, core))
			assert.Equal(t, current, conformance.ReadFile(t, currentPath))
			assert.Equal(t, index, conformance.ReadFile(t, indexPath))

			resultPath := filepath.Join(fixtureDir, filepath.FromSlash(conformance.Str(journal["target"])), "result.json")
			private := filepath.Join(filepath.Dir(staging), "quarantined")
			if scenario.blockQuarantine {
				assert.Contains(t, stderr.String(), "cleanup incomplete; journal retained")
				assert.NoFileExists(t, resultPath)
				assert.FileExists(t, journalPath)
				private = staging
			} else {
				assert.Contains(t, stderr.String(), "capture contains selected credentials; private evidence quarantined")
				assert.NoFileExists(t, journalPath)
				result := conformance.ReadJSON(t, resultPath)
				assert.Equal(t, "failed", result["status"])
				assert.Equal(t, "quarantined", result["credentialScan"])
				assert.Equal(t, true, result["publicationCommitted"])
				assert.Empty(t, result["files"])
			}
			encoded, err := json.Marshal(secret)
			require.NoError(t, err)
			escaped := string(encoded[1 : len(encoded)-1])
			public := codexHeaderEvidence(t, fixtureDir, filepath.Join(fixtureDir, "runtime"))
			t.Logf("record exit=%d, core unchanged=%t, export unchanged=%t, report in public package=%t",
				exit.ExitCode(), bytes.Equal(current, conformance.ReadFile(t, currentPath)), after[filepath.Join("raw", "raw.jsonl")] == before[filepath.Join("raw", "raw.jsonl")],
				strings.Contains(public[filepath.Join(filepath.FromSlash(conformance.Str(journal["target"])), "report.json")], escaped))
			for _, representation := range []string{secret, escaped} {
				assert.NotContains(t, stderr.String(), representation)
				for path, contents := range public {
					assert.NotContains(t, contents, representation, "private header in public fixture file %s", path)
				}
				for path, contents := range after {
					assert.NotContains(t, contents, representation, "private header in export %s", path)
				}
			}
			reportPath := filepath.Join(private, "report.json")
			if assert.FileExists(t, reportPath) {
				assert.Equal(t, secret, conformance.ReadJSON(t, reportPath)["diagnostic"])
				assert.Contains(t, string(conformance.ReadFile(t, reportPath)), escaped)
				info, err := os.Stat(private)
				require.NoError(t, err)
				assert.Zero(t, info.Mode().Perm()&0o077)
			}
		})
	}
}
