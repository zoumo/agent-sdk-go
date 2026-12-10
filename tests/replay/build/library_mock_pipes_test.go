//go:build darwin || linux

package build

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"

	"github.com/zoumo/agent-sdk-go/internal/testsupport/replaytest"
	agenttestify "github.com/zoumo/agent-sdk-go/replay"
	"github.com/zoumo/agent-sdk-go/tests/replay/internal/replaylibrary"
)

func TestLibraryMockAgentCallerPipes(t *testing.T) {
	binary := testutil.BuildCLI(t, false)
	for _, tc := range []struct {
		name, blocked, cancel string
	}{
		{name: "blocking input rejected", blocked: "Streams.In"},
		{name: "blocking output rejected", blocked: "Streams.Out"},
		{name: "successful replay"},
		{name: "cancellation while waiting for input EOF", cancel: "read"},
		{name: "cancellation while writing to a full pipe", cancel: "write"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wire := "{}"
			if tc.cancel == "write" {
				wire = `{"payload":"` + strings.Repeat("x", 1<<20) + `"}`
			}
			fixture := prepareMockPipeFixture(t, binary, wire)
			input, inputPeer, outputPeer, output := mockPipes(t, tc.blocked != "Streams.In", tc.blocked != "Streams.Out")
			streams := agenttestify.Streams{In: input, Out: output, Err: os.Stderr}
			inputFlags, outputFlags := mockPipeFlags(t, input), mockPipeFlags(t, output)
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			if tc.blocked != "" {
				require.NoError(t, inputPeer.Close())
				index := filepath.Join(fixture.FixtureDir, "executions", "index.json")
				before := mustRead(t, index)
				result, err := fixture.MockAgent(ctx, agenttestify.MockAgentOptions{}, streams)
				require.Nil(t, result)
				require.ErrorContains(t, err, tc.blocked+" anonymous pipe must have O_NONBLOCK set by the caller")
				require.Equal(t, before, mustRead(t, index))
			} else {
				if tc.cancel == "write" {
					require.NoError(t, inputPeer.Close())
				}
				type outcome struct {
					result *agenttestify.MockAgentResult
					err    error
				}
				done := make(chan outcome, 1)
				go func() {
					result, err := fixture.MockAgent(ctx, agenttestify.MockAgentOptions{}, streams)
					done <- outcome{result: result, err: err}
				}()

				want := wire + "\n"
				if tc.cancel == "write" {
					want = want[:1]
				}
				require.NoError(t, outputPeer.SetReadDeadline(time.Now().Add(5*time.Second)))
				frame := make([]byte, len(want))
				_, err := io.ReadFull(outputPeer, frame)
				require.NoError(t, err)
				require.Equal(t, want, string(frame))
				require.Equal(t, inputFlags, mockPipeFlags(t, input), "during replay")
				require.Equal(t, outputFlags, mockPipeFlags(t, output), "during replay")
				select {
				case early := <-done:
					t.Fatalf("replay returned before EOF or cancellation: %v", early.err)
				default:
				}
				if tc.cancel == "" {
					require.NoError(t, inputPeer.Close())
				} else {
					cancel()
				}
				select {
				case observed := <-done:
					if tc.cancel != "" {
						require.ErrorIs(t, observed.err, context.Canceled)
					} else {
						require.NoError(t, observed.err)
						require.NotNil(t, observed.result)
						require.True(t, observed.result.ExecutionComplete)
					}
				case <-time.After(5 * time.Second):
					t.Fatal("replay did not stop with both borrowed descriptors still open")
				}
			}
			require.Equal(t, inputFlags, mockPipeFlags(t, input), "after replay")
			require.Equal(t, outputFlags, mockPipeFlags(t, output), "after replay")
		})
	}
}

func TestStandaloneMockAcceptsBlockingStandardPipes(t *testing.T) {
	binary := testutil.BuildCLI(t, false)
	fixture := prepareMockPipeFixture(t, binary, "{}")
	input, inputPeer, outputPeer, output := mockPipes(t, false, false)
	require.Zero(t, mockPipeFlags(t, input)&unix.O_NONBLOCK)
	require.Zero(t, mockPipeFlags(t, output)&unix.O_NONBLOCK)
	require.NoError(t, inputPeer.Close())
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, binary, "agent", "mock", "--fixture-dir", fixture.FixtureDir)
	var stderr bytes.Buffer
	cmd.Stdin, cmd.Stdout, cmd.Stderr = input, output, &stderr
	require.NoError(t, cmd.Run(), "%s", &stderr)
	require.NoError(t, outputPeer.SetReadDeadline(time.Now().Add(5*time.Second)))
	var frame [3]byte
	_, err := io.ReadFull(outputPeer, frame[:])
	require.NoError(t, err)
	require.Equal(t, "{}\n", string(frame[:]))
}

func mockPipes(t *testing.T, inputNonblock, outputNonblock bool) (input, inputPeer, outputPeer, output *os.File) {
	t.Helper()
	input, inputPeer, err := os.Pipe()
	require.NoError(t, err)
	t.Cleanup(func() { _ = input.Close(); _ = inputPeer.Close() })
	outputPeer, output, err = os.Pipe()
	require.NoError(t, err)
	t.Cleanup(func() { _ = outputPeer.Close(); _ = output.Close() })
	for _, stream := range []struct {
		file     *os.File
		nonblock bool
	}{{input, inputNonblock}, {output, outputNonblock}} {
		raw, err := stream.file.SyscallConn()
		require.NoError(t, err)
		var flagErr error
		require.NoError(t, raw.Control(func(fd uintptr) { flagErr = unix.SetNonblock(int(fd), stream.nonblock) }))
		require.NoError(t, flagErr)
	}
	var marker [1]byte
	_, err = output.Write(marker[:])
	require.NoError(t, err)
	_, err = io.ReadFull(outputPeer, marker[:])
	require.NoError(t, err)
	return input, inputPeer, outputPeer, output
}

func mockPipeFlags(t *testing.T, file *os.File) int {
	t.Helper()
	raw, err := file.SyscallConn()
	require.NoError(t, err)
	var flags int
	var flagErr error
	require.NoError(t, raw.Control(func(fd uintptr) { flags, flagErr = unix.FcntlInt(fd, unix.F_GETFL, 0) }))
	require.NoError(t, flagErr)
	return flags
}

func prepareMockPipeFixture(t *testing.T, binary, wire string) *agenttestify.Fixture {
	t.Helper()
	root := t.TempDir()
	source, fixturePath := filepath.Join(root, "synthetic"), filepath.Join(root, "fixture")
	require.NoError(t, os.MkdirAll(filepath.Join(source, "raw"), 0o700))
	plan := mustRead(t, replaylibrary.WriteLibraryPlan(t, source))
	raw := fmt.Appendf(nil, `{"ordinal":1,"direction":"s2c","epoch":1,"channel":"protocol","wire":%s}`+"\n", wire)
	manifest := fmt.Appendf(nil, `{"provenance":"consumer","planSHA256":"%x","files":{"raw.jsonl":"%x"}}`,
		sha256.Sum256(plan), sha256.Sum256(raw))
	require.NoError(t, os.WriteFile(filepath.Join(source, "raw", "raw.jsonl"), raw, 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(source, "manifest.json"), manifest, 0o600))
	runCLI(t, binary, "prepare", "--fixture-dir", fixturePath, "--recording", source)
	fixture, err := agenttestify.Open(fixturePath)
	require.NoError(t, err)
	return fixture
}
