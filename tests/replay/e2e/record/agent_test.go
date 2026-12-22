package record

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

	"github.com/zoumo/agent-sdk-go/internal/testsupport/replaytest/conformance"
)

func TestAgentRecordSourcesDoNotLaunchDriver(t *testing.T) {
	for _, source := range []string{"case", "plan", "recording"} {
		t.Run(source, func(t *testing.T) {
			root := t.TempDir()
			agent, drivers, env := conformance.IsolatedCommands(t, root, "codex")
			marker := filepath.Join(root, "driver-launched")
			require.NoError(t, os.WriteFile(filepath.Join(drivers, "agent-sdk-testify-codex"), []byte("#!/bin/sh\ntouch "+conformance.ShellQuote(marker)+"\nexit 42\n"), 0o700))
			var fixtureDir string
			switch source {
			case "case":
				fixtureDir = conformance.PrepareFixture(t, env, "--agent", "codex", "--case", "conversation.follow-up")
			case "plan":
				fixtureDir = conformance.PrepareFixture(t, env, "--plan", conformance.WriteConsumerPlan(t, root, "public-agent"))
			case "recording":
				producer := conformance.PrepareFixture(t, env, "--agent", "codex", "--case", "conversation.follow-up")
				material := conformance.ArtifactByID(t, producer, conformance.CurrentMaterialID(t, producer))
				fixtureDir = conformance.PrepareFixture(t, env, "--recording", conformance.FixtureMaterialRoot(t, producer, material))
				require.NoError(t, os.RemoveAll(producer))
			}
			descriptor := conformance.ReadJSON(t, filepath.Join(fixtureDir, "fixture.json"))
			for _, action := range []string{"record", "mock"} {
				route := conformance.Obj(conformance.Obj(descriptor["routes"])[action])
				require.Equal(t, "external-sdk", route["executor"])
				require.Len(t, conformance.Array(route["connections"]), 1)
			}
			initial := conformance.CurrentMaterialID(t, fixtureDir)
			var previousID, previousWorkspace string
			for range 2 {
				result, reference := conformance.RunAgentResult(t, env, fixtureDir, conformance.RequestOne, "record", "--cmd", agent, "--", "app-server", "--listen", "stdio://")
				require.Zero(t, result.Code, result.Stderr)
				require.JSONEq(t, `{"id":1,"result":{"synthetic":true}}`, result.Stdout)
				require.Equal(t, "passed", reference["status"])
				execution := conformance.ReadJSON(t, conformance.ResolveFixtureReference(t, conformance.ResultPackageRoot(t, fixtureDir, reference), conformance.Str(reference["execution"])))
				executionArgs := conformance.StringsOf(execution["args"])
				require.Equal(t, "--cmd", executionArgs[0])
				require.NotContains(t, executionArgs, "--fixture-dir")
				workspace := conformance.ExecutionOverlayPath(t, fixtureDir, execution, "workspace")
				require.NotEqual(t, previousID, reference["executionId"])
				require.NotEqual(t, previousWorkspace, workspace)
				require.NoFileExists(t, filepath.Join(workspace, "previous-execution"))
				require.NoError(t, os.WriteFile(filepath.Join(workspace, "previous-execution"), []byte("isolated"), 0o600))
				previousID, previousWorkspace = conformance.Str(reference["executionId"]), workspace
				material := conformance.Obj(reference["material"])
				require.NotEqual(t, initial, material["id"])
				require.Equal(t, conformance.CurrentMaterialID(t, fixtureDir), material["id"])
				aggregate := conformance.ReadJSON(t, conformance.ResolveFixtureReference(t, conformance.ResultPackageRoot(t, fixtureDir, reference), conformance.Str(reference["result"])))
				artifact := conformance.Obj(aggregate["material"])
				require.Equal(t, conformance.Obj(execution["artifact"])["id"], artifact["id"])
				for key, value := range material {
					require.Equal(t, artifact[key], value, key)
				}
				provenance := "external"
				if source == "plan" {
					provenance = "consumer"
				}
				require.Equal(t, provenance, material["provenance"])
				materialRoot := conformance.FixtureMaterialRoot(t, fixtureDir, material)
				conformance.AssertFileHashes(t, materialRoot, conformance.Obj(conformance.ReadJSON(t, filepath.Join(materialRoot, "manifest.json"))["files"]))
				require.NoFileExists(t, filepath.Join(materialRoot, "result.json"))
				sealed := conformance.ReadAllFiles(t, materialRoot)
				// A parent business report written after capture cannot enter the material.
				conformance.WriteJSON(t, filepath.Join(root, "parent-report.json"), conformance.Object{"status": "failed"})
				replay, mockReference := conformance.RunAgentResult(t, env, fixtureDir, conformance.RequestOne, "mock", "--", "app-server", "--listen", "stdio://")
				require.Zero(t, replay.Code, replay.Stderr)
				require.Equal(t, "passed", mockReference["status"])
				require.Equal(t, material, mockReference["material"])
				require.NotEqual(t, reference["executionId"], mockReference["executionId"])
				require.Equal(t, "passed", conformance.ReadJSON(t, conformance.ResolveFixtureReference(t, conformance.ResultPackageRoot(t, fixtureDir, mockReference), conformance.Str(mockReference["receipt"])))["status"])
				require.Equal(t, sealed, conformance.ReadAllFiles(t, materialRoot))
			}
			require.NoFileExists(t, marker)
		})
	}
}

