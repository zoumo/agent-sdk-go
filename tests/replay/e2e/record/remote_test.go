package record

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/internal/testsupport/replaytest/conformance"
)

// Drive the installed process interactively: client EOF follows receipt of the
// response, as with an SDK, so EOF cannot discard an in-flight response.
func recordRemote(t *testing.T, env []string, fixtureDir string, remote *conformance.ControlledRemote, mode string) (conformance.CommandResult, conformance.Object) {
	t.Helper()
	r, w, err := os.Pipe()
	require.NoError(t, err)
	defer r.Close()
	defer w.Close()
	require.NoError(t, r.SetReadDeadline(time.Now().Add(10*time.Second)))
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	path := "/" + mode
	args := append([]string{"agent", "record", "--fixture-dir", fixtureDir, "--result-fd", "3"}, remote.Args(path)...)
	if mode == "deadline" {
		args = append(args, "--timeout", "1s")
	}
	cmd := exec.CommandContext(ctx, os.Getenv("AGENT_REPLAY_BIN"), args...)
	cmd.Env, cmd.ExtraFiles = env, []*os.File{w}
	stdin, err := cmd.StdinPipe()
	require.NoError(t, err)
	defer stdin.Close()
	stdout, err := cmd.StdoutPipe()
	require.NoError(t, err)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	require.NoError(t, cmd.Start())
	t.Cleanup(func() { _ = cmd.Process.Kill() })
	require.NoError(t, w.Close())
	reader := bufio.NewReader(r)
	readResult := func() conformance.Object {
		line, err := reader.ReadBytes('\n')
		require.NoError(t, err)
		var value conformance.Object
		require.NoError(t, json.Unmarshal(line, &value))
		return value
	}
	started := readResult()
	require.Equal(t, "running", started["status"])
	_, err = io.WriteString(stdin, conformance.RequestOne)
	require.NoError(t, err)
	var response []byte
	if mode == "success" || mode == "cancel" || mode == "deadline" || mode == "early" {
		response, err = bufio.NewReader(stdout).ReadBytes('\n')
		require.NoError(t, err)
		require.Equal(t, conformance.RemoteReply+"\n", string(response)) //nolint:testifylint // Exact message bytes and JSONL framing are contractual.
	}
	switch mode {
	case "success":
		require.NoError(t, stdin.Close())
	case "cancel":
		require.NoError(t, cmd.Process.Signal(syscall.SIGTERM))
	}
	remaining, err := io.ReadAll(stdout)
	require.NoError(t, err)
	waitErr := cmd.Wait()
	if mode == "success" {
		require.NoError(t, waitErr, stderr.String())
	} else {
		require.Error(t, waitErr, stderr.String())
		require.Equal(t, 1, cmd.ProcessState.ExitCode(), stderr.String())
	}
	completed := readResult()
	require.Equal(t, started["executionId"], completed["executionId"])
	require.Equal(t, completed, conformance.ReadJSON(t, conformance.ResolveFixtureReference(t, conformance.ResultPackageRoot(t, fixtureDir, completed), conformance.Str(completed["result"]))))
	require.Equal(t, conformance.DigestFile(t, conformance.ResolveFixtureReference(t, conformance.ResultPackageRoot(t, fixtureDir, completed), conformance.Str(completed["execution"]))), completed["executionSHA256"])
	select {
	case <-remote.Disconnected:
	case <-ctx.Done():
		t.Fatal("record left its connection open")
	}
	select {
	case request := <-remote.Requests:
		require.Equal(t, strings.TrimSuffix(conformance.RequestOne, "\n"), request)
	default:
		t.Fatal("service did not receive the client frame")
	}
	// No implicit shutdown RPC or additional protocol request may reach the service.
	require.Empty(t, remote.Requests)
	remote.AssertAlive(t)
	return conformance.CommandResult{Stdout: string(append(response, remaining...)), Stderr: stderr.String(), Code: cmd.ProcessState.ExitCode()}, completed
}

