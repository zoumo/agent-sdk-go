package conformance

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestPackageLifecycleInstalledCLI(t *testing.T) {
	root := t.TempDir()
	agent, _, env := IsolatedCommands(t, root, "codex")
	plan := WriteConsumerPlan(t, root, "package-lifecycle")
	seed := filepath.Join(root, "external-seed")
	donor := PrepareFixture(t, env, "--agent", "codex", "--case", "SDK-CASE-001")
	MustRun(t, env, root, "", "export", "--fixture-dir", donor, "--output", seed)
	fixture := PrepareFixture(t, env, "--plan", plan, "--history-seed", seed)
	require.NoError(t, os.RemoveAll(donor))
	require.EqualValues(t, 7, ReadJSON(t, filepath.Join(fixture, "fixture.json"))["schemaVersion"])
	result, notification := runAgentResult(t, env, fixture, requestOne, "record",
		"--cmd", agent, "--", "app-server", "--listen", "stdio://")
	require.Zero(t, result.Code, result.Stderr)
	require.EqualValues(t, 3, notification["schemaVersion"])
	require.Equal(t, true, notification["publicationCommitted"])
	materialID := Str(notification["materialId"])
	packageRoot := filepath.Join(fixture, "packages", materialID)
	executionRoot := filepath.Join(packageRoot, "executions", Str(notification["executionId"]))
	require.DirExists(t, filepath.Join(packageRoot, "material"))
	require.NoDirExists(t, filepath.Join(fixture, "materials"))
	require.NoDirExists(t, filepath.Join(fixture, "executions", Str(notification["executionId"])))
	require.NoDirExists(t, filepath.Join(executionRoot, "capture"))
	aggregate := ReadJSON(t, filepath.Join(executionRoot, "result.json"))
	require.EqualValues(t, 1, aggregate["schemaVersion"])
	require.Equal(t, materialID, aggregate["materialId"])
	AssertFileHashes(t, packageRoot, Obj(aggregate["files"]))
	recordDescriptor := ReadJSON(t, filepath.Join(executionRoot, "execution.json"))
	require.Empty(t, Obj(recordDescriptor["artifact"])["manifestSHA256"])
	require.Equal(t, materialID, Obj(recordDescriptor["artifact"])["id"])
	require.Equal(t, ReadFile(t, plan), ReadFile(t, filepath.Join(fixture, "source", "plan.json")))
	current := ReadJSON(t, filepath.Join(fixture, "current.json"))
	require.Equal(t, materialID, current["materialId"])
	require.Equal(t, DigestFile(t, filepath.Join(packageRoot, "material", "material.json")), current["materialSHA256"])
	canonicalFixture, err := filepath.EvalSymlinks(fixture)
	require.NoError(t, err)
	for _, action := range []string{"record", "mock"} {
		snapshot := ReadJSON(t, filepath.Join(fixture, "runtime", "routes", action+".json"))
		require.EqualValues(t, 1, snapshot["schemaVersion"])
		require.Equal(t, action, snapshot["action"])
		require.Equal(t, materialID, snapshot["materialId"])
		require.Equal(t, fixtureRouteWorkspace(canonicalFixture, action), snapshot["workspace"])
	}
	replay, mock := runAgentResult(t, env, fixture, requestOne, "mock",
		"--", "app-server", "--listen", "stdio://")
	require.Zero(t, replay.Code, replay.Stderr)
	require.JSONEq(t, result.Stdout, replay.Stdout)
	require.Equal(t, materialID, mock["materialId"])
	require.Equal(t, false, mock["publicationCommitted"])
	receipt := ReadJSON(t, ResolveFixtureReference(t, packageRoot, Str(mock["receipt"])))
	require.EqualValues(t, 2, receipt["schemaVersion"])
	require.EqualValues(t, 1, receipt["version"])
	require.Equal(t, "material", receipt["recording"])
	require.Equal(t, materialID, receipt["materialId"])
	mockAggregate := ReadJSON(t, filepath.Join(packageRoot, "executions", Str(mock["executionId"]), "result.json"))
	AssertFileHashes(t, packageRoot, Obj(mockAggregate["files"]))
	exported := filepath.Join(root, "exported")
	MustRun(t, env, root, "", "export", "--fixture-dir", fixture, "--output", exported)
	hashes := treeDigestForPackageTest(t, filepath.Join(packageRoot, "material"))
	require.Equal(t, hashes, treeDigestForPackageTest(t, exported))
	AssertMaterialHashes(t, exported, ReadJSON(t, filepath.Join(exported, "material.json")))
	require.NoError(t, os.RemoveAll(filepath.Join(fixture, "runtime")))
	require.Equal(t, current, ReadJSON(t, filepath.Join(fixture, "current.json")))
	require.NoError(t, os.RemoveAll(fixture))
	require.NoError(t, os.RemoveAll(seed))
	require.NoError(t, os.Remove(plan))
	imported := PrepareFixture(t, env, "--recording", exported)
	require.NoError(t, os.RemoveAll(exported))
	replayed, notice := runAgentResult(t, env, imported, requestOne, "mock", "--", "app-server", "--listen", "stdio://")
	require.Zero(t, replayed.Code, replayed.Stderr)
	require.JSONEq(t, result.Stdout, replayed.Stdout)
	require.Equal(t, materialID, notice["materialId"])
	importedPackage := filepath.Join(imported, "packages", materialID)
	durable := filepath.Join(importedPackage, "executions", Str(notice["executionId"]), "receipts", "main.result.json")
	require.Equal(t, notice, ReadJSON(t, durable), "notification and durable result share schema and package-relative references")
	secondExport := filepath.Join(root, "second-export")
	MustRun(t, env, root, "", "export", "--fixture-dir", imported, "--output", secondExport)
	require.Equal(t, hashes, treeDigestForPackageTest(t, secondExport))
}

func treeDigestForPackageTest(t *testing.T, root string) map[string]string {
	t.Helper()
	result := map[string]string{}
	require.NoError(t, filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.Type().IsRegular() {
			relative, err := filepath.Rel(root, path)
			if err != nil {
				return err
			}
			result[filepath.ToSlash(relative)] = DigestFile(t, path)
		}
		return nil
	}))
	return result
}
