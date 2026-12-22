package admission

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/internal/testsupport/replaytest/conformance"
)

func TestPackageSeedClaudeMaterializationReachesNative(t *testing.T) {
	python, err := exec.LookPath("python3")
	require.NoError(t, err)
	_, _, env := conformance.IsolatedCommands(t, t.TempDir(), "claude")
	root := t.TempDir()
	core := filepath.Join(root, "seed-package", "material")
	plan := conformance.Object{"version": 1, "agentType": "claude", "provider": "claude", "caseId": "synthetic-seed", "driverProfile": "consumer", "project": "/old/project", "scenario": conformance.Object{"files": conformance.Object{}}}
	conformance.WriteJSON(t, filepath.Join(core, "source-plan.json"), plan)
	sourceHash := conformance.DigestFile(t, filepath.Join(core, "source-plan.json"))
	target := "config/projects/-old-project/parent.jsonl"
	saved := filepath.Join(core, "history", "runtime", filepath.FromSlash(target))
	require.NoError(t, os.MkdirAll(filepath.Dir(saved), 0o700))
	require.NoError(t, os.WriteFile(saved, []byte("{\"sessionId\":\"parent\",\"cwd\":\"/old/project\"}\n"), 0o600))
	savedHash := conformance.DigestFile(t, saved)
	plan["sourcePlanSHA256"] = sourceHash
	plan["historyBindings"] = []any{conformance.Object{"role": "runtime", "sessionId": "parent", "project": "/old/project", "nativeTarget": target, "source": "history/runtime/" + target, "sha256": savedHash}}
	conformance.WriteJSON(t, filepath.Join(core, "plan.json"), plan)
	for _, name := range []string{"raw.jsonl", "stderr.raw"} {
		require.NoError(t, os.MkdirAll(filepath.Join(core, "raw"), 0o700))
		require.NoError(t, os.WriteFile(filepath.Join(core, "raw", name), nil, 0o600))
	}
	conformance.WriteJSON(t, filepath.Join(core, "raw", "manifest.json"), conformance.Object{})
	conformance.WriteJSON(t, filepath.Join(core, "raw", "transport.json"), conformance.Object{"captureStatus": "complete", "cleanupComplete": true})
	conformance.WriteJSON(t, filepath.Join(core, "report.json"), conformance.Object{"status": "captured"})
	planHash := conformance.DigestFile(t, filepath.Join(core, "plan.json"))
	conformance.WriteJSON(t, filepath.Join(core, "manifest.json"), conformance.Object{"materialFormatVersion": 3, "provenance": "capture", "status": "captured", "captureStatus": "complete", "sourcePlanSHA256": sourceHash, "planSHA256": planHash, "files": conformance.OfficialInventory(t, core)})
	conformance.WriteJSON(t, filepath.Join(core, "material.json"), conformance.Object{"formatVersion": 3, "id": "synthetic-seed", "kind": "capture", "action": "record", "provenance": "consumer", "sourcePlanSHA256": sourceHash, "planSHA256": planHash, "manifestSHA256": conformance.DigestFile(t, filepath.Join(core, "manifest.json")), "recordingSHA256": conformance.DigestFile(t, filepath.Join(core, "raw", "raw.jsonl")), "connections": []string{"main"}})
	consumer := filepath.Join(root, "consumer.json")
	conformance.WriteJSON(t, consumer, conformance.Object{"version": 1, "agentType": "claude", "provider": "claude", "caseId": "consumer", "driverProfile": "consumer", "project": "/old/project", "scenario": conformance.Object{"files": conformance.Object{}}})
	before := conformance.OfficialInventory(t, core)
	for _, shape := range []string{"core", "package"} {
		t.Run(shape, func(t *testing.T) {
			seed := core
			prefix := ""
			if shape == "package" {
				seed, prefix = filepath.Dir(core), "material/"
			}
			fixture := conformance.PrepareFixture(t, env, "--plan", consumer, "--history-seed", seed)
			marker := filepath.Join(t.TempDir(), "native-started")
			native := filepath.Join(t.TempDir(), "native")
			script := fmt.Sprintf("#!%s\nimport pathlib, sys\nif sys.argv[1:] == ['--version']:\n print('controlled-seed-only'); sys.exit(0)\npathlib.Path(%q).write_text('native started')\nsys.exit(7)\n", python, marker)
			require.NoError(t, os.WriteFile(native, []byte(script), 0o700))
			result := conformance.RunTool(t, env, t.TempDir(), "", "agent", "record", "--fixture-dir", fixture, "--cmd", native, "--", "--output-format", "stream-json", "--input-format", "stream-json", "--permission-prompt-tool", "stdio")
			require.Equal(t, 1, result.Code, result.Stderr)
			require.FileExists(t, marker, result.Stderr)
			executions := conformance.Array(conformance.FixtureIndex(t, fixture)["executions"])
			require.Len(t, executions, 1)
			execution := conformance.Obj(executions[0])
			id := conformance.Str(execution["id"])
			pkg := filepath.Join(fixture, "packages", conformance.Str(execution["materialId"]))
			receipt := conformance.ReadJSON(t, filepath.Join(pkg, "executions", id, "materialization.json"))
			changes := conformance.Array(receipt["transformations"])
			require.Len(t, changes, 1)
			change := conformance.Obj(changes[0])
			require.Equal(t, "executions/"+id+"/capture/history-source/source/"+prefix+"history/runtime/"+target, change["source"])
			require.Equal(t, savedHash, change["sourceSHA256"])
			require.Equal(t, savedHash, conformance.DigestFile(t, filepath.Join(pkg, conformance.Str(change["source"]))))
			require.Equal(t, change["derivedSHA256"], conformance.DigestFile(t, filepath.Join(pkg, conformance.Str(change["derived"]))))
			require.NotEqual(t, change["sourceSHA256"], change["derivedSHA256"])
		})
	}
	require.Equal(t, before, conformance.OfficialInventory(t, core))
}
