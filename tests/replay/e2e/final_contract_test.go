package conformance

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/internal/testsupport/replaytest"
)

// These synthetic peers use the real record, verify, qualification and adoption
// writers. Their output proves offline contract wiring, never live SDK success.
func TestFinalContractsQualifiedChildHistorySeed(t *testing.T) {
	for _, provider := range []string{"codex", "claude"} {
		t.Run(provider, func(t *testing.T) { checkQualifiedChildHistorySeed(t, provider) })
	}
}

func checkQualifiedChildHistorySeed(t *testing.T, provider string) {
	python, err := exec.LookPath("python3")
	require.NoError(t, err)
	_, drivers, env := IsolatedCommands(t, t.TempDir(), provider)
	agent := filepath.Join(t.TempDir(), "synthetic-history-agent")
	require.NoError(t, os.WriteFile(agent, []byte("#!"+python+"\n"+`
import json, os, pathlib, sys, re
if sys.argv[1:] == ['--version']:
    print('synthetic-history-only')
    sys.exit(0)
config = pathlib.Path(os.environ.get('CODEX_HOME', os.environ.get('CLAUDE_CONFIG_DIR')))
if 'CODEX_HOME' in os.environ:
    for identity in ['parent', 'child']:
        p = config / 'sessions' / (identity + '.jsonl')
        p.parent.mkdir(parents=True, exist_ok=True)
        payload = {'id': identity, 'cwd': os.getcwd()}
        if identity == 'child': payload['parentThreadId'] = 'parent'
        p.write_text(json.dumps({'type':'session_meta', 'payload':payload})+'\n')
else:
    key = re.sub(r'[^a-zA-Z0-9]', '-', os.getcwd())
    if '--resume' in sys.argv:
        assert sys.argv[sys.argv.index('--resume')+1] == 'parent'
        assert (config / 'projects' / key / 'parent.jsonl').is_file()
        assert (config / 'projects' / key / 'parent/subagents/agent-child.jsonl').is_file()

    for name, data in [('parent.jsonl', {'sessionId':'parent', 'cwd':os.getcwd()}), ('parent/subagents/agent-child.jsonl', {'sessionId':'parent', 'agentId':'child', 'cwd':os.getcwd()})]:
        p = config / 'projects' / key / name
        p.parent.mkdir(parents=True, exist_ok=True)
        p.write_text(json.dumps(data)+'\n')
        if '/subagents/' in name:
            p.with_suffix('.meta.json').write_text('{"agentType":"synthetic"}\n')
for line in sys.stdin:
    request = json.loads(line)
    print(json.dumps({'id':request['id'], 'result':{'synthetic':True}}), flush=True)
`), 0o700))
	repository, err := testutil.RepositoryRoot()
	require.NoError(t, err)
	driverCode := fmt.Sprintf(`
import json, pathlib, subprocess, sys
sys.dont_write_bytecode = True
sys.path.insert(0, %q)
request = json.loads(pathlib.Path(sys.argv[2]).read_text())
runtime = json.loads(pathlib.Path(request['runtime']).read_text())
plan = json.loads((pathlib.Path(request['materials']) / 'case.json').read_text())
if plan['caseId'] == 'SDK-CASE-035':
    from seed import verify_seed
    plan["_runtime"] = runtime
    seed = verify_seed(plan)
    import copy
    for key, value in [('sessionId','wrong-parent'), ('provider','wrong-provider')]:
        broken = copy.deepcopy(plan)
        broken['historySeed'][key] = value
        try: verify_seed(broken)
        except ValueError: pass
        else: raise AssertionError('tampered seed identity accepted')
    broken = copy.deepcopy(plan)
    broken['historySeed']['materialPlan']['sha256'] = '0'*64
    try: verify_seed(broken)
    except ValueError: pass
    else: raise AssertionError('tampered seed hash accepted')
    broken = copy.deepcopy(plan)
    broken['historyBindings'][0]['sha256'] = '0'*64
    try: verify_seed(broken)
    except ValueError: pass
    else: raise AssertionError('tampered history binding accepted')


    assert seed['sessionId'] == 'parent' and seed['agentIds'] == ['child']
    assert len(plan['historyBindings']) >= 2
    if plan['provider'] == 'claude':
        assert plan['args'][plan['args'].index('--resume')+1] == 'parent'
    # These checks run before the child record process exists.
    (pathlib.Path(runtime['output'])/'parent-seed-validated.json').write_text(json.dumps({'provider':plan['provider'],'seed':seed,'bindings':plan['historyBindings']}))
peer = runtime['peer']
payload = {'id':1, 'method':'conformance', 'params':{'cwd':plan['project']}}
child = subprocess.run([peer['command']]+peer.get('args',[]), input=json.dumps(payload)+'\n', text=True, capture_output=True, timeout=10)
sys.stderr.write(child.stderr)
if child.returncode: sys.exit(child.returncode)
assert json.loads(child.stdout)['result']['synthetic'] is True
report = {'provider':plan['provider'], 'caseId':plan['caseId'], 'storyId':plan['storyId'],
          'status':'passed', 'branchStatus':'passed', 'captureStatus':'complete', 'gaps':[],
          'officialSDK':({'package': '@anthropic-ai/claude-agent-sdk', 'version': '0.3.293'}
                          if plan['provider'] == 'claude' else {'package': 'codex-app-server-remote-client', 'version': '0.0.0', 'revision': '108730843ae4303ae79e9b6b936343f0b7c483bb'}),
          'receipts':[{'history-query':{'method':'thread/list','params':{'parentThreadId':'parent'},
                      'response':{'data':[{'id':'child','parentThreadId':'parent'}]}}}]}
if plan['provider']=='claude':
    report['receipts']=[{'list_subagents':{'sessionId':'parent','agentIds':['child']}}]
out = pathlib.Path(runtime['output'])
(out / ('replay-report.json' if runtime.get('replay') else 'report.json')).write_text(json.dumps(report))
(out / 'result.json').write_text(json.dumps({'status':'passed','sdk':report['officialSDK']}))
`, filepath.Join(repository, "tests", "replay", "driver_contracts"))
	installPythonDriver(t, drivers, provider, python, driverCode)
	nativeArgs := []string{"app-server", "--listen", "stdio://"}
	if provider == "claude" {
		nativeArgs = []string{"--input-format", "stream-json", "--output-format", "stream-json", "--permission-prompt-tool", "stdio"}
	}
	producer := PrepareFixture(t, env, "--agent", provider, "--case", "SDK-CASE-034", "--model", "synthetic-contract-only")
	MustRun(t, env, t.TempDir(), "", append([]string{"official", "record", "--fixture-dir", producer, "--cmd", agent, "--"}, nativeArgs...)...)
	material := LatestCapture(t, producer)
	packageRoot := filepath.Join(producer, "packages", Str(material["id"]))
	core := filepath.Join(packageRoot, "material")
	require.Equal(t, "captured", ReadJSON(t, filepath.Join(core, "report.json"))["status"])
	before := OfficialInventory(t, core)
	plan := ReadJSON(t, filepath.Join(core, "plan.json"))
	payload, err := json.Marshal(Object{"id": 1, "method": "conformance", "params": Object{"cwd": plan["project"]}})
	require.NoError(t, err)
	ordinary, notice := runAgentResult(t, env, producer, string(payload)+"\n", "mock", append([]string{"--"}, nativeArgs...)...)
	require.Zero(t, ordinary.Code, ordinary.Stderr)
	ordinaryID := Str(notice["executionId"])
	ordinaryRoot := filepath.Join(packageRoot, "executions", ordinaryID)
	ordinaryAggregate := ReadJSON(t, filepath.Join(ordinaryRoot, "result.json"))
	for _, name := range []string{"isolation.json", "prepared-plan.json"} {
		require.Contains(t, Obj(ordinaryAggregate["files"]), "executions/"+ordinaryID+"/"+name)
	}
	require.NoDirExists(t, filepath.Join(packageRoot, "verify"))
	AssertFileHashes(t, packageRoot, Obj(ordinaryAggregate["files"]))
	corpus := NewSyntheticCorpus(t)
	MustRun(t, env, t.TempDir(), "", "official", "verify", "--fixture-dir", producer, "--index", corpus.Index, "--scenarios", corpus.Scenarios, "--archive", corpus.Archive)
	verifyRoot, verification := LatestOfficialVerification(t, producer)
	require.NoFileExists(t, filepath.Join(verifyRoot, "mock-isolation.json"))
	mockID := Str(Obj(Array(verification["executions"])[0])["executionId"])
	require.NotEqual(t, ordinaryID, mockID, "verification must bind only its own actual execution")
	mockRoot := filepath.Join(packageRoot, "executions", mockID)
	aggregate := ReadJSON(t, filepath.Join(mockRoot, "result.json"))
	for _, name := range []string{"isolation.json", "prepared-plan.json"} {
		require.Contains(t, Obj(aggregate["files"]), "executions/"+mockID+"/"+name)
		// The same allocation writer creates both shapes; their identities and
		// observed overlay values are specific to each execution.
		require.Len(t, ReadJSON(t, filepath.Join(mockRoot, name)), len(ReadJSON(t, filepath.Join(ordinaryRoot, name))))
		original := ReadFile(t, filepath.Join(mockRoot, name))
		require.NoError(t, os.WriteFile(filepath.Join(mockRoot, name), []byte("{}\n"), 0o600))
		rejected := RunTool(t, env, t.TempDir(), "", "prepare", "--recording", packageRoot, "--fixture-dir", filepath.Join(t.TempDir(), "tampered-mock"))
		require.Equal(t, 1, rejected.Code)
		require.NoError(t, os.WriteFile(filepath.Join(mockRoot, name), original, 0o600))
	}
	AssertFileHashes(t, packageRoot, Obj(aggregate["files"]))
	require.Equal(t, before, OfficialInventory(t, core))
	var attempt string
	for _, value := range Array(ReadJSON(t, corpus.Index)["cases"]) {
		entry := Obj(value)
		if entry["provider"] == provider && entry["caseId"] == "SDK-CASE-034" {
			require.Equal(t, "admitted", entry["adoption"])
			attempt = filepath.Join(filepath.Dir(corpus.Index), Str(entry["materials"]))
		}
	}
	require.NotEmpty(t, attempt)
	seedBefore := OfficialInventory(t, attempt)
	archivedSeed := filepath.Join(corpus.Archive, filepath.Base(attempt))
	seedFixture := PrepareFixture(t, env, "--agent", provider, "--case", "SDK-CASE-035", "--history-seed", archivedSeed)
	sourceBytes := ReadFile(t, filepath.Join(seedFixture, "source", "plan.json"))
	require.NotContains(t, string(sourceBytes), "historySeed")
	require.Equal(t, seedBefore, OfficialInventory(t, attempt))
	seedPlan := ReadJSON(t, filepath.Join(attempt, "plan.json"))
	for _, value := range Array(seedPlan["historyBindings"]) {
		binding := Obj(value)
		if provider == "codex" {
			for _, location := range []string{"baseline", filepath.Join("templates", "record")} {
				require.Equal(t, ReadFile(t, filepath.Join(attempt, Str(binding["source"]))), ReadFile(t, filepath.Join(seedFixture, "runtime", location, Str(binding["nativeTarget"]))))
			}
		}
	}

	require.Equal(t, "captured", ReadJSON(t, filepath.Join(attempt, "report.json"))["status"])
	// Standalone exported core has no selected business facts, even though its
	// native history, source plan and capture inventory are complete.
	rejected := RunTool(t, env, t.TempDir(), "", "prepare", "--agent", provider, "--case", "SDK-CASE-035", "--history-seed", core, "--fixture-dir", filepath.Join(t.TempDir(), "rejected"))
	require.Equal(t, 1, rejected.Code)
	require.Contains(t, rejected.Stderr, "qualified complete package")
	rejected = RunTool(t, env, t.TempDir(), "", "prepare", "--agent", provider, "--case", "SDK-CASE-035", "--history-seed", attempt, "--fixture-dir", filepath.Join(t.TempDir(), "published-core"))
	require.Equal(t, 1, rejected.Code)
	require.Contains(t, rejected.Stderr, "qualified complete package")
	reviewPath := filepath.Join(archivedSeed, "review.json")
	oldReview := ReadFile(t, reviewPath)
	review := ReadJSON(t, reviewPath)
	Obj(review["record"])["path"] = "record/unrelated/result.json"
	WriteJSON(t, reviewPath, review)
	rejected = RunTool(t, env, t.TempDir(), "", "prepare", "--agent", provider, "--case", "SDK-CASE-035", "--history-seed", archivedSeed, "--fixture-dir", filepath.Join(t.TempDir(), "wrong-selection"))
	require.Equal(t, 1, rejected.Code)
	require.NoError(t, os.WriteFile(reviewPath, oldReview, 0o600))
	// Delete every external source. Both source closure and route history remain
	// available from the new fixture; a new record uses only the frozen seed.
	require.NoError(t, os.RemoveAll(producer))
	require.NoError(t, os.RemoveAll(attempt))
	require.NoError(t, os.RemoveAll(corpus.Archive))
	MustRun(t, env, t.TempDir(), "", append([]string{"official", "record", "--fixture-dir", seedFixture, "--cmd", agent, "--"}, nativeArgs...)...)
	require.Equal(t, sourceBytes, ReadFile(t, filepath.Join(seedFixture, "source", "plan.json")))
	recordRoots, err := filepath.Glob(filepath.Join(seedFixture, "packages", "*", "record", "*", "parent-seed-validated.json"))
	require.NoError(t, err)
	require.Len(t, recordRoots, 1)
	parent := ReadJSON(t, recordRoots[0])
	require.Equal(t, provider, parent["provider"])
	for _, binding := range Array(parent["bindings"]) {
		require.True(t, strings.HasPrefix(Str(Obj(binding)["source"]), "history/seed/"))
	}
	seededCore := FixtureMaterialRoot(t, seedFixture, LatestCapture(t, seedFixture))
	seededPlan := ReadJSON(t, filepath.Join(seededCore, "plan.json"))
	require.Equal(t, "parent", Obj(seededPlan["historySeed"])["sessionId"])
	require.Equal(t, DigestFile(t, filepath.Join(seedFixture, "source", "plan.json")), seededPlan["sourcePlanSHA256"])

	require.Equal(t, []any{"child"}, Obj(seededPlan["historySeed"])["agentIds"])
	MustRun(t, env, t.TempDir(), "", "official", "verify", "--fixture-dir", seedFixture)

	if target := os.Getenv("TESTIFY_FINAL_CONTRACT_INVENTORY"); target != "" {
		target += "-" + provider
		require.NoError(t, WriteJSONFile(target, Object{"seedPackage": seedBefore, "ordinaryMockExecution": ordinaryAggregate, "officialMockExecution": aggregate, "seededCore": OfficialInventory(t, seededCore)}))
	}
}
