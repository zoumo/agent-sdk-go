package corpus

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/zoumo/agent-sdk-go/internal/claudeconfig"
	"github.com/zoumo/agent-sdk-go/internal/codexconfig"
	"github.com/zoumo/agent-sdk-go/internal/replay/tool"
)

// The scan describes this capture only. It never sanitizes or rewrites evidence.
func ScanCaptureCredentials(root string) (string, error) {
	var env map[string]string
	if err := tool.ReadJSON(filepath.Join(root, "native.env.private.json"), &env); err != nil {
		return "unavailable", err
	}
	return ScanCaptureCredentialsWithEnvironment(root, env)
}

// ScanCaptureCredentialsWithEnvironment is for prepared actions whose selected
// environment is already represented by a descriptor and must not be copied
// into material as a private native.env file.
func ScanCaptureCredentialsWithEnvironment(root string, env map[string]string) (string, error) {
	var plan tool.Object
	if err := tool.ReadJSON(filepath.Join(root, "plan.json"), &plan); err != nil && !os.IsNotExist(err) {
		return "unavailable", err
	}
	config := filepath.Join(root, "config")
	return scanCaptureCredentials(root, config, config, env, nil, nil, nil, plan, false)
}

// ScanCaptureCredentialsWithPlan applies plan-specific evidence rules before
// package publication, when the plan is still held by the recording caller.
func ScanCaptureCredentialsWithPlan(root string, plan tool.Object, env map[string]string) (string, error) {
	config := filepath.Join(root, "config")
	return scanCaptureCredentials(root, config, config, env, nil, nil, nil, plan, false)
}

func ScanCodexCaptureCredentials(root, config, privateConfig string, env map[string]string) (string, error) {
	secrets, err := codexconfig.PrivateCredentialValues(privateConfig)
	if err != nil {
		return "unavailable", err
	}
	return scanCaptureCredentials(root, config, privateConfig, env, secrets, nil, nil, nil, false)
}

// ScanPiCaptureCredentials also checks saved session history for credentials
// and includes the isolated Pi auth and model stores as credential sources.
func ScanPiCaptureCredentials(root, config string, env map[string]string) (string, error) {
	var secrets []string
	var modelAliases []string
	appendSecret := func(value any) {
		if text := tool.Str(value); text != "" {
			secrets = append(secrets, text)
		}
	}
	var auth tool.Object
	if err := tool.ReadJSON(filepath.Join(config, "auth.json"), &auth); err == nil {
		for _, value := range auth {
			credential := tool.Obj(value)
			for _, key := range []string{"key", "access", "refresh"} {
				appendSecret(credential[key])
			}
		}
	} else if !os.IsNotExist(err) {
		return "unavailable", err
	}
	var models tool.Object
	if err := tool.ReadJSON(filepath.Join(config, "models.json"), &models); err == nil {
		addModelCredentials := func(settings tool.Object) {
			appendSecret(settings["apiKey"])
			for _, value := range tool.Obj(settings["headers"]) {
				appendSecret(value)
			}
		}
		for name, value := range tool.Obj(models["providers"]) {
			provider := tool.Obj(value)
			if name != "" && tool.Str(provider["apiKey"]) == name {
				// Some model routes use the provider name as the API key. The
				// name also appears in Pi's typed routing metadata.
				modelAliases = append(modelAliases, name)
				for _, header := range tool.Obj(provider["headers"]) {
					appendSecret(header)
				}
			} else {
				addModelCredentials(provider)
			}
			for _, model := range tool.Array(provider["models"]) {
				addModelCredentials(tool.Obj(model))
			}
			for _, override := range tool.Obj(provider["modelOverrides"]) {
				addModelCredentials(tool.Obj(override))
			}
		}
	} else if !os.IsNotExist(err) {
		return "unavailable", err
	}
	var plan tool.Object
	if err := tool.ReadJSON(filepath.Join(root, "plan.json"), &plan); err != nil && !os.IsNotExist(err) {
		return "unavailable", err
	}
	defaultConfig := filepath.Join(root, "config")
	return scanCaptureCredentials(root, defaultConfig, defaultConfig, env, secrets, modelAliases, piPlannedModelSection(plan, models), plan, true)
}