func TestAgentRemoteRecordLifecycle(t *testing.T) {
	root := t.TempDir()
	_, drivers, env := conformance.IsolatedCommands(t, root, "codex")
	marker := filepath.Join(root, "native-or-driver-launched")
	for _, name := range []string{"codex", "claude", "agent-sdk-testify-codex"} {
		require.NoError(t, os.WriteFile(filepath.Join(drivers, name), []byte("#!/bin/sh\ntouch "+conformance.ShellQuote(marker)+"\nexit 42\n"), 0o700))
	}
	remote := conformance.NewControlledRemote(t)
	fixtureDir := conformance.PrepareFixture(t, env, "--plan", conformance.WriteConsumerPlan(t, root, "remote-record"))
	result, reference := recordRemote(t, env, fixtureDir, remote, "success")
	require.Zero(t, result.Code, result.Stderr)
	require.Equal(t, "passed", reference["status"])
	receipt := conformance.ReadJSON(t, conformance.ResolveFixtureReference(t, conformance.ResultPackageRoot(t, fixtureDir, reference), conformance.Str(reference["receipt"])))
	require.Equal(t, "complete", receipt["captureStatus"])
	require.Equal(t, "remote-websocket", receipt["target"])
	for _, field := range []string{"remoteConnected", "remoteClosed", "clientEOF", "cleanupComplete"} {
		require.Equal(t, true, receipt[field], field)
	}
	for _, field := range []string{"nativeLaunched", "reaped"} {
		require.Equal(t, false, receipt[field], field)
	}
	require.Nil(t, receipt["nativeExitCode"])
	require.NotContains(t, receipt, "stdinEOFAction")
	material := conformance.Obj(reference["material"])
	require.Equal(t, conformance.CurrentMaterialID(t, fixtureDir), material["id"])
	artifact := conformance.ArtifactByID(t, fixtureDir, conformance.Str(material["id"]))
	materialRoot := conformance.FixtureMaterialRoot(t, fixtureDir, material)
	conformance.AssertMaterialHashes(t, materialRoot, artifact)
	raw := string(conformance.ReadFile(t, filepath.Join(materialRoot, "raw", "raw.jsonl")))
	require.Contains(t, raw, `"large":9007199254740993,"exponent":1e+09`)
	manifest := conformance.ReadJSON(t, filepath.Join(materialRoot, "raw", "manifest.json"))
	require.Equal(t, "websocket", conformance.Obj(manifest["native"])["transport"])
	require.Empty(t, conformance.Obj(manifest["native"])["executable"])
	require.Empty(t, conformance.Obj(manifest["native"])["sha256"])
	sealed := conformance.ReadAllFiles(t, materialRoot)
	exported := filepath.Join(root, "exported")
	conformance.MustRun(t, env, root, "", "export", "--fixture-dir", fixtureDir, "--output", exported)
	imported := conformance.PrepareFixture(t, env, "--recording", exported)
	replay := conformance.RunPreparedMock(t, env, imported, "", conformance.RequestOne)
	require.JSONEq(t, conformance.RemoteReply, replay.Stdout)
	for _, directory := range []string{fixtureDir, exported, imported} {
		evidence := string(conformance.ReadAllFiles(t, directory))
		for _, secret := range []string{remote.Token, remote.TokenFile, remote.Server.URL, strings.TrimPrefix(remote.Server.URL, "http")} {
			require.NotContains(t, evidence, secret)
		}
	}
	require.Equal(t, sealed, conformance.ReadAllFiles(t, materialRoot))
	require.NoFileExists(t, marker)
	require.Equal(t, remote.Token+"\n", string(conformance.ReadFile(t, remote.TokenFile)))
	remote.AssertAlive(t)
}

func TestAgentRemoteFailureKeepsCurrentAndService(t *testing.T) {
	for _, mode := range []string{"early", "cancel", "deadline", "binary", "multiline", "oversized"} {
		t.Run(mode, func(t *testing.T) {
			root := t.TempDir()
			agent, _, env := conformance.IsolatedCommands(t, root, "codex")
			remote := conformance.NewControlledRemote(t)
			fixtureDir := conformance.PrepareFixture(t, env, "--plan", conformance.WriteConsumerPlan(t, root, "remote-failure"), "--max-frame-bytes", "1024")
			conformance.RecordConsumer(t, env, fixtureDir, agent, conformance.RequestOne)
			current := conformance.ReadFile(t, filepath.Join(fixtureDir, "current.json"))
			result, reference := recordRemote(t, env, fixtureDir, remote, mode)
			require.Equal(t, 1, result.Code)
			require.Equal(t, "failed", reference["status"])
			require.NotContains(t, reference, "material")
			require.Equal(t, current, conformance.ReadFile(t, filepath.Join(fixtureDir, "current.json")))
			receiptPath := conformance.ResolveFixtureReference(t, conformance.ResultPackageRoot(t, fixtureDir, reference), conformance.Str(reference["receipt"]))
			receipt := conformance.ReadJSON(t, receiptPath)
			require.Equal(t, "failed", receipt["captureStatus"])
			require.Equal(t, true, receipt["remoteConnected"])
			require.Equal(t, true, receipt["remoteClosed"])
			require.Equal(t, true, receipt["cleanupComplete"])
			require.Equal(t, false, receipt["nativeLaunched"])
			require.Equal(t, false, receipt["reaped"])
			if mode == "cancel" || mode == "deadline" {
				reason := "canceled"
				if mode == "deadline" {
					reason = "deadline"
				}
				require.Equal(t, reason, receipt["reason"])
			}
			if mode == "early" {
				require.Contains(t, string(conformance.ReadFile(t, filepath.Join(conformance.ResultPackageRoot(t, fixtureDir, reference), "executions", conformance.Str(reference["executionId"]), "capture", "raw", "raw.jsonl"))), `"direction":"s2c"`)
			}
			// The same service and fixture accept a fresh connection after failure.
			success, _ := recordRemote(t, env, fixtureDir, remote, "success")
			require.Zero(t, success.Code, success.Stderr)
			remote.AssertAlive(t)
		})
	}
}

