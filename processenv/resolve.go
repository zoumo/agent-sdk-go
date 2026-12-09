package processenv

import (
	"errors"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"
)

const maxValueFileSize = 64 * 1024

// Resolver reads each value source once. Use a new resolver for each operation.
// A zero resolver reads absolute paths on the local filesystem.
type Resolver struct {
	files fs.FS
	cache map[string]map[string]string
}

func NewResolver(files fs.FS) *Resolver {
	return &Resolver{files: files}
}

func (r *Resolver) load(field, path string) (map[string]string, error) {
	if data, ok := r.cache[path]; ok {
		return data, nil
	}
	source, name := r.files, path
	if source == nil {
		if !filepath.IsAbs(path) {
			return nil, invalidArgument(field, "file_system_required", "relative paths require a file system")
		}
		source, name = os.DirFS(filepath.Dir(path)), filepath.Base(path)
	} else if filepath.IsAbs(path) {
		return nil, invalidArgument(field, "file_ref", "absolute paths require local file access")
	}
	data, err := readValues(source, name)
	if err != nil {
		return nil, invalidArgument(field, "file_invalid", "references an unreadable or invalid file")
	}
	r.cache[path] = data
	return data, nil
}

func (r *Resolver) Resolve(rules Rules, values []NamedValue, imports []ImportSource) ([]NamedValue, error) {
	if err := rules.Validate(values, imports); err != nil {
		return nil, err
	}
	return r.resolve(rules, values, imports)
}

func (r *Resolver) resolve(rules Rules, values []NamedValue, imports []ImportSource) ([]NamedValue, error) {
	if r.cache == nil {
		r.cache = make(map[string]map[string]string)
	}
	var result []NamedValue
	positions := make(map[string]int, len(values))
	put := func(entry NamedValue) {
		key := rules.Key(entry.Name)
		if pos, ok := positions[key]; ok {
			result[pos] = entry
			return
		}
		positions[key] = len(result)
		result = append(result, entry)
	}
	for _, source := range imports {
		data, err := r.load(rules.Field, source.FileRef.Path)
		if err != nil {
			return nil, err
		}
		seen := make(map[string]struct{}, len(data))
		for _, name := range slices.Sorted(maps.Keys(data)) {
			key := rules.Key(name)
			if _, ok := seen[key]; ok {
				return nil, invalidArgument(rules.Field+"From", "duplicate", "contains a duplicate name in one file")
			}
			seen[key] = struct{}{}
			if err := rules.validateName(name); err != nil {
				return nil, err
			}
			if err := rules.validateValue(data[name]); err != nil {
				return nil, err
			}
			put(Literal(name, data[name]))
		}
	}
	for _, entry := range values {
		if entry.Value != nil {
			put(entry)
			continue
		}
		ref := entry.ValueFrom.FileKeyRef
		data, err := r.load(rules.Field, ref.Path)
		if err != nil {
			return nil, err
		}
		value, ok := data[ref.Key]
		if !ok {
			return nil, invalidArgument(rules.Field, "file_key_missing", "references a missing file key")
		}
		if err := rules.validateValue(value); err != nil {
			return nil, err
		}
		put(Literal(entry.Name, value))
	}
	return result, nil
}

var errValueFile = errors.New("invalid value file")

func readValues(files fs.FS, path string) (map[string]string, error) {
	// Stat before open also avoids opening non-regular paths through filesystems
	// that implement fs.StatFS (opening a named pipe can block).
	info, err := fs.Stat(files, path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxValueFileSize {
		return nil, errValueFile
	}
	file, err := files.Open(path)
	if err != nil {
		return nil, errValueFile
	}
	defer file.Close()
	info, err = file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxValueFileSize {
		return nil, errValueFile
	}
	data, err := io.ReadAll(io.LimitReader(file, maxValueFileSize+1))
	if err != nil || len(data) > maxValueFileSize {
		return nil, errValueFile
	}
	return parseValueFile(string(data))
}

// Files consist of NAME='literal value' assignments, blank lines, and comment
// lines. A quoted value may span lines. Quote escaping and expansion are absent.
func parseValueFile(content string) (map[string]string, error) {
	if !utf8.ValidString(content) || strings.ContainsRune(content, 0) {
		return nil, errValueFile
	}
	entries := make(map[string]string)
	for content != "" {
		content = strings.TrimLeft(content, " \t\r\n")
		if content == "" {
			break
		}
		if content[0] == '#' {
			_, content, _ = strings.Cut(content, "\n")
			continue
		}
		key, remainder, ok := strings.Cut(content, "=")
		if !ok || !ValidFileKey(key) || !strings.HasPrefix(remainder, "'") {
			return nil, errValueFile
		}
		value, remainder, ok := strings.Cut(remainder[1:], "'")
		if !ok {
			return nil, errValueFile
		}
		tail, next, _ := strings.Cut(remainder, "\n")
		if strings.Trim(tail, " \t\r") != "" {
			return nil, errValueFile
		}
		if _, ok := entries[key]; ok {
			return nil, errValueFile
		}
		entries[key] = value
		content = next
	}
	return entries, nil
}
