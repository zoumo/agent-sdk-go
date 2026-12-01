package capture

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"
)

func (j *journal) portablePaths(data []byte) []byte {
	paths := make([]string, 0, len(j.options.PathAliases))
	for path := range j.options.PathAliases {
		if path != "" {
			paths = append(paths, path)
		}
	}
	// Nested route paths must win over the fixture root.
	slices.SortFunc(paths, func(a, b string) int {
		if len(a) == len(b) {
			return strings.Compare(a, b)
		}
		return len(b) - len(a)
	})
	for _, path := range paths {
		replacement := []byte(j.options.PathAliases[path])
		data = bytes.ReplaceAll(data, []byte(path), replacement)
		encoded, err := json.Marshal(path)
		if err == nil {
			data = bytes.ReplaceAll(data, encoded[1:len(encoded)-1], replacement)
		}
	}
	return data
}
