package library_test

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	agenttestify "github.com/zoumo/agent-sdk-go/replay"
)

func TestLibraryPrepareOpenExportWithoutCLI(t *testing.T) {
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
	require.Equal(t, cwd, workingDirectory(t))
	canonicalFixture, err := filepath.EvalSymlinks(fixtureDir)
	require.NoError(t, err)
	require.Equal(t, canonicalFixture, prepared.FixtureDir)
	require.Equal(t, agenttestify.ToolSourceEmbedded, prepared.Tool.Source)
	require.Equal(t, libraryModule, prepared.Tool.Module)
	require.NotEmpty(t, prepared.Tool.Version)
	require.NotEmpty(t, prepared.Tool.ModuleRevision)
	require.NotEmpty(t, prepared.Tool.ModuleTime)
	require.NotEmpty(t, prepared.Tool.GoVersion)
	require.Empty(t, prepared.Tool.Command)
	require.Empty(t, prepared.Tool.Args)
	require.Empty(t, prepared.Tool.SHA256)
	require.NotNil(t, prepared.Current)

	require.FileExists(t, filepath.Join(fixtureDir, "fixture.json"))
	require.FileExists(t, filepath.Join(fixtureDir, "current.json"))
	fixtureDescriptor := readLibraryJSON(t, filepath.Join(fixtureDir, "fixture.json"))
	require.EqualValues(t, 7, fixtureDescriptor["schemaVersion"])
	tool := fixtureDescriptor["tool"].(map[string]any)
	require.Equal(t, "embedded", tool["source"])
	require.Equal(t, libraryModule, tool["module"])
	require.NotContains(t, tool, "command")
	require.NotContains(t, tool, "args")
	require.NotContains(t, tool, "sha256")
	for _, path := range []string{
		"runtime/baseline/workspace",
		"runtime/routes/record",
		"runtime/routes/mock",
		"runtime/templates/record",
		"runtime/templates/mock",
		"source",
	} {
		require.DirExists(t, filepath.Join(fixtureDir, filepath.FromSlash(path)))
	}
	for _, path := range []string{
		"executions/index.json",
		"packages/index.json",
	} {
		require.FileExists(t, filepath.Join(fixtureDir, filepath.FromSlash(path)))
	}
	descriptor, err := os.Stat(filepath.Join(fixtureDir, "fixture.json"))
	require.NoError(t, err)
	require.Zero(t, descriptor.Mode().Perm()&0o222)

	for _, action := range []string{"record", "mock"} {
		route := prepared.Routes[action]
		require.True(t, route.Enabled)
		require.NotEmpty(t, route.Connections)
		for _, connection := range route.Connections {
			require.Equal(t, agenttestify.ConnectionTransportInProcess, connection.Transport)
			require.Empty(t, connection.Command)
			require.Empty(t, connection.Args)
			require.Empty(t, connection.Launcher)
		}
	}

	opened, err := agenttestify.Open(fixtureDir)
	require.NoError(t, err)
	require.Equal(t, cwd, workingDirectory(t))
	require.Equal(t, prepared.FixtureID, opened.FixtureID)
	require.Equal(t, prepared.Tool, opened.Tool)
	require.Equal(t, prepared.AgentType, opened.AgentType)
	require.Equal(t, prepared.Source, opened.Source)
	require.Equal(t, prepared.Workspace, opened.Workspace)
	require.Equal(t, prepared.ProtocolCwd, opened.ProtocolCwd)
	require.Equal(t, prepared.Routes, opened.Routes)
	require.Equal(t, prepared.Current, opened.Current)

	output := filepath.Join(root, "exported")
	err = agenttestify.Export(agenttestify.ExportOptions{FixtureDir: fixtureDir, Output: output})
	require.NoError(t, err)
	require.Equal(t, cwd, workingDirectory(t))
	require.Equal(t, treeHashes(t, prepared.Current.Path), treeHashes(t, output))
	require.Equal(t, treeContents(t, prepared.Current.Path), treeContents(t, output))
	require.NoFileExists(t, filepath.Join(output, "fixture.json"))
	require.NoFileExists(t, filepath.Join(output, "current.json"))
	require.NoDirExists(t, filepath.Join(output, "executions"))
	require.NoDirExists(t, filepath.Join(output, "runtime"))

	importedDir := filepath.Join(root, "imported")
	imported, err := agenttestify.Prepare(agenttestify.PrepareOptions{
		FixtureDir: importedDir,
		Agent:      "codex",
		Recording:  output,
	})
	require.NoError(t, err)
	require.NotNil(t, imported.Current)
	expectedMaterial := *prepared.Current
	expectedMaterial.Path = imported.Current.Path
	if _, err := os.Stat(filepath.Join(output, "material.json")); os.IsNotExist(err) {
		// Descriptorless legacy bytes have no durable material identity. Each
		// prepare assigns one in control, without adding an envelope to the core.
		require.NotEmpty(t, imported.Current.ID)
		require.NotEqual(t, prepared.Current.ID, imported.Current.ID)
		require.Equal(t, "external", imported.Current.Provenance)
		_, err := time.Parse(time.RFC3339Nano, imported.Current.CreatedAt)
		require.NoError(t, err)
		expectedMaterial.ID = imported.Current.ID
		expectedMaterial.Provenance = "external"
		expectedMaterial.CreatedAt = imported.Current.CreatedAt
	}
	require.Equal(t, expectedMaterial, *imported.Current)
	exportedHashes, importedHashes := treeHashes(t, output), treeHashes(t, imported.Current.Path)
	require.Equal(t, exportedHashes, importedHashes)
	assertImportedMaterialBytes(t, output, imported.Current.Path)

	reopened, err := agenttestify.Open(importedDir)
	require.NoError(t, err)
	require.Equal(t, imported.Current, reopened.Current)
}
