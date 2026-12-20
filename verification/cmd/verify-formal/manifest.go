package main

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/pelletier/go-toml/v2"
)

type manifest struct {
	ID          string
	Commit      string
	Directories []string
	Files       []string
	Sources     map[string]string
	Module      string
	Rules       []string
	Witnesses   []string
	Lean        []string `toml:"lean,omitempty"`
	Packages    []string
	ReplayFiles []string `toml:"replay_files"`
	Existing    string
	Replay      string
	Tests       []string
	Mutations   []mutation
}

type mutation struct {
	ID       string
	Rule     string
	Source   string
	Edits    [][]string
	Replay   signature
	Existing signature
}

type signature struct {
	Test    string
	Pattern string
}

var requiredCases = map[string][]string{
	"corelease": {"preserved", "allTraces", "refuseBusy", "admitIdle", "terminal", "witnesses"},
	"interactionledger": {
		"preserved", "allTraces", "exclusive", "unknownConsumed", "stable", "isolated",
		"witnessA1", "witnessA2", "witnessA3", "witnessA4", "witnessA5",
	},
	"input": nil,
	"interrupt": {
		"allTraces", "dispatchOnce", "waiterIsolation", "freshWork", "lateFinish", "retryUnsent",
		"witnessT1", "witnessT2", "witnessT3", "witnessT4", "witnessT5",
	},
	"eventstream":     nil,
	"background":      nil,
	"sessionrecovery": nil,
}

var pendingCases = map[string]bool{
	"opencode":          true,
	"opencodelifecycle": true,
}

