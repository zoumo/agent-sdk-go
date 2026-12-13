package main

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

func (check *runner) overlay(suite string, change mutation) (string, error) {
	replacements := map[string]string{}
	if suite == "existing" {
		for _, path := range check.ReplayFiles {
			replacements[path] = ""
		}
	}
	if change.ID != "" {
		data, err := os.ReadFile(change.Source)
		if err != nil {
			return "", err
		}
		text := string(data)
		for _, edit := range change.Edits {
			if strings.Count(text, edit[0]) != 1 {
				return "", fmt.Errorf("%s: review changed source in %s at %q", change.ID, change.Source, edit[0])
			}
			text = strings.Replace(text, edit[0], edit[1], 1)
		}
		path := filepath.Join(check.temp, filepath.Base(change.Source))
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			return "", err
		}
		replacements[change.Source] = path
	}
	if len(replacements) == 0 {
		return "", nil
	}
	data, err := json.Marshal(map[string]map[string]string{"Replace": replacements})
	if err != nil {
		return "", err
	}
	path := filepath.Join(check.temp, "overlay.json")
	return path, os.WriteFile(path, data, 0o600)
}

type testSet map[string]bool

func (spec manifest) classifyGo(out result, suite string, change mutation, expected testSet) (string, testSet) {
	switch {
	case out.status == "timeout" || strings.Contains(out.text, "timed out"):
		return "timeout", nil
	case strings.Contains(out.text, "[build failed]") || strings.Contains(out.text, `"Action":"build-fail"`):
		return "compile-error", nil
	case (out.code != 0 && out.code != 1) || strings.Contains(out.text, "panic:") || strings.Contains(out.text, "DATA RACE"):
		return "tool-error", nil
	}
	sig := change.Replay
	if suite == "existing" {
		sig = change.Existing
	}
	tests, finished, names := testSet{}, testSet{}, testSet{}
	packages, started := testSet{}, testSet{}
	var output strings.Builder
	var failed, matched bool
	replay := regexp.MustCompile(spec.Replay)
	for line := range strings.Lines(out.text) {
		var event struct{ Package, Action, Test, Output string }
		if err := json.Unmarshal([]byte(line), &event); err != nil {
			return "tool-error", nil
		}
		pkg := strings.TrimPrefix(event.Package, "github.com/zoumo/agent-sdk-go/")
		key := event.Package + "/" + event.Test
		switch event.Action {
		case "skip":
			return "not-covered", nil
		case "run":
			if tests[key] || event.Test == "" || event.Package == "" {
				return "invalid-result", nil
			}
			if suite == "existing" && replay.MatchString(event.Test) {
				return "unexpected-replay", nil
			}
			tests[key] = true
			names[event.Test] = true
			started[pkg] = true
		case "fail", "pass":
			if event.Test == "" {
				if packages[pkg] || pkg == "" {
					return "invalid-result", nil
				}
				packages[pkg] = true
			} else {
				if !tests[key] || finished[key] {
					return "invalid-result", nil
				}
				finished[key] = true
			}
			if event.Action == "fail" {
				failed = true
				matched = matched || (event.Test != "" && event.Test == sig.Test)
			}
		case "output":
			if event.Test != "" && event.Test == sig.Test {
				output.WriteString(event.Output)
			}
		}
	}
	if len(tests) == 0 || !maps.Equal(tests, finished) || !maps.Equal(started, packages) || len(packages) != len(spec.Packages) ||
		(expected != nil && !maps.Equal(tests, expected)) {
		return "not-covered", tests
	}
	for _, pkg := range spec.Packages {
		if !packages[pkg] {
			return "not-covered", tests
		}
	}
	if suite != "existing" {
		for _, name := range spec.Tests {
			if !names[name] {
				return "not-covered", tests
			}
		}
	}
	if failed != (out.code == 1) {
		return "tool-error", tests
	}
	if change.ID == "" {
		if failed {
			return "baseline-failure", tests
		}
		return "pass", tests
	}
	if !failed {
		return "missed", tests
	}
	if matched && regexp.MustCompile(sig.Pattern).MatchString(output.String()) {
		return "caught", tests
	}
	return "unexpected-failure", tests
}

func (check *runner) goTest(suite string, change mutation, expected testSet) (result, testSet) {
	name := change.ID
	if name == "" {
		name = "M0"
	}
	name += "-" + suite
	args := []string{"go", "test", "-buildvcs=true", "-json", "-count=1", "-timeout=30s"}
	switch suite {
	case "existing":
		if check.Existing != "" {
			args = append(args, "-run", check.Existing)
		}
	case "replay":
		args = append(args, "-run", check.Replay)
	case "restored":
		if check.Existing != "" {
			args = append(args, "-run", check.Existing+"|"+check.Replay)
		}
	}
	overlay, err := check.overlay(suite, change)
	if err != nil {
		return check.record(name, result{status: "tool-error", text: err.Error()}), nil
	}
	if overlay != "" {
		args = append(args, "-overlay", overlay)
	}
	for _, pkg := range check.Packages {
		args = append(args, "./"+pkg)
	}
	out := check.invoke(".", 150*time.Second, args...)
	status, tests := check.classifyGo(out, suite, change, expected)
	out.status = status
	return check.record(name, out), tests
}
