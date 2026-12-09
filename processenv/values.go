package processenv

import (
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"
)

// NamedValue assigns an environment variable or an HTTP header. Exactly one of
// Value and ValueFrom is required. A pointer preserves an explicit empty value.
type NamedValue struct {
	Name      string       `json:"name" yaml:"name"`
	Value     *string      `json:"value,omitempty" yaml:"value,omitempty"`
	ValueFrom *ValueSource `json:"valueFrom,omitempty" yaml:"valueFrom,omitempty"`
}

// Literal creates a NamedValue with an explicit value.
func Literal(name, value string) NamedValue {
	return NamedValue{Name: name, Value: &value}
}

// ValueSource selects one value from a file.
type ValueSource struct {
	FileKeyRef *FileKeyRef `json:"fileKeyRef,omitempty" yaml:"fileKeyRef,omitempty"`
}

// FileKeyRef reads a case-sensitive key from a file.
type FileKeyRef struct {
	Path string `json:"path" yaml:"path"`
	Key  string `json:"key" yaml:"key"`
}

// ImportSource imports all entries from one file, using the file's keys as names.
type ImportSource struct {
	FileRef *FileRef `json:"fileRef,omitempty" yaml:"fileRef,omitempty"`
}

// FileRef names a local absolute path or a path relative to a supplied filesystem.
type FileRef struct {
	Path string `json:"path" yaml:"path"`
}

func CloneValues(values []NamedValue) []NamedValue {
	cloned := slices.Clone(values)
	for i, entry := range values {
		if entry.Value != nil {
			value := *entry.Value
			cloned[i].Value = &value
		}
		if entry.ValueFrom != nil {
			source := *entry.ValueFrom
			if source.FileKeyRef != nil {
				ref := *source.FileKeyRef
				source.FileKeyRef = &ref
			}
			cloned[i].ValueFrom = &source
		}
	}
	return cloned
}

func CloneImports(imports []ImportSource) []ImportSource {
	cloned := slices.Clone(imports)
	for i, source := range imports {
		if source.FileRef != nil {
			ref := *source.FileRef
			cloned[i].FileRef = &ref
		}
	}
	return cloned
}

type ValidationError struct {
	Field   string
	Reason  string
	Message string
}

func (e *ValidationError) Error() string { return e.Field + " " + e.Message }

func invalidArgument(field, reason, message string) error {
	return &ValidationError{Field: field, Reason: reason, Message: message}
}

type Rules struct {
	Field      string
	Key        func(string) string
	ValidName  func(string) bool
	ValidValue func(string) bool
}

func EnvRules() Rules {
	return Rules{
		Field:      "env",
		Key:        func(name string) string { return name },
		ValidName:  func(name string) bool { return name != "" && !strings.ContainsAny(name, "=\x00") },
		ValidValue: func(value string) bool { return !strings.ContainsRune(value, 0) },
	}
}

func (rules Rules) Validate(values []NamedValue, imports []ImportSource) error {
	if rules.Key == nil || rules.ValidName == nil || rules.ValidValue == nil {
		return invalidArgument("values", "invalid_rules", "require key, name, and value rules")
	}
	seen := make(map[string]struct{}, len(values))
	for _, entry := range values {
		if err := rules.validateName(entry.Name); err != nil {
			return err
		}
		key := rules.Key(entry.Name)
		if _, ok := seen[key]; ok {
			return invalidArgument(rules.Field, "duplicate", "contains a duplicate name")
		}
		seen[key] = struct{}{}
		if (entry.Value == nil) == (entry.ValueFrom == nil) {
			return invalidArgument(rules.Field, "value_choice", "requires exactly one of value and valueFrom")
		}
		if entry.Value != nil {
			if err := rules.validateValue(*entry.Value); err != nil {
				return err
			}
			continue
		}
		ref := entry.ValueFrom.FileKeyRef
		if ref == nil || !validFilePath(ref.Path) || !ValidFileKey(ref.Key) {
			return invalidArgument(rules.Field, "file_key_ref", "requires a fileKeyRef with a valid file path and key")
		}
	}
	for _, source := range imports {
		if source.FileRef == nil || !validFilePath(source.FileRef.Path) {
			return invalidArgument(rules.Field+"From", "file_ref", "requires a fileRef with a valid file path")
		}
	}
	return nil
}

func validFilePath(path string) bool {
	if filepath.IsAbs(path) {
		return filepath.Clean(path) == path && filepath.Dir(path) != path && !strings.ContainsRune(path, 0)
	}
	return fs.ValidPath(path) && path != "." && !strings.ContainsAny(path, "\\:\x00")
}

func ValidFileKey(key string) bool {
	if key == "" {
		return false
	}
	for _, c := range key {
		if !isTokenChar(c) {
			return false
		}
	}
	return true
}

func isTokenChar(c rune) bool {
	return c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' ||
		strings.ContainsRune("!#$%&'*+-.^_`|~", c)
}

func (rules Rules) validateName(name string) error {
	if !utf8.ValidString(name) {
		return invalidArgument(rules.Field+" key", "invalid_utf8", "must be valid UTF-8")
	}
	if !rules.ValidName(name) {
		return invalidArgument(rules.Field+" key", "invalid", "contains an invalid name")
	}
	return nil
}

func (rules Rules) validateValue(value string) error {
	if !utf8.ValidString(value) {
		return invalidArgument(rules.Field+" value", "invalid_utf8", "must be valid UTF-8")
	}
	if !rules.ValidValue(value) {
		return invalidArgument(rules.Field+" value", "invalid", "contains an invalid character")
	}
	return nil
}
