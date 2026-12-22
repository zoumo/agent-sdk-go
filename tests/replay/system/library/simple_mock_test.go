package library_test

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	agenttestify "github.com/zoumo/agent-sdk-go/replay"
)

func TestLibraryMockWithoutCLI(t *testing.T) {
	root := t.TempDir()
	isolateLibraryTest(t, root)
	cwd := workingDirectory(t)
	fixtureDir := filepath.Join(root, "fixture")

	prepared, err := agenttestify.Prepare(agenttestify.PrepareOptions{
		FixtureDir: fixtureDir,
		Agent:      "codex",
		Case:       "conversation.follow-up",
	})
	require.NoError(t, err)

	mockResult, stdout, stderr, mockErr := runLibraryMock(t, prepared, agenttestify.MockAgentOptions{
		NativeArgs: []string{"app-server", "--listen", "stdio://"},
	}, mainClientFrames(t, prepared))
	require.NoError(t, mockErr, stderr)
	require.Empty(t, stderr)
	requireJSONLines(t, stdout)
	require.Contains(t, stdout, `"method":"turn/completed"`)
	require.Equal(t, cwd, workingDirectory(t))

	require.NotNil(t, mockResult)
	require.Equal(t, agenttestify.ConnectionStatusPassed, mockResult.ConnectionStatus)
	require.Equal(t, agenttestify.ExecutionStatusPassed, mockResult.ExecutionStatus)
	require.True(t, mockResult.ExecutionComplete)
	require.Equal(t, prepared.FixtureID, mockResult.FixtureID)
	require.Equal(t, "main", mockResult.ConnectionID)
	require.NotEmpty(t, mockResult.ExecutionID)
	require.Equal(t, prepared.Current, mockResult.Material)
	require.FileExists(t, mockResult.ExecutionPath)
	require.FileExists(t, mockResult.ResultPath)
	require.Empty(t, mockResult.ProcessReceiptPath)
	require.NoFileExists(t, filepath.Join(filepath.Dir(mockResult.ExecutionPath), "receipts", "main.process.json"))
	receipt := readLibraryJSON(t, mockResult.ReceiptPath)
	require.Equal(t, "passed", receipt["status"])
	require.Equal(t, true, receipt["fullConsumption"])
	require.Equal(t, true, receipt["clientEOF"])
	require.Equal(t, "in-process", receipt["transport"])
	require.NotContains(t, receipt, "exitCode")
	require.Equal(t, prepared.Current.RecordingSHA256, receipt["recordingSHA256"])
	require.NotNil(t, mockResult.Execution)
	connection := mockResult.Execution.Connections[0]
	require.Equal(t, agenttestify.MockTransportInProcess, connection.Transport)
	require.Nil(t, connection.ExitCode)
	require.Empty(t, connection.ProcessReceiptPath)
	require.True(t, connection.CleanupComplete)
}
