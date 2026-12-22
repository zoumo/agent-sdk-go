package conformance

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// Each caller owns a separate result channel. Tests resolve the actual execution
// from that channel, never from the newest execution directory.
func runAgentResult(t *testing.T, env []string, fixtureDir, input, action string, extra ...string) (CommandResult, Object) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "result.jsonl")
	file, err := os.Create(path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = file.Close() })
	args := []string{"agent", action, "--fixture-dir", fixtureDir, "--result-fd", "3"}
	args = append(args, extra...)
	result := runToolWithFiles(t, env, t.TempDir(), input, []*os.File{file}, args...)
	require.NoError(t, file.Close())
	lines := strings.Split(strings.TrimSpace(string(ReadFile(t, path))), "\n")
	require.Len(t, lines, 2, result.Stderr)
	var started, completed Object
	require.NoError(t, json.Unmarshal([]byte(lines[0]), &started))
	require.NoError(t, json.Unmarshal([]byte(lines[1]), &completed))
	require.Equal(t, "running", started["status"])
	require.Equal(t, started["executionId"], completed["executionId"])
	require.Equal(t, started["connectionId"], completed["connectionId"])
	packageRoot := filepath.Join(fixtureDir, "packages", Str(completed["materialId"]))
	require.Equal(t, started["materialId"], completed["materialId"])
	require.Equal(t, started["executionSHA256"], completed["executionSHA256"])
	resultPath := ResolveFixtureReference(t, packageRoot, Str(completed["result"]))
	executionPath := ResolveFixtureReference(t, packageRoot, Str(completed["execution"]))
	require.Equal(t, completed, ReadJSON(t, resultPath))
	require.Equal(t, DigestFile(t, executionPath), completed["executionSHA256"])
	require.Equal(t, completed["executionId"], ReadJSON(t, executionPath)["executionId"])
	return result, completed
}

func TestAgentRecordSourcesDoNotLaunchDriver(t *testing.T) {
	for _, source := range []string{"case", "plan", "recording"} {
		t.Run(source, func(t *testing.T) {
			root := t.TempDir()
			agent, drivers, env := IsolatedCommands(t, root, "codex")
			marker := filepath.Join(root, "driver-launched")
			require.NoError(t, os.WriteFile(filepath.Join(drivers, "agent-sdk-testify-codex"), []byte("#!/bin/sh\ntouch "+shellQuote(marker)+"\nexit 42\n"), 0o700))
			var fixtureDir string
			switch source {
			case "case":
				fixtureDir = PrepareFixture(t, env, "--agent", "codex", "--case", "SDK-CASE-001")
			case "plan":
				fixtureDir = PrepareFixture(t, env, "--plan", WriteConsumerPlan(t, root, "public-agent"))
			case "recording":
				producer := PrepareFixture(t, env, "--agent", "codex", "--case", "SDK-CASE-001")
				material := artifactByID(t, producer, CurrentMaterialID(t, producer))
				fixtureDir = PrepareFixture(t, env, "--recording", FixtureMaterialRoot(t, producer, material))
				require.NoError(t, os.RemoveAll(producer))
			}
			descriptor := ReadJSON(t, filepath.Join(fixtureDir, "fixture.json"))
			for _, action := range []string{"record", "mock"} {
				route := Obj(Obj(descriptor["routes"])[action])
				require.Equal(t, "external-sdk", route["executor"])
				require.Len(t, Array(route["connections"]), 1)
			}
			initial := CurrentMaterialID(t, fixtureDir)
			var previousID, previousWorkspace string
			for range 2 {
				result, reference := runAgentResult(t, env, fixtureDir, requestOne, "record", "--cmd", agent, "--", "app-server", "--listen", "stdio://")
				require.Zero(t, result.Code, result.Stderr)
				require.JSONEq(t, `{"id":1,"result":{"synthetic":true}}`, result.Stdout)
				require.Equal(t, "passed", reference["status"])
				execution := ReadJSON(t, ResolveFixtureReference(t, resultPackageRoot(t, fixtureDir, reference), Str(reference["execution"])))
				executionArgs := StringsOf(execution["args"])
				require.Equal(t, "--cmd", executionArgs[0])
				require.NotContains(t, executionArgs, "--fixture-dir")
				workspace := executionOverlayPath(t, fixtureDir, execution, "workspace")
				require.NotEqual(t, previousID, reference["executionId"])
				require.NotEqual(t, previousWorkspace, workspace)
				require.NoFileExists(t, filepath.Join(workspace, "previous-execution"))
				require.NoError(t, os.WriteFile(filepath.Join(workspace, "previous-execution"), []byte("isolated"), 0o600))
				previousID, previousWorkspace = Str(reference["executionId"]), workspace
				material := Obj(reference["material"])
				require.NotEqual(t, initial, material["id"])
				require.Equal(t, CurrentMaterialID(t, fixtureDir), material["id"])
				aggregate := ReadJSON(t, ResolveFixtureReference(t, resultPackageRoot(t, fixtureDir, reference), Str(reference["result"])))
				artifact := Obj(aggregate["material"])
				require.Equal(t, Obj(execution["artifact"])["id"], artifact["id"])
				for key, value := range material {
					require.Equal(t, artifact[key], value, key)
				}
				provenance := "external"
				if source == "plan" {
					provenance = "consumer"
				}
				require.Equal(t, provenance, material["provenance"])
				materialRoot := FixtureMaterialRoot(t, fixtureDir, material)
				AssertFileHashes(t, materialRoot, Obj(ReadJSON(t, filepath.Join(materialRoot, "manifest.json"))["files"]))
				require.NoFileExists(t, filepath.Join(materialRoot, "result.json"))
				sealed := ReadAllFiles(t, materialRoot)
				// A parent business report written after capture cannot enter the material.
				WriteJSON(t, filepath.Join(root, "parent-report.json"), Object{"status": "failed"})
				replay, mockReference := runAgentResult(t, env, fixtureDir, requestOne, "mock", "--", "app-server", "--listen", "stdio://")
				require.Zero(t, replay.Code, replay.Stderr)
				require.Equal(t, "passed", mockReference["status"])
				require.Equal(t, material, mockReference["material"])
				require.NotEqual(t, reference["executionId"], mockReference["executionId"])
				require.Equal(t, "passed", ReadJSON(t, ResolveFixtureReference(t, resultPackageRoot(t, fixtureDir, mockReference), Str(mockReference["receipt"])))["status"])
				require.Equal(t, sealed, ReadAllFiles(t, materialRoot))
			}
			require.NoFileExists(t, marker)
		})
	}
}

