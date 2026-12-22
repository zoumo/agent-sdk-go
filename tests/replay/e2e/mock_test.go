package conformance

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"

	"github.com/zoumo/agent-sdk-go/internal/testsupport/replaytest"
)

func TestMockUnverifiedConsumerCurrent(t *testing.T) {
	root := t.TempDir()
	agent, _, env := IsolatedCommands(t, root, "codex")
	producer := PrepareFixture(t, env, "--plan", WriteConsumerPlan(t, root, "mock-unverified"))
	RecordConsumer(t, env, producer, agent, requestOne)
	original := FixtureMaterialRoot(t, producer, LatestCapture(t, producer))
	fixtureDir := PrepareFixture(t, env, "--recording", original)
	require.NoError(t, os.RemoveAll(producer))
	material := Obj(Array(materialIndex(t, fixtureDir)["materials"])[0])
	require.Equal(t, "consumer", material["provenance"])
	materialRoot := FixtureMaterialRoot(t, fixtureDir, material)
	require.NoFileExists(t, filepath.Join(materialRoot, "verification.json"))
	before := ReadAllFiles(t, materialRoot)
	current := ReadFile(t, filepath.Join(fixtureDir, "current.json"))
	descriptor := ReadFile(t, filepath.Join(fixtureDir, "fixture.json"))
	// The material has no official verifier; this must not become a mock gate.
	rejected := RunTool(t, env, t.TempDir(), "", "official", "verify", "--fixture-dir", fixtureDir)
	require.Equal(t, 1, rejected.Code, rejected.Stderr)
	require.Contains(t, rejected.Stderr, "no applicable official verifier")
	require.Empty(t, Array(FixtureIndex(t, fixtureDir)["executions"]))
	var previousWorkspace, previousReceipt string
	var previousReceiptBytes []byte
	for range 2 {
		result := RunPreparedMock(t, env, fixtureDir, "", requestOne)
		require.JSONEq(t, `{"id":1,"result":{"synthetic":true}}`, result.Stdout)
		execution := LatestExecution(t, fixtureDir, "mock")
		require.Equal(t, material["id"], Obj(execution["artifact"])["id"])
		workspace := executionOverlayPath(t, fixtureDir, execution, "workspace")
		require.NotEqual(t, previousWorkspace, workspace)
		require.NoFileExists(t, filepath.Join(workspace, "previous-execution"))
		require.NoError(t, os.WriteFile(filepath.Join(workspace, "previous-execution"), []byte("isolated"), 0o600))
		previousWorkspace = workspace
		connection := Obj(Array(execution["connections"])[0])
		receiptPath := ResolveFixtureReference(t, executionPackageRoot(t, fixtureDir, execution), Str(connection["receipt"]))
		receipt := ReadJSON(t, receiptPath)
		require.Equal(t, "passed", receipt["status"])
		require.EqualValues(t, 1, receipt["version"])
		require.Equal(t, "Go native mock", receipt["peer"])
		require.Equal(t, "codex", receipt["provider"])
		require.Equal(t, DigestFile(t, filepath.Join(materialRoot, "raw", "raw.jsonl")), receipt["recordingSHA256"])
		require.EqualValues(t, 2, receipt["frames"])
		info, err := os.Stat(receiptPath)
		require.NoError(t, err)
		require.Equal(t, os.FileMode(0o600), info.Mode().Perm())
		if previousReceipt != "" {
			require.NotEqual(t, previousReceipt, receiptPath)
			require.Equal(t, previousReceiptBytes, ReadFile(t, previousReceipt))
		}
		previousReceipt = receiptPath
		previousReceiptBytes = ReadFile(t, previousReceipt)
		require.Equal(t, true, receipt["fullConsumption"])
		require.Equal(t, true, receipt["clientEOF"])
		require.Equal(t, true, receipt["cleanupComplete"])
		require.Equal(t, false, receipt["nativeLaunched"])
		process := ReadJSON(t, ResolveFixtureReference(t, executionPackageRoot(t, fixtureDir, execution), Str(connection["processReceipt"])))
		require.Equal(t, "passed", process["status"])
		require.Zero(t, process["exitCode"])
	}
	require.Equal(t, before, ReadAllFiles(t, materialRoot))
	require.Equal(t, current, ReadFile(t, filepath.Join(fixtureDir, "current.json")))
	require.Equal(t, descriptor, ReadFile(t, filepath.Join(fixtureDir, "fixture.json")))
}

