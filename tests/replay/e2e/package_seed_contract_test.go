package conformance

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestPackageSeedClaudeMaterializationReachesNative(t *testing.T) {
	python, err := exec.LookPath("python3")
	require.NoError(t, err)
	_, _, env := IsolatedCommands(t, t.TempDir(), "claude")
	root := t.TempDir()
	core := filepath.Join(root, "seed-package", "material")
	plan := Object{"version": 1, "agentType": "claude", "provider": "claude", "caseId": "synthetic-seed", "driverProfile": "consumer", "project": "/old/project", "scenario": Object{"files": Object{}}}
	WriteJSON(t, filepath.Join(core, "source-plan.json"), plan)
	sourceHash := DigestFile(t, filepath.Join(core, "source-plan.json"))
	target := "config/projects/-old-project/parent.jsonl"
	saved := filepath.Join(core, "history", "runtime", filepath.FromSlash(target))
	require.NoError(t, os.MkdirAll(filepath.Dir(saved), 0o700))
	require.NoError(t, os.WriteFile(saved, []byte("{\"sessionId\":\"parent\",\"cwd\":\"/old/project\"}\n"), 0o600))
	savedHash := DigestFile(t, saved)
	plan["sourcePlanSHA256"] = sourceHash
	plan["historyBindings"] = []any{Object{"role": "runtime", "sessionId": "parent", "project": "/old/project", "nativeTarget": target, "source": "history/runtime/" + target, "sha256": savedHash}}
	WriteJSON(t, filepath.Join(core, "plan.json"), plan)
	for _, name := range []string{"raw.jsonl", "stderr.raw"} {
		require.NoError(t, os.MkdirAll(filepath.Join(core, "raw"), 0o700))
		require.NoError(t, os.WriteFile(filepath.Join(core, "raw", name), nil, 0o600))
	}
	WriteJSON(t, filepath.Join(core, "raw", "manifest.json"), Object{})
	WriteJSON(t, filepath.Join(core, "raw", "transport.json"), Object{"captureStatus": "complete", "cleanupComplete": true})
	WriteJSON(t, filepath.Join(core, "report.json"), Object{"status": "captured"})
	planHash := DigestFile(t, filepath.Join(core, "plan.json"))
	WriteJSON(t, filepath.Join(core, "manifest.json"), Object{"materialFormatVersion": 3, "provenance": "capture", "status": "captured", "captureStatus": "complete", "sourcePlanSHA256": sourceHash, "planSHA256": planHash, "files": OfficialInventory(t, core)})
	WriteJSON(t, filepath.Join(core, "material.json"), Object{"formatVersion": 3, "id": "synthetic-seed", "kind": "capture", "action": "record", "provenance": "consumer", "sourcePlanSHA256": sourceHash, "planSHA256": planHash, "manifestSHA256": DigestFile(t, filepath.Join(core, "manifest.json")), "recordingSHA256": DigestFile(t, filepath.Join(core, "raw", "raw.jsonl")), "connections": []string{"main"}})
	consumer := filepath.Join(root, "consumer.json")
	WriteJSON(t, consumer, Object{"version": 1, "agentType": "claude", "provider": "claude", "caseId": "consumer", "driverProfile": "consumer", "project": "/old/project", "scenario": Object{"files": Object{}}})
	before := OfficialInventory(t, core)
	for _, shape := range []string{"core", "package"} {
		t.Run(shape, func(t *testing.T) {
			seed := core
			prefix := ""
			if shape == "package" {
				seed, prefix = filepath.Dir(core), "material/"
			}
			fixture := PrepareFixture(t, env, "--plan", consumer, "--history-seed", seed)
			marker := filepath.Join(t.TempDir(), "native-started")
			native := filepath.Join(t.TempDir(), "native")
			script := fmt.Sprintf("#!%s\nimport pathlib, sys\nif sys.argv[1:] == ['--version']:\n print('controlled-seed-only'); sys.exit(0)\npathlib.Path(%q).write_text('native started')\nsys.exit(7)\n", python, marker)
			require.NoError(t, os.WriteFile(native, []byte(script), 0o700))
			result := RunTool(t, env, t.TempDir(), "", "agent", "record", "--fixture-dir", fixture, "--cmd", native, "--", "--output-format", "stream-json", "--input-format", "stream-json", "--permission-prompt-tool", "stdio")
			require.Equal(t, 1, result.Code, result.Stderr)
			require.FileExists(t, marker, result.Stderr)
			executions := Array(FixtureIndex(t, fixture)["executions"])
			require.Len(t, executions, 1)
			execution := Obj(executions[0])
			id := Str(execution["id"])
			pkg := filepath.Join(fixture, "packages", Str(execution["materialId"]))
			receipt := ReadJSON(t, filepath.Join(pkg, "executions", id, "materialization.json"))
			changes := Array(receipt["transformations"])
			require.Len(t, changes, 1)
			change := Obj(changes[0])
			require.Equal(t, "executions/"+id+"/capture/history-source/source/"+prefix+"history/runtime/"+target, change["source"])
			require.Equal(t, savedHash, change["sourceSHA256"])
			require.Equal(t, savedHash, DigestFile(t, filepath.Join(pkg, Str(change["source"]))))
			require.Equal(t, change["derivedSHA256"], DigestFile(t, filepath.Join(pkg, Str(change["derived"]))))
			require.NotEqual(t, change["sourceSHA256"], change["derivedSHA256"])
		})
	}
	require.Equal(t, before, OfficialInventory(t, core))
}