func TestConsumerRecordAndMockWithSDKStartupArgs(t *testing.T) {
	root := t.TempDir()
	agent, _, env := IsolatedCommands(t, root, "claude")
	argvFile := filepath.Join(root, "observed-argv")
	require.NoError(t, os.WriteFile(agent, []byte("#!/bin/sh\n"+
		"printf '%s\\0' \"$@\" > "+shellQuote(argvFile)+"\n"+
		"while IFS= read -r line; do printf '%s\\n' '{\"id\":1,\"result\":{\"synthetic\":true}}'; done\n"), 0o700))
	planPath := WriteConsumerPlan(t, root, "consumer-sdk-startup-args")
	plan := ReadJSON(t, planPath)
	plan["agentType"] = "claude"
	WriteJSON(t, planPath, plan)
	fixtureDir := PrepareFixture(t, env, "--plan", planPath)

	const marker = "private-inline-settings-marker"
	native := []string{
		"--output-format", "stream-json",
		"--input-format=stream-json",
		"--permission-mode=auto",
		"--settings", `{"sandbox":{"enabled":true},"tag":"` + marker + `"}`,
		"--future-option", " leading 'quoted' argument\n", "", "--",
	}
	recordArgs := append([]string{"--cmd", agent, "--"}, native...)
	result, record := runAgentResult(t, env, fixtureDir, requestOne, "record", recordArgs...)
	require.Zero(t, result.Code, result.Stderr)
	require.Equal(t, "passed", record["status"])
	require.Equal(t, strings.Join(native, "\x00")+"\x00", string(ReadFile(t, argvFile)))
	materialRoot := FixtureMaterialRoot(t, fixtureDir, Obj(record["material"]))
	manifest := ReadJSON(t, filepath.Join(materialRoot, "raw", "manifest.json"))
	require.Empty(t, Obj(manifest["native"])["args"])
	sealed := ReadAllFiles(t, materialRoot)

	route := ReadJSON(t, filepath.Join(fixtureDir, "runtime", "routes", "mock.json"))
	connection := Obj(Array(route["connections"])[0])
	mockArgs := StringsOf(connection["args"])
	require.Equal(t, "--", mockArgs[len(mockArgs)-1])
	for _, input := range []string{requestOne, requestTwo} {
		replay := RunTool(t, env, root, input, append(slices.Clone(mockArgs), native...)...)
		if input == requestOne {
			require.Zero(t, replay.Code, replay.Stderr)
			require.Equal(t, result.Stdout, replay.Stdout)
		} else {
			require.Equal(t, 1, replay.Code, replay.Stderr)
			require.Empty(t, replay.Stdout)
			execution := LatestExecution(t, fixtureDir, "mock")
			receipt := Obj(Array(execution["connections"])[0])["receipt"]
			outcome := ReadJSON(t, ResolveFixtureReference(t, executionPackageRoot(t, fixtureDir, execution), Str(receipt)))
			require.Equal(t, "strict-replay", outcome["failureClass"])
		}
		require.NotContains(t, replay.Stderr, marker)
	}
	require.Equal(t, sealed, ReadAllFiles(t, materialRoot))
	require.NotContains(t, result.Stderr, marker)
	evidence := string(readFixtureEvidence(t, fixtureDir))
	for _, arg := range []string{marker, "--permission-mode=auto", "--future-option"} {
		require.NotContains(t, evidence, arg)
	}
}

