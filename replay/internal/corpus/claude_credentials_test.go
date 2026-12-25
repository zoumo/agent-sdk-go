package corpus

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/internal/claudeconfig"
)

func TestScanClaudeCustomHeaders(t *testing.T) {
	const headers = "X-Demo: selected/route\r\nX-Empty: \t"
	for _, scenario := range []struct {
		name, file, headers, content string
		quarantined                  bool
	}{
		{name: "stderr", file: "stderr.log", headers: headers, content: "failed to use selected/route", quarantined: true},
		{name: "report with alternate JSON escapes", file: "driver-report.json", headers: headers, content: `{"diagnostic":"\u0073elected\/route"}`, quarantined: true},
		{name: "header names only", file: "driver-report.json", headers: headers, content: `{"diagnostic":"X-Demo and \u0058-Empty"}`},
		{name: "blank selection", file: "stderr.log", headers: "\t\r\n", content: "normal diagnostic\t\r\n"},
		{name: "absent selection", file: "driver-report.json", content: `{"diagnostic":"selected/route"}`},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			root := t.TempDir()
			env := map[string]string{}
			if scenario.headers != "" {
				env[claudeconfig.CustomHeadersEnv] = scenario.headers
			}
			require.NoError(t, os.WriteFile(filepath.Join(root, scenario.file), []byte(scenario.content), 0o600))
			status, err := ScanCaptureCredentialsWithEnvironment(root, env)
			if scenario.quarantined {
				require.ErrorIs(t, err, errCaptureCredentials)
				require.Equal(t, "quarantined", status)
				return
			}
			require.NoError(t, err)
			require.Equal(t, "pass", status)
		})
	}
}
