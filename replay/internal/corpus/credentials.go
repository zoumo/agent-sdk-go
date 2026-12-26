package corpus

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/zoumo/agent-sdk-go/internal/claudeconfig"
	"github.com/zoumo/agent-sdk-go/internal/codexconfig"
	"github.com/zoumo/agent-sdk-go/internal/confighome"
	"github.com/zoumo/agent-sdk-go/internal/replay/tool"
)

type credentialSources struct {
	captureRoot     string
	executionConfig string
	privateConfig   string
}

func captureLocalSources(root string) credentialSources {
	config := filepath.Join(root, "config")
	return credentialSources{captureRoot: root, executionConfig: config, privateConfig: config}
}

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
	plan, err := captureCredentialPlan(root)
	if err != nil {
		return "unavailable", err
	}
	return scanCaptureCredentials(captureLocalSources(root), env, credentialMatcher{}, plan)
}

func captureCredentialPlan(root string) (tool.Object, error) {
	var plan tool.Object
	if err := tool.ReadJSON(filepath.Join(root, "plan.json"), &plan); err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	return plan, nil
}

// ScanCaptureCredentialsWithPlan applies plan-specific evidence rules before
// package publication, when the plan is still held by the recording caller.
func ScanCaptureCredentialsWithPlan(root string, plan tool.Object, env map[string]string) (string, error) {
	return scanCaptureCredentials(captureLocalSources(root), env, credentialMatcher{}, plan)
}

// ClaudeCredentialSources separates the initial prepared file from the copy a
// native execution may refresh. The official driver can scan saved values after
// the record transaction has scrubbed its execution config.
type ClaudeCredentialSources struct {
	PreparedConfig  string
	ExecutionConfig string
	SavedValues     []string
}

func ScanClaudeCaptureCredentials(captureRoot string, sources ClaudeCredentialSources, env map[string]string) (string, error) {
	secrets := slices.Clone(sources.SavedValues)
	for _, config := range []string{sources.PreparedConfig, sources.ExecutionConfig} {
		values, err := ReadClaudeFileCredentials(config)
		if err != nil {
			return "unavailable", err
		}
		secrets = append(secrets, values...)
	}
	return scanCaptureCredentials(credentialSources{captureRoot: captureRoot}, env, credentialMatcher{values: secrets}, nil)
}

func ReadClaudeFileCredentials(config string) ([]string, error) {
	var credentials tool.Object
	if err := confighome.ReadPrivateJSON(config, claudeconfig.CredentialsFile, &credentials); err != nil {
		return nil, errors.New("cannot read private Claude credential file for capture scan")
	}
	return fileCredentialValues(credentials), nil
}

func ScanCodexCaptureCredentials(captureRoot, executionConfig, privateConfig string, env map[string]string) (string, error) {
	secrets, err := codexconfig.PrivateCredentialValues(privateConfig)
	if err != nil {
		return "unavailable", err
	}
	sources := credentialSources{captureRoot: captureRoot, executionConfig: executionConfig, privateConfig: privateConfig}
	return scanCaptureCredentials(sources, env, credentialMatcher{values: secrets}, nil)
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
	plan, err := captureCredentialPlan(root)
	if err != nil {
		return "unavailable", err
	}
	matcher := credentialMatcher{values: secrets, modelAliases: modelAliases, modelSections: piPlannedModelSection(plan, models), includeHistory: true}
	return scanCaptureCredentials(captureLocalSources(root), env, matcher, plan)
}

func fileCredentialValues(root tool.Object) []string {
	var secrets []string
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
	credentials(root)
	return secrets
}

type credentialMatcher struct {
	values         []string
	modelAliases   []string
	modelSections  map[string]string
	includeHistory bool
}

