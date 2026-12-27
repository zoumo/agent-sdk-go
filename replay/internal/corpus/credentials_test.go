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
		{name: "short header equals ordinary JSON key", artifact: "driver-report.json", evidence: `{"id":1,"nested":[{"\u0069d":2}],"diagnostic":"valid"}`, environment: map[string]string{"ANTHROPIC_CUSTOM_HEADERS": "X-Flag: id"}},
		{name: "header equals JSON boolean", artifact: "driver-report.json", evidence: "{\n\"ok\":true,\"items\":[false,null]\n}", environment: map[string]string{"ANTHROPIC_CUSTOM_HEADERS": "X-Flag: true\nX-Off: false\nX-Empty: null"}},
		{name: "four character header as string", artifact: "driver-report.json", evidence: `{"diagnostic":"true"}`, environment: map[string]string{"ANTHROPIC_CUSTOM_HEADERS": "X-Flag: true"}, quarantine: true},
		{name: "long numeric header in JSON diagnostic", artifact: "driver-report.json", evidence: `{"diagnostic":"received 123456789"}`, environment: map[string]string{"ANTHROPIC_CUSTOM_HEADERS": "Authorization: 123456789"}, quarantine: true},
		{name: "long numeric header in escaped JSON diagnostic", artifact: "driver-report.json", evidence: `{"diagnostic":"received \u003123456789"}`, environment: map[string]string{"ANTHROPIC_CUSTOM_HEADERS": "Authorization: 123456789"}, quarantine: true},
		{name: "long numeric header in plain diagnostic", artifact: "stderr.log", evidence: "received 123456789\n", environment: map[string]string{"ANTHROPIC_CUSTOM_HEADERS": "Authorization: 123456789"}, quarantine: true},
		{name: "long numeric header equals JSON number", artifact: "driver-report.json", evidence: `{"requestId":123456789,"counts":[123456789]}`, environment: map[string]string{"ANTHROPIC_CUSTOM_HEADERS": "Authorization: 123456789"}},
		{name: "long numeric header equals prefixed JSON number", artifact: "stderr.log", evidence: `[info] {"requestId":123456789,"counts":[123456789]}`, environment: map[string]string{"ANTHROPIC_CUSTOM_HEADERS": "Authorization: 123456789"}},
		{name: "named short header structured field", artifact: "driver-report.json", evidence: `{"headers":{"x-flag":"\u0069d"}}`, environment: map[string]string{"ANTHROPIC_CUSTOM_HEADERS": "X-Flag: id"}, quarantine: true},
		{name: "named short header in prefixed JSON log", artifact: "stderr.log", evidence: `[debug] received {"headers":{"X-Flag":" ab\u0063 "}}`, environment: map[string]string{"ANTHROPIC_CUSTOM_HEADERS": "X-Flag: abc"}, quarantine: true},
		{name: "ordinary prefixed JSON log", artifact: "stderr.log", evidence: `[debug] received {"\u0061bc":1,"headers":{"X-Flag":"abcd","Other":"unrelated abc"}}`, environment: map[string]string{"ANTHROPIC_CUSTOM_HEADERS": "X-Flag: abc"}},
		{name: "ordinary prefixed JSON number", artifact: "stderr.log", evidence: `[debug] received {"headers":{"X-Flag":1},"count":1}`, environment: map[string]string{"ANTHROPIC_CUSTOM_HEADERS": "X-Flag: 1"}},
		{name: "named short header prefix collision", artifact: "stderr.log", evidence: "echoing X-Flag: 10\n", environment: map[string]string{"ANTHROPIC_CUSTOM_HEADERS": "X-Flag: 1"}},
		{name: "short auth in escaped diagnostic", artifact: "driver-report.json", evidence: `{"diagnostic":"Authorization: Bearer \u0061bc"}`, environment: map[string]string{"ANTHROPIC_API_KEY": "abc"}, quarantine: true},
		{name: "short auth in log", artifact: "stderr.log", evidence: "Authorization: Bearer abc\n", environment: map[string]string{"ANTHROPIC_API_KEY": "abc"}, quarantine: true},
		{name: "short auth overlaps structured log prefix", artifact: "stderr.log", evidence: "received: x[1]\n", environment: map[string]string{"ANTHROPIC_API_KEY": "x["}, quarantine: true},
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

func TestScanCodexNamedHeaderValues(t *testing.T) {
	for _, source := range []string{"http_headers", "env_http_headers"} {
		t.Run(source, func(t *testing.T) {
			config, root := t.TempDir(), t.TempDir()
			value := "abc"
			var env map[string]string
			if source == "env_http_headers" {
				value = "SYNTHETIC_ROUTE_KEY"
				env = map[string]string{value: "abc"}
			}
			data := "model_provider = 'test'\n[model_providers.test." + source + "]\nX-Route = '" + value + "'\n"
			require.NoError(t, os.WriteFile(filepath.Join(config, "config.toml"), []byte(data), 0o600))
			path := filepath.Join(root, "report.json")
			require.NoError(t, os.WriteFile(path, []byte(`{"abc":1,"diagnostic":"unrelated abcd"}`), 0o600))
			status, err := ScanCaptureCredentialsWithFiles(root, "codex", FileCredentialSources{ExecutionConfig: config}, nil, env)
			assert.NoError(t, err)
			assert.Equal(t, "pass", status)
			require.NoError(t, os.WriteFile(path, []byte(`{"diagnostic":"echoing x-route: \u0061bc"}`), 0o600))
			status, err = ScanCaptureCredentialsWithFiles(root, "codex", FileCredentialSources{ExecutionConfig: config}, nil, env)
			assert.ErrorIs(t, err, errCaptureCredentials)
			assert.Equal(t, "quarantined", status)
		})
	}
}
