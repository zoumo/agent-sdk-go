package library_test

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	agenttestify "github.com/zoumo/agent-sdk-go/replay"
)

func TestLibraryRecordFailureRetainsEvidenceAndCurrent(t *testing.T) {
	root := t.TempDir()
	isolateLibraryTest(t, root)
	cwd := workingDirectory(t)
	fixtureDir := filepath.Join(root, "fixture")
	prepared, err := agenttestify.Prepare(agenttestify.PrepareOptions{
		FixtureDir: fixtureDir,
		Plan:       writeLibraryPlan(t, root),
	})
	require.NoError(t, err)

	successPeer := writeLibraryRecordPeer(t, root, "success")
	success, _, _, err := runLibraryRecord(t, prepared, agenttestify.RecordAgentOptions{
		Command:    successPeer,
		NativeArgs: []string{"app-server", "--listen", "stdio://"},
		Timeout:    10 * time.Second,
	}, `{"id":1,"method":"synthetic"}`+"\n")
	require.NoError(t, err)
	require.NotNil(t, success.Material)
	currentBefore := readFile(t, filepath.Join(fixtureDir, "current.json"))

	failurePeer := writeLibraryRecordPeer(t, root, "failure")
	failed, stdout, stderr, recordErr := runLibraryRecord(t, prepared, agenttestify.RecordAgentOptions{
		Command:    failurePeer,
		NativeArgs: []string{"app-server", "--listen", "stdio://"},
		Timeout:    10 * time.Second,
	}, `{"id":2,"method":"synthetic"}`+"\n")
	require.Error(t, recordErr)
	require.Empty(t, stdout)
	require.Empty(t, stderr)
	require.Equal(t, cwd, workingDirectory(t))
	require.Equal(t, currentBefore, readFile(t, filepath.Join(fixtureDir, "current.json")))

	require.NotNil(t, failed)
	require.Equal(t, agenttestify.ConnectionStatusFailed, failed.ConnectionStatus)
	require.Equal(t, agenttestify.ExecutionStatusFailed, failed.ExecutionStatus)
	require.True(t, failed.ExecutionComplete)
	require.Equal(t, prepared.FixtureID, failed.FixtureID)
	require.Equal(t, "main", failed.ConnectionID)
	require.NotEmpty(t, failed.ExecutionID)
	require.Nil(t, failed.Material)
	require.FileExists(t, failed.ExecutionPath)
	require.FileExists(t, failed.ReceiptPath)
	require.FileExists(t, failed.ProcessReceiptPath)
	require.FileExists(t, failed.ResultPath)
	// Failed capture retains its native raw evidence in the execution domain;
	// the stable protocol receipt is a separate connection-owned file.
	require.Contains(t, string(readFile(t, filepath.Join(filepath.Dir(failed.ExecutionPath), "capture", "raw", "stderr.raw"))), "synthetic library record failure")

	resultReference := readLibraryJSON(t, failed.ResultPath)
	require.Equal(t, "failed", resultReference["status"])
	require.NotEmpty(t, resultReference["error"])
	failurePath := filepath.Join(filepath.Dir(failed.ExecutionPath), "receipts", "main.failure.json")
	require.FileExists(t, failurePath)
	require.Equal(t, "failed", readLibraryJSON(t, failurePath)["status"])

	opened, err := agenttestify.Open(fixtureDir)
	require.NoError(t, err)
	require.Equal(t, success.Material, opened.Current)
	require.Equal(t, cwd, workingDirectory(t))
}