func TestAgentFailureResultsKeepCurrent(t *testing.T) {
	root := t.TempDir()
	agent, _, env := IsolatedCommands(t, root, "codex")
	fixtureDir := PrepareFixture(t, env, "--plan", WriteConsumerPlan(t, root, "agent-failure"))
	RecordConsumer(t, env, fixtureDir, agent, requestOne)
	current := ReadFile(t, filepath.Join(fixtureDir, "current.json"))
	failing := filepath.Join(root, "failing-agent")
	require.NoError(t, os.WriteFile(failing, []byte("#!/bin/sh\necho native-failure >&2\nexit 7\n"), 0o700))
	failed, reference := runAgentResult(t, env, fixtureDir, requestTwo, "record", "--cmd", failing, "--", "app-server", "--listen", "stdio://")
	require.Equal(t, 1, failed.Code)
	require.Equal(t, "failed", reference["status"])
	require.NotContains(t, reference, "material")
	resultPackage := filepath.Join(fixtureDir, "packages", Str(reference["materialId"]))
	receiptPath := ResolveFixtureReference(t, resultPackage, Str(reference["receipt"]))
	require.FileExists(t, receiptPath)
	executionPath := ResolveFixtureReference(t, resultPackage, Str(reference["execution"]))
	require.Contains(t, string(ReadFile(t, filepath.Join(filepath.Dir(executionPath), "capture", "raw", "stderr.raw"))), "native-failure")
	require.Equal(t, current, ReadFile(t, filepath.Join(fixtureDir, "current.json")))
	bad, mockReference := runAgentResult(t, env, fixtureDir, `{"id":1,"method":"wrong"}`+"\n", "mock")
	require.Equal(t, 1, bad.Code)
	require.Equal(t, "failed", mockReference["status"])
	mockPackage := filepath.Join(fixtureDir, "packages", Str(mockReference["materialId"]))
	require.Equal(t, "failed", ReadJSON(t, ResolveFixtureReference(t, mockPackage, Str(mockReference["receipt"])))["status"])
	require.Equal(t, "failed", ReadJSON(t, ResolveFixtureReference(t, mockPackage, Str(mockReference["processReceipt"])))["status"])
	require.Equal(t, current, ReadFile(t, filepath.Join(fixtureDir, "current.json")))
}

