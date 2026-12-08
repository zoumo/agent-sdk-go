// Package processenv declares and resolves environment variables for SDK child processes.
package processenv

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/zoumo/agent-sdk-go/internal/envdecl"
)

type (
	NamedValue   = envdecl.NamedValue
	ValueSource  = envdecl.ValueSource
	FileKeyRef   = envdecl.FileKeyRef
	ImportSource = envdecl.ImportSource
	FileRef      = envdecl.FileRef
)

func Literal(name, value string) NamedValue { return envdecl.Literal(name, value) }

// Declaration applies imports in order, then applies explicit entries.
// File references for child processes must be absolute paths.
type Declaration struct {
	Env     []NamedValue   `json:"env,omitempty" yaml:"env,omitempty"`
	EnvFrom []ImportSource `json:"envFrom,omitempty" yaml:"envFrom,omitempty"`
}

func (d Declaration) Empty() bool { return len(d.Env) == 0 && len(d.EnvFrom) == 0 }

func (d Declaration) Clone() Declaration {
	return Declaration{Env: envdecl.CloneValues(d.Env), EnvFrom: envdecl.CloneImports(d.EnvFrom)}
}

// Validate checks the declaration without reading any files.
func (d Declaration) Validate() error {
	if err := envdecl.EnvRules().Validate(d.Env, d.EnvFrom); err != nil {
		return err
	}
	for _, entry := range d.Env {
		if entry.ValueFrom != nil && !filepath.IsAbs(entry.ValueFrom.FileKeyRef.Path) {
			return &envdecl.ValidationError{Field: "env", Reason: "file_system_required", Message: "fileKeyRef path must be absolute"}
		}
	}
	for _, source := range d.EnvFrom {
		if !filepath.IsAbs(source.FileRef.Path) {
			return &envdecl.ValidationError{Field: "envFrom", Reason: "file_system_required", Message: "fileRef path must be absolute"}
		}
	}
	return nil
}

// Resolve freezes the effective child environment. A nil base inherits the
// current host environment. A non-nil base, including an empty slice, replaces
// it. Each referenced file is read once. Only accept references from callers
// trusted to read files as the SDK process.
func (d Declaration) Resolve(base []string) (Snapshot, error) {
	if err := d.Validate(); err != nil {
		return Snapshot{}, err
	}
	if base == nil {
		base = os.Environ()
	}
	resolved, err := envdecl.NewResolver(nil).Resolve(envdecl.EnvRules(), d.Env, d.EnvFrom)
	if err != nil {
		return Snapshot{}, err
	}
	entries := make([]string, 0, len(base)+len(resolved))
	entries = append(entries, base...)
	for _, entry := range resolved {
		entries = append(entries, entry.Name+"="+*entry.Value)
	}
	return Snapshot{entries: entries}, nil
}

// Snapshot is a frozen child environment. It does not consult the host or files
// again. The zero value is the empty environment, not the inherited one.
type Snapshot struct {
	entries []string
}

// Entries returns a non-nil copy suitable for low-level process options.
func (s Snapshot) Entries() []string { return append([]string{}, s.entries...) }

// LookupEnv returns the last value of name, including an explicit empty value.
func (s Snapshot) LookupEnv(name string) (string, bool) {
	for _, entry := range slices.Backward(s.entries) {
		key, value, ok := strings.Cut(entry, "=")
		if ok && (key == name || (runtime.GOOS == "windows" && strings.EqualFold(key, name))) {
			return value, true
		}
	}
	return "", false
}
