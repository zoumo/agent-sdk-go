package record

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/internal/testsupport/replaytest/conformance"
)

func TestAgentRecordProtectsProxyCredentials(t *testing.T) {
	const proxy = "http://synthetic-user:protocol-secret@proxy.invalid:8181"
	const frameStart = `{"id":1,"proxy":"`
	const logStart = "native-before "
	escapedProxy := strings.ReplaceAll(proxy, "/", `\/`)
	ordinary := "IFS= read -r line\nprintf '%s\\n' '{\"id\":1,\"result\":true}'"
	tests := []struct {
		name        string
		script      string
		input       string
		limits      []string
		reason      string
		partialFile string
		partial     string
	}{
		{
			name: "stderr",
			script: `printf 'native-before %s' "${https_proxy%:*}" >&2
sleep 0.05
printf ':%s native-after\n' "${https_proxy##*:}" >&2
` + ordinary,
			input: conformance.RequestOne,
		},
		{
			name:   "client",
			script: "IFS= read -r line",
			input:  `{"id":1,"proxy":"http:\/\u002fsynthetic-user:protocol-secret@proxy.invalid:8181"}` + "\n",
			reason: "sensitive-data",
		},
		{
			name: "server",
			script: `IFS= read -r line
printf '{"id":1,"proxy":"%s"}\n' "$https_proxy"`,
			input:  conformance.RequestOne,
			reason: "sensitive-data",
		},
		{
			name: "unterminated-server",
			script: `IFS= read -r line
printf '{"id":1,"proxy":"%s"' "$https_proxy"`,
			input:  conformance.RequestOne,
			reason: "transport-error",
		},
		{
			name:        "frame-limit",
			script:      "IFS= read -r line",
			input:       frameStart + escapedProxy + "\"}\n",
			limits:      []string{"--max-frame-bytes", strconv.Itoa(len(frameStart) + len(escapedProxy) - 2)},
			reason:      "limit",
			partialFile: "c2s.partial.raw",
			partial:     frameStart,
		},
		{
			name:        "protocol-limit",
			script:      "IFS= read -r line",
			input:       frameStart + proxy + "\"}\n",
			limits:      []string{"--protocol-bytes", strconv.Itoa(len(frameStart) + len(proxy) - 2)},
			reason:      "limit",
			partialFile: "c2s.partial.raw",
			partial:     frameStart,
		},
		{
			name:        "stderr-limit",
			script:      "IFS= read -r line\nprintf 'native-before %s' \"$https_proxy\" >&2",
			input:       conformance.RequestOne,
			limits:      []string{"--stderr-bytes", strconv.Itoa(len(logStart) + len(proxy) - 2)},
			reason:      "limit",
			partialFile: "stderr.raw",
			partial:     logStart,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			root := t.TempDir()
			agent, _, env := conformance.IsolatedCommands(t, root, "codex")
			env = append(env, "https_proxy="+proxy)
			fixture := conformance.PrepareFixture(t, env, append([]string{"--plan", conformance.WriteConsumerPlan(t, root, "proxy-credentials")}, test.limits...)...)
			conformance.RecordConsumer(t, env, fixture, agent, conformance.RequestOne)
			before := conformance.ReadFile(t, filepath.Join(fixture, "current.json"))
			require.NoError(t, os.WriteFile(agent, []byte("#!/bin/sh\n"+test.script+"\n"), 0o700))
			recorded, result := conformance.RunAgentResult(t, env, fixture, test.input, "record", "--cmd", agent, "--", "app-server", "--listen", "stdio://")
			pkg := conformance.ResultPackageRoot(t, fixture, result)
			descriptor := conformance.ResolveFixtureReference(t, pkg, conformance.Str(result["execution"]))
			execution := filepath.Dir(descriptor)
			raw := filepath.Join(execution, "capture", "raw")
			if test.reason != "" {
				require.Equal(t, 1, recorded.Code, recorded.Stderr)
				require.Equal(t, "failed", result["status"])
				require.NotContains(t, result, "material")
				require.Empty(t, recorded.Stdout)
				require.NoDirExists(t, filepath.Join(pkg, "material"))
				require.Equal(t, before, conformance.ReadFile(t, filepath.Join(fixture, "current.json")))
				require.FileExists(t, filepath.Join(raw, "manifest.json"))
				require.NoFileExists(t, filepath.Join(raw, "s2c.partial.raw"))
				transport := conformance.ReadJSON(t, filepath.Join(raw, "transport.json"))
				require.Equal(t, "failed", transport["captureStatus"])
				require.Equal(t, test.reason, transport["reason"])
				require.FileExists(t, filepath.Join(execution, "receipts", "main.failure.json"))
				if test.reason == "sensitive-data" {
					require.Contains(t, recorded.Stderr, "native protocol contains a sensitive environment value")
				}
				if test.partialFile != "c2s.partial.raw" {
					require.NoFileExists(t, filepath.Join(raw, "c2s.partial.raw"))
				}
				if test.partialFile != "" {
					require.Equal(t, test.partial, string(conformance.ReadFile(t, filepath.Join(raw, test.partialFile))))
				}
			} else {
				require.Zero(t, recorded.Code, recorded.Stderr)
				require.Equal(t, "passed", result["status"])
				require.Equal(t, "{\"id\":1,\"result\":true}\n", recorded.Stdout)
				material := conformance.FixtureMaterialRoot(t, fixture, conformance.Obj(result["material"]))
				require.Equal(t, "native-before [REDACTED] native-after\n", string(conformance.ReadFile(t, filepath.Join(material, "raw", "stderr.raw"))))
			}
			require.NotContains(t, recorded.Stderr, proxy)
			require.NotContains(t, string(conformance.ReadAllFiles(t, fixture)), "protocol-secret")
		})
	}
}
