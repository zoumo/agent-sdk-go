package corpus

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestPiCaptureCredentialModelAlias(t *testing.T) {
	write := func(t *testing.T, root, name, data string) {
		t.Helper()
		path := filepath.Join(root, name)
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
		require.NoError(t, os.WriteFile(path, []byte(data), 0o600))
	}
	config := t.TempDir()
	write(t, config, "models.json", `{"providers":{"example":{"apiKey":"example","headers":{"Authorization":"private-token"}}}}`)
	const event = `{"direction":"s2c","wire":{"type":"message_end","message":{"role":"assistant","provider":"example"}}}
{"direction":"c2s","wire":{"type":"set_model","provider":"example","modelId":"test-model"}}
{"direction":"s2c","wire":{"type":"response","command":"set_model","success":true,"data":{"provider":"example","id":"test-model"}}}
{"direction":"s2c","wire":{"type":"response","command":"get_entries","success":true,"data":{"entries":[{"type":"model_change","provider":"example"},{"type":"message","message":{"role":"assistant","provider":"example"}}]}}}
{"direction":"s2c","wire":{"type":"response","command":"get_messages","success":true,"data":{"messages":[{"role":"assistant","provider":"example"}]}}}
{"direction":"s2c","wire":{"type":"response","command":"get_tree","success":true,"data":{"tree":[{"entry":{"type":"model_change","provider":"example"},"children":[{"entry":{"type":"message","message":{"role":"assistant","provider":"example"}}}]}]}}}`
	const history = `{"type":"model_change","provider":"example","modelId":"test-model"}`

	tests := []struct {
		name, path, content string
	}{
		{name: "routing metadata"},
		{name: "probe reply text", path: "remote-probe/raw/raw.jsonl", content: `{"direction":"s2c","wire":{"type":"message_end","message":{"role":"assistant","provider":"example","content":[{"type":"text","text":"example"}]}}}`},
		{name: "reply text", path: "raw/raw.jsonl", content: `{"direction":"s2c","wire":{"type":"message_end","message":{"role":"assistant","provider":"example","content":[{"type":"text","text":"example"}]}}}`},
		{name: "escaped metadata cannot mask reply text", path: "raw/raw.jsonl", content: `{"direction":"s2c","wire":{"type":"message_end","message":{"role":"assistant","provider":"ex\u0061mple","content":[{"type":"text","text":"example"}]}}}`},
		{name: "message query text", path: "raw/raw.jsonl", content: `{"direction":"s2c","wire":{"type":"response","command":"get_messages","success":true,"data":{"messages":[{"role":"assistant","provider":"example","content":[{"type":"text","text":"example"}]}]}}}`},
		{name: "entry query untyped data", path: "raw/raw.jsonl", content: `{"direction":"s2c","wire":{"type":"response","command":"get_entries","success":true,"data":{"entries":[{"type":"unknown","provider":"example"}]}}}`},
		{name: "failed tree query", path: "raw/raw.jsonl", content: `{"direction":"s2c","wire":{"type":"response","command":"get_tree","success":false,"data":{"tree":[{"entry":{"type":"model_change","provider":"example"}}]}}}`},
		{name: "model switch extra field", path: "raw/raw.jsonl", content: `{"direction":"c2s","wire":{"type":"set_model","provider":"example","modelId":"test-model","apiKey":"example"}}`},
		{name: "wrong client method", path: "raw/raw.jsonl", content: `{"direction":"c2s","wire":{"type":"prompt","provider":"example","modelId":"test-model"}}`},
		{name: "failed model switch response", path: "raw/raw.jsonl", content: `{"direction":"s2c","wire":{"type":"response","command":"set_model","success":false,"data":{"provider":"example","id":"test-model"}}}`},
		{name: "history text", path: "history/session.jsonl", content: `{"type":"message","message":{"role":"user","content":"example"}}`},
		{name: "invocation outside model flag", path: "raw/manifest.json", content: `{"native":{"args":["--mode","rpc","--system-prompt","example"]}}`},
		{name: "header credential", path: "history/session.jsonl", content: `{"type":"message","message":{"role":"assistant","provider":"private-token"}}`},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			root := t.TempDir()
			write(t, root, "raw/manifest.json", `{"native":{"args":["--model","example/test-model"]}}`)
			write(t, root, "raw/raw.jsonl", event)
			write(t, root, "remote-probe/raw/manifest.json", `{"native":{"args":["--mode","rpc","--model","example/test-model","--session","/tmp/controlled.jsonl"]}}`)
			write(t, root, "remote-probe/raw/raw.jsonl", event)
			write(t, root, "history/session.jsonl", history)
			if test.path != "" {
				write(t, root, test.path, test.content)
			}
			scan, err := ScanCaptureCredentialsWithFiles(root, "pi", FileCredentialSources{ExecutionConfig: config}, nil, nil)
			if test.path == "" {
				require.NoError(t, err)
				require.Equal(t, "pass", scan)
			} else {
				require.ErrorIs(t, err, errCaptureCredentials)
				require.Equal(t, "quarantined", scan)
			}
		})
	}
}