func TestAgentCancellationPersistsOwnedExecution(t *testing.T) {
	for _, action := range []string{"record", "mock"} {
		t.Run(action, func(t *testing.T) {
			root := t.TempDir()
			agent, _, env := IsolatedCommands(t, root, "codex")
			fixtureDir := PrepareFixture(t, env, "--plan", WriteConsumerPlan(t, root, "agent-cancel"))
			RecordConsumer(t, env, fixtureDir, agent, requestOne)
			current := ReadFile(t, filepath.Join(fixtureDir, "current.json"))
			r, w, err := os.Pipe()
			require.NoError(t, err)
			defer r.Close()
			defer w.Close()
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			args := []string{"agent", action, "--fixture-dir", fixtureDir, "--result-fd", "3"}
			if action == "record" {
				args = append(args, "--cmd", agent, "--", "app-server", "--listen", "stdio://")
			}
			cmd := exec.CommandContext(ctx, os.Getenv("AGENT_REPLAY_BIN"), args...)
			cmd.Env = env
			cmd.ExtraFiles = []*os.File{w}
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
			require.NoError(t, r.SetReadDeadline(time.Now().Add(10*time.Second)))
			reader := bufio.NewReader(r)
			line, err := reader.ReadBytes('\n')
			require.NoError(t, err)
			var started Object
			require.NoError(t, json.Unmarshal(line, &started))
			require.Equal(t, "running", started["status"])
			_, err = stdin.Write([]byte(requestOne))
			require.NoError(t, err)
			_, err = bufio.NewReader(stdout).ReadBytes('\n')
			require.NoError(t, err)
			require.NoError(t, cmd.Process.Signal(syscall.SIGTERM))
			require.Error(t, cmd.Wait(), stderr.String())
			require.Equal(t, 1, cmd.ProcessState.ExitCode(), stderr.String())
			line, err = reader.ReadBytes('\n')
			require.NoError(t, err)
			var completed Object
			require.NoError(t, json.Unmarshal(line, &completed))
			require.Equal(t, started["executionId"], completed["executionId"])
			require.Equal(t, "failed", completed["status"])
			if action == "mock" {
				require.Equal(t, "canceled", completed["failureClass"])
				require.Equal(t, "canceled", ReadJSON(t, ResolveFixtureReference(t, filepath.Join(fixtureDir, "packages", Str(completed["materialId"])), Str(completed["receipt"])))["failureClass"])
			}
			resultPackage := filepath.Join(fixtureDir, "packages", Str(completed["materialId"]))
			require.Equal(t, completed, ReadJSON(t, ResolveFixtureReference(t, resultPackage, Str(completed["result"]))))
			require.FileExists(t, ResolveFixtureReference(t, resultPackage, Str(completed["receipt"])))
			require.Equal(t, current, ReadFile(t, filepath.Join(fixtureDir, "current.json")))
		})
	}
}

func TestAgentResultBackpressureIsBounded(t *testing.T) {
	for _, action := range []string{"record", "mock"} {
		t.Run(action, func(t *testing.T) {
			root := t.TempDir()
			agent, _, env := IsolatedCommands(t, root, "codex")
			fixtureDir := PrepareFixture(t, env, "--plan", WriteConsumerPlan(t, root, "result-backpressure"))
			RecordConsumer(t, env, fixtureDir, agent, requestOne)
			current := ReadFile(t, filepath.Join(fixtureDir, "current.json"))
			r, w, err := os.Pipe()
			require.NoError(t, err)
			defer r.Close()
			defer w.Close()
			fd := int(w.Fd())
			require.NoError(t, syscall.SetNonblock(fd, true))
			for {
				_, err := syscall.Write(fd, bytes.Repeat([]byte("x"), 4096))
				if err != nil {
					require.ErrorIs(t, err, syscall.EAGAIN)
					break
				}
			}
			args := []string{"agent", action, "--fixture-dir", fixtureDir, "--result-fd", "3"}
			if action == "record" {
				args = append(args, "--timeout", "50ms", "--cmd", agent, "--", "app-server", "--listen", "stdio://")
			} else {
				args = append(args, "--timeout", "0.05")
			}
			started := time.Now()
			result := runToolWithFiles(t, env, root, "", []*os.File{w}, args...)
			require.Less(t, time.Since(started), 3*time.Second, "notification ignored timeout/backpressure")
			require.Equal(t, 1, result.Code)
			require.Contains(t, result.Stderr, "timeout")
			rows := Array(FixtureIndex(t, fixtureDir)["executions"])
			require.Len(t, rows, 2)
			require.Equal(t, "failed", Obj(rows[1])["status"])
			id := Str(Obj(rows[1])["id"])
			reference := ReadJSON(t, filepath.Join(fixtureDir, "packages", Str(Obj(rows[1])["materialId"]), "executions", id, "receipts", "main.result.json"))
			require.Equal(t, id, reference["executionId"])
			require.Equal(t, "failed", reference["status"])
			require.Equal(t, current, ReadFile(t, filepath.Join(fixtureDir, "current.json")))
		})
	}
}
