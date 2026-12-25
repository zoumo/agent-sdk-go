package corpus

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestScanSelectedCredentialRepresentations(t *testing.T) {
	for _, testCase := range []struct {
		name, artifact, evidence string
		environment              map[string]string
		quarantine               bool
	}{
		{name: "bare JSON numbers", artifact: "driver-report.json", evidence: `{"id":1,"version":1.2,"nested":[1,true],"status":"schema-v1"}`, environment: map[string]string{"ANTHROPIC_CUSTOM_HEADERS": "X-Flag: 1"}},
		{name: "short JSON string", artifact: "driver-report.json", evidence: `{"diagnostic":"1"}`, environment: map[string]string{"ANTHROPIC_CUSTOM_HEADERS": "X-Flag: 1"}, quarantine: true},
		{name: "escaped short JSON string", artifact: "driver-report.json", evidence: `{"diagnostic":"\u0031"}`, environment: map[string]string{"ANTHROPIC_CUSTOM_HEADERS": "X-Flag: 1"}, quarantine: true},
		{name: "short plain text", artifact: "stderr.log", evidence: "1\n", environment: map[string]string{"ANTHROPIC_CUSTOM_HEADERS": "X-Flag: 1"}, quarantine: true},
		{name: "short named header", artifact: "driver-report.json", evidence: `{"diagnostic":"echoing X-Flag: 1"}`, environment: map[string]string{"ANTHROPIC_CUSTOM_HEADERS": "X-Flag: 1\nX-Other: synthetic-long"}, quarantine: true},
		{name: "escaped environment credential", artifact: "driver-report.json", evidence: `{"other":"ordinary","diagnostic":"synthetic\u0026key\\key"}`, environment: map[string]string{"ANTHROPIC_API_KEY": `synthetic&key\key`}, quarantine: true},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			root := t.TempDir()
			require.NoError(t, os.WriteFile(filepath.Join(root, testCase.artifact), []byte(testCase.evidence), 0o600))
			status, err := ScanCaptureCredentialsWithEnvironment(root, testCase.environment)
			if testCase.quarantine {
				assert.ErrorIs(t, err, errCaptureCredentials)
				assert.Equal(t, "quarantined", status)
			} else {
				assert.NoError(t, err)
				assert.Equal(t, "pass", status)
			}
		})
	}
}