func TestMockRejectsRemovedInputsBeforeExecution(t *testing.T) {
	root := t.TempDir()
	_, _, env := IsolatedCommands(t, root, "codex")
	fixtureDir := PrepareFixture(t, env, "--agent", "codex", "--case", "SDK-CASE-001")
	before := ReadAllFiles(t, fixtureDir)
	for _, args := range [][]string{
		{"--case", "SDK-CASE-001"},
		{"--recording", "/absent/material"},
		{"--plan", "/absent/plan"},
		{"--agent", "codex"},
		{"--report", filepath.Join(root, "report.json")},
		{"--list"},
		{"--describe"},
		{"--json"},
		{"--version"},
		{"-v"},
		{"version"},
		{"help"},
		{"--", "--version"},
		{"--", "--help"},
		{"--prepare"},
		{"--run", "/absent/run"},
		{"--finish", "/absent/run"},
		{"--provider", "codex"},
		{"--connection", "undeclared"},
		{"--timeout", "-1"},
		{"--progress-fd", "1"},
		{"--result-fd", "0"},
		{"--result-fd", "1"},
		{"--result-fd", "3", "--progress-fd", "3"},
		{"app-server", "--listen", "http://localhost:1"},
		{"--sdk-test-handshakes", "answer"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			argv := append([]string{"agent", "mock", "--fixture-dir", fixtureDir}, args...)
			result := RunTool(t, env, t.TempDir(), requestOne, argv...)
			require.Equal(t, 1, result.Code, result.Stderr)
			require.Empty(t, result.Stdout)
			require.True(t, bytes.Equal(before, ReadAllFiles(t, fixtureDir)), "rejected input changed fixture files")
			require.NoFileExists(t, filepath.Join(root, "report.json"))
		})
	}
	result := RunTool(t, env, t.TempDir(), "", "agent", "mock")
	require.Equal(t, 1, result.Code, result.Stderr)
	require.Contains(t, result.Stderr, "mock requires --fixture-dir")
}

func TestMockLauncherRejectsMetaCommandsAndNonStdioTransport(t *testing.T) {
	root := t.TempDir()
	_, _, env := IsolatedCommands(t, root, "codex")
	fixtureDir := PrepareFixture(t, env, "--agent", "codex", "--case", "SDK-CASE-001")
	launcher := fixtureLauncher(fixtureDir, "main")
	before := ReadAllFiles(t, fixtureDir)
	for _, args := range [][]string{{"--version"}, {"-v"}, {"--help"}, {"help"}, {"app-server", "--help"}, {"app-server", "--listen", "http://localhost:1"}} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			cmd := exec.CommandContext(t.Context(), launcher, args...)
			cmd.Env = env
			cmd.Dir = t.TempDir()
			var stdout, stderr bytes.Buffer
			cmd.Stdout, cmd.Stderr = &stdout, &stderr
			require.Error(t, cmd.Run())
			require.Equal(t, 1, cmd.ProcessState.ExitCode(), stderr.String())
			require.Empty(t, stdout.String())
			require.NotContains(t, stderr.String(), "http://localhost:1")
			require.Equal(t, before, ReadAllFiles(t, fixtureDir), "launcher rejected input changed fixture files")
		})
	}
	inputs := builtinInputs(t, "codex", "SDK-CASE-001")
	cmd := exec.CommandContext(t.Context(), launcher, "app-server", "--listen", "stdio://", "--fixture-dir", "/absent/fixture", "--connection", "probe", "--case", "other")
	cmd.Env = env
	cmd.Dir = t.TempDir()
	cmd.Stdin = strings.NewReader(inputs["main"])
	data, err := cmd.CombinedOutput()
	require.NoError(t, err, "%s", data)
	execution := LatestExecution(t, fixtureDir, "mock")
	require.NotContains(t, execution, "nativeArgs")

	// Old launchers pass native arguments without a delimiter.
	legacy := RunTool(t, env, root, inputs["main"], "agent", "mock", "--fixture-dir", fixtureDir, "app-server", "--listen", "stdio://")
	require.Zero(t, legacy.Code, legacy.Stderr)
	execution = LatestExecution(t, fixtureDir, "mock")
	require.Equal(t, []string{"app-server", "--listen", "stdio://"}, StringsOf(execution["nativeArgs"]))
}

