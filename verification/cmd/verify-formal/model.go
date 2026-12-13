package main

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

func (check *runner) copyInput(name string) error {
	data, err := os.ReadFile(filepath.Join("verification", check.ID, name))
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(check.temp, name), data, 0o600)
}

func (check *runner) prepareModel() error {
	if os.Getenv("TLA2TOOLS") == "" {
		return errors.New("set TLA2TOOLS to the pinned jar, see verification/README.md")
	}
	jar, err := os.ReadFile(os.Getenv("TLA2TOOLS"))
	if err != nil {
		return err
	}
	digest, err := os.ReadFile("verification/tla2tools.sha256")
	if err != nil {
		return err
	}
	if got := fmt.Sprintf("%x", sha256.Sum256(jar)); got != strings.TrimSpace(string(digest)) {
		return fmt.Errorf("TLC checksum mismatch: got %s", got)
	}
	check.jar, err = filepath.Abs(os.Getenv("TLA2TOOLS"))
	if err != nil {
		return err
	}
	config, err := os.ReadFile(filepath.Join("verification", check.ID, check.Module+".cfg"))
	if err != nil {
		return err
	}
	if got := strings.Join(strings.Fields(string(config)), " "); got != check.config("0") {
		return fmt.Errorf("%s.cfg: expected %q, got %q", check.Module, check.config("0"), got)
	}
	return check.copyInput(check.Module + ".tla")
}

func (check *runner) config(number string) string {
	return "CONSTANT Mutation = " + number + " INIT Init NEXT Next INVARIANT " + strings.Join(check.Rules, " ")
}

var (
	searchDone = regexp.MustCompile(`\b[1-9]\d* distinct states found, 0 states left on queue\.`)
	action     = regexp.MustCompile(`(?m)^State \d+: <(\w+) line `)
)

func classifyTLC(out result, expected string) (string, string) {
	if out.status == "timeout" {
		return "timeout", ""
	}
	if strings.Contains(out.text, "Parsing or semantic analysis failed") {
		return "compile-error", ""
	}
	if strings.Contains(out.text, "Model checking completed. No error has been found.") {
		states := searchDone.FindString(out.text)
		if out.code != 0 || states == "" {
			return "incomplete", states
		}
		if expected != "" {
			return "missed", states
		}
		return "pass", states
	}
	if strings.Contains(out.text, "Error: Invariant ") {
		var steps []string
		for _, match := range action.FindAllStringSubmatch(out.text, -1) {
			steps = append(steps, match[1])
		}
		if out.code == 12 && expected != "" && len(steps) > 0 &&
			strings.Contains("\n"+out.text+"\n", "\nError: Invariant "+expected+" is violated.\n") {
			return "caught", fmt.Sprintf("%s (%d steps) %s", expected, len(steps), strings.Join(steps, " -> "))
		}
		return "unexpected-failure", ""
	}
	return "tool-error", ""
}

func (check *runner) tlc(change mutation) result {
	start := time.Now()
	name, number := "M0", "0"
	probes := []string{change.Rule}
	if change.ID == "" {
		probes = append(probes, check.Witnesses...)
	} else {
		name, number = change.ID, change.ID[1:]
	}
	var log strings.Builder
	var status string
	for _, expected := range probes {
		config := check.config(number) + "\n"
		if change.ID == "" && expected != "" {
			config += "INVARIANT " + expected + "\n"
		}
		if err := os.WriteFile(filepath.Join(check.temp, check.Module+".cfg"), []byte(config), 0o600); err != nil {
			fmt.Fprintln(&log, err)
			status = "tool-error"
			break
		}
		out := check.invoke(check.temp, time.Minute, "java", "-Djava.io.tmpdir="+check.temp,
			"-XX:+UseParallelGC", "-cp", check.jar, "tlc2.TLC", "-workers", "1", "-fp", "0", check.Module)
		log.WriteString(out.text)
		verdict, detail := classifyTLC(out, expected)
		status = verdict
		if (expected == "" && status != "pass") || (expected != "" && status != "caught") {
			fmt.Fprintf(&log, "\nTLC exit %d, expected %s\n", out.code, strings.Join(strings.Fields(config), " "))
			break
		}
		if change.ID != "" {
			detail = "Expected counterexample " + detail
		} else if expected != "" {
			detail = "Reachability witness " + detail
			status = "pass"
		}
		fmt.Fprintln(&log, detail)
		fmt.Fprintln(check.report, detail)
	}
	if change.ID == "" && status == "pass" {
		fmt.Fprintln(check.report, "TLC passed:", strings.Join(check.Rules, ", "))
	}
	return check.record(name+"-tlc", result{text: log.String(), status: status, seconds: fmt.Sprintf("%.3f", time.Since(start).Seconds())})
}

func (check *runner) audit() error {
	pin, err := os.ReadFile("verification/lean-toolchain")
	if err != nil {
		return err
	}
	for _, name := range []string{check.Module + ".lean", "Audit.lean"} {
		if err := check.copyInput(name); err != nil {
			return err
		}
	}
	root := os.Getenv("LEAN_SYSROOT")
	if !filepath.IsAbs(root) {
		return errors.New("set LEAN_SYSROOT to the absolute path of the pinned Lean installation")
	}
	lean := filepath.Join(root, "bin", "lean")
	start := time.Now()
	version := strings.TrimPrefix(strings.TrimSpace(string(pin)), "leanprover/lean4:v")
	out := check.invoke(check.temp, 30*time.Second, lean, "--version")
	if out.code == 0 && !strings.HasPrefix(out.text, "Lean (version "+version+",") {
		out.status = "tool-error"
		out.text += "expected Lean " + version + "\n"
	}
	for _, args := range [][]string{
		{lean, "-DwarningAsError=true", "-o", check.Module + ".olean", check.Module + ".lean"},
		{lean, "-DwarningAsError=true", "Audit.lean"},
	} {
		if out.status != "pass" {
			break
		}
		step := check.invoke(check.temp, 5*time.Minute, args...)
		if step.status == "pass" && args[len(args)-1] == "Audit.lean" {
			step = check.classifyLean(step)
		}
		out.text += step.text
		out.status = step.status
		if step.code == 1 {
			out.status = "compile-error"
		}
	}
	out.seconds = fmt.Sprintf("%.3f", time.Since(start).Seconds())
	if recorded := check.record("lean", out); recorded.status != "pass" {
		return fmt.Errorf("proof audit %s, see lean.log", recorded.status)
	}
	check.audited = make(map[string]bool)
	for _, target := range check.Lean {
		check.audited[target] = true
	}
	fmt.Fprint(check.report, out.text)
	return nil
}

func (spec manifest) classifyLean(out result) result {
	if len(regexp.MustCompile(`(?m)^Axiom audit passed$`).FindAllStringIndex(out.text, 2)) != 1 {
		out.status = "incomplete"
		out.text += "missing or duplicate successful axiom audit\n"
	}
	for _, target := range spec.Lean {
		name := regexp.QuoteMeta(spec.Module + "." + target)
		report := regexp.MustCompile(`(?m)^'` + name + `' (does not depend on any axioms|depends on axioms: \[[^]\n]+\])$`)
		if len(report.FindAllStringIndex(out.text, 2)) != 1 {
			out.status = "incomplete"
			out.text += "missing or duplicate axiom report for " + target + "\n"
		}
	}
	return out
}
