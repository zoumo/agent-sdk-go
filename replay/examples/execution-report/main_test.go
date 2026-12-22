package main

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/replay"
)

// Closing mock input before the first request produces a durable failed execution.
func TestReadExecutionReport(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "fixture")
	fixture, err := replay.Prepare(replay.PrepareOptions{FixtureDir: dir, Agent: "codex", Case: "conversation.follow-up"})
	require.NoError(t, err)
	output, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	require.NoError(t, err)
	defer output.Close()
	mock, err := fixture.StartMockAgent(t.Context(), replay.MockAgentOptions{}, replay.StartMockAgentStreams{
		Reader: io.NopCloser(strings.NewReader("")), Writer: output, Stderr: io.Discard,
	})
	require.NoError(t, err)
	defer mock.Abort()
	result, err := mock.Wait(t.Context())
	require.ErrorContains(t, err, "early client EOF")
	require.NotNil(t, result)

	var out bytes.Buffer
	require.NoError(t, run([]string{dir, result.ExecutionID}, &out))
	require.Equal(t, "execution="+result.ExecutionID+" status=failed complete=true\nconnection=main status=failed consumed=false\n", out.String())
}
