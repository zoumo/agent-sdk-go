package mock

import (
	"bufio"
	"bytes"
	"context"
	"io"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"

	"github.com/zoumo/agent-sdk-go/internal/testsupport/replaytest"
	"github.com/zoumo/agent-sdk-go/internal/testsupport/replaytest/conformance"
)

func TestMockProgressWritesLastByteAfterSplice(t *testing.T) {
	root := t.TempDir()
	_, _, env := conformance.IsolatedCommands(t, root, "codex")
	raw := `{"ordinal":1,"direction":"s2c","epoch":1,"channel":"protocol","wire":{}}` + "\n"
	fixture := conformance.PrepareFixture(t, env, "--recording", conformance.SyntheticReplayMaterial(t, "codex", raw))
	reader, writer := testutil.ProgressPipe(t)
	fd := writer.Fd()
	capacity, err := unix.FcntlInt(fd, unix.F_SETPIPE_SZ, os.Getpagesize())
	require.NoError(t, err)
	require.Equal(t, os.Getpagesize(), capacity)

	source, sourceWriter, err := os.Pipe()
	require.NoError(t, err)
	defer source.Close()
	defer sourceWriter.Close()
	_, err = sourceWriter.Write([]byte{'x'})
	require.NoError(t, err)
	spliced, err := unix.Splice(int(source.Fd()), nil, int(fd), nil, 1, unix.SPLICE_F_NONBLOCK)
	require.NoError(t, err)
	require.EqualValues(t, 1, spliced)
	var marker [1]byte
	_, err = io.ReadFull(reader, marker[:])
	require.NoError(t, err)
	padding := bytes.Repeat([]byte{'x'}, capacity-1)
	_, err = writer.Write(padding)
	require.NoError(t, err)

	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Getenv("AGENT_REPLAY_BIN"), "agent", "mock",
		"--fixture-dir", fixture, "--progress-fd", "3", "--timeout", "4")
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
	readFD := int(reader.Fd())
	// Wait for the marker without draining any of the existing pipe buffer.
	require.Eventually(t, func() bool {
		buffered, err := unix.IoctlGetInt(readFD, unix.TIOCINQ)
		return err == nil && buffered == capacity
	}, 2*time.Second, 5*time.Millisecond)
	require.NoError(t, input.Close())
	require.NoError(t, cmd.Wait(), stderr.String())
	require.NoError(t, writer.Close())
	all, err := io.ReadAll(reader)
	require.NoError(t, err)
	require.Equal(t, append(padding, '1'), all)
}