// syntheticReplayMaterial builds private synthetic input for the public CLI.
// It never changes the catalog, builtin snapshot or original recording bytes.
func syntheticReplayMaterial(t *testing.T, provider, raw string) string {
	t.Helper()
	root := t.TempDir()
	planPath := WriteConsumerPlan(t, root, "synthetic-replay")
	plan := ReadJSON(t, planPath)
	plan["agentType"] = provider
	WriteJSON(t, filepath.Join(root, "plan.json"), plan)
	require.NoError(t, os.MkdirAll(filepath.Join(root, "raw"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(root, "raw", "raw.jsonl"), []byte(raw), 0o600))
	WriteJSON(t, filepath.Join(root, "manifest.json"), Object{
		"provenance": "consumer", "planSHA256": DigestFile(t, filepath.Join(root, "plan.json")),
		"files": Object{"raw.jsonl": digestBytes([]byte(raw))},
	})
	return root
}

func TestMockTimeoutPolicyAndSourceBytes(t *testing.T) {
	for _, provider := range []string{"codex", "claude"} {
		for _, tc := range []struct {
			name, wire         string
			timeoutMS, delayMS int
			args               []string
			code               int
		}{
			{name: "scenario timeout", wire: "{}", timeoutMS: 40, delayMS: 1000, code: 1},
			{name: "explicit overrides scenario", wire: "{}", timeoutMS: 1, delayMS: 30, args: []string{"--timeout", "1"}},
			// Opaque wire variants and both providers' timeout selection are
			// tested in process. Keep one actual CLI source-byte path.
			{name: "source native version", wire: `{ "claude_code_version":"2.1.1" }`},
		} {
			if (provider == "claude") != (tc.name == "source native version") {
				continue
			}
			t.Run(provider+"/"+tc.name, func(t *testing.T) {
				root := t.TempDir()
				_, _, env := IsolatedCommands(t, root, provider)
				raw := fmt.Sprintf(`{"version":1,"provenance":"synthetic","timeoutMs":%d,"frames":[{"ordinal":1,"direction":"s2c","epoch":1,"channel":"protocol","delayMs":%d,"wire":%s}]}`, tc.timeoutMS, tc.delayMS, tc.wire)
				material := syntheticReplayMaterial(t, provider, raw)
				fixtureDir := PrepareFixture(t, env, "--recording", material)
				args := append([]string{"agent", "mock", "--fixture-dir", fixtureDir}, tc.args...)
				result := RunTool(t, env, root, "", args...)
				require.Equal(t, tc.code, result.Code, result.Stderr)
				execution := LatestExecution(t, fixtureDir, "mock")
				receipt := ReadJSON(t, ResolveFixtureReference(t, executionPackageRoot(t, fixtureDir, execution), Str(Obj(Array(execution["connections"])[0])["receipt"])))
				require.Equal(t, digestBytes([]byte(raw)), receipt["recordingSHA256"])
				if tc.code == 0 {
					require.Equal(t, tc.wire+"\n", result.Stdout)
					require.Equal(t, "passed", receipt["status"])
					require.Equal(t, true, receipt["clientEOF"])
				} else {
					require.Empty(t, result.Stdout)
					require.Contains(t, result.Stderr, "deadline exceeded")
					require.Equal(t, "failed", receipt["status"])
					require.Equal(t, false, receipt["clientEOF"])
					require.Equal(t, "timeout", receipt["failureClass"])
				}
			})
		}
	}
}

func TestMockProgressReceiptWaitsForEOF(t *testing.T) {
	for _, ending := range []string{"EOF", "extra", "timeout"} {
		t.Run(ending, func(t *testing.T) {
			root := t.TempDir()
			_, _, env := IsolatedCommands(t, root, "codex")
			raw := `{"ordinal":1,"direction":"s2c","epoch":1,"channel":"protocol","wire":{}}` + "\n"
			fixtureDir := PrepareFixture(t, env, "--recording", syntheticReplayMaterial(t, "codex", raw))
			progress, notification := testutil.ProgressPipe(t)
			// Prime and drain the pipe before taking the flag snapshot. Darwin
			// records the first write in the flags returned by F_GETFL.
			var marker [1]byte
			_, err := notification.Write(marker[:])
			require.NoError(t, err)
			_, err = io.ReadFull(progress, marker[:])
			require.NoError(t, err)
			fd := notification.Fd()
			flags, err := unix.FcntlInt(fd, unix.F_GETFL, 0)
			require.NoError(t, err)
			require.NotZero(t, flags&unix.O_NONBLOCK)
			ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, os.Getenv("AGENT_REPLAY_BIN"), "agent", "mock", "--fixture-dir", fixtureDir, "--timeout", "0.4", "--progress-fd", "3")
			cmd.Env, cmd.Dir = env, root
			cmd.ExtraFiles = []*os.File{notification}
			input, err := cmd.StdinPipe()
			require.NoError(t, err)
			defer input.Close()
			output, err := cmd.StdoutPipe()
			require.NoError(t, err)
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			require.NoError(t, cmd.Start())
			t.Cleanup(func() {
				if cmd.ProcessState == nil {
					_ = cmd.Process.Kill()
					_ = cmd.Wait()
				}
			})
			require.NoError(t, progress.SetReadDeadline(time.Now().Add(5*time.Second)))
			_, err = io.ReadFull(progress, marker[:])
			require.NoError(t, err)
			require.Equal(t, "1", string(marker[:]))
			activeFlags, flagErr := unix.FcntlInt(fd, unix.F_GETFL, 0)
			require.NoError(t, flagErr)
			assert.Equal(t, flags, activeFlags, "parent's progress flags while Replay waits for EOF")
			line, err := bufio.NewReader(output).ReadString('\n')
			require.NoError(t, err)
			require.Equal(t, "{}\n", line)
			execution := LatestExecution(t, fixtureDir, "mock")
			receiptPath := ResolveFixtureReference(t, executionPackageRoot(t, fixtureDir, execution), Str(Obj(Array(execution["connections"])[0])["receipt"]))
			// Publication may reserve the path, but must not claim success yet.
			require.Empty(t, ReadFile(t, receiptPath))
			switch ending {
			case "EOF":
				require.NoError(t, input.Close())
			case "extra":
				_, err = io.WriteString(input, " ")
				require.NoError(t, err)
				require.NoError(t, input.Close())
			}
			err = cmd.Wait()
			finalFlags, flagErr := unix.FcntlInt(fd, unix.F_GETFL, 0)
			require.NoError(t, flagErr)
			assert.Equal(t, flags, finalFlags, "parent's progress flags after Replay exits")
			require.NoError(t, notification.Close())
			receipt := ReadJSON(t, receiptPath)
			require.Equal(t, true, receipt["fullConsumption"])
			code := 0
			if ending == "EOF" {
				require.NoError(t, err, stderr.String())
				require.Equal(t, "passed", receipt["status"])
				require.Equal(t, true, receipt["clientEOF"])
				remaining, err := io.ReadAll(progress)
				require.NoError(t, err)
				require.Empty(t, remaining, "only one progress marker is sent")
			} else {
				code = 1
				require.Error(t, err)
				require.Equal(t, "failed", receipt["status"])
				require.Equal(t, false, receipt["clientEOF"])
				if ending == "extra" {
					require.Equal(t, "strict-replay", receipt["failureClass"])
				}
				require.NotEmpty(t, stderr.String())
			}
			require.Equal(t, code, cmd.ProcessState.ExitCode())
		})
	}
}

