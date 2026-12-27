package corpus

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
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
	return ScanCaptureCredentialsWithPlan(root, plan, env)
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
	credentials, err := readCaptureLocalCredentials(filepath.Join(root, "config"), env)
	if err != nil {
		return "unavailable", err
	}
	return scanCaptureCredentials(root, env, credentialMatcher{FileCredentials: credentials}, plan)
}

// FileCredentials contains selected values saved only in private capture scratch.
type FileCredentials struct {
	Values            []string
	Headers           map[string][]string
	HeaderEnvironment []string
	PiModelAliases    []string
}

func (c *FileCredentials) Add(other FileCredentials) {
	c.Values = append(c.Values, other.Values...)
	c.HeaderEnvironment = append(c.HeaderEnvironment, other.HeaderEnvironment...)
	c.PiModelAliases = append(c.PiModelAliases, other.PiModelAliases...)
	if len(other.Headers) > 0 && c.Headers == nil {
		c.Headers = make(map[string][]string)
	}
	for name, values := range other.Headers {
		c.Headers[name] = append(c.Headers[name], values...)
	}
}

// FileCredentialSources keeps the prepared inputs, mutable execution files,
// and values collected before an official execution scrub separate.
type FileCredentialSources struct {
	PreparedConfig  string
	ExecutionConfig string
	Saved           FileCredentials
}

func ReadCaptureFileCredentials(provider, config string, env map[string]string) (FileCredentials, error) {
	if config == "" {
		return FileCredentials{}, nil
	}
	credentials, _, err := readCaptureFileCredentials(provider, config, env)
	return credentials, err
}

func ScanCaptureCredentialsWithFiles(root, provider string, sources FileCredentialSources, plan tool.Object, env map[string]string) (string, error) {
	if plan == nil && provider == "pi" {
		var err error
		plan, err = captureCredentialPlan(root)
		if err != nil {
			return "unavailable", err
		}
	}
	matcher := credentialMatcher{includeHistory: provider == "pi"}
	matcher.Add(sources.Saved)
	for _, config := range []string{sources.PreparedConfig, sources.ExecutionConfig} {
		if config == "" {
			continue
		}
		credentials, models, err := readCaptureFileCredentials(provider, config, env)
		if err != nil {
			return "unavailable", err
		}
		matcher.Add(credentials)
		// Native Pi's typed model exception uses the execution registry.
		// A post-capture report has no native model-section exception.
		if provider == "pi" && config == sources.ExecutionConfig {
			matcher.modelSections = piPlannedModelSection(plan, models)
		}
	}
	if provider == "pi" {
		local, err := readCaptureLocalCredentials(filepath.Join(root, "config"), env)
		if err != nil {
			return "unavailable", err
		}
		matcher.Add(local)
	}
	return scanCaptureCredentials(root, env, matcher, plan)
}

func readCaptureFileCredentials(provider, config string, env map[string]string) (FileCredentials, tool.Object, error) {
	switch provider {
	case "claude":
		var credentials tool.Object
		if err := confighome.ReadPrivateJSON(config, claudeconfig.CredentialsFile, &credentials); err != nil {
			return FileCredentials{}, nil, errors.New("cannot read private Claude credential file for capture scan")
		}
		return FileCredentials{Values: fileCredentialValues(credentials)}, nil, nil
	case "codex":
		credentials, err := readCaptureLocalCredentials(config, env)
		if err != nil {
			return FileCredentials{}, nil, err
		}
		private, err := codexconfig.PrivateCredentialValues(config)
		if err != nil {
			return FileCredentials{}, nil, err
		}
		credentials.Add(FileCredentials{Values: private.Values, Headers: private.Headers})
		return credentials, nil, nil
	case "pi":
		return readPiFileCredentials(config)
	default:
		return FileCredentials{}, nil, errors.New("unsupported recording file credentials")
	}
}

func readCaptureLocalCredentials(config string, env map[string]string) (FileCredentials, error) {
	var credentials FileCredentials
	for _, name := range []string{codexconfig.AuthFile, claudeconfig.CredentialsFile} {
		var value tool.Object
		if err := tool.ReadJSON(filepath.Join(config, name), &value); err == nil {
			credentials.Values = append(credentials.Values, fileCredentialValues(value)...)
		} else if !os.IsNotExist(err) {
			return FileCredentials{}, errors.New("cannot read private credential file for capture scan")
		}
	}
	data, err := os.ReadFile(filepath.Join(config, codexconfig.ConfigFile))
	if os.IsNotExist(err) {
		return credentials, nil
	}
	if err != nil {
		return FileCredentials{}, errors.New("cannot read Codex configuration for capture scan")
	}
	selected, err := codexconfig.CredentialValues(data, env)
	if err != nil {
		return FileCredentials{}, err
	}
	credentials.Add(FileCredentials{Values: selected.Values, Headers: selected.Headers, HeaderEnvironment: selected.HeaderEnvironment})
	return credentials, nil
}