func TestPiCaptureCredentialPlannedModelSection(t *testing.T) {
	const plan = `{"provider":"pi","caseId":"SDK-CASE-044","driverProfile":"ordinary-resume","piAdmission":true,"cliVersion":"1.10.0","model":"example/group/test"}`
	const namedSection = `"<model>\nYou are powered by the model Test Model (id: group/test, provider: example).\n</model>"`
	const section = `"<model>\nYou are powered by the model group/test (provider: example).\n</model>"`
	const message = `{"role":"system","content":"","sections":{"model":` + section + `}}`
	const frame = `{"direction":"s2c","wire":{"type":"message_start","message":` + message + `}}`
	const ended = `{"direction":"s2c","wire":{"type":"agent_end","messages":[` + message + `]}}`
	const history = `{"type":"message","message":` + message + `}`
	const rawPath = "raw/raw.jsonl"
	const historyPath = "history/runtime/config/sessions/admission/session.jsonl"
	for _, tc := range []struct {
		name, file, data, plan string
		modelName              string
		env                    map[string]string
		pass                   bool
	}{
		{name: "native main", file: rawPath, data: frame, plan: plan, pass: true},
		{name: "named model with explicit id", file: rawPath, data: strings.Replace(frame, section, namedSection, 1), plan: plan, modelName: "Test Model", pass: true},
		{name: "untrusted display name", file: rawPath, data: strings.Replace(frame, section, namedSection, 1), plan: plan},
		{name: "name matches but route in section differs", file: rawPath, data: strings.Replace(frame, section, strings.Replace(namedSection, "id: group/test", "id: group/other", 1), 1), plan: plan, modelName: "Test Model"},
		{name: "native probe", file: "remote-probe/raw/raw.jsonl", data: ended, plan: plan, pass: true},
		{name: "saved session", file: historyPath, data: history, plan: plan, pass: true},
		{name: "no plan", file: rawPath, data: frame},
		{name: "non-admission plan", file: rawPath, data: frame, plan: strings.ReplaceAll(plan, "true", "false")},
		{name: "different case", file: rawPath, data: frame, plan: strings.ReplaceAll(plan, "044", "045")},
		{name: "different provider", file: rawPath, data: frame, plan: strings.ReplaceAll(plan, "example/", "other/")},
		{name: "different model", file: rawPath, data: frame, plan: strings.ReplaceAll(plan, "group/test", "group/other")},
		{name: "extra prefix", file: rawPath, data: strings.Replace(frame, "<model>", "extra <model>", 1), plan: plan},
		{name: "extra suffix", file: rawPath, data: strings.Replace(frame, "</model>", "</model> extra", 1), plan: plan},
		{name: "client source", file: rawPath, data: strings.Replace(frame, "s2c", "c2s", 1), plan: plan},
		{name: "unrelated event", file: rawPath, data: strings.Replace(frame, "message_start", "unknown", 1), plan: plan},
		{name: "user role", file: rawPath, data: strings.Replace(frame, "system", "user", 1), plan: plan},
		{name: "content present", file: rawPath, data: strings.Replace(frame, `"content":""`, `"content":"extra"`, 1), plan: plan},
		{name: "wrong section", file: rawPath, data: strings.Replace(frame, `"model":`, `"context":`, 1), plan: plan},
		{name: "extra plain occurrence", file: rawPath, data: frame + "\n" + `{"text":"example"}`, plan: plan},
		{name: "extra escaped occurrence", file: rawPath, data: frame + "\n" + `{"text":"ex\u0061mple"}`, plan: plan},
		{name: "escaped section cannot mask plain occurrence", file: rawPath, data: strings.Replace(frame, "example", `ex\u0061mple`, 1) + "\n" + `{"text":"example"}`, plan: plan},
		{name: "duplicate role", file: rawPath, data: strings.Replace(frame, `"role":"system"`, `"role":"user","role":"system"`, 1), plan: plan},
		{name: "case-insensitive role", file: rawPath, data: strings.Replace(frame, `"role":`, `"Role":`, 1), plan: plan},
		{name: "seed history", file: "history/seed/config/sessions/admission/session.jsonl", data: history, plan: plan},
		{name: "report", file: "report.json", data: frame, plan: plan},
		{name: "same value from environment credential", file: rawPath, data: frame, plan: plan, env: map[string]string{"SERVICE_KEY": "example"}},
		{name: "saved model section with environment key", file: historyPath, data: history, plan: plan, env: map[string]string{"SERVICE_KEY": "example"}},
		{name: "saved model section with environment token", file: historyPath, data: history, plan: plan, env: map[string]string{"SERVICE_TOKEN": "example"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, config := t.TempDir(), t.TempDir()
			name := tc.modelName
			if name == "" {
				name = "group/test"
			}
			registry := `{"providers":{"example":{"apiKey":"example","models":[{"id":"group/test","name":"` + name + `"}]}}}`
			require.NoError(t, os.WriteFile(filepath.Join(config, "models.json"), []byte(registry), 0o600))
			if tc.plan != "" {
				require.NoError(t, os.WriteFile(filepath.Join(root, "plan.json"), []byte(tc.plan), 0o600))
			}
			file := filepath.Join(root, tc.file)
			require.NoError(t, os.MkdirAll(filepath.Dir(file), 0o700))
			require.NoError(t, os.WriteFile(file, []byte(tc.data), 0o600))
			status, err := ScanCaptureCredentialsWithFiles(root, "pi", FileCredentialSources{ExecutionConfig: config}, nil, tc.env)
			if tc.pass {
				require.NoError(t, err)
				require.Equal(t, "pass", status)
			} else {
				require.ErrorIs(t, err, errCaptureCredentials)
				require.Equal(t, "quarantined", status)
			}
		})
	}
}