func TestMockProgressBackpressureHonorsTimeout(t *testing.T) {
	root := t.TempDir()
	_, _, env := IsolatedCommands(t, root, "codex")
	raw := `{"ordinal":1,"direction":"s2c","epoch":1,"channel":"protocol","wire":{}}` + "\n" +
		`{"ordinal":2,"direction":"c2s","epoch":1,"channel":"protocol","wire":{}}` + "\n"
	fixtureDir := PrepareFixture(t, env, "--recording", syntheticReplayMaterial(t, "codex", raw))
	currentPath := filepath.Join(fixtureDir, "current.json")
	current := ReadFile(t, currentPath)

	progress, notification := testutil.ProgressPipe(t)
	fd := int(notification.Fd())
	// Fill all available space, including any tail smaller than a block.
	filled := 0
	for _, chunk := range [][]byte{make([]byte, 4096), {0}} {
		for {
			n, err := syscall.Write(fd, chunk)
			if errors.Is(err, syscall.EAGAIN) {
				break
			}
			require.NoError(t, err)
			filled += n
		}
	}
	require.Positive(t, filled)
	flags, err := unix.FcntlInt(uintptr(fd), unix.F_GETFL, 0)
	require.NoError(t, err)
	require.NotZero(t, flags&unix.O_NONBLOCK)

	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Getenv("AGENT_REPLAY_BIN"), "agent", "mock", "--fixture-dir", fixtureDir,
		"--progress-fd", "3", "--timeout", "0.2", "--", "app-server", "--listen", "stdio://")
	cmd.Env, cmd.Dir = env, root
	cmd.ExtraFiles = []*os.File{notification}
	input, err := cmd.StdinPipe()
	require.NoError(t, err)
	defer input.Close()
	output, err := cmd.StdoutPipe()
	require.NoError(t, err)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	started := time.Now()
	require.NoError(t, cmd.Start())
	t.Cleanup(func() {
		if cmd.ProcessState == nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	})
	frame, err := bufio.NewReader(output).ReadString('\n')
	require.NoError(t, err)
	require.Equal(t, "{}\n", frame)
	activeFlags, err := unix.FcntlInt(uintptr(fd), unix.F_GETFL, 0)
	require.NoError(t, err)
	assert.Equal(t, flags, activeFlags, "parent's progress flags before the completion marker")
	_, err = io.WriteString(input, "{}\n")
	require.NoError(t, err)
	require.NoError(t, input.Close())
	err = cmd.Wait()
	t.Logf("CLI wait with a full, unread progress pipe took %s", time.Since(started))
	require.NoError(t, ctx.Err(), "CLI should exit under its own timeout: %v; stderr: %s", err, stderr.String())
	var exitErr *exec.ExitError
	require.ErrorAs(t, err, &exitErr)
	require.Equal(t, 1, exitErr.ExitCode(), stderr.String())
	require.Contains(t, stderr.String(), "context deadline exceeded")
	finalFlags, err := unix.FcntlInt(uintptr(fd), unix.F_GETFL, 0)
	require.NoError(t, err)
	require.Equal(t, flags, finalFlags)
	require.NoError(t, notification.Close())
	require.NoError(t, progress.SetReadDeadline(time.Now().Add(time.Second)))
	data, err := io.ReadAll(progress)
	require.NoError(t, err, "no writer should hold the progress pipe open")
	require.Equal(t, make([]byte, filled), data, "the full pipe received no marker")

	execution := LatestExecution(t, fixtureDir, "mock")
	receipt := ReadJSON(t, ResolveFixtureReference(t, executionPackageRoot(t, fixtureDir, execution), Str(Obj(Array(execution["connections"])[0])["receipt"])))
	require.Equal(t, "failed", receipt["status"])
	require.Equal(t, "timeout", receipt["failureClass"])
	require.Equal(t, true, receipt["fullConsumption"])
	require.Equal(t, current, ReadFile(t, currentPath))
}
