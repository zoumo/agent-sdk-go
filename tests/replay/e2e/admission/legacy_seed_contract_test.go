package admission

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/internal/replay/tool"
	"github.com/zoumo/agent-sdk-go/internal/testsupport/replaytest"
	"github.com/zoumo/agent-sdk-go/internal/testsupport/replaytest/conformance"
)

// Explicit synthetic legacy inputs preserve rollout names and Claude's sidecar
// coverage independently of the current recording corpus.
func TestFinalContractsLegacyChildHistorySeed(t *testing.T) {
	for _, provider := range []string{"codex", "claude"} {
		t.Run(provider, func(t *testing.T) { checkLegacyChildHistorySeed(t, provider) })
	}
}

func checkLegacyChildHistorySeed(t *testing.T, provider string) {
	python, err := exec.LookPath("python3")
	require.NoError(t, err)
	repository, err := testutil.RepositoryRoot()
	require.NoError(t, err)
	original := syntheticLegacyChildHistory(t, provider)
	require.NotContains(t, conformance.ReadJSON(t, filepath.Join(original, "plan.json")), "historyBindings")
	inventory := conformance.OfficialInventory(t, original)
	external := filepath.Join(t.TempDir(), "legacy-source")
	require.NoError(t, tool.CopyTree(original, external))
	require.Equal(t, inventory, conformance.OfficialInventory(t, external))
	priorHash := conformance.DigestFile(t, filepath.Join(external, "plan.json"))
	agent, drivers, env := conformance.IsolatedCommands(t, t.TempDir(), provider)
	require.NoError(t, os.WriteFile(agent, []byte("#!"+python+"\n"+`
import json, os, pathlib, re, sys
if sys.argv[1:] == ['--version']:
    print('synthetic-legacy-contract-only')
    sys.exit(0)
for line in sys.stdin:
    request = json.loads(line)
    if 'CLAUDE_CONFIG_DIR' in os.environ:
        parent, children = request['params']['parent'], request['params']['children']
        assert sys.argv[sys.argv.index('--resume')+1] == parent
        project = pathlib.Path(os.environ['CLAUDE_CONFIG_DIR']) / 'projects' / re.sub(r'[^a-zA-Z0-9]', '-', os.getcwd())
        names = [parent + '.jsonl'] + [parent + '/subagents/agent-' + child + '.jsonl' for child in children]
        for name in names:
            rows = [json.loads(row) for row in (project / name).read_text().splitlines() if row.strip()]
            assert any(row.get('cwd') == os.getcwd() for row in rows)
            assert all(row.get('sessionId', parent) == parent for row in rows)
        for child in children:
            assert (project / parent / 'subagents' / ('agent-' + child + '.meta.json')).is_file()
    print(json.dumps({'id':request['id'], 'result':{'synthetic':True}}), flush=True)
`), 0o700))
	driverCode := fmt.Sprintf(`
import json, pathlib, subprocess, sys
sys.dont_write_bytecode = True
sys.path.insert(0, %q)
from seed import verify_seed
request = json.loads(pathlib.Path(sys.argv[2]).read_text())
plan = json.loads((pathlib.Path(request['materials']) / 'case.json').read_text())
runtime = json.loads(pathlib.Path(request["runtime"]).read_text())
plan["_runtime"] = runtime
seed = verify_seed(plan)
assert len(seed['files']) == 2
if runtime['replay']:
    assert 'files' not in plan['historySeed']
    assert len(plan['historyBindings']) >= 2
peer = runtime['peer']
payload = {'id':1, 'method':'synthetic-legacy-observation', 'params':{'parent':seed['sessionId'], 'children':seed['agentIds']}}
child = subprocess.run([peer['command']]+peer.get('args',[]), input=json.dumps(payload)+'\n', text=True, capture_output=True, timeout=15)
sys.stderr.write(child.stderr)
if child.returncode: sys.exit(child.returncode)
assert json.loads(child.stdout)['result']['synthetic'] is True
verify_seed(plan)
report = {'provider':plan['provider'], 'caseId':plan['caseId'], 'storyId':plan['storyId'],
          'status':'passed', 'branchStatus':'passed', 'captureStatus':'complete', 'gaps':[],
          'officialSDK':({'package': '@anthropic-ai/claude-agent-sdk', 'version': '0.3.293'}
                          if plan['provider'] == 'claude' else {'package': 'codex-app-server-remote-client', 'version': '0.0.0', 'revision': '108730843ae4303ae79e9b6b936343f0b7c483bb'})}
out = pathlib.Path(runtime['output'])
(out / 'validated-seed.json').write_text(json.dumps(seed))
(out / ('replay-report.json' if runtime['replay'] else 'report.json')).write_text(json.dumps(report))
(out / 'result.json').write_text(json.dumps({'status':'passed','sdk':report['officialSDK']}))
`, filepath.Join(repository, "tests", "replay", "driver_contracts"))
	installPythonDriver(t, drivers, provider, python, driverCode)
	fixture := conformance.PrepareFixture(t, env, "--agent", provider, "--case", "history.discover-existing-child", "--history-seed", external)
	require.Equal(t, inventory, conformance.OfficialInventory(t, filepath.Join(fixture, "source", "history-seed", "source")))
	require.NoError(t, os.RemoveAll(external))
	nativeArgs := []string{"app-server", "--listen", "stdio://"}
	if provider == "claude" {
		nativeArgs = []string{"--input-format", "stream-json", "--output-format", "stream-json", "--permission-prompt-tool", "stdio"}
	}
	conformance.MustRun(t, env, t.TempDir(), "", append([]string{"official", "record", "--fixture-dir", fixture, "--cmd", agent, "--"}, nativeArgs...)...)
	core := conformance.FixtureMaterialRoot(t, fixture, conformance.LatestCapture(t, fixture))
	plan := conformance.ReadJSON(t, filepath.Join(core, "plan.json"))
	seed := conformance.Obj(plan["historySeed"])
	for _, key := range []string{"files", "sourceFiles", "projectFiles", "sourceRoot"} {
		require.NotContains(t, seed, key)
	}
	require.Equal(t, 3, int(conformance.ReadJSON(t, filepath.Join(core, "manifest.json"))["materialFormatVersion"].(float64)))
	require.Equal(t, "history/seed/source/plan.json", conformance.Obj(seed["materialPlan"])["path"])
	require.Equal(t, priorHash, conformance.Obj(seed["materialPlan"])["sha256"])
	require.Equal(t, conformance.DigestFile(t, filepath.Join(fixture, "source", "plan.json")), plan["sourcePlanSHA256"])
	require.NotEqual(t, priorHash, plan["sourcePlanSHA256"])
	require.Equal(t, inventory, conformance.OfficialInventory(t, filepath.Join(core, "history", "seed", "source")))
	saved := conformance.Obj(conformance.ReadJSON(t, filepath.Join(original, "manifest.json"))["savedFiles"])
	require.Len(t, conformance.Array(plan["historyBindings"]), len(saved))
	for _, value := range conformance.Array(plan["historyBindings"]) {
		binding := conformance.Obj(value)
		target := conformance.Str(binding["nativeTarget"])
		require.Equal(t, "seed", binding["role"])
		require.Equal(t, "history/seed/source/"+target, binding["source"])
		require.Equal(t, saved[target], binding["sha256"])
	}
	before := conformance.OfficialInventory(t, core)
	conformance.MustRun(t, env, t.TempDir(), "", "official", "verify", "--fixture-dir", fixture)
	require.Equal(t, before, conformance.OfficialInventory(t, core))
	require.Equal(t, inventory, conformance.OfficialInventory(t, original))
	if target := os.Getenv("TESTIFY_LEGACY_SEED_INVENTORY"); target != "" {
		require.NoError(t, conformance.WriteJSONFile(target+"-"+provider+".json", conformance.Object{"source": inventory, "core": before, "plan": plan}))
	}
}