func discover(selected string) ([]manifest, error) {
	if _, ok := requiredCases[selected]; selected != "" && !ok {
		return nil, fmt.Errorf("unknown case %q", selected)
	}
	entries, err := os.ReadDir("verification")
	if err != nil {
		return nil, err
	}
	var cases []manifest
	missing := maps.Clone(requiredCases)
	for _, entry := range entries {
		id := entry.Name()
		if !entry.IsDir() || id == "cmd" || (selected != "" && selected != id) {
			continue
		}
		if pendingCases[id] {
			continue
		}
		path := filepath.Join("verification", id, "manifest.toml")
		if _, ok := requiredCases[id]; !ok {
			return nil, fmt.Errorf("unregistered case %q", id)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		var spec manifest
		if err := toml.NewDecoder(bytes.NewReader(data)).DisallowUnknownFields().Decode(&spec); err != nil {
			var strict *toml.StrictMissingError
			if errors.As(err, &strict) {
				return nil, fmt.Errorf("%s: %w\n%s", path, err, strict.String())
			}
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		if err := spec.validate(id); err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		delete(missing, id)
		cases = append(cases, spec)
	}
	ids := slices.Sorted(maps.Keys(missing))
	if slices.Contains(ids, "corelease") {
		ids = append([]string{"corelease"}, slices.DeleteFunc(ids, func(id string) bool { return id == "corelease" })...)
	}
	for _, id := range ids {
		if selected == "" || selected == id {
			return nil, fmt.Errorf("missing required case %s", id)
		}
	}
	return cases, nil
}

func (spec manifest) validate(id string) error {
	if spec.ID != id || !regexp.MustCompile(`^[a-z][a-z0-9]*$`).MatchString(id) {
		return fmt.Errorf("expected directory ID %q, got %q", id, spec.ID)
	}
	if !regexp.MustCompile(`^[0-9a-f]{40}$`).MatchString(spec.Commit) || len(spec.Sources) == 0 {
		return errors.New("missing reviewed commit or source hashes")
	}
	if !regexp.MustCompile(`^[A-Za-z]\w*$`).MatchString(spec.Module) || len(spec.Mutations) == 0 {
		return errors.New("missing model module or mutation controls")
	}
	for _, target := range requiredCases[id] {
		if !slices.Contains(spec.Lean, target) {
			return fmt.Errorf("missing required Lean targets including %s", target)
		}
	}
	if id == "corelease" && (len(spec.Rules) != 4 || len(spec.Witnesses) != 7 ||
		len(spec.Tests) != 9 || len(spec.Mutations) != 6 || !slices.Contains(spec.Directories, "agent/internal/corelease") ||
		!slices.Contains(spec.Files, "agent/codex/core.go")) {
		return errors.New("require 4 rules, 7 witnesses, 9 replay tests, 6 mutations and CoreLease/Codex sources")
	}
	for key, values := range map[string][]string{
		"rules": spec.Rules, "witnesses": spec.Witnesses, "lean": spec.Lean,
		"packages": spec.Packages, "replay_files": spec.ReplayFiles, "tests": spec.Tests,
	} {
		if key == "lean" && values == nil {
			continue
		}
		unique := slices.Sorted(slices.Values(values))
		if len(values) == 0 || unique[0] == "" || len(slices.Compact(unique)) != len(values) {
			return fmt.Errorf("empty or duplicate %s", key)
		}
	}
	for _, path := range slices.Concat(spec.Packages, spec.ReplayFiles, spec.Directories, spec.Files) {
		if !fs.ValidPath(path) || path == "." {
			return fmt.Errorf("invalid repository path %q", path)
		}
	}
	for _, file := range spec.ReplayFiles {
		if !strings.HasSuffix(file, "_test.go") || !slices.Contains(spec.Packages, filepath.Dir(file)) {
			return fmt.Errorf("expected a replay test file in the declared packages, got %q", file)
		}
		if _, err := os.Stat(file); err != nil {
			return err
		}
	}
	if _, err := regexp.Compile(spec.Existing); err != nil {
		return err
	}
	replay, err := regexp.Compile(spec.Replay)
	if err != nil || replay.MatchString("") {
		return fmt.Errorf("invalid replay selector %q", spec.Replay)
	}
	for _, name := range spec.Tests {
		if !replay.MatchString(name) {
			return fmt.Errorf("replay selector omits %s", name)
		}
	}
	for index, change := range spec.Mutations {
		if len(spec.Lean) > 0 && !slices.Contains(spec.Lean, spec.witness(change.ID)) {
			return fmt.Errorf("%s: missing Lean witness %s", change.ID, spec.witness(change.ID))
		}
		if !regexp.MustCompile(`^[A-Z][1-9]\d*$`).MatchString(change.ID) || change.ID[1:] != strconv.Itoa(index+1) ||
			!slices.Contains(spec.Rules, change.Rule) || spec.Sources[change.Source] == "" || len(change.Edits) == 0 {
			return fmt.Errorf("invalid mutation %d (%s), review ID, rule, source and edits", index+1, change.ID)
		}
		for _, edit := range change.Edits {
			if len(edit) != 2 || edit[0] == "" || edit[0] == edit[1] {
				return fmt.Errorf("%s: expected distinct before and after strings", change.ID)
			}
		}
		if !slices.Contains(spec.Tests, change.Replay.Test) {
			return fmt.Errorf("%s: missing replay %q", change.ID, change.Replay.Test)
		}
		for _, sig := range []signature{change.Replay, change.Existing} {
			if sig == (signature{}) {
				continue
			}
			pattern, err := regexp.Compile(sig.Pattern)
			if err != nil || sig.Test == "" || pattern.MatchString("") {
				return fmt.Errorf("%s: invalid failure signature for %s", change.ID, sig.Test)
			}
		}
	}
	return nil
}

func (spec manifest) witness(id string) string {
	if spec.ID == "corelease" && len(id) == 2 && id[0] == 'M' && id[1] >= '1' && id[1] <= '6' {
		return "witnesses"
	}
	return "witness" + id
}

func (spec manifest) review() error {
	files := slices.Clone(spec.Files)
	for _, dir := range spec.Directories {
		entries, err := os.ReadDir(dir)
		if err != nil {
			return err
		}
		for _, entry := range entries {
			name := entry.Name()
			if !entry.IsDir() && strings.HasSuffix(name, ".go") && !strings.HasSuffix(name, "_test.go") {
				files = append(files, filepath.Join(dir, name))
			}
		}
	}
	expected := maps.Clone(spec.Sources)
	var diff []string
	for _, path := range files {
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		got := fmt.Sprintf("%x", sha256.Sum256(data))
		switch want, ok := expected[path]; {
		case !ok:
			diff = append(diff, "added "+path+" "+got)
		case want != got:
			diff = append(diff, fmt.Sprintf("changed %s expected %s got %s", path, want, got))
		}
		delete(expected, path)
	}
	for path := range expected {
		diff = append(diff, "missing "+path)
	}
	if len(diff) != 0 {
		slices.Sort(diff)
		return fmt.Errorf("review required against %s:\n%s", spec.Commit, strings.Join(diff, "\n"))
	}
	return nil
}
