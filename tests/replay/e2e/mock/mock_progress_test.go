package mock

import (
	"bufio"
	"bytes"
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"

	"github.com/zoumo/agent-sdk-go/internal/testsupport/replaytest"
	"github.com/zoumo/agent-sdk-go/internal/testsupport/replaytest/conformance"
)

func TestMockProgressEntryPoints(t *testing.T) {
	for _, mode := range []string{"embedded", "renamed executable"} {
		t.Run(mode, func(t *testing.T) {
			root := t.TempDir()
			_, _, env := conformance.IsolatedCommands(t, root, "codex")
			raw := `{"ordinal":1,"direction":"s2c","epoch":1,"channel":"protocol","wire":{}}` + "\n" +
				`{"ordinal":2,"direction":"c2s","epoch":1,"channel":"protocol","wire":{}}` + "\n"
			fixture := conformance.PrepareFixture(t, env, "--recording", conformance.SyntheticReplayMaterial(t, "codex", raw))
			args := []string{"agent", "mock", "--fixture-dir", fixture, "--progress-fd", "3", "--timeout", "4"}
			bin, err := os.Executable()
			require.NoError(t, err)
			if mode == "embedded" {
				args = append([]string{"conformance-embedded-replay"}, args...)
			} else {
				bin = filepath.Join(root, "agent-replay")
				require.NoError(t, os.WriteFile(bin, conformance.ReadFile(t, os.Getenv("AGENT_REPLAY_BIN")), 0o700))
			}
			reader, writer := testutil.ProgressPipe(t)
			// Prime the pipe before the embedded host snapshots its flags on Darwin.
			_, err = writer.Write([]byte{'x'})
			require.NoError(t, err)
			var marker [1]byte
			_, err = io.ReadFull(reader, marker[:])
			require.NoError(t, err)
			ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, bin, args...)
			cmd.Env, cmd.Dir = env, root
			cmd.ExtraFiles = []*os.File{writer}
			input, err := cmd.StdinPipe()
			require.NoError(t, err)
			defer input.Close()
			output, err := cmd.StdoutPipe()
			require.NoError(t, err)
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			require.NoError(t, cmd.Start())
			defer func() {
				if cmd.ProcessState == nil {
					_ = cmd.Process.Kill()
					_ = cmd.Wait()
				}
			}()
			frame, err := bufio.NewReader(output).ReadString('\n')
			require.NoError(t, err)
			require.Equal(t, "{}\n", frame)
			if mode == "renamed executable" {
				require.NoError(t, os.Rename(bin, bin+".old"))
			}
			_, err = io.WriteString(input, "{}\n")
			require.NoError(t, err)
			require.NoError(t, reader.SetReadDeadline(time.Now().Add(4*time.Second)))
			_, err = io.ReadFull(reader, marker[:])
			require.NoError(t, err)
			require.Equal(t, byte('1'), marker[0])
			require.NoError(t, input.Close())
			require.NoError(t, cmd.Wait(), stderr.String())
			require.NoError(t, writer.Close())
			rest, err := io.ReadAll(reader)
			require.NoError(t, err)
			require.Empty(t, rest)
		})
	}
}

func TestMockProgressDescriptorFailures(t *testing.T) {
	for _, mode := range []string{"blocking pipe", "closed reader"} {
		t.Run(mode, func(t *testing.T) {
			root := t.TempDir()
			_, _, env := conformance.IsolatedCommands(t, root, "codex")
			raw := `{"ordinal":1,"direction":"s2c","epoch":1,"channel":"protocol","wire":{}}` + "\n"
			fixture := conformance.PrepareFixture(t, env, "--recording", conformance.SyntheticReplayMaterial(t, "codex", raw))
			var writer *os.File
			wantError, wantOutput := "--progress-fd anonymous pipe write end must have O_NONBLOCK set by the caller", ""
			if mode == "blocking pipe" {
				r, w, err := os.Pipe()
				require.NoError(t, err)
				defer r.Close()
				defer w.Close()
				writer = w
			} else {
				r, w := testutil.ProgressPipe(t)
				require.NoError(t, r.Close())
				writer = w
				wantError, wantOutput = "broken pipe", "{}\n"
			}
			fd := writer.Fd()
			flags, err := unix.FcntlInt(fd, unix.F_GETFL, 0)
			require.NoError(t, err)
			ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, os.Getenv("AGENT_REPLAY_BIN"), "agent", "mock",
				"--fixture-dir", fixture, "--progress-fd", "3", "--timeout", "4")
			cmd.Env, cmd.Dir = env, root
			cmd.ExtraFiles = []*os.File{writer}
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			out, err := cmd.Output()
			var exitErr *exec.ExitError
			require.ErrorAs(t, err, &exitErr)
			require.Equal(t, 1, exitErr.ExitCode(), stderr.String())
			require.Contains(t, stderr.String(), wantError)
			require.Equal(t, wantOutput, string(out))
			after, err := unix.FcntlInt(fd, unix.F_GETFL, 0)
			require.NoError(t, err)
			require.Equal(t, flags&unix.O_NONBLOCK, after&unix.O_NONBLOCK)
			execution := conformance.LatestExecution(t, fixture, "mock")
			receipt := conformance.ReadJSON(t, conformance.ResolveFixtureReference(t, conformance.ExecutionPackageRoot(t, fixture, execution), conformance.Str(conformance.Obj(conformance.Array(execution["connections"])[0])["receipt"])))
			require.Equal(t, "transport", receipt["failureClass"])
		})
	}
}
