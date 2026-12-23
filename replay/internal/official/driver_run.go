package official

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/zoumo/agent-sdk-go/internal/replay/tool"
	"github.com/zoumo/agent-sdk-go/replay/internal/lifecycle"
)

type driverRunOptions struct {
	Activity   *lifecycle.OfficialRun
	Driver     string
	Env        map[string]string
	Workspace  string
	Root       string
	PrivateDir string
	Material   tool.Object
	Runtime    tool.Object
	Peers      map[string]tool.Command
	ReportFile string
	// Inspect may add policy-owned evidence after the process and reports are
	// available. The runner hashes its writes together with the driver tree.
	Inspect func(outcome, report tool.Object, priorErr error) error
}

type driverRunResult struct {
	Process            tool.Object
	Outcome            tool.Object
	Report             tool.Object
	ProcessGroupFailed bool
}

func runDriver(ctx context.Context, o driverRunOptions) (result *driverRunResult, runErr error) {
	if err := validateDriverRuntime(o.Runtime); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(o.Root, 0o700); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(o.PrivateDir, 0o700); err != nil {
		return nil, err
	}
	var credentials tool.CaptureCredentials
	if o.Runtime["replay"] == false {
		credentials = tool.NewCaptureCredentials(tool.CaptureEnvironmentCredentials(o.Env))
	}
	output := o.Root
	if !credentials.Empty() {
		output = filepath.Join(o.PrivateDir, "driver-output")
		if err := os.Mkdir(output, 0o700); err != nil {
			return nil, err
		}
		defer func() { runErr = errors.Join(runErr, os.RemoveAll(output)) }()
		o.Runtime["output"] = output
	}
	self, err := os.Executable()
	if err != nil {
		return nil, err
	}
	peer := DriverPeer{}
	results := tool.Object{}
	for id, command := range o.Peers {
		results[id] = filepath.Join(o.Root, "peer-"+id+".results.jsonl")
		request := filepath.Join(o.PrivateDir, "peer-"+id+".json")
		if err := tool.WriteJSON(request, command); err != nil {
			return nil, err
		}
		launcher, err := WritePeerLauncher(o.PrivateDir, id, tool.Command{Command: self, Args: []string{
			"--internal-peer",
			"--request", request,
			"--lifecycle", filepath.Join(o.Root, "peer-"+id+".process.json"),
			"--results", tool.Str(results[id]),
		}})
		if err != nil {
			return nil, err
		}
		entry := tool.Command{Command: launcher}
		switch id {
		case "main":
			peer.Command = entry
		case "probe":
			peer.Probe = &entry
		default:
			return nil, fmt.Errorf("unsupported driver connection %s", id)
		}
	}
	o.Runtime["fixtureDir"] = o.Activity.FixtureDir
	o.Runtime["agentResults"] = results
	o.Runtime["peer"] = peer
	runtimePath := filepath.Join(o.PrivateDir, "runtime.json")
	if err := tool.WriteJSON(runtimePath, o.Runtime); err != nil {
		return nil, err
	}
	materials := filepath.Join(o.PrivateDir, "materials")
	if err := os.MkdirAll(materials, 0o700); err != nil {
		return nil, err
	}
	if err := tool.WriteJSON(filepath.Join(materials, "case.json"), o.Material); err != nil {
		return nil, err
	}
	requestPath := filepath.Join(o.PrivateDir, "request.json")
	if err := tool.WriteJSON(requestPath, Request{Case: tool.Str(o.Material["caseId"]), Materials: materials, Runtime: runtimePath}); err != nil {
		return nil, err
	}
	stdout, err := os.OpenFile(filepath.Join(o.Root, "stdout.log"), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, err
	}
	stderr, err := os.OpenFile(filepath.Join(o.Root, "stderr.log"), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, errors.Join(err, stdout.Close())
	}
	cmd := exec.CommandContext(context.WithoutCancel(ctx), o.Driver, "--request", requestPath)
	stdoutWriter, flushStdout := credentials.RedactWriter(stdout)
	stderrWriter, flushStderr := credentials.RedactWriter(stderr)
	cmd.Env, cmd.Dir, cmd.Stdout, cmd.Stderr = environment(o.Env), o.Workspace, stdoutWriter, stderrWriter
	if !credentials.Empty() {
		cmd.WaitDelay = 2 * time.Second
	}
	runErr = o.Activity.WaitDriver(ctx, cmd)
	runErr = errors.Join(runErr, flushStdout(runErr != nil), flushStderr(runErr != nil), stdout.Close(), stderr.Close())
	result = &driverRunResult{
		Process: tool.Object{"started": cmd.Process != nil, "reaped": cmd.ProcessState != nil, "cleanupComplete": cmd.ProcessState != nil},
	}
	if cmd.ProcessState != nil {
		result.Process["exitCode"] = cmd.ProcessState.ExitCode()
	}
	if cmd.Process != nil {
		pid := cmd.Process.Pid
		result.Process["pid"] = pid
		if err := tool.WaitProcessGroup(pid); err != nil {
			result.Process["cleanupComplete"] = false
			result.ProcessGroupFailed = true
			runErr = errors.Join(runErr, err)
		} else if err := o.Activity.TrackProcess("driver", "stopped", pid); err != nil {
			runErr = errors.Join(runErr, err)
		}
	}
	if output != o.Root && !result.ProcessGroupFailed {
		runErr = errors.Join(runErr, preserveDriverOutput(output, o.Root, credentials))
	}
	outcomeErr := tool.ReadJSON(filepath.Join(o.Root, "result.json"), &result.Outcome)
	reportErr := tool.ReadJSON(filepath.Join(o.Root, o.ReportFile), &result.Report)
	runErr = errors.Join(runErr, outcomeErr, reportErr)
	if o.Inspect != nil {
		runErr = errors.Join(runErr, o.Inspect(result.Outcome, result.Report, runErr))
	}
	// Each output has a single final owner; launch inputs stay in runtime.
	if _, err := os.Stat(filepath.Join(o.Root, "result.json")); err == nil {
		runErr = errors.Join(runErr, os.Rename(filepath.Join(o.Root, "result.json"), filepath.Join(o.Root, "driver-result.json")))
	}
	if !result.ProcessGroupFailed {
		if err := sealPeerEvidence(o.Activity, o.Root, o.Peers); err != nil {
			result.ProcessGroupFailed = true
			runErr = errors.Join(runErr, err)
		}
	}
	_ = os.Remove(filepath.Join(o.Root, "origin.json"))
	return result, runErr
}

var errDriverCredentials = errors.New("official driver output contains a sensitive environment value")

func preserveDriverOutput(source, target string, credentials tool.CaptureCredentials) error {
	var result error
	walkErr := filepath.WalkDir(source, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || path == source {
			return err
		}
		rel, err := filepath.Rel(source, path)
		if err != nil {
			return err
		}
		if credentials.Contains([]byte(filepath.ToSlash(rel))) {
			result = errors.Join(result, errDriverCredentials)
			if entry.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		destination := filepath.Join(target, rel)
		if entry.IsDir() {
			if err := os.Mkdir(destination, 0o700); err != nil {
				result = errors.Join(result, err)
				return filepath.SkipDir
			}
			return nil
		}
		if !entry.Type().IsRegular() {
			result = errors.Join(result, errors.New("unsafe official driver output file"))
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			result = errors.Join(result, err)
			return nil
		}
		if credentials.Contains(data) {
			result = errors.Join(result, errDriverCredentials)
			return nil
		}
		file, err := os.OpenFile(destination, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			result = errors.Join(result, err)
			return nil
		}
		_, err = file.Write(data)
		result = errors.Join(result, err, file.Close())
		return nil
	})
	return errors.Join(result, walkErr)
}
