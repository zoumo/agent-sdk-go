package corpus

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"regexp"
	"slices"
	"strings"
)

var (
	oauthEmailPattern  = regexp.MustCompile(`(?i)\b[A-Z0-9._%+-]+@[A-Z0-9.-]+\.[A-Z]{2,}\b`)
	oauthTokenPatterns = []*regexp.Regexp{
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
	if containsOfficialLoginText(string(data)) {
		return errCaptureCredentials
	}
	if found, _ := scanOfficialLoginJSON(data); found {
		return errCaptureCredentials
	}
	return nil
}

func scanOfficialLoginJSON(data []byte) (found, valid bool) {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	for {
		var value any
		err := decoder.Decode(&value)
		if err == io.EOF {
			return false, valid
		}
		if err != nil {
			return false, false
		}
		valid = true
		if inspectOfficialLoginJSON(value) {
			return true, true
		}
	}
}

func inspectOfficialLoginJSON(value any) bool {
	switch value := value.(type) {
	case []any:
		return slices.ContainsFunc(value, inspectOfficialLoginJSON)
	case map[string]any:
		if wire, ok := value["wire"].(map[string]any); ok && inspectOfficialLoginWire(wire) {
			return true
		}
		if _, ok := value["jsonrpc"]; ok && inspectOfficialLoginWire(value) {
			return true
		}
		if _, ok := value["error"]; ok && inspectOfficialLoginObject(value) {
			return true
		}
		for _, item := range value {
			if inspectOfficialLoginJSON(item) {
				return true
			}
		}
	}
	return false
}

func inspectOfficialLoginWire(wire map[string]any) bool {
	for name, value := range wire {
		switch name {
		case "result":
			if inspectOfficialLoginObject(value) {
				return true
			}
		case "error":
			if inspectOfficialLoginObject(value) {
				return true
			}
		}
	}
	return false
}

func inspectOfficialLoginObject(value any) bool {
	switch value := value.(type) {
	case string:
		return containsOfficialLoginText(value)
	case []any:
		return slices.ContainsFunc(value, inspectOfficialLoginObject)
	case map[string]any:
		for name, item := range value {
			if sensitiveOfficialLoginField(name) && officialLoginFieldPopulated(item) {
				return true
			}
			if inspectOfficialLoginObject(item) {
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
	if oauthEmailPattern.MatchString(value) {
		return true
	}
	for _, pattern := range oauthTokenPatterns {
		if pattern.MatchString(value) {
			return true
		}
	}
	return false
}