func readPiFileCredentials(config string) (FileCredentials, tool.Object, error) {
	credentials := FileCredentials{Headers: make(map[string][]string)}
	appendSecret := func(value any) {
		if text := tool.Str(value); text != "" {
			credentials.Values = append(credentials.Values, text)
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
		return FileCredentials{}, nil, errors.New("cannot read private Pi authentication for capture scan")
	}
	var models tool.Object
	if err := tool.ReadJSON(filepath.Join(config, "models.json"), &models); err == nil {
		addHeaders := func(settings tool.Object) {
			for name, value := range tool.Obj(settings["headers"]) {
				if text := tool.Str(value); text != "" {
					credentials.Headers[name] = append(credentials.Headers[name], text)
				}
			}
		}
		addModelCredentials := func(settings tool.Object) {
			appendSecret(settings["apiKey"])
			addHeaders(settings)
		}
		for name, value := range tool.Obj(models["providers"]) {
			provider := tool.Obj(value)
			if name != "" && tool.Str(provider["apiKey"]) == name {
				// Some model routes use the provider name as the API key. The
				// name also appears in Pi's typed routing metadata.
				credentials.PiModelAliases = append(credentials.PiModelAliases, name)
				addHeaders(provider)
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
		return FileCredentials{}, nil, errors.New("cannot read private Pi models for capture scan")
	}
	return credentials, models, nil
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
	FileCredentials
	namedHeaders   []namedCredentialHeader
	modelSections  map[string]string
	includeHistory bool
}

func scanCaptureCredentials(root string, env map[string]string, matcher credentialMatcher, plan tool.Object) (string, error) {
	matcher.Add(claudeHeaderCredentials(env[claudeconfig.CustomHeadersEnv]))
	for key, value := range env {
		if value != "" && !slices.Contains(matcher.HeaderEnvironment, key) && (strings.Contains(key, "TOKEN") || strings.Contains(key, "KEY")) {
			matcher.Values = append(matcher.Values, value)
		}
	}
	for name, values := range matcher.Headers {
		slices.Sort(values)
		for _, value := range slices.Compact(values) {
			if short, scalar := shortCredential(value), jsonScalarHeaderValue(value); short || scalar {
				trimmed := strings.TrimSpace(value)
				numericDiagnostic := !short && scalar && strings.ContainsRune("-0123456789", rune(trimmed[0]))
				matcher.namedHeaders = append(matcher.namedHeaders, newNamedCredentialHeader(name, value, numericDiagnostic))
			} else {
				// Keep the existing substring and escape coverage for long headers.
				matcher.Values = append(matcher.Values, value)
			}
		}
	}
	slices.Sort(matcher.Values)
	matcher.Values = slices.Compact(matcher.Values)
	slices.Sort(matcher.PiModelAliases)
	matcher.PiModelAliases = slices.Compact(matcher.PiModelAliases)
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

func claudeHeaderCredentials(headers string) FileCredentials {
	credentials := FileCredentials{Headers: make(map[string][]string)}
	for line := range strings.SplitSeq(headers, "\n") {
		name, value, ok := strings.Cut(line, ":")
		name, value = strings.TrimSpace(name), strings.TrimSpace(value)
		if ok && name != "" && value != "" {
			credentials.Headers[name] = append(credentials.Headers[name], value)
		} else if line = strings.TrimSpace(line); line != "" {
			credentials.Values = append(credentials.Values, line)
		}
	}
	return credentials
}

var jsonStringLiteral = regexp.MustCompile(`"(?:[^"\\\x00-\x1f]|\\[^\x00-\x1f])*"`)

func shortCredential(value string) bool {
	return utf8.RuneCountInString(value) <= 3
}

func jsonScalarHeaderValue(value string) bool {
	trimmed := strings.TrimSpace(value)
	return json.Valid([]byte(trimmed)) && !strings.ContainsAny(trimmed[:1], `"{[`)
}

type namedCredentialHeader struct {
	name, value       string
	line              *regexp.Regexp
	numericDiagnostic bool
}

func newNamedCredentialHeader(name, value string, numericDiagnostic bool) namedCredentialHeader {
	// Match a whole field name and value in text such as a diagnostic.
	// Short values must not match a prefix of an unrelated header value.
	pattern := `(^|[^!#$%&'*+.^_|~0-9A-Za-z\x60-])(?i:` + regexp.QuoteMeta(name) +
		`):[ \t]*` + regexp.QuoteMeta(value) + `($|[ \t\r\n"',;)\]}])`
	return namedCredentialHeader{name: name, value: value, line: regexp.MustCompile(pattern), numericDiagnostic: numericDiagnostic}
}

func (m credentialMatcher) containsCredential(data []byte, plainText bool) bool {
	shortAuth := false
	for _, value := range m.Values {
		if shortCredential(value) {
			shortAuth = true
		} else if bytes.Contains(data, []byte(value)) {
			return true
		}
	}
	if len(m.namedHeaders) == 0 && !shortAuth && (len(m.Values) == 0 || !bytes.ContainsRune(data, '\\')) {
		return false
	}
	if plainText {
		for line := range bytes.SplitSeq(data, []byte{'\n'}) {
			text := string(bytes.TrimSpace(line))
			for _, header := range m.namedHeaders {
				if text == header.value {
					return true
				}
			}
			if slices.Contains(m.Values, text) {
				return true
			}
		}
	}
	// JSON and JSONL follow the same token rules. Do not treat object keys
	// or non-string scalars as the value of an unrelated named header.
	if matched, valid := m.matchJSON(data, true); valid || matched {
		return matched
	}
	for line := range bytes.SplitSeq(data, []byte{'\n'}) {
		if matched, valid := m.matchJSON(line, true); valid || matched {
			if matched {
				return true
			}
			continue
		}
		if m.matchJSONFragments(line, true) {
			return true
		}
	}
	return false
}

func (m credentialMatcher) matchJSONFragments(data []byte, standalone bool) bool {
	if standalone {
		if m.matchText(string(bytes.TrimSpace(data)), false) {
			return true
		}
	} else if m.matchNamedHeaderText(string(data)) {
		return true
	}
	textStart := 0
	for offset := 0; offset < len(data); {
		next := bytes.IndexAny(data[offset:], `[{"`)
		if next < 0 {
			break
		}
		start := offset + next
		offset = start + 1
		decoder := json.NewDecoder(bytes.NewReader(data[start:]))
		var fragment json.RawMessage
		if decoder.Decode(&fragment) != nil {
			continue
		}
		if standalone && m.matchText(string(bytes.TrimSpace(data[textStart:start])), true) {
			return true
		}
		if matched, _ := m.matchJSON(fragment, standalone); matched {
			return true
		}
		offset = start + int(decoder.InputOffset())
		textStart = offset
	}
	return standalone && m.matchText(string(bytes.TrimSpace(data[textStart:])), true)
}

func (m credentialMatcher) matchJSON(data []byte, standalone bool) (matched, valid bool) {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	for {
		matched, err := m.matchJSONValue(decoder, "", standalone)
		if err != nil {
			return false, errors.Is(err, io.EOF) && valid
		}
		if matched {
			return true, true
		}
		valid = true
	}
}

func (m credentialMatcher) matchJSONValue(decoder *json.Decoder, field string, standalone bool) (bool, error) {
	token, err := decoder.Token()
	if err != nil {
		return false, err
	}
	switch token := token.(type) {
	case string:
		for _, header := range m.namedHeaders {
			if strings.EqualFold(field, header.name) && strings.TrimSpace(token) == header.value {
				return true, nil
			}
		}
		if standalone && m.matchText(token, true) {
			return true, nil
		}
		return len(m.namedHeaders) != 0 && m.matchJSONFragments([]byte(token), false), nil
	case json.Delim:
		for decoder.More() {
			name := field
			if token == '{' {
				key, err := decoder.Token()
				if err != nil {
					return false, err
				}
				name, _ = key.(string)
				// Escaped long selected authentication in object keys was
				// detectable in existing evidence scans.
				if standalone {
					for _, value := range m.Values {
						if !shortCredential(value) && strings.Contains(name, value) {
							return true, nil
						}
					}
				}
			}
			if matched, err := m.matchJSONValue(decoder, name, standalone); matched || err != nil {
				return matched, err
			}
		}
		_, err := decoder.Token()
		if errors.Is(err, io.EOF) {
			err = io.ErrUnexpectedEOF
		}
		return false, err
	default:
		return false, nil
	}
}

func (m credentialMatcher) matchText(text string, diagnostic bool) bool {
	for _, value := range m.Values {
		if strings.Contains(text, value) {
			return true
		}
	}
	for _, header := range m.namedHeaders {
		if text == header.value || diagnostic && header.numericDiagnostic && strings.Contains(text, header.value) {
			return true
		}
	}
	return m.matchNamedHeaderText(text)
}

func (m credentialMatcher) matchNamedHeaderText(text string) bool {
	return slices.ContainsFunc(m.namedHeaders, func(header namedCredentialHeader) bool {
		return header.line.MatchString(text)
	})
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
	escaped := escapedPiModelAliasCounts(data, m.PiModelAliases)
	for _, alias := range m.PiModelAliases {
		path := filepath.ToSlash(rel)
		count := bytes.Count(data, []byte(alias)) + escaped[alias]
		sections, valid := piPlannedModelSections(path, data, alias, m.modelSections[alias])
		if !valid || (count > 0 && count != piModelAliasMetadata(path, data, alias)+sections) {
			return errCaptureCredentials
		}
	}
	return nil
}

func escapedPiModelAliasCounts(data []byte, aliases []string) map[string]int {
	if len(aliases) == 0 || !bytes.ContainsRune(data, '\\') {
		return nil
	}
	counts := make(map[string]int)
	for _, literal := range jsonStringLiteral.FindAll(data, -1) {
		var decoded string
		if !bytes.ContainsRune(literal, '\\') || json.Unmarshal(literal, &decoded) != nil {
			continue
		}
		for _, alias := range aliases {
			if added := strings.Count(decoded, alias) - bytes.Count(literal, []byte(alias)); added > 0 {
				counts[alias] += added
			}
		}
	}
	return counts
}
