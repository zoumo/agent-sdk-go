package corpus

import (
	"bytes"
	"encoding/json"
	"os"
	"regexp"
	"strings"
)

var (
	oauthEmailPattern     = regexp.MustCompile(`(?i)\b[A-Z0-9._%+-]+@[A-Z0-9.-]+\.[A-Z]{2,}\b`)
	oauthJSONFieldPattern = regexp.MustCompile(`(?i)["'](?:token|access[_ -]?token|refresh[_ -]?token|id[_ -]?token|oauth[_ -]?token|auth[_ -]?token|bearer[_ -]?token|email|email[_ -]?address|account[_ -]?email|user[_ -]?email)["']\s*:\s*(?:"[^"]+"|'[^']+'|[A-Za-z0-9._~+/=-]{6,})`)
	oauthTokenPatterns    = []*regexp.Regexp{
		regexp.MustCompile(`(?i)\b(?:access[_ -]?token|refresh[_ -]?token|id[_ -]?token|oauth[_ -]?token|bearer[_ -]?token|token)\s*[:=]\s*["']?[A-Za-z0-9._~+/=-]{6,}`),
		regexp.MustCompile(`(?i)\bBearer\s+[A-Za-z0-9._~+/=-]{6,}`),
		regexp.MustCompile(`\beyJ[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\b`),
	}
)

// Official login keeps OAuth values in the CLI's own credential store. The
// protocol capture may carry only provider descriptions and model data, so an
// OAuth response or an error that echoes account or token material fails the
// capture instead of relying on a value learned from the host environment.
func checkAntigravityOfficialLoginValues(path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if inspectOfficialLoginBytes(data, 0) {
		return errCaptureCredentials
	}
	return nil
}

const maxOfficialLoginJSONDepth = 4

// inspectOfficialLoginBytes scans complete JSON streams and JSON objects embedded
// in mixed diagnostics. Strings which themselves contain JSON are decoded and
// checked again because protocol messages can carry escaped or double-encoded
// provider output.
func inspectOfficialLoginBytes(data []byte, depth int) bool {
	if depth > maxOfficialLoginJSONDepth {
		return false
	}
	if containsOfficialLoginText(string(data)) {
		return true
	}
	for offset := 0; offset < len(data); offset++ {
		if data[offset] != '{' && data[offset] != '[' {
			continue
		}
		decoder := json.NewDecoder(bytes.NewReader(data[offset:]))
		decoder.UseNumber()
		var value any
		if err := decoder.Decode(&value); err != nil {
			continue
		}
		if inspectOfficialLoginJSON(value, depth) {
			return true
		}
		offset += int(decoder.InputOffset()) - 1
	}
	return false
}

func inspectOfficialLoginJSON(value any, depth int) bool {
	switch value := value.(type) {
	case string:
		if containsOfficialLoginText(value) {
			return true
		}
		if depth == maxOfficialLoginJSONDepth {
			return false
		}
		return inspectOfficialLoginBytes([]byte(value), depth+1)
	case []any:
		for _, item := range value {
			if inspectOfficialLoginJSON(item, depth) {
				return true
			}
		}
	case map[string]any:
		for name, item := range value {
			if sensitiveOfficialLoginField(name) && officialLoginFieldPopulated(item) {
				return true
			}
			if inspectOfficialLoginJSON(item, depth) {
				return true
			}
		}
	}
	return false
}

func sensitiveOfficialLoginField(name string) bool {
	normalized := strings.NewReplacer("_", "", "-", "").Replace(strings.ToLower(name))
	switch normalized {
	case "token", "accesstoken", "refreshtoken", "idtoken", "oauthtoken", "authtoken", "bearertoken",
		"email", "emailaddress", "accountemail", "useremail":
		return true
	default:
		return false
	}
}

func officialLoginFieldPopulated(value any) bool {
	switch value := value.(type) {
	case string:
		return strings.TrimSpace(value) != ""
	case nil:
		return false
	default:
		return true
	}
}

func containsOfficialLoginText(value string) bool {
	if oauthEmailPattern.MatchString(value) || oauthJSONFieldPattern.MatchString(value) {
		return true
	}
	for _, pattern := range oauthTokenPatterns {
		if pattern.MatchString(value) {
			return true
		}
	}
	return false
}
