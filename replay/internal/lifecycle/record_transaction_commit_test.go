package lifecycle

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/internal/replay/tool"
)

func readLifecycleIndex(path string) (*Index, error) {
	var index Index
	if err := tool.ReadJSON(path, &index); err != nil {
		return nil, err
	}
	fixtureDir, err := CanonicalFixtureDir(filepath.Dir(filepath.Dir(path)))
	if err != nil {
		return nil, err
	}
	var materials MaterialIndex
	if err := tool.ReadJSON(MaterialIndexPath(fixtureDir), &materials); err != nil {
		return nil, err
	}
	for i := range materials.Materials {
		materials.Materials[i].Path = MaterialRoot(fixtureDir, materials.Materials[i].ID)
	}
	index.Artifacts = materials.Materials
	return &index, nil
}

func readLifecycleRecordExecution(t *testing.T, fixtureDir, executionID string) Execution {
	t.Helper()
	fixture, err := OpenFixture(fixtureDir)
	require.NoError(t, err)
	execution, err := ReadExecution(fixtureDir, fixture, filepath.Join(ExecutionDir(fixtureDir, executionID), "execution.json"))
	require.NoError(t, err)
	return *execution
}

func TestRecordTransactionCommitsFinalCapture(t *testing.T) {
	fixtureDir := prepareRecordTransactionFixture(t)
	var packages int
	result, fd := recordResultFile(t)
	fixture, err := OpenFixture(fixtureDir)
	require.NoError(t, err)

	err = runRecordTransaction(t.Context(), recordTransactionRequest(fixtureDir, fd), successfulRecordPolicy(t, &packages))
	require.NoError(t, err)
	require.Equal(t, 1, packages)

	results := readRecordResults(t, result)
	require.Equal(t, "running", results[0]["status"])
	require.Equal(t, "passed", results[1]["status"])
	require.Equal(t, results[0]["executionId"], results[1]["executionId"])
	require.NotNil(t, results[1]["material"])
	for _, value := range results {
		require.EqualValues(t, 3, value["schemaVersion"])
		for _, reference := range []string{"execution", "result", "receipt", "processReceipt"} {
			if item, ok := value[reference]; ok {
				require.False(t, filepath.IsAbs(tool.Str(item)), reference)
			}
		}
	}
	require.NotContains(t, tool.Obj(results[1]["material"]), "path")
	durable := tool.Object{}
	require.NoError(t, tool.ReadJSON(filepath.Join(PackageRoot(fixtureDir, tool.Str(results[1]["materialId"])), filepath.FromSlash(tool.Str(results[1]["result"]))), &durable))
	require.Equal(t, results[1], durable)

	index, err := readLifecycleIndex(IndexPath(fixtureDir))
	require.NoError(t, err)
	require.Len(t, index.Executions, 1)
	require.Equal(t, "passed", index.Executions[0].Status)
	require.Len(t, index.Artifacts, 1)
	material := index.Artifacts[0]
	require.Equal(t, material.ID, tool.Obj(results[1]["material"])["id"])

	var current Current
	require.NoError(t, tool.ReadJSON(filepath.Join(fixtureDir, "current.json"), &current))
	require.Equal(t, material.ID, current.MaterialID)
	_, err = inspectMaterial(fixture, material)
	require.NoError(t, err)

	target, err := os.Readlink(filepath.Join(fixture.ResourceRoot, "routes", "record", "workspace"))
	require.NoError(t, err)
	require.Equal(t, filepath.Join(fixture.ResourceRoot, "templates", "record", "workspace"), target)
	execution := readLifecycleRecordExecution(t, fixtureDir, index.Executions[0].ID)
	require.NoFileExists(t, filepath.Join(filepath.Dir(execution.Home), recordTargetFile))
	require.Equal(t, material.ID, execution.Artifact.ID)
	require.Empty(t, execution.Artifact.ManifestSHA256)
	require.Equal(t, results[0]["executionSHA256"], results[1]["executionSHA256"])
	require.NoFileExists(t, filepath.Join(execution.Config, "auth.json"))
	assertRecordLockAvailable(t, fixtureDir)
}

func recordResultFile(t *testing.T) (*os.File, int) {
	t.Helper()
	file, err := os.CreateTemp(t.TempDir(), "record-result")
	require.NoError(t, err)
	t.Cleanup(func() { _ = file.Close() })
	return file, int(file.Fd())
}

func readRecordResults(t *testing.T, file *os.File) []tool.Object {
	t.Helper()
	data, err := os.ReadFile(file.Name())
	require.NoError(t, err)
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	require.Len(t, lines, 2)
	results := make([]tool.Object, 0, len(lines))
	for _, line := range lines {
		var value tool.Object
		require.NoError(t, json.Unmarshal([]byte(line), &value))
		results = append(results, value)
	}
	return results
}
