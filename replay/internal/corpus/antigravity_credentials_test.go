package corpus

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/internal/replay/tool"
)

func writeOfficialLoginEvidence(t *testing.T, root, name, content string) {
	t.Helper()
	path := filepath.Join(root, filepath.FromSlash(name))
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
}

func TestOfficialLoginScanRejectsUnknownOAuthAccountAndTokenValues(t *testing.T) {
	plan := tool.Object{
		"provider": "antigravity", "caseId": "SDK-CASE-044", "driverProfile": "ordinary-resume",
		"model": "gemini-helium", "authMode": AntigravityAuthOfficialLogin,
	}
	for _, testCase := range []struct {
		name, file, content string
	}{
		{
			name:    "OAuth result fields",
			file:    "raw/raw.jsonl",
			content: `{"ordinal":1,"direction":"s2c","channel":"protocol","epoch":1,"elapsedMs":1,"wire":{"jsonrpc":"2.0","id":1,"result":{"email":"synthetic@example.invalid","token":"synthetic-token-value"}}}` + "\n",
		},
		{
			name:    "OAuth error data",
			file:    "raw/raw.jsonl",
			content: `{"ordinal":1,"direction":"s2c","channel":"protocol","epoch":1,"elapsedMs":1,"wire":{"jsonrpc":"2.0","id":1,"error":{"code":-32603,"message":"authentication failed","data":{"refresh_token":"synthetic-refresh-value"}}}}` + "\n",
		},
		{
			name:    "OAuth error text",
			file:    "raw/raw.jsonl",
			content: `{"ordinal":1,"direction":"s2c","channel":"protocol","epoch":1,"elapsedMs":1,"wire":{"jsonrpc":"2.0","id":1,"error":{"code":-32603,"message":"login synthetic@example.invalid failed with access_token=synthetic-token-value"}}}` + "\n",
		},
		{
			name:    "ACP result message",
			file:    "raw/raw.jsonl",
			content: `{"ordinal":1,"direction":"s2c","channel":"protocol","epoch":1,"elapsedMs":1,"wire":{"jsonrpc":"2.0","id":1,"result":{"text":"account synthetic@example.invalid access_token=synthetic-token-value"}}}` + "\n",
		},
		{
			name: "ACP result token without a known secret",
			file: "raw/raw.jsonl",
			content: `{"ordinal":1,"direction":"s2c","channel":"protocol","epoch":1,"elapsedMs":1,"wire":{"jsonrpc":"2.0","id":1,"result":{"text":"` +
				"access_" + "token=" + "synthetic-" + "oauth-" + "value-7f3a" +
				`"}}}` + "\n",
		},
		{
			name:    "ACP diagnostic",
			file:    "raw/stderr.raw",
			content: "account synthetic@example.invalid refresh_token=synthetic-token-value\n",
		},
		{
			name:    "driver report error",
			file:    "record-report.json",
			content: `{"status":"failed","error":{"message":"Bearer synthetic-token-value for synthetic@example.invalid"}}` + "\n",
		},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			root := t.TempDir()
			writeOfficialLoginEvidence(t, root, testCase.file, testCase.content)
			status, err := ScanCaptureCredentialsWithPlan(root, plan, map[string]string{"HOME": "/isolated/home"})
			require.Equal(t, "quarantined", status)
			require.ErrorIs(t, err, errCaptureCredentials)
		})
	}
}

func TestOfficialLoginScanKeepsItsRulesScopedToThatModeAndProtocolData(t *testing.T) {
	content := `{"ordinal":1,"direction":"s2c","channel":"protocol","epoch":1,"elapsedMs":1,"wire":{"jsonrpc":"2.0","id":1,"result":{"text":"The email and token labels are ordinary task text.","usage":{"inputTokens":12,"outputTokens":4}}}}` + "\n"
	for _, testCase := range []struct {
		name string
		plan tool.Object
	}{
		{
			name: "API-key mode",
			plan: tool.Object{"provider": "antigravity", "caseId": "SDK-CASE-044", "driverProfile": "ordinary-resume", "model": "gemini-helium"},
		},
		{
			name: "ordinary protocol text and token counters",
			plan: tool.Object{"provider": "antigravity", "caseId": "SDK-CASE-044", "driverProfile": "ordinary-resume", "model": "gemini-helium", "authMode": AntigravityAuthOfficialLogin},
		},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			root := t.TempDir()
			writeOfficialLoginEvidence(t, root, "raw/raw.jsonl", content)
			status, err := ScanCaptureCredentialsWithPlan(root, testCase.plan, map[string]string{"HOME": "/isolated/home"})
			require.NoError(t, err)
			require.Equal(t, "pass", status)
		})
	}
}

