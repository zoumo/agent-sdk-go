package antigravityconfig

import (
	"maps"
	"slices"
)

const (
	APIKey   = "GEMINI_API_KEY"
	Endpoint = "GOOGLE_GEMINI_BASE_URL"
)

var environmentNames = []string{"SSL_CERT_FILE", "SSL_CERT_DIR", APIKey, Endpoint}

func EnvironmentNames() []string { return slices.Clone(environmentNames) }

func IsEnvironmentName(name string) bool { return slices.Contains(environmentNames, name) }

func WithoutGeminiAuthentication(values map[string]string) map[string]string {
	filtered := maps.Clone(values)
	delete(filtered, APIKey)
	delete(filtered, Endpoint)
	return filtered
}
