package conformance

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// The legacy capture is synthetic. Its immutable business/capture facts remain
// in the old core while current verification uses the ordinary package owners.
func TestFinalContractsLegacyCaptureAdmission(t *testing.T) {
	python, err := exec.LookPath("python3")
	require.NoError(t, err)
	_, drivers, env := IsolatedCommands(t, t.TempDir(), "claude")
	driver := `
import json, pathlib, subprocess, sys
request = json.loads(pathlib.Path(sys.argv[2]).read_text())
runtime = json.loads(pathlib.Path(request['runtime']).read_text())
plan = json.loads((pathlib.Path(request['materials']) / 'case.json').read_text())
peer = runtime['peer']
child = subprocess.run([peer['command']]+peer.get('args',[]), input='{"id":1,"method":"ping"}\n', text=True, capture_output=True, timeout=10)
sys.stderr.write(child.stderr)
if child.returncode: sys.exit(child.returncode)
assert json.loads(child.stdout) == {'id':1,'result':{}}
report = {'provider':plan['provider'], 'caseId':plan['caseId'], 'storyId':plan['storyId'],
          'status':'passed','branchStatus':'passed','captureStatus':'complete','gaps':[],
          'officialSDK':{'package':'@anthropic-ai/claude-agent-sdk','version':'0.3.293'}}
out = pathlib.Path(runtime['output'])
(out / 'replay-report.json').write_text(json.dumps(report))
(out / 'result.json').write_text(json.dumps({'status':'passed','sdk':report['officialSDK']}))
`
	installPythonDriver(t, drivers, "claude", python, driver)
	frozen, err := filepath.Abs("../../../replay/data/claude/SDK-US-001/SDK-CASE-001/a20a91079e61b0c328b17d36")
	require.NoError(t, err)
	fixture := PrepareFixture(t, env, "--recording", frozen)
	registry := materialIndex(t, fixture)
	material := Obj(Array(registry["materials"])[0])
	id := Str(material["id"])
	core := filepath.Join(fixture, "packages", id, "material")
	plan := ReadJSON(t, filepath.Join(fixture, "source", "plan.json"))
	plan["project"], plan["recordingIsolation"] = "/synthetic/legacy-project", "personal-skills-v1"
	require.NoError(t, os.RemoveAll(core))
	WriteJSON(t, filepath.Join(core, "plan.json"), plan)
	raw := []byte("{\"ordinal\":1,\"direction\":\"c2s\",\"channel\":\"protocol\",\"epoch\":1,\"elapsedMs\":0,\"wire\":{\"id\":1,\"method\":\"ping\"}}\n{\"ordinal\":2,\"direction\":\"s2c\",\"channel\":\"protocol\",\"epoch\":1,\"elapsedMs\":1,\"wire\":{\"id\":1,\"result\":{}}}\n")
	require.NoError(t, os.MkdirAll(filepath.Join(core, "raw"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(core, "raw", "raw.jsonl"), raw, 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(core, "raw", "stderr.raw"), nil, 0o600))
	WriteJSON(t, filepath.Join(core, "raw", "transport.json"), Object{"captureStatus": "complete", "cleanupComplete": true, "nativeLaunched": true, "reaped": true, "clientEOF": true, "frames": 2})
	WriteJSON(t, filepath.Join(core, "raw", "manifest.json"), Object{
		"captureStatus": "complete", "files": OfficialInventory(t, filepath.Join(core, "raw")),
		"native":          Object{"executable": "/synthetic/native", "sha256": strings.Repeat("a", 64), "cwd": plan["project"]},
		"recordingFormat": Object{"name": "agent-mock-jsonl", "version": 1, "transport": "stdio-jsonl"},
	})
	WriteJSON(t, filepath.Join(core, "report.json"), Object{"provider": plan["provider"], "caseId": plan["caseId"], "storyId": plan["storyId"], "status": "passed", "branchStatus": "passed", "captureStatus": "complete", "officialSDK": Object{"package": "claude-agent-sdk", "version": "synthetic-legacy-contract"}})
	WriteJSON(t, filepath.Join(core, "result.json"), Object{"status": "passed"})
	WriteJSON(t, filepath.Join(core, "summary.json"), Object{"provider": plan["provider"], "case": plan["caseId"], "mode": "record", "result": Object{"status": "passed"}, "recordingSHA256": DigestFile(t, filepath.Join(core, "raw", "raw.jsonl"))})
	WriteJSON(t, filepath.Join(core, "manifest.json"), Object{"provenance": "capture", "status": "passed", "captureStatus": "complete", "credentialScan": "pass", "planSHA256": DigestFile(t, filepath.Join(core, "plan.json")), "files": OfficialInventory(t, filepath.Join(core, "raw"))})
	files := OfficialInventory(t, core)
	material["formatVersion"], material["kind"], material["action"], material["provenance"] = 2, "capture", "record", "official"
	material["files"], material["connections"] = files, []string{"main"}
	material["planSHA256"], material["manifestSHA256"], material["recordingSHA256"] = files["plan.json"], files["manifest.json"], files["raw/raw.jsonl"]
	for _, key := range []string{"officialOrigin", "originSHA256", "sourcePlanSHA256", "legacyInventorySHA256"} {
		delete(material, key)
	}
	delete(registry, "descriptorless")
	WriteJSON(t, filepath.Join(core, "material.json"), material)
	WriteJSON(t, filepath.Join(fixture, "packages", "index.json"), registry)
	current := ReadJSON(t, filepath.Join(fixture, "current.json"))
	current["materialSHA256"], current["manifestSHA256"] = DigestFile(t, filepath.Join(core, "material.json")), files["manifest.json"]
	delete(current, "legacyFormat")
	delete(current, "legacyInventorySHA256")
	WriteJSON(t, filepath.Join(fixture, "current.json"), current)
	before := OfficialInventory(t, core)
	corpus := NewSyntheticCorpus(t)
	result := RunTool(t, env, t.TempDir(), "", "official", "verify", "--fixture-dir", fixture, "--index", corpus.Index, "--scenarios", corpus.Scenarios, "--archive", corpus.Archive)
	require.Zero(t, result.Code, result.Stderr)
	verifyRoot, verification := LatestOfficialVerification(t, fixture)
	require.Equal(t, "passed", verification["status"])
	require.EqualValues(t, 3, verification["schemaVersion"])
	admission := ReadJSON(t, filepath.Join(fixture, "runtime", "official", filepath.Base(verifyRoot), "admission-summary.json"))
	require.Equal(t, "admitted", admission["status"])
	captureSDK := ReadJSON(t, filepath.Join(core, "report.json"))["officialSDK"]
	require.NotEqual(t, captureSDK, ReadJSON(t, filepath.Join(verifyRoot, "replay-report.json"))["officialSDK"])
	var publishedSDK any
	for _, value := range Array(ReadJSON(t, corpus.Index)["cases"]) {
		if row := Obj(value); row["provider"] == "claude" && row["caseId"] == "SDK-CASE-001" {
			publishedSDK = row["officialSDK"]
		}
	}
	require.Equal(t, captureSDK, publishedSDK)
	attempt := Str(admission["materials"])
	archived := filepath.Join(corpus.Archive, filepath.Base(attempt))
	require.Equal(t, before, OfficialInventory(t, attempt))
	require.Equal(t, before, OfficialInventory(t, core))
	require.FileExists(t, filepath.Join(archived, "verify", filepath.Base(verifyRoot), "verification.json"))
	require.NoDirExists(t, filepath.Join(attempt, "verify"))
	imported := PrepareFixture(t, env, "--recording", attempt)
	require.Equal(t, before, OfficialInventory(t, filepath.Join(imported, "packages", id, "material")))
	// A later admission reads back the prior published material through
	// VerifyAdopted before replacing its index entry with the new exact proof.
	MustRun(t, env, t.TempDir(), "", "official", "verify", "--fixture-dir", fixture, "--index", corpus.Index, "--scenarios", corpus.Scenarios, "--archive", corpus.Archive)
	verifyRoot, _ = LatestOfficialVerification(t, fixture)
	admission = ReadJSON(t, filepath.Join(fixture, "runtime", "official", filepath.Base(verifyRoot), "admission-summary.json"))
	require.Equal(t, "admitted", admission["status"])
	attempt = Str(admission["materials"])
	archived = filepath.Join(corpus.Archive, filepath.Base(attempt))
	require.Equal(t, before, OfficialInventory(t, attempt))
	indexBefore := ReadFile(t, corpus.Index)
	for _, status := range []string{"failed", "untriggered", "no-trigger"} {
		failedDriver := strings.Replace(driver, "'status':'passed','branchStatus':'passed'", "'status':'"+status+"','branchStatus':'"+status+"'", 1)
		if status == "no-trigger" {
			failedDriver = strings.Replace(driver, "peer = runtime['peer']", "sys.exit(0)", 1)
		}
		installPythonDriver(t, drivers, "claude", python, failedDriver)
		failed := RunTool(t, env, t.TempDir(), "", "official", "verify", "--fixture-dir", fixture, "--index", corpus.Index, "--scenarios", corpus.Scenarios, "--archive", corpus.Archive)
		require.Equal(t, 1, failed.Code, failed.Stderr)
		require.Equal(t, indexBefore, ReadFile(t, corpus.Index))
		require.Equal(t, before, OfficialInventory(t, core))
	}
	for _, ref := range []string{"report.json", filepath.Join("verify", filepath.Base(verifyRoot), "replay-report.json")} {
		source := attempt
		if ref != "report.json" {
			source = archived
		}
		path := filepath.Join(source, ref)
		original := ReadFile(t, path)
		require.NoError(t, os.WriteFile(path, []byte("{}\n"), 0o600))
		rejected := RunTool(t, env, t.TempDir(), "", "prepare", "--recording", source, "--fixture-dir", filepath.Join(t.TempDir(), "tampered"))
		require.Equal(t, 1, rejected.Code)
		require.NoError(t, os.WriteFile(path, original, 0o600))
	}
}