func TestConsumerRecordAndMockWithSDKStartupArgs(t *testing.T) {
	root := t.TempDir()
	agent, _, env := conformance.IsolatedCommands(t, root, "claude")
	argvFile := filepath.Join(root, "observed-argv")
	require.NoError(t, os.WriteFile(agent, []byte("#!/bin/sh\n"+
		"printf '%s\\0' \"$@\" > "+conformance.ShellQuote(argvFile)+"\n"+
		"while IFS= read -r line; do printf '%s\\n' '{\"id\":1,\"result\":{\"synthetic\":true}}'; done\n"), 0o700))
	planPath := conformance.WriteConsumerPlan(t, root, "consumer-sdk-startup-args")
	plan := conformance.ReadJSON(t, planPath)
	plan["agentType"] = "claude"
	conformance.WriteJSON(t, planPath, plan)
	fixtureDir := conformance.PrepareFixture(t, env, "--plan", planPath)

	const marker = "private-inline-settings-marker"
	native := []string{
		"--output-format", "stream-json",
		"--input-format=stream-json",
		"--permission-mode=auto",
		"--settings", `{"sandbox":{"enabled":true},"tag":"` + marker + `"}`,
		"--future-option", " leading 'quoted' argument\n", "", "--",
	}
	recordArgs := append([]string{"--cmd", agent, "--"}, native...)
	result, record := conformance.RunAgentResult(t, env, fixtureDir, conformance.RequestOne, "record", recordArgs...)
	require.Zero(t, result.Code, result.Stderr)
	require.Equal(t, "passed", record["status"])
	require.Equal(t, strings.Join(native, "\x00")+"\x00", string(conformance.ReadFile(t, argvFile)))
	materialRoot := conformance.FixtureMaterialRoot(t, fixtureDir, conformance.Obj(record["material"]))
	manifest := conformance.ReadJSON(t, filepath.Join(materialRoot, "raw", "manifest.json"))
	require.Empty(t, conformance.Obj(manifest["native"])["args"])
	sealed := conformance.ReadAllFiles(t, materialRoot)

	route := conformance.ReadJSON(t, filepath.Join(fixtureDir, "runtime", "routes", "mock.json"))
	connection := conformance.Obj(conformance.Array(route["connections"])[0])
	mockArgs := conformance.StringsOf(connection["args"])
	require.Equal(t, "--", mockArgs[len(mockArgs)-1])
	for _, input := range []string{conformance.RequestOne, conformance.RequestTwo} {
		replay := conformance.RunTool(t, env, root, input, append(slices.Clone(mockArgs), native...)...)
		if input == conformance.RequestOne {
			require.Zero(t, replay.Code, replay.Stderr)
			require.Equal(t, result.Stdout, replay.Stdout)
		} else {
			require.Equal(t, 1, replay.Code, replay.Stderr)
			require.Empty(t, replay.Stdout)
			execution := conformance.LatestExecution(t, fixtureDir, "mock")
			receipt := conformance.Obj(conformance.Array(execution["connections"])[0])["receipt"]
			outcome := conformance.ReadJSON(t, conformance.ResolveFixtureReference(t, conformance.ExecutionPackageRoot(t, fixtureDir, execution), conformance.Str(receipt)))
			require.Equal(t, "strict-replay", outcome["failureClass"])
		}
		require.NotContains(t, replay.Stderr, marker)
	}
	require.Equal(t, sealed, conformance.ReadAllFiles(t, materialRoot))
	require.NotContains(t, result.Stderr, marker)
	evidence := string(conformance.ReadFixtureEvidence(t, fixtureDir))
	for _, arg := range []string{marker, "--permission-mode=auto", "--future-option"} {
		require.NotContains(t, evidence, arg)
	}
}

