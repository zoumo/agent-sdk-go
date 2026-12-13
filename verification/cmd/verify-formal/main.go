package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

func main() {
	selected := flag.String("case", "", "verify one case")
	flag.Parse()
	mode := strings.Join(flag.Args(), " ")
	if mode != "" && mode != "mutations" && (*selected == "" || !strings.HasPrefix(mode, "go-only ")) {
		fmt.Fprintln(os.Stderr, "usage: verify-formal [-case ID] [mutations | go-only ID]")
		os.Exit(2)
	}
	if err := run(*selected, mode); err != nil {
		command := "mise run verify:formal"
		if *selected != "" {
			command += ":" + *selected
		}
		if mode != "" {
			command += " -- " + mode
		}
		fmt.Fprintf(os.Stderr, "%v\nRerun with a fresh FORMAL_RESULTS directory: %s\n", err, command)
		os.Exit(1)
	}
}

func evidence(dir string) (string, error) {
	parent := os.TempDir()
	if dir != "" {
		parent = filepath.Dir(dir)
	}
	parent, err := filepath.Abs(parent)
	if err != nil {
		return "", err
	}
	parent, err = filepath.EvalSymlinks(parent)
	if err != nil {
		return "", err
	}
	root, err := filepath.Abs(".")
	if err != nil {
		return "", err
	}
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		return "", err
	}
	if parent == root || strings.HasPrefix(parent, root+string(os.PathSeparator)) {
		return "", errors.New("choose a fresh FORMAL_RESULTS directory outside the checkout")
	}
	if dir == "" {
		return os.MkdirTemp(parent, "formal-")
	}
	path := filepath.Join(parent, filepath.Base(dir))
	return path, os.Mkdir(path, 0o700)
}

func run(selected, mode string) error {
	dir, err := evidence(os.Getenv("FORMAL_RESULTS"))
	if err != nil {
		return err
	}
	fmt.Println("Evidence:", dir)
	log, err := os.Create(filepath.Join(dir, "run.log"))
	if err != nil {
		return err
	}
	defer log.Close()
	report := io.MultiWriter(os.Stdout, log)
	cases, err := discover(selected)
	if err != nil {
		fmt.Fprintln(report, err)
		return err
	}
	commands := [][]string{{"git", "rev-parse", "HEAD"}, {"git", "status", "--short"}, {"go", "version"}}
	if !strings.HasPrefix(mode, "go-only ") {
		commands = append(commands, []string{"java", "-version"})
	}
	for _, command := range commands {
		result := execute(".", 30*time.Second, command...)
		fmt.Fprint(report, result.text)
		if result.code != 0 {
			return fmt.Errorf("%s: %s %s: %s", cases[0].ID, strings.Join(command, " "), result.status, result.text)
		}
		if command[0] == "java" {
			version := regexp.MustCompile(`version "(\d+)`).FindStringSubmatch(result.text)
			if len(version) == 0 {
				return fmt.Errorf("%s: missing Java version, require Java 17+", cases[0].ID)
			}
			if major, err := strconv.Atoi(version[1]); err != nil || major < 17 {
				return fmt.Errorf("%s: require Java 17+, got %s", cases[0].ID, version[1])
			}
		}
	}
	return verifyCases(cases, dir, report, mode, execute)
}

type commandRunner func(string, time.Duration, ...string) result

func verifyCases(cases []manifest, dir string, report io.Writer, mode string, invoke commandRunner) error {
	var failures []error
	for _, spec := range cases {
		fmt.Fprintf(report, "\n[%s]\n", spec.ID)
		check := runner{manifest: spec, output: filepath.Join(dir, spec.ID), report: report, invoke: invoke, results: map[string]string{}}
		err := check.verify(mode)
		if err == nil {
			err = check.complete(mode)
		}
		if err != nil {
			fmt.Fprintln(report, err)
			failures = append(failures, fmt.Errorf("%s: %w", spec.ID, err))
		} else {
			fmt.Fprintln(report, spec.ID, "pass")
		}
	}
	return errors.Join(failures...)
}

type runner struct {
	manifest
	output  string
	report  io.Writer
	temp    string
	jar     string
	invoke  commandRunner
	results map[string]string
	audited map[string]bool
}

func (check *runner) complete(mode string) error {
	required := []string{"sources", "M0-replay"}
	if !strings.HasPrefix(mode, "go-only ") {
		required = append(required, "M0-tlc")
		if len(check.Lean) > 0 || len(requiredCases[check.ID]) > 0 {
			required = append(required, "lean")
		}
	}
	for _, name := range required {
		if status := check.results[name]; status != "pass" {
			return fmt.Errorf("missing successful %s result, got %q", name, status)
		}
	}
	return nil
}

func (check *runner) verify(mode string) error {
	if err := os.Mkdir(check.output, 0o700); err != nil {
		return err
	}
	temp, err := os.MkdirTemp(check.output, "work-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(temp)
	check.temp = temp
	if err := check.review(); err != nil {
		return err
	}
	check.results["sources"] = "pass"
	fmt.Fprintln(check.report, "Reviewed sources match", check.Commit)
	if id, ok := strings.CutPrefix(mode, "go-only "); ok {
		for _, change := range check.Mutations {
			if id == change.ID {
				return check.compare([]mutation{change}, false)
			}
		}
		return fmt.Errorf("unknown mutation %q", id)
	}
	if err := check.prepareModel(); err != nil {
		return err
	}
	if model := check.tlc(mutation{}); model.status != "pass" {
		return fmt.Errorf("M0-tlc %s, see M0-tlc.log", model.status)
	}
	if len(check.Lean) != 0 {
		if err := check.audit(); err != nil {
			return err
		}
	}
	if mode == "mutations" {
		return check.compare(check.Mutations, true)
	}
	replay, _ := check.goTest("replay", mutation{}, nil)
	if replay.status != "pass" {
		return fmt.Errorf("M0-replay %s, see M0-replay.log", replay.status)
	}
	return nil
}

type result struct {
	text    string
	code    int
	status  string
	seconds string
}

func execute(dir string, timeout time.Duration, args ...string) result {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	start := time.Now()
	cmd := exec.CommandContext(ctx, args[0], args[1:]...)
	cmd.Dir = dir
	cmd.WaitDelay = time.Second
	cmd.Env = append(cmd.Environ(), "GOPROXY=off", "GOENV=off", "GOWORK=off", "LEAN_PATH="+dir)
	data, err := cmd.CombinedOutput()
	out := result{text: string(data), status: "pass", seconds: fmt.Sprintf("%.3f", time.Since(start).Seconds())}
	if err != nil {
		out.status = "tool-error"
		out.code = cmd.ProcessState.ExitCode()
		if ctx.Err() != nil {
			out.status = "timeout"
		} else if out.code == -1 {
			out.text += err.Error() + "\n"
		}
	}
	return out
}

func (check *runner) record(name string, out result) result {
	if _, recorded := check.results[name]; recorded {
		out.status = "duplicate-result"
		return out
	}
	if err := os.WriteFile(filepath.Join(check.output, name+".log"), []byte(out.text), 0o600); err != nil {
		fmt.Fprintln(check.report, err)
		out.status = "tool-error"
	}
	check.results[name] = out.status
	fmt.Fprintf(check.report, "%s %s %ss\n", name, out.status, out.seconds)
	if name == "M0-replay" && out.status == "pass" {
		fmt.Fprintf(check.report, "%d required Go replays passed\n", len(check.Tests))
	}
	if out.status != "pass" && out.status != "caught" && out.status != "missed" {
		fmt.Fprintln(check.report, out.text)
	}
	return out
}
