package record

import (
	"bytes"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/pelletier/go-toml/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/internal/testsupport/replaytest/conformance"
)

func TestRecordQuarantinesCodexEscapedHeaders(t *testing.T) {
	const header = "X-Synthetic-Auth"
	const envKey = "SDK_TEST_CODEX_HEADER"
	for _, source := range []string{"http_headers", "env_http_headers"} {
		for _, scenario := range []struct {
			name, secret, escape string
		}{
			{name: "html", secret: "synthetic-<tenant>&", escape: `\u003c`},
			{name: "quote", secret: `synthetic-"tenant`, escape: `\"`},
			{name: "backslash", secret: `synthetic-\tenant`, escape: `\\`},
		} {
			t.Run(source+"/"+scenario.name, func(t *testing.T) {
				root := t.TempDir()
				agent, _, env := conformance.IsolatedCommands(t, root, "codex")
				value := scenario.secret
				var peerCheck string
				if source == "env_http_headers" {
					value = envKey
					env = append(env, envKey+"="+scenario.secret)
					peerCheck = "test \"$" + envKey + "\" = " + conformance.ShellQuote(scenario.secret)
				} else {
					headerLine, err := toml.Marshal(map[string]string{header: scenario.secret})
					require.NoError(t, err)
					peerCheck = "/usr/bin/grep -Fq -- " + conformance.ShellQuote(strings.TrimSpace(string(headerLine))) + " \"$CODEX_HOME/config.toml\""
				}
				config, err := toml.Marshal(conformance.Object{
					"model_provider": "synthetic",
					"model_providers": conformance.Object{
						"synthetic": conformance.Object{
							"name":     "synthetic",
							"base_url": "https://synthetic-gateway.invalid",
							source:     map[string]string{header: value},
						},
					},
				})
				require.NoError(t, err)
				require.NoError(t, os.WriteFile(filepath.Join(root, "host-config", "config.toml"), config, 0o600))
				plan := conformance.WriteConsumerPlan(t, root, "codex-escaped-header")
				fixture := conformance.PrepareFixture(t, env, "--plan", plan)
				env = append(env, "CODEX_HOME=do-not-read-host-config", envKey+"=unselected-runtime-value")

				run := func(encoded []byte) conformance.CommandResult {
					t.Helper()
					response := `{"id":1,"result":{"diagnostic":` + string(encoded) + `}}`
					script := "#!/bin/sh\nset -eu\n" + peerCheck + "\n" +
						"IFS= read -r frame\nprintf '%s\\n' " + conformance.ShellQuote(response) + "\n"
					require.NoError(t, os.WriteFile(agent, []byte(script), 0o700))
					result := conformance.RunTool(t, env, root, conformance.RequestOne,
						"agent", "record", "--fixture-dir", fixture, "--cmd", agent, "--",
						"app-server", "--listen", "stdio://")
					require.Equal(t, response+"\n", result.Stdout, "peer did not emit the exact wire frame")
					return result
				}
				export := func(name string) map[string]string {
					t.Helper()
					path := filepath.Join(root, name)
					conformance.MustRun(t, env, root, "", "export", "--fixture-dir", fixture, "--output", path)
					files := codexHeaderEvidence(t, path)
					require.Contains(t, files, filepath.Join("raw", "raw.jsonl"))
					return files
				}
				clean := run([]byte(`"ordinary diagnostic for X-Synthetic-Auth: <note> & \"quoted\" \\path"`))
				require.Zero(t, clean.Code, clean.Stderr)
				currentPath := filepath.Join(fixture, "current.json")
				indexPath := filepath.Join(fixture, "packages", "index.json")
				currentBefore := conformance.ReadFile(t, currentPath)
				indexBefore := conformance.ReadFile(t, indexPath)
				material := conformance.FixtureMaterialRootByID(t, fixture, conformance.CurrentMaterialID(t, fixture))
				sealed := conformance.ReadAllFiles(t, material)
				exportBefore := export("export-before")

				encoded, err := json.Marshal(scenario.secret)
				require.NoError(t, err)
				escaped := encoded[1 : len(encoded)-1]
				require.Contains(t, string(escaped), scenario.escape)
				require.NotContains(t, string(encoded), scenario.secret)
				rejected := run(encoded)
				currentAfter := conformance.ReadFile(t, currentPath)
				indexAfter := conformance.ReadFile(t, indexPath)
				published, err := filepath.Glob(filepath.Join(fixture, "packages", "*", "material"))
				require.NoError(t, err)
				privateDirs := []string{filepath.Join(fixture, "runtime")}
				if rejected.Code != 0 {
					execution := conformance.LatestExecution(t, fixture, "record")
					capture := filepath.Join(conformance.ExecutionPackageRoot(t, fixture, execution),
						"executions", conformance.Str(execution["executionId"]), "capture")
					if info, err := os.Lstat(capture); err == nil {
						require.True(t, info.IsDir(), "retained capture must be a directory")
						require.Zero(t, info.Mode().Perm()&0o077, "retained capture must be private")
						privateDirs = append(privateDirs, capture)
					} else {
						require.True(t, os.IsNotExist(err), "could not inspect retained capture: %v", err)
					}
				}
				evidence := codexHeaderEvidence(t, fixture, privateDirs...)
				exportAfter := export("export-after")
				encodedPublic := false
				for _, contents := range evidence {
					encodedPublic = encodedPublic || strings.Contains(contents, string(escaped))
				}
				t.Logf("record exit=%d, current advanced=%t, index changed=%t, published materials=%d, encoded value in public evidence=%t",
					rejected.Code, !bytes.Equal(currentBefore, currentAfter), !bytes.Equal(indexBefore, indexAfter), len(published), encodedPublic)

				assert.NotZero(t, rejected.Code)
				assert.Contains(t, rejected.Stderr, "capture contains selected credentials; private evidence quarantined")
				for _, representation := range []string{scenario.secret, string(escaped)} {
					assert.NotContains(t, rejected.Stderr, representation, "selected credential in stderr")
					for path, contents := range evidence {
						assert.NotContains(t, contents, representation, "selected credential in public fixture file %s", path)
					}
					for path, contents := range exportAfter {
						assert.NotContains(t, contents, representation, "selected credential in export file %s", path)
					}
				}
				assert.True(t, bytes.Equal(currentBefore, currentAfter), "current changed")
				assert.True(t, bytes.Equal(indexBefore, indexAfter), "package index changed")
				assert.Equal(t, []string{material}, published)
				assert.True(t, bytes.Equal(sealed, conformance.ReadAllFiles(t, material)), "previous material changed")
				assert.True(t, maps.Equal(exportBefore, exportAfter), "export changed")
			})
		}
	}
}

func codexHeaderEvidence(t *testing.T, root string, privateDirs ...string) map[string]string {
	t.Helper()
	files := map[string]string{}
	require.NoError(t, filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() && slices.Contains(privateDirs, path) {
			return filepath.SkipDir
		}
		if !entry.Type().IsRegular() {
			return nil
		}
		relative, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		contents, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		files[relative] = string(contents)
		return nil
	}))
	return files
}
