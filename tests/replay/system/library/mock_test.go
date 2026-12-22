package library_test

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	agenttestify "github.com/zoumo/agent-sdk-go/replay"
)

func TestLibraryStartMockAgentFullConsumptionAndReport(t *testing.T) {
	root := t.TempDir()
	isolateLibraryTest(t, root)
	cwd := workingDirectory(t)
	environment := append([]string(nil), os.Environ()...)
	slices.Sort(environment)
	fixtureDir := filepath.Join(root, "fixture")
	prepared, err := agenttestify.Prepare(agenttestify.PrepareOptions{
		FixtureDir: fixtureDir,
		Agent:      "codex",
		Case:       "conversation.follow-up",
	})
	require.NoError(t, err)

	input := newControlledInput(mainClientFrames(t, prepared))
	output := &testWriteCloser{}
	var stderr bytes.Buffer
	run, err := prepared.StartMockAgent(t.Context(), agenttestify.MockAgentOptions{
		NativeArgs: []string{"app-server", "--listen", "stdio://"},
	}, agenttestify.StartMockAgentStreams{
		Reader: input,
		Writer: output,
		Stderr: &stderr,
	})
	require.NoError(t, err)
	require.NotNil(t, run)
	require.Equal(t, prepared.FixtureID, run.Start.FixtureID)
	require.Equal(t, "main", run.Start.ConnectionID)
	require.Equal(t, agenttestify.MockTransportInProcess, run.Start.Transport)
	require.Equal(t, *prepared.Current, run.Start.Material)
	require.NotEmpty(t, run.Start.ExecutionID)
	require.NotEmpty(t, run.Start.ExecutionSHA256)
	require.NotEqual(t, prepared.Routes["mock"].Workspace, run.Start.Workspace)
	require.NotEqual(t, prepared.Routes["mock"].ProtocolCwd, run.Start.ProtocolCwd)
	require.Equal(t, run.Start.Config, run.Start.Env["CODEX_HOME"])
	require.FileExists(t, run.Start.ExecutionPath)
	running := readLibraryJSON(t, filepath.Join(filepath.Dir(run.Start.ExecutionPath), "receipts", "main.result.json"))
	require.Equal(t, "running", running["status"])
	require.Equal(t, "in-process", running["transport"])
	require.NotContains(t, running, "processId")
	require.NotContains(t, running, "command")
	require.NotContains(t, running, "exitCode")

	select {
	case _, ok := <-run.FullConsumption():
		require.True(t, ok)
	case <-time.After(5 * time.Second):
		t.Fatal("full consumption did not arrive before client EOF")
	}
	require.Contains(t, output.String(), `"method":"turn/completed"`)
	select {
	case <-run.Done():
		t.Fatal("run completed before client EOF")
	default:
	}
	require.False(t, output.Closed(), "full consumption must not close the writer before client EOF")
	require.NoError(t, input.CloseEOF())

	result, err := run.Wait(t.Context())
	require.NoError(t, err, stderr.String())
	require.NotNil(t, result)
	require.Equal(t, agenttestify.ConnectionStatusPassed, result.ConnectionStatus)
	require.Equal(t, agenttestify.ExecutionStatusPassed, result.ExecutionStatus)
	require.True(t, result.ExecutionComplete)
	require.Equal(t, "main", result.ConnectionID)
	require.Equal(t, "main", run.Start.ConnectionID)
	require.FileExists(t, run.Start.ExecutionPath)
	require.NotEmpty(t, run.Start.Env)
	select {
	case <-run.Done():
	default:
		t.Fatal("Done remained open after Wait returned")
	}

	require.NotNil(t, result.Execution)
	require.True(t, result.Execution.Complete)
	require.Equal(t, agenttestify.ExecutionStatusPassed, result.Execution.Status)
	require.Len(t, result.Execution.Connections, 1)
	connection := result.Execution.Connections[0]
	require.Equal(t, "main", connection.ID)
	require.Equal(t, agenttestify.ConnectionStatusPassed, connection.Status)
	require.Equal(t, agenttestify.MockTransportInProcess, connection.Transport)
	require.True(t, connection.FullConsumption)
	require.True(t, connection.ClientEOF)
	require.False(t, connection.NativeLaunched)
	require.True(t, connection.CleanupComplete)
	require.Nil(t, connection.ExitCode)
	require.Empty(t, connection.ProcessReceiptPath)
	require.Empty(t, result.ProcessReceiptPath)
	require.FileExists(t, connection.ReceiptPath)
	require.FileExists(t, connection.ResultPath)
	require.NoFileExists(t, filepath.Join(filepath.Dir(run.Start.ExecutionPath), "receipts", "main.process.json"))
	terminal := readLibraryJSON(t, connection.ResultPath)
	require.Equal(t, "passed", terminal["status"])
	require.Equal(t, "in-process", terminal["transport"])
	require.NotContains(t, terminal, "processId")
	require.NotContains(t, terminal, "command")
	require.NotContains(t, terminal, "processReceipt")
	require.True(t, input.Closed())
	require.True(t, output.Closed())

	require.Equal(t, cwd, workingDirectory(t))
	after := append([]string(nil), os.Environ()...)
	slices.Sort(after)
	require.Equal(t, environment, after)
}
