package corpus

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/internal/replay/tool"
)

func TestCaptureCredentialScanRejectsEveryForwardedProxyValueWithoutRewriting(t *testing.T) {
	const proxy = "http://synthetic-user:scan-secret@proxy.invalid:8181/?edge=a&port=b"
	content := []byte(`{"url":"http:\/\/synthetic-user:scan-secret@proxy.invalid:8181/?edge=a\u0026port=b"}` + "\n")
	root := t.TempDir()
	raw := filepath.Join(root, "raw")
	require.NoError(t, os.Mkdir(raw, 0o700))
	path := filepath.Join(raw, "raw.jsonl")
	require.NoError(t, os.WriteFile(path, content, 0o600))
	for _, name := range []string{"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "NO_PROXY", "http_proxy", "https_proxy", "all_proxy", "no_proxy"} {
		t.Run(name, func(t *testing.T) {
			status, err := ScanCaptureCredentialsWithEnvironment(root, map[string]string{name: proxy})
			require.ErrorIs(t, err, errCaptureCredentials)
			require.NotContains(t, err.Error(), proxy)
			require.Equal(t, "quarantined", status)
			actual, err := os.ReadFile(path)
			require.NoError(t, err)
			require.Equal(t, content, actual)
		})
	}
	status, err := ScanCaptureCredentialsWithPlan(root, tool.Object{}, map[string]string{"UNRELATED_PROXY": proxy})
	require.NoError(t, err)
	require.Equal(t, "pass", status)
}