func TestAgentRemotePreflightAndAuthentication(t *testing.T) {
	root := t.TempDir()
	agent, _, env := conformance.IsolatedCommands(t, root, "codex")
	remote := conformance.NewControlledRemote(t)
	fixtureDir := conformance.PrepareFixture(t, env, "--plan", conformance.WriteConsumerPlan(t, root, "remote-preflight"))
	for _, extra := range [][]string{
		{"--url", remote.Args("/")[1]},
		{"--token-file", remote.TokenFile},
		{"--url", "https://localhost/", "--token-file", remote.TokenFile},
		{"--url", "ws://user:secret@localhost/", "--token-file", remote.TokenFile},
		{"--url", "ws://localhost/?token=secret", "--token-file", remote.TokenFile},
		{"--url", remote.Args("/")[1], "--token-file", filepath.Join(root, "missing")},
		append(remote.Args("/"), "--cmd", agent),
		append(remote.Args("/"), "--cmd="),
		append(remote.Args("/"), "--", "app-server"),
		append(remote.Args("/"), "--"),
	} {
		before := conformance.ReadAllFiles(t, fixtureDir)
		result := conformance.RunTool(t, env, root, "", append([]string{"agent", "record", "--fixture-dir", fixtureDir}, extra...)...)
		require.Equal(t, 1, result.Code, extra)
		require.Equal(t, before, conformance.ReadAllFiles(t, fixtureDir))
	}
	for _, token := range []string{"", "invalid token"} {
		require.NoError(t, os.WriteFile(remote.TokenFile, []byte(token), 0o600))
		before := conformance.ReadAllFiles(t, fixtureDir)
		result := conformance.RunTool(t, env, root, "", append([]string{"agent", "record", "--fixture-dir", fixtureDir}, remote.Args("/")...)...)
		require.Equal(t, 1, result.Code)
		require.Equal(t, before, conformance.ReadAllFiles(t, fixtureDir))
	}
	require.NoError(t, os.WriteFile(remote.TokenFile, []byte(remote.Token), 0o600))
	require.NoError(t, os.Chmod(remote.TokenFile, 0o644))
	before := conformance.ReadAllFiles(t, fixtureDir)
	badPermissions := conformance.RunTool(t, env, root, "", append([]string{"agent", "record", "--fixture-dir", fixtureDir}, remote.Args("/")...)...)
	require.Equal(t, 1, badPermissions.Code)
	require.Equal(t, before, conformance.ReadAllFiles(t, fixtureDir))
	require.NoError(t, os.Chmod(remote.TokenFile, 0o600))
	// An actual authentication rejection is an execution failure with a receipt.
	require.NoError(t, os.WriteFile(remote.TokenFile, []byte("wrong-private-bearer"), 0o600))
	failed, reference := conformance.RunAgentResult(t, env, fixtureDir, "", "record", remote.Args("/")...)
	require.Equal(t, 1, failed.Code)
	require.Equal(t, "failed", reference["status"])
	receipt := conformance.ReadJSON(t, conformance.ResolveFixtureReference(t, conformance.ResultPackageRoot(t, fixtureDir, reference), conformance.Str(reference["receipt"])))
	require.NotEqual(t, true, receipt["remoteConnected"])
	require.Equal(t, true, receipt["cleanupComplete"])
	require.Equal(t, false, receipt["nativeLaunched"])
	require.NotContains(t, failed.Stderr, "wrong-private-bearer")
	require.NotContains(t, string(conformance.ReadAllFiles(t, fixtureDir)), "wrong-private-bearer")
	remote.AssertAlive(t)
}

