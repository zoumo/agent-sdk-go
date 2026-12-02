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
		replacement := j.options.PathAliases[path]
		data = bytes.ReplaceAll(data, []byte(path), []byte(replacement))
		encodedPath, pathErr := json.Marshal(path)
		encodedReplacement, replErr := json.Marshal(replacement)
		if pathErr == nil && replErr == nil {
			data = bytes.ReplaceAll(data, encodedPath[1:len(encodedPath)-1], encodedReplacement[1:len(encodedReplacement)-1])
		}
	}
	return data
}
