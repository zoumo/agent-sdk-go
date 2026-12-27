package confighome

import (
	"maps"
	"os"
	"slices"
)

var proxyNames = []string{
	"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "NO_PROXY",
	"http_proxy", "https_proxy", "all_proxy", "no_proxy",
}

func ProxyNames() []string { return slices.Clone(proxyNames) }

func IsProxy(name string) bool { return slices.Contains(proxyNames, name) }

func WithoutProxies(values map[string]string) map[string]string {
	selected := maps.Clone(values)
	for _, name := range proxyNames {
		delete(selected, name)
	}
	return selected
}

func Select(names []string, lookup func(string) (string, bool)) map[string]string {
	values := make(map[string]string)
	for _, name := range names {
		if value, ok := lookup(name); ok {
			values[name] = value
		}
	}
	return values
}

func ApplyCurrentProxies(values map[string]string) {
	for _, name := range proxyNames {
		if value, ok := os.LookupEnv(name); ok {
			values[name] = value
		} else {
			delete(values, name)
		}
	}
}

func Entries(values map[string]string) []string {
	entries := make([]string, 0, len(values))
	for _, name := range slices.Sorted(maps.Keys(values)) {
		entries = append(entries, name+"="+values[name])
	}
	return entries
}