func scanCaptureCredentials(sources credentialSources, env map[string]string, matcher credentialMatcher, plan tool.Object) (string, error) {
	matcher.values = append(matcher.values, claudeHeaderCredentials(env[claudeconfig.CustomHeadersEnv])...)
	for key, value := range env {
		if value != "" && (strings.Contains(key, "TOKEN") || strings.Contains(key, "KEY")) {
			matcher.values = append(matcher.values, value)
		}
	}
	if sources.privateConfig != "" {
		for _, name := range []string{codexconfig.AuthFile, claudeconfig.CredentialsFile} {
			var value tool.Object
			if err := tool.ReadJSON(filepath.Join(sources.privateConfig, name), &value); err == nil {
				matcher.values = append(matcher.values, fileCredentialValues(value)...)
			} else if !os.IsNotExist(err) {
				return "unavailable", err
			}
		}
	}
	if sources.executionConfig != "" {
		data, err := os.ReadFile(filepath.Join(sources.executionConfig, codexconfig.ConfigFile))
		if err == nil {
			values, err := codexconfig.CredentialValues(data, env)
			if err != nil {
				return "unavailable", err
			}
			matcher.values = append(matcher.values, values...)
		} else if !os.IsNotExist(err) {
			return "unavailable", err
		}
	}
	root := sources.captureRoot
	for _, pattern := range []string{"raw/*", "remote-probe/raw/*", "*report.json", "*diagnostics.private.json", "result.json", "stderr.log", "stdout.log", "remote-service.json"} {
		paths, err := filepath.Glob(filepath.Join(root, pattern))
		if err != nil {
			return "unavailable", err
		}
		for _, path := range paths {
			if err := matcher.check(path, root); errors.Is(err, errCaptureCredentials) {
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
	if matcher.includeHistory {
		history := filepath.Join(root, "history")
		err := filepath.WalkDir(history, func(path string, entry fs.DirEntry, err error) error {
			if err != nil && path == history && os.IsNotExist(err) {
				return nil
			}
			if err != nil || !entry.Type().IsRegular() {
				return err
			}
			return matcher.check(path, root)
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
			if shortCredential(value) {
				secrets = append(secrets, strings.TrimSpace(line))
			}
		}
	}
	return secrets
}

var jsonStringLiteral = regexp.MustCompile(`"(?:[^"\\\x00-\x1f]|\\[^\x00-\x1f])*"`)

func shortCredential(secret string) bool {
	return utf8.RuneCountInString(secret) <= 3
}

func (m credentialMatcher) containsCredential(data []byte, plainText bool) bool {
	short := false
	for _, secret := range m.values {
		if shortCredential(secret) {
			short = true
		} else if bytes.Contains(data, []byte(secret)) {
			return true
		}
	}
	if len(m.values) == 0 || (!short && !bytes.ContainsRune(data, '\\')) {
		return false
	}
	if short && plainText {
		for line := range bytes.SplitSeq(data, []byte("\n")) {
			if trimmed := bytes.TrimSpace(line); len(trimmed) > 0 && slices.Contains(m.values, string(trimmed)) {
				return true
			}
		}
	}
	for len(data) > 0 {
		match := jsonStringLiteral.FindIndex(data)
		if match == nil {
			return false
		}
		literal := data[match[0]:match[1]]
		data = data[match[1]:]
		escaped := bytes.ContainsRune(literal, '\\')
		if !short && !escaped {
			continue
		}
		var decoded string
		if json.Unmarshal(literal, &decoded) != nil {
			continue
		}
		for _, secret := range m.values {
			if shortCredential(secret) {
				if decoded == secret {
					return true
				}
			} else if escaped && strings.Contains(decoded, secret) {
				return true
			}
		}
	}
	return false
}

func (m credentialMatcher) check(path, root string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if m.containsCredential(data, filepath.Ext(path) == ".log" || filepath.Base(path) == "stderr.raw") {
		return errCaptureCredentials
	}
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return err
	}
	for _, alias := range m.modelAliases {
		path := filepath.ToSlash(rel)
		count := bytes.Count(data, []byte(alias))
		sections, valid := piPlannedModelSections(path, data, alias, m.modelSections[alias])
		if !valid || (count > 0 && count != piModelAliasMetadata(path, data, alias)+sections) {
			return errCaptureCredentials
		}
	}
	return nil
}