func scanCaptureCredentials(root, config, privateConfig string, env map[string]string, secrets, modelAliases []string, modelSections map[string]string, plan tool.Object, includeHistory bool) (string, error) {
	headerSecrets := claudeHeaderCredentials(env[claudeconfig.CustomHeadersEnv])
	secrets = append(secrets, headerSecrets...)
	for key, value := range env {
		if value != "" && (strings.Contains(key, "TOKEN") || strings.Contains(key, "KEY")) {
			secrets = append(secrets, value)
		}
	}
	var credentials func(any)
	credentials = func(value any) {
		switch value := value.(type) {
		case map[string]any:
			for key, item := range value {
				name := strings.ToLower(key)
				if text, ok := item.(string); ok && text != "" && (strings.Contains(name, "token") || strings.Contains(name, "api_key") || strings.Contains(name, "apikey")) {
					secrets = append(secrets, text)
				}
				credentials(item)
			}
		case []any:
			for _, item := range value {
				credentials(item)
			}
		}
	}
	for _, name := range []string{codexconfig.AuthFile, ".credentials.json"} {
		var value tool.Object
		if err := tool.ReadJSON(filepath.Join(privateConfig, name), &value); err == nil {
			credentials(value)
		} else if !os.IsNotExist(err) {
			return "unavailable", err
		}
	}
	data, err := os.ReadFile(filepath.Join(config, codexconfig.ConfigFile))
	if err == nil {
		values, err := codexconfig.CredentialValues(data, env)
		if err != nil {
			return "unavailable", err
		}
		secrets = append(secrets, values...)
	} else if !os.IsNotExist(err) {
		return "unavailable", err
	}
	for _, pattern := range []string{"raw/*", "remote-probe/raw/*", "*report.json", "*diagnostics.private.json", "stderr.log", "stdout.log", "remote-service.json"} {
		paths, err := filepath.Glob(filepath.Join(root, pattern))
		if err != nil {
			return "unavailable", err
		}
		for _, path := range paths {
			if err := checkCredentialValues(path, root, secrets, headerSecrets, modelAliases, modelSections); errors.Is(err, errCaptureCredentials) {
				return "quarantined", err
			} else if err != nil {
				return "unavailable", err
			}
			if AntigravityOfficialLogin(plan) {
				if err := checkAntigravityOfficialLoginValues(path); errors.Is(err, errCaptureCredentials) {
					return "quarantined", err
				} else if err != nil {
					return "unavailable", err
				}
			}
		}
	}
	if includeHistory {
		history := filepath.Join(root, "history")
		err := filepath.WalkDir(history, func(path string, entry fs.DirEntry, err error) error {
			if err != nil && path == history && os.IsNotExist(err) {
				return nil
			}
			if err != nil || !entry.Type().IsRegular() {
				return err
			}
			return checkCredentialValues(path, root, secrets, headerSecrets, modelAliases, modelSections)
		})
		if errors.Is(err, errCaptureCredentials) {
			return "quarantined", err
		}
		if err != nil {
			return "unavailable", err
		}
	}
	return "pass", nil
}

var errCaptureCredentials = errors.New("capture contains selected credentials; private evidence quarantined")

func claudeHeaderCredentials(headers string) []string {
	if strings.TrimSpace(headers) == "" {
		return nil
	}
	secrets := []string{headers}
	for line := range strings.SplitSeq(headers, "\n") {
		name, value, ok := strings.Cut(line, ":")
		if value = strings.TrimSpace(value); ok && strings.TrimSpace(name) != "" && value != "" {
			secrets = append(secrets, value)
		}
	}
	return secrets
}

var jsonStringLiteral = regexp.MustCompile(`"(?:[^"\\\x00-\x1f]|\\[^\x00-\x1f])*"`)

func containsJSONEscapedCredential(data []byte, secrets []string) bool {
	if !bytes.ContainsRune(data, '\\') {
		return false
	}
	for len(data) > 0 {
		match := jsonStringLiteral.FindIndex(data)
		if match == nil {
			return false
		}
		literal := data[match[0]:match[1]]
		data = data[match[1]:]
		if !bytes.ContainsRune(literal, '\\') {
			continue
		}
		var decoded string
		if json.Unmarshal(literal, &decoded) != nil {
			continue
		}
		for _, secret := range secrets {
			if strings.Contains(decoded, secret) {
				return true
			}
		}
	}
	return false
}

func checkCredentialValues(path, root string, secrets, escapedSecrets, modelAliases []string, modelSections map[string]string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	for _, secret := range secrets {
		if bytes.Contains(data, []byte(secret)) {
			return errCaptureCredentials
		}
	}
	if len(escapedSecrets) > 0 && containsJSONEscapedCredential(data, escapedSecrets) {
		return errCaptureCredentials
	}
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return err
	}
	for _, alias := range modelAliases {
		path := filepath.ToSlash(rel)
		count := bytes.Count(data, []byte(alias))
		sections, valid := piPlannedModelSections(path, data, alias, modelSections[alias])
		if !valid || (count > 0 && count != piModelAliasMetadata(path, data, alias)+sections) {
			return errCaptureCredentials
		}
	}
	return nil
}