func TestRemoteTokenStaysOutsideFixtureEvidence(t *testing.T) {
	root := t.TempDir()
	_, _, env := conformance.IsolatedCommands(t, root, "codex")
	remote := conformance.NewControlledRemote(t)
	fixtureDir := conformance.PrepareFixture(t, env, "--plan", conformance.WriteConsumerPlan(t, root, "runtime-token"))
	token := []byte(remote.Token + "\n")
	path := filepath.Join(fixtureDir, "source", "remote-token.private")
	require.NoError(t, os.WriteFile(path, token, 0o600))
	before := conformance.ReadAllFiles(t, fixtureDir)
	rejected := conformance.RunTool(t, env, root, "", "agent", "record", "--fixture-dir", fixtureDir, "--url", remote.Args("/")[1], "--token-file", path)
	require.Equal(t, 1, rejected.Code)
	require.Contains(t, rejected.Stderr, "token file must be outside fixture evidence")
	require.Equal(t, before, conformance.ReadAllFiles(t, fixtureDir))
	require.NoError(t, os.Remove(path))
	remote.TokenFile = filepath.Join(fixtureDir, "runtime", "remote-token.private")
	require.NoError(t, os.WriteFile(remote.TokenFile, token, 0o600))
	result, reference := recordRemote(t, env, fixtureDir, remote, "success")
	require.Zero(t, result.Code, result.Stderr)
	require.Equal(t, "passed", reference["status"])
	exported := filepath.Join(root, "exported")
	conformance.MustRun(t, env, root, "", "export", "--fixture-dir", fixtureDir, "--output", exported)
	require.NotContains(t, string(conformance.ReadAllFiles(t, exported)), remote.Token)
}

func TestAgentRemoteEarlyCloseBoundsBackpressuredDrain(t *testing.T) {
	root := t.TempDir()
	_, _, env := conformance.IsolatedCommands(t, root, "codex")
	remote := conformance.NewControlledRemote(t)
	fixtureDir := conformance.PrepareFixture(t, env, "--plan", conformance.WriteConsumerPlan(t, root, "remote-backpressure"))
	r, w, err := os.Pipe()
	require.NoError(t, err)
	defer r.Close()
	defer w.Close()
	// Fill the caller's stdout before starting capture. The bridge can observe
	// the small response and remote close while journal output remains blocked.
	fd := int(w.Fd())
	require.NoError(t, syscall.SetNonblock(fd, true))
	for {
		_, err := syscall.Write(fd, bytes.Repeat([]byte("x"), 4096))
		if err != nil {
			require.ErrorIs(t, err, syscall.EAGAIN)
			break
		}
	}
	resultPath := filepath.Join(root, "results.jsonl")
	resultFile, err := os.Create(resultPath)
	require.NoError(t, err)
	defer resultFile.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	args := append([]string{"agent", "record", "--fixture-dir", fixtureDir, "--result-fd", "3"}, remote.Args("/early")...)
	cmd := exec.CommandContext(ctx, os.Getenv("AGENT_REPLAY_BIN"), args...)
	cmd.Env, cmd.ExtraFiles, cmd.Stdout = env, []*os.File{resultFile}, w
	stdin, err := cmd.StdinPipe()
	require.NoError(t, err)
	defer stdin.Close()
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	started := time.Now()
	require.NoError(t, cmd.Start())
	t.Cleanup(func() { _ = cmd.Process.Kill() })
	_, err = io.WriteString(stdin, conformance.RequestOne)
	require.NoError(t, err)
	require.Error(t, cmd.Wait(), stderr.String())
	require.Equal(t, 1, cmd.ProcessState.ExitCode(), stderr.String())
	require.Less(t, time.Since(started), 5*time.Second, "early remote failure waited indefinitely for stdout")
	require.NoError(t, resultFile.Close())
	lines := strings.Split(strings.TrimSpace(string(conformance.ReadFile(t, resultPath))), "\n")
	require.Len(t, lines, 2)
	var reference conformance.Object
	require.NoError(t, json.Unmarshal([]byte(lines[1]), &reference))
	require.Equal(t, "failed", reference["status"])
	receiptPath := conformance.ResolveFixtureReference(t, conformance.ResultPackageRoot(t, fixtureDir, reference), conformance.Str(reference["receipt"]))
	receipt := conformance.ReadJSON(t, receiptPath)
	require.Contains(t, conformance.Str(receipt["error"]), "drain exceeded cleanup deadline")
	require.Equal(t, true, receipt["cleanupComplete"])
	require.Equal(t, true, receipt["remoteClosed"])
	require.Equal(t, false, receipt["nativeLaunched"])
	require.Contains(t, string(conformance.ReadFile(t, filepath.Join(conformance.ResultPackageRoot(t, fixtureDir, reference), "executions", conformance.Str(reference["executionId"]), "capture", "raw", "raw.jsonl"))), `"large":9007199254740993`)
	remote.AssertAlive(t)
	// A fresh execution can use the same caller-owned service after cleanup.
	select {
	case <-remote.Disconnected:
	case <-ctx.Done():
		t.Fatal("connection was not released")
	}
	require.Equal(t, strings.TrimSuffix(conformance.RequestOne, "\n"), <-remote.Requests)
	require.Empty(t, remote.Requests)
	success, _ := recordRemote(t, env, fixtureDir, remote, "success")
	require.Zero(t, success.Code, success.Stderr)
}