func TestAgentFailureResultsKeepCurrent(t *testing.T) {
	root := t.TempDir()
	agent, _, env := conformance.IsolatedCommands(t, root, "codex")
	fixtureDir := conformance.PrepareFixture(t, env, "--plan", conformance.WriteConsumerPlan(t, root, "agent-failure"))
	conformance.RecordConsumer(t, env, fixtureDir, agent, conformance.RequestOne)
	current := conformance.ReadFile(t, filepath.Join(fixtureDir, "current.json"))
	failing := filepath.Join(root, "failing-agent")
	require.NoError(t, os.WriteFile(failing, []byte("#!/bin/sh\necho native-failure >&2\nexit 7\n"), 0o700))
	failed, reference := conformance.RunAgentResult(t, env, fixtureDir, conformance.RequestTwo, "record", "--cmd", failing, "--", "app-server", "--listen", "stdio://")
	require.Equal(t, 1, failed.Code)
	require.Equal(t, "failed", reference["status"])
	require.NotContains(t, reference, "material")
	resultPackage := filepath.Join(fixtureDir, "packages", conformance.Str(reference["materialId"]))
	receiptPath := conformance.ResolveFixtureReference(t, resultPackage, conformance.Str(reference["receipt"]))
	require.FileExists(t, receiptPath)
	executionPath := conformance.ResolveFixtureReference(t, resultPackage, conformance.Str(reference["execution"]))
	require.Contains(t, string(conformance.ReadFile(t, filepath.Join(filepath.Dir(executionPath), "capture", "raw", "stderr.raw"))), "native-failure")
	require.Equal(t, current, conformance.ReadFile(t, filepath.Join(fixtureDir, "current.json")))
	bad, mockReference := conformance.RunAgentResult(t, env, fixtureDir, `{"id":1,"method":"wrong"}`+"\n", "mock")
	require.Equal(t, 1, bad.Code)
	require.Equal(t, "failed", mockReference["status"])
	mockPackage := filepath.Join(fixtureDir, "packages", conformance.Str(mockReference["materialId"]))
	require.Equal(t, "failed", conformance.ReadJSON(t, conformance.ResolveFixtureReference(t, mockPackage, conformance.Str(mockReference["receipt"])))["status"])
	require.Equal(t, "failed", conformance.ReadJSON(t, conformance.ResolveFixtureReference(t, mockPackage, conformance.Str(mockReference["processReceipt"])))["status"])
	require.Equal(t, current, conformance.ReadFile(t, filepath.Join(fixtureDir, "current.json")))
}

