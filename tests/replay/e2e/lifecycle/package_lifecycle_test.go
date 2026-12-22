package lifecycle

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/internal/testsupport/replaytest/conformance"
)

func TestPackageLifecycleInstalledCLI(t *testing.T) {
	root := t.TempDir()
	agent, _, env := conformance.IsolatedCommands(t, root, "codex")
	plan := conformance.WriteConsumerPlan(t, root, "package-lifecycle")
	seed := filepath.Join(root, "external-seed")
	donor := conformance.PrepareFixture(t, env, "--agent", "codex", "--case", "conversation.follow-up")
	conformance.MustRun(t, env, root, "", "export", "--fixture-dir", donor, "--output", seed)
	fixture := conformance.PrepareFixture(t, env, "--plan", plan, "--history-seed", seed)
	require.NoError(t, os.RemoveAll(donor))
	require.EqualValues(t, 7, conformance.ReadJSON(t, filepath.Join(fixture, "fixture.json"))["schemaVersion"])
	result, notification := conformance.RunAgentResult(t, env, fixture, conformance.RequestOne, "record",
		"--cmd", agent, "--", "app-server", "--listen", "stdio://")
	require.Zero(t, result.Code, result.Stderr)
	require.EqualValues(t, 3, notification["schemaVersion"])
	require.Equal(t, true, notification["publicationCommitted"])
	materialID := conformance.Str(notification["materialId"])
	packageRoot := filepath.Join(fixture, "packages", materialID)
	executionRoot := filepath.Join(packageRoot, "executions", conformance.Str(notification["executionId"]))
	require.DirExists(t, filepath.Join(packageRoot, "material"))
	require.NoDirExists(t, filepath.Join(fixture, "materials"))
	require.NoDirExists(t, filepath.Join(fixture, "executions", conformance.Str(notification["executionId"])))
	require.NoDirExists(t, filepath.Join(executionRoot, "capture"))
	aggregate := conformance.ReadJSON(t, filepath.Join(executionRoot, "result.json"))
	require.EqualValues(t, 1, aggregate["schemaVersion"])
	require.Equal(t, materialID, aggregate["materialId"])
	conformance.AssertFileHashes(t, packageRoot, conformance.Obj(aggregate["files"]))
	recordDescriptor := conformance.ReadJSON(t, filepath.Join(executionRoot, "execution.json"))
	require.Empty(t, conformance.Obj(recordDescriptor["artifact"])["manifestSHA256"])
	require.Equal(t, materialID, conformance.Obj(recordDescriptor["artifact"])["id"])
	require.Equal(t, conformance.ReadFile(t, plan), conformance.ReadFile(t, filepath.Join(fixture, "source", "plan.json")))
	current := conformance.ReadJSON(t, filepath.Join(fixture, "current.json"))
	require.Equal(t, materialID, current["materialId"])
	require.Equal(t, conformance.DigestFile(t, filepath.Join(packageRoot, "material", "material.json")), current["materialSHA256"])
	canonicalFixture, err := filepath.EvalSymlinks(fixture)
	require.NoError(t, err)
	for _, action := range []string{"record", "mock"} {
		snapshot := conformance.ReadJSON(t, filepath.Join(fixture, "runtime", "routes", action+".json"))
		require.EqualValues(t, 1, snapshot["schemaVersion"])
		require.Equal(t, action, snapshot["action"])
		require.Equal(t, materialID, snapshot["materialId"])
		require.Equal(t, fixtureRouteWorkspace(canonicalFixture, action), snapshot["workspace"])
	}
	replay, mock := conformance.RunAgentResult(t, env, fixture, conformance.RequestOne, "mock",
		"--", "app-server", "--listen", "stdio://")
	require.Zero(t, replay.Code, replay.Stderr)
	require.JSONEq(t, result.Stdout, replay.Stdout)
	require.Equal(t, materialID, mock["materialId"])
	require.Equal(t, false, mock["publicationCommitted"])
	receipt := conformance.ReadJSON(t, conformance.ResolveFixtureReference(t, packageRoot, conformance.Str(mock["receipt"])))
	require.EqualValues(t, 2, receipt["schemaVersion"])
	require.EqualValues(t, 1, receipt["version"])
	require.Equal(t, "material", receipt["recording"])
	require.Equal(t, materialID, receipt["materialId"])
	mockAggregate := conformance.ReadJSON(t, filepath.Join(packageRoot, "executions", conformance.Str(mock["executionId"]), "result.json"))
	conformance.AssertFileHashes(t, packageRoot, conformance.Obj(mockAggregate["files"]))
	exported := filepath.Join(root, "exported")
	conformance.MustRun(t, env, root, "", "export", "--fixture-dir", fixture, "--output", exported)
	hashes := treeDigestForPackageTest(t, filepath.Join(packageRoot, "material"))
	require.Equal(t, hashes, treeDigestForPackageTest(t, exported))
	conformance.AssertMaterialHashes(t, exported, conformance.ReadJSON(t, filepath.Join(exported, "material.json")))
	require.NoError(t, os.RemoveAll(filepath.Join(fixture, "runtime")))
	require.Equal(t, current, conformance.ReadJSON(t, filepath.Join(fixture, "current.json")))
	require.NoError(t, os.RemoveAll(fixture))
	require.NoError(t, os.RemoveAll(seed))
	require.NoError(t, os.Remove(plan))
	imported := conformance.PrepareFixture(t, env, "--recording", exported)
	require.NoError(t, os.RemoveAll(exported))
	replayed, notice := conformance.RunAgentResult(t, env, imported, conformance.RequestOne, "mock", "--", "app-server", "--listen", "stdio://")
	require.Zero(t, replayed.Code, replayed.Stderr)
	require.JSONEq(t, result.Stdout, replayed.Stdout)
	require.Equal(t, materialID, notice["materialId"])
	importedPackage := filepath.Join(imported, "packages", materialID)
	durable := filepath.Join(importedPackage, "executions", conformance.Str(notice["executionId"]), "receipts", "main.result.json")
	require.Equal(t, notice, conformance.ReadJSON(t, durable), "notification and durable result share schema and package-relative references")
	secondExport := filepath.Join(root, "second-export")
	conformance.MustRun(t, env, root, "", "export", "--fixture-dir", imported, "--output", secondExport)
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
			result[filepath.ToSlash(relative)] = conformance.DigestFile(t, path)
		}
		return nil
	}))
	return result
}