func TestOfficialLoginScanReadsNestedAndDecodedProtocolEvidence(t *testing.T) {
	official := tool.Object{
		"provider": "antigravity", "caseId": "SDK-CASE-044", "driverProfile": "ordinary-resume",
		"model": "gemini-helium", "authMode": AntigravityAuthOfficialLogin,
	}
	apiKey := tool.Object{
		"provider": "antigravity", "caseId": "SDK-CASE-044", "driverProfile": "ordinary-resume",
		"model": "gemini-helium",
	}
	for _, testCase := range []struct {
		name, file, content string
	}{
		{
			name:    "session update fields",
			file:    "raw/raw.jsonl",
			content: `{"wire":{"jsonrpc":"2.0","method":"session/update","params":{"update":{"content":[{"type":"text","text":"visible"}],"token":"synthetic-oauth-value"}}}}` + "\n",
		},
		{
			name:    "escaped account in notification text",
			file:    "raw/raw.jsonl",
			content: `{"wire":{"jsonrpc":"2.0","method":"session/update","params":{"update":{"content":[{"type":"text","text":"provider said {\"\\u0065mail\":\"not-an-email\"}"}]}}}}` + "\n",
		},
		{
			name:    "embedded token in message body",
			file:    "raw/raw.jsonl",
			content: `{"wire":{"jsonrpc":"2.0","method":"session/update","params":{"update":{"content":[{"type":"text","text":"payload {\"\\u0072efresh_token\":\"x\"}"}]}}}}` + "\n",
		},
		{
			name:    "unicode-decoded structured field",
			file:    "raw/raw.jsonl",
			content: `{"wire":{"jsonrpc":"2.0","id":1,"result":{"\u0074oken":"synthetic-oauth-value"}}}` + "\n",
		},
		{
			name:    "mixed stderr diagnostic",
			file:    "raw/stderr.raw",
			content: "provider diagnostic: {\"access_token\":\"synthetic-oauth-value\"} complete\n",
		},
		{
			name:    "report gap message",
			file:    "report.json",
			content: `{"status":"failed","gaps":[{"message":"provider returned {\"id_token\":\"synthetic-oauth-value\"}"}]}` + "\n",
		},
		{
			name:    "report error data",
			file:    "report.json",
			content: `{"status":"failed","error":{"data":{"\u0065mail":"synthetic@example.invalid"}}}` + "\n",
		},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			root := t.TempDir()
			writeOfficialLoginEvidence(t, root, testCase.file, testCase.content)
			status, err := ScanCaptureCredentialsWithPlan(root, official, map[string]string{"HOME": "/isolated/home"})
			require.Equal(t, "quarantined", status)
			require.ErrorIs(t, err, errCaptureCredentials)

			apiKeyRoot := t.TempDir()
			writeOfficialLoginEvidence(t, apiKeyRoot, testCase.file, testCase.content)
			status, err = ScanCaptureCredentialsWithPlan(apiKeyRoot, apiKey, map[string]string{"HOME": "/isolated/home"})
			require.NoError(t, err)
			require.Equal(t, "pass", status)
		})
	}
}

func TestOfficialLoginScanDoesNotTreatCountersOrOrdinaryNestedTextAsCredentials(t *testing.T) {
	plan := tool.Object{
		"provider": "antigravity", "caseId": "SDK-CASE-044", "driverProfile": "ordinary-resume",
		"model": "gemini-helium", "authMode": AntigravityAuthOfficialLogin,
	}
	for _, testCase := range []struct {
		name, file, content string
	}{
		{
			name:    "protocol usage counters",
			file:    "raw/raw.jsonl",
			content: `{"wire":{"jsonrpc":"2.0","id":1,"result":{"usage":{"inputTokens":12,"outputTokens":4}}}}` + "\n",
		},
		{
			name:    "ordinary decoded JSON text",
			file:    "raw/raw.jsonl",
			content: `{"wire":{"jsonrpc":"2.0","method":"session/update","params":{"text":"notes {\"email_label\":\"ordinary task text\",\"token_limit\":12}"}}}` + "\n",
		},
		{
			name:    "diagnostic counters",
			file:    "raw/stderr.raw",
			content: "request diagnostic: {\"inputTokens\":12,\"outputTokens\":4}\n",
		},
		{
			name:    "report counters",
			file:    "report.json",
			content: `{"status":"passed","gaps":[{"message":"token usage: {\"inputTokens\":12,\"outputTokens\":4}"}]}` + "\n",
		},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			root := t.TempDir()
			writeOfficialLoginEvidence(t, root, testCase.file, testCase.content)
			status, err := ScanCaptureCredentialsWithPlan(root, plan, map[string]string{"HOME": "/isolated/home"})
			require.NoError(t, err)
			require.Equal(t, "pass", status)
		})
	}
}
