package library_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/tests/replay/internal/replaylibrary"
)

const (
	libraryModule      = replaylibrary.LibraryModule
	libraryRemoteReply = `{ "id":1, "result":{"synthetic":true,"large":9007199254740993,"exponent":1e+09} }`

	piHistoryName = "2026-11-24T15-00-00-000Z_session-pi.jsonl"
)

var (
	isolateLibraryTest           = replaylibrary.IsolateLibraryTest
	workingDirectory             = replaylibrary.WorkingDirectory
	treeHashes                   = replaylibrary.TreeHashes
	readFile                     = replaylibrary.ReadFile
	writeFile                    = replaylibrary.WriteFile
	writeLibraryPlan             = replaylibrary.WriteLibraryPlan
	runLibraryMock               = replaylibrary.RunLibraryMock
	readLibraryJSON              = replaylibrary.ReadLibraryJSON
	mainClientFrames             = replaylibrary.MainClientFrames
	newControlledInput           = replaylibrary.NewControlledInput
	cleanupMockRun               = replaylibrary.CleanupMockRun
	awaitFullConsumption         = replaylibrary.AwaitFullConsumption
	testContext                  = replaylibrary.TestContext
	runLibraryRecord             = replaylibrary.RunLibraryRecord
	writeLibraryRecordPeer       = replaylibrary.WriteLibraryRecordPeer
	assertPublishedLibraryRecord = replaylibrary.AssertPublishedLibraryRecord
	shellQuote                   = replaylibrary.ShellQuote
)

type testWriteCloser = replaylibrary.TestWriteCloser

func treeContents(t *testing.T, root string) map[string][]byte {
	t.Helper()
	contents := map[string][]byte{}
	require.NoError(t, filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		contents[filepath.ToSlash(rel)] = readFile(t, path)
		return nil
	}))
	return contents
}

func assertImportedMaterialBytes(t *testing.T, exportedRoot, importedRoot string) {
	t.Helper()
	exported, imported := treeContents(t, exportedRoot), treeContents(t, importedRoot)
	require.Len(t, imported, len(exported))
	for name, want := range exported {
		got, present := imported[name]
		require.True(t, present, name)
		require.Equal(t, want, got, name)
	}
}

func requireJSONLines(t *testing.T, value string) {
	t.Helper()
	for line := range strings.SplitSeq(strings.TrimSpace(value), "\n") {
		require.True(t, json.Valid([]byte(line)), line)
	}
}