func TestPiCaptureCredentialSourcesAcrossStreams(t *testing.T) {
	const marker = "synthetic-pi-credential-for-test"
	for _, stream := range []string{"raw/raw.jsonl", "remote-probe/raw/raw.jsonl", "history/runtime/config/sessions/admission/session.jsonl"} {
		t.Run(stream, func(t *testing.T) {
			for _, source := range []struct {
				name, file, content string
				env                 map[string]string
			}{
				{name: "environment key", env: map[string]string{"SERVICE_KEY": marker}},
				{name: "environment token", env: map[string]string{"SERVICE_TOKEN": marker}},
				{name: "capture auth", file: "config/auth.json", content: `{"api_key":"` + marker + `"}`},
				{name: "capture credentials", file: "config/.credentials.json", content: `{"session":{"accessToken":"` + marker + `"}}`},
				{
					name: "config header environment",
					file: "config/config.toml",
					content: "model_provider = 'test'\n" +
						"[model_providers.test.env_http_headers]\nAuthorization = 'SERVICE_AUTH'\n",
					env: map[string]string{"SERVICE_AUTH": marker},
				},
			} {
				t.Run(source.name, func(t *testing.T) {
					root, config := t.TempDir(), t.TempDir()
					write := func(name, content string) {
						t.Helper()
						path := filepath.Join(root, name)
						require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
						require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
					}
					if source.file != "" {
						write(source.file, source.content)
					}
					write(stream, `{"content":"`+marker+`"}`)
					status, err := ScanCaptureCredentialsWithFiles(root, "pi", FileCredentialSources{ExecutionConfig: config}, nil, source.env)
					require.ErrorIs(t, err, errCaptureCredentials)
					require.Equal(t, "quarantined", status)
				})
			}
		})
	}
}
