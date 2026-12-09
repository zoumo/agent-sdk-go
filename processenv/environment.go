// Package processenv declares and resolves environment variables for SDK child processes.
package processenv

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
)

// Declaration applies imports in order, then applies explicit entries.
// File references for child processes must be absolute paths.
// The zero value inherits the process environment.
type Declaration struct {
	Env       []NamedValue   `json:"env,omitempty" yaml:"env,omitempty"`
	EnvFrom   []ImportSource `json:"envFrom,omitempty" yaml:"envFrom,omitempty"`
	complete  []string
	overrides []string
}

// Complete supplies the entire child environment without host inheritance.
// Even nil entries explicitly select an empty environment.
func Complete(entries []string) Declaration {
	return Declaration{complete: append([]string{}, entries...)}
}

// IsComplete reports whether the declaration replaces the host environment.
func (d Declaration) IsComplete() bool { return d.complete != nil }

// Empty reports whether only the default host environment is selected.
func (d Declaration) Empty() bool {
	return !d.IsComplete() && len(d.Env) == 0 && len(d.EnvFrom) == 0 && len(d.overrides) == 0
}

// WithOverrides adds KEY=value entries after the base, imports, and explicit
// entries. Later overrides take precedence, including explicit empty values.
func (d Declaration) WithOverrides(entries ...string) Declaration {
	d.overrides = slices.Concat(d.overrides, entries)
	return d
}

// Entries returns a copy of the complete environment, or nil when the
// declaration still needs resolution against the host or its value sources.
func (d Declaration) Entries() []string {
	if !d.IsComplete() || len(d.Env) != 0 || len(d.EnvFrom) != 0 {
		return nil
	}
	return append(append([]string{}, d.complete...), d.overrides...)
}

func (d Declaration) Clone() Declaration {
	d.Env, d.EnvFrom = CloneValues(d.Env), CloneImports(d.EnvFrom)
	return d
}

// Validate checks the declaration without reading any files.
func (d Declaration) Validate() error {
	return d.validate(processRules(runtime.GOOS == "windows"))
}

func processRules(foldCase bool) Rules {
	rules := EnvRules()
	if foldCase {
		rules.Key = strings.ToLower
	}
	return rules
}

func (d Declaration) validate(rules Rules) error {
	if err := rules.Validate(d.Env, d.EnvFrom); err != nil {
		return err
	}
	for _, entries := range [][]string{d.complete, d.overrides} {
		for _, entry := range entries {
			raw := entry
			if runtime.GOOS == "windows" && strings.HasPrefix(raw, "=") {
				raw = raw[1:]
			}
			key, _, ok := strings.Cut(raw, "=")
			if !ok || key == "" || strings.ContainsRune(entry, 0) {
				return invalidArgument("env", "invalid", "contains an invalid environment entry")
			}
		}
	}
	for _, entry := range d.Env {
		if entry.ValueFrom != nil && !filepath.IsAbs(entry.ValueFrom.FileKeyRef.Path) {
			return invalidArgument("env", "file_system_required", "fileKeyRef path must be absolute")
		}
	}
	for _, source := range d.EnvFrom {
		if !filepath.IsAbs(source.FileRef.Path) {
			return invalidArgument("envFrom", "file_system_required", "fileRef path must be absolute")
		}
	}
	return nil
}

// Resolve freezes the effective child environment. A nil base inherits the
// current host environment. A non-nil base, including an empty slice, replaces
// it. Each referenced file is read once. Only accept references from callers
// trusted to read files as the SDK process.
func (d Declaration) Resolve(base []string) (Snapshot, error) {
	return d.resolve(base, processRules(runtime.GOOS == "windows"))
}

func (d Declaration) resolve(base []string, rules Rules) (Snapshot, error) {
	if err := d.validate(rules); err != nil {
		return Snapshot{}, err
	}
	if d.IsComplete() {
		base = d.complete
	} else if base == nil {
		base = os.Environ()
	}
	resolved, err := new(Resolver).resolve(rules, d.Env, d.EnvFrom)
	if err != nil {
		return Snapshot{}, err
	}
	entries := make([]string, 0, len(base)+len(resolved)+len(d.overrides))
	entries = append(entries, base...)
	for _, entry := range resolved {
		entries = append(entries, entry.Name+"="+*entry.Value)
	}
	return Snapshot{entries: append(entries, d.overrides...)}, nil
}

// ResolveForDir freezes the child environment for a process running in dir.
// When inheriting, this includes the working directory adjustments made by os/exec.
func (d Declaration) ResolveForDir(dir string) (Snapshot, error) {
	if d.IsComplete() {
		return d.Resolve(nil)
	}
	return d.Resolve((&exec.Cmd{Dir: dir}).Environ())
}

// Snapshot is a frozen child environment. It does not consult the host or files
// again. The zero value is the empty environment, not the inherited one.
type Snapshot struct {
	entries []string
}

// Entries returns a non-nil copy suitable for low-level process options.
func (s Snapshot) Entries() []string { return append([]string{}, s.entries...) }

// LaunchEntries returns a copy for os/exec. On Windows it requires SYSTEMROOT
// so os/exec cannot add the host's value to the frozen environment.
func (s Snapshot) LaunchEntries() ([]string, error) {
	return s.launchEntries(runtime.GOOS == "windows")
}

func (s Snapshot) launchEntries(windows bool) ([]string, error) {
	if windows {
		if _, ok := s.lookupEnv("SYSTEMROOT", strings.ToLower); !ok {
			return nil, invalidArgument("env", "systemroot_required", "requires SYSTEMROOT to launch a process on Windows")
		}
	}
	return s.Entries(), nil
}

// Declaration reuses the frozen environment for another step of the same launch.
func (s Snapshot) Declaration() Declaration {
	if s.entries == nil {
		return Complete(nil)
	}
	return Declaration{complete: s.entries}
}

// LookupEnv returns the last value of name, including an explicit empty value.
func (s Snapshot) LookupEnv(name string) (string, bool) {
	return s.lookupEnv(name, processRules(runtime.GOOS == "windows").Key)
}

func (s Snapshot) lookupEnv(name string, key func(string) string) (string, bool) {
	want := key(name)
	for _, entry := range slices.Backward(s.entries) {
		name, value, ok := strings.Cut(entry, "=")
		if ok && key(name) == want {
			return value, true
		}
	}
	return "", false
}