func TestAgentCancellationPersistsOwnedExecution(t *testing.T) {
	for _, action := range []string{"record", "mock"} {
		t.Run(action, func(t *testing.T) {
			root := t.TempDir()
			agent, _, env := conformance.IsolatedCommands(t, root, "codex")
			fixtureDir := conformance.PrepareFixture(t, env, "--plan", conformance.WriteConsumerPlan(t, root, "agent-cancel"))
			conformance.RecordConsumer(t, env, fixtureDir, agent, conformance.RequestOne)
			current := conformance.ReadFile(t, filepath.Join(fixtureDir, "current.json"))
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
			var started conformance.Object
			require.NoError(t, json.Unmarshal(line, &started))
			require.Equal(t, "running", started["status"])
			_, err = stdin.Write([]byte(conformance.RequestOne))
			require.NoError(t, err)
			_, err = bufio.NewReader(stdout).ReadBytes('\n')
			require.NoError(t, err)
			require.NoError(t, cmd.Process.Signal(syscall.SIGTERM))
			require.Error(t, cmd.Wait(), stderr.String())
			require.Equal(t, 1, cmd.ProcessState.ExitCode(), stderr.String())
			line, err = reader.ReadBytes('\n')
			require.NoError(t, err)
			var completed conformance.Object
			require.NoError(t, json.Unmarshal(line, &completed))
			require.Equal(t, started["executionId"], completed["executionId"])
			require.Equal(t, "failed", completed["status"])
			if action == "mock" {
				require.Equal(t, "canceled", completed["failureClass"])
				require.Equal(t, "canceled", conformance.ReadJSON(t, conformance.ResolveFixtureReference(t, filepath.Join(fixtureDir, "packages", conformance.Str(completed["materialId"])), conformance.Str(completed["receipt"])))["failureClass"])
			}
			resultPackage := filepath.Join(fixtureDir, "packages", conformance.Str(completed["materialId"]))
			require.Equal(t, completed, conformance.ReadJSON(t, conformance.ResolveFixtureReference(t, resultPackage, conformance.Str(completed["result"]))))
			require.FileExists(t, conformance.ResolveFixtureReference(t, resultPackage, conformance.Str(completed["receipt"])))
			require.Equal(t, current, conformance.ReadFile(t, filepath.Join(fixtureDir, "current.json")))
		})
	}
}

func TestAgentResultBackpressureIsBounded(t *testing.T) {
	for _, action := range []string{"record", "mock"} {
		t.Run(action, func(t *testing.T) {
			root := t.TempDir()
			agent, _, env := conformance.IsolatedCommands(t, root, "codex")
			fixtureDir := conformance.PrepareFixture(t, env, "--plan", conformance.WriteConsumerPlan(t, root, "result-backpressure"))
			conformance.RecordConsumer(t, env, fixtureDir, agent, conformance.RequestOne)
			current := conformance.ReadFile(t, filepath.Join(fixtureDir, "current.json"))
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
			result := conformance.RunToolWithFiles(t, env, root, "", []*os.File{w}, args...)
			require.Less(t, time.Since(started), 3*time.Second, "notification ignored timeout/backpressure")
			require.Equal(t, 1, result.Code)
			require.Contains(t, result.Stderr, "timeout")
			rows := conformance.Array(conformance.FixtureIndex(t, fixtureDir)["executions"])
			require.Len(t, rows, 2)
			require.Equal(t, "failed", conformance.Obj(rows[1])["status"])
			id := conformance.Str(conformance.Obj(rows[1])["id"])
			reference := conformance.ReadJSON(t, filepath.Join(fixtureDir, "packages", conformance.Str(conformance.Obj(rows[1])["materialId"]), "executions", id, "receipts", "main.result.json"))
			require.Equal(t, id, reference["executionId"])
			require.Equal(t, "failed", reference["status"])
			require.Equal(t, current, conformance.ReadFile(t, filepath.Join(fixtureDir, "current.json")))
		})
	}
}
