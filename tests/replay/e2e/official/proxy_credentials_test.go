package official

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/internal/testsupport/replaytest/conformance"
)

func TestOfficialRecordProtectsProxyCredentials(t *testing.T) {
	const proxy = "http://synthetic-user:{{PASSWORD_b9tp7oky}}@proxy.invalid:8181"
	for _, mode := range []string{"driver-logs", "raw-rejected", "report-rejected"} {
		t.Run(mode, func(t *testing.T) {
			agent, drivers, env := conformance.IsolatedCommands(t, t.TempDir(), "codex")
			env = append(env, "HTTPS_PROXY="+proxy)
			driverMode := "passed"
			if mode == "report-rejected" {
				driverMode = "proxy-leak"
			}
			conformance.SetControlledOfficialDriver(t, drivers, driverMode)
			driver := filepath.Join(drivers, "agent-sdk-testify-codex")
			control := filepath.Join(drivers, "controlled-driver")
			require.NoError(t, os.Rename(driver, control))
			script := `#!/bin/sh
printf 'driver-out %s' "${HTTPS_PROXY%:*}"
printf 'driver-err %s' "${HTTPS_PROXY%:*}" >&2
sleep 0.05
printf ':%s tail\n' "${HTTPS_PROXY##*:}"
printf ':%s tail\n' "${HTTPS_PROXY##*:}" >&2
exec ` + conformance.ShellQuote(control) + ` "$@"
`
			require.NoError(t, os.WriteFile(driver, []byte(script), 0o700))
			if mode == "raw-rejected" {
				require.NoError(t, os.WriteFile(agent, []byte(`#!/bin/sh
if [ "$1" = --version ]; then
  printf 'proxy-test 1.0\n'
  exit 0
fi
IFS= read -r line
printf '{"id":1,"proxy":"%s"}\n' "$HTTPS_PROXY"
`), 0o700))
			}
			fixture := conformance.PrepareFixture(t, env, "--agent", "codex", "--case", "conversation.follow-up", "--model", "synthetic-model")
			before := conformance.ReadFile(t, filepath.Join(fixture, "current.json"))
			recorded := conformance.RunTool(t, env, t.TempDir(), "", "official", "record", "--fixture-dir", fixture, "--cmd", agent, "--", "app-server", "--listen", "stdio://")
			execution := conformance.LatestExecution(t, fixture, "record")
			materialID := conformance.Str(conformance.Obj(execution["artifact"])["id"])
			pkg := filepath.Join(fixture, "packages", materialID)
			results, err := filepath.Glob(filepath.Join(pkg, "record", "*", "result.json"))
			require.NoError(t, err)
			require.Len(t, results, 1, recorded.Stderr)
			official := conformance.ReadJSON(t, results[0])
			recordRoot := filepath.Dir(results[0])
			require.Equal(t, "driver-out [REDACTED] tail\n", string(conformance.ReadFile(t, filepath.Join(recordRoot, "stdout.log"))))
			stderr := string(conformance.ReadFile(t, filepath.Join(recordRoot, "stderr.log")))
			require.Contains(t, stderr, "driver-err [REDACTED] tail\n")
			switch mode {
			case "driver-logs":
				require.Zero(t, recorded.Code, recorded.Stderr)
				require.Equal(t, "passed", official["status"])
				require.Equal(t, "pass", official["credentialScan"])
			case "raw-rejected":
				require.NotZero(t, recorded.Code, recorded.Stderr)
				require.Equal(t, "failed", official["status"])
				require.Equal(t, false, official["publicationCommitted"])
				require.Equal(t, before, conformance.ReadFile(t, filepath.Join(fixture, "current.json")))
				require.Contains(t, stderr, "native protocol contains a sensitive environment value")
				rejected := conformance.RunTool(t, env, t.TempDir(), "", "prepare", "--recording", filepath.Join(pkg, "material"), "--fixture-dir", filepath.Join(t.TempDir(), "rejected"))
				require.NotZero(t, rejected.Code)
			case "report-rejected":
				require.NotZero(t, recorded.Code, recorded.Stderr)
				require.Equal(t, "failed", official["status"])
				require.Equal(t, "quarantined", official["credentialScan"])
				require.Contains(t, recorded.Stderr, "official driver output contains a sensitive environment value")
				require.NoFileExists(t, filepath.Join(recordRoot, "report.json"))
				require.NoFileExists(t, filepath.Join(recordRoot, "driver-result.json"))
				require.NoFileExists(t, filepath.Join(recordRoot, "diagnostics", "unsafe.json"))
				require.FileExists(t, filepath.Join(recordRoot, "diagnostics", "safe.json"))
				conformance.SetControlledOfficialDriver(t, drivers, "local")
				admission := conformance.NewSyntheticCorpus(t)
				index := conformance.ReadFile(t, admission.Index)
				verified := conformance.RunTool(t, env, t.TempDir(), "", "official", "verify", "--fixture-dir", fixture, "--index", admission.Index, "--behavior", admission.BehaviorDir, "--archive", admission.Archive)
				require.NotZero(t, verified.Code)
				require.Equal(t, index, conformance.ReadFile(t, admission.Index))
			}
			require.NotContains(t, recorded.Stderr, proxy)
			require.NotContains(t, string(conformance.ReadAllFiles(t, fixture)), proxy)
		})
	}
}