func syntheticLegacyChildHistory(t *testing.T, provider string) string {
	t.Helper()
	root := t.TempDir()
	const project = "/synthetic/legacy/project"
	const parent, child = "legacy-parent", "legacy-child"
	plan := conformance.Object{
		"provider": provider, "driverProfile": "history", "project": project,
		"model": "synthetic-model", "recordingIsolation": "personal-skills-v1",
		"scenario": conformance.Object{
			"parameters": conformance.Object{"historyTarget": "child-messages"},
			"files":      conformance.Object{"fixture.txt": "synthetic legacy seed\n"},
		},
	}
	conformance.WriteJSON(t, filepath.Join(root, "plan.json"), plan)
	receipts := []conformance.Object{{"list_subagents": conformance.Object{"sessionId": parent, "agentIds": []string{child}}}}
	history := map[string]conformance.Object{
		"config/projects/-synthetic-legacy-project/" + parent + ".jsonl":                                   {"cwd": project, "sessionId": parent},
		"config/projects/-synthetic-legacy-project/" + parent + "/subagents/agent-" + child + ".jsonl":     {"cwd": project, "sessionId": parent, "agentId": child},
		"config/projects/-synthetic-legacy-project/" + parent + "/subagents/agent-" + child + ".meta.json": {"agentType": "fixture_reader"},
	}
	if provider == "codex" {
		receipts = []conformance.Object{{"history-query": conformance.Object{
			"method":   "thread/list",
			"params":   conformance.Object{"parentThreadId": parent},
			"response": conformance.Object{"data": []conformance.Object{{"id": child, "parentThreadId": parent}}},
		}}}
		history = map[string]conformance.Object{
			"config/sessions/2026/11/01/rollout-" + parent + ".jsonl": {"type": "session_meta", "payload": conformance.Object{"id": parent, "cwd": project}},
			"config/sessions/2026/11/01/rollout-" + child + ".jsonl":  {"type": "session_meta", "payload": conformance.Object{"id": child, "cwd": project, "parentThreadId": parent}},
		}
	}
	saved := conformance.Object{}
	for name, row := range history {
		path := filepath.Join(root, filepath.FromSlash(name))
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
		data, err := json.Marshal(row)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(path, append(data, '\n'), 0o600))
		saved[name] = conformance.DigestFile(t, path)
	}
	conformance.WriteJSON(t, filepath.Join(root, "report.json"), conformance.Object{"status": "passed", "provenance": "synthetic", "receipts": receipts})
	require.NoError(t, os.MkdirAll(filepath.Join(root, "raw"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(root, "raw", "raw.jsonl"), []byte("{}\n"), 0o600))
	conformance.WriteJSON(t, filepath.Join(root, "manifest.json"), conformance.Object{
		"provenance": "capture", "status": "passed", "captureStatus": "complete",
		"planSHA256": conformance.DigestFile(t, filepath.Join(root, "plan.json")), "savedFiles": saved,
		"files": conformance.Object{"raw.jsonl": conformance.DigestFile(t, filepath.Join(root, "raw", "raw.jsonl"))},
	})
	return root
}
