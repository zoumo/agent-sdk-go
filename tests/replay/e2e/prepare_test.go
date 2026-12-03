package conformance

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/internal/replay/tool"
	"github.com/zoumo/agent-sdk-go/internal/testsupport/replaytest/builtintest"
	"github.com/zoumo/agent-sdk-go/replay"
)

func TestSelfContainedRecordingPrepare(t *testing.T) {
	root := t.TempDir()
	agent, _, env := isolatedCommands(t, root, "codex")
	producer := prepareFixture(t, env, "--plan", writeConsumerPlan(t, root, "self-contained"))
	recordConsumer(t, env, producer, agent, requestOne)
	original := fixtureMaterialRoot(t, producer, latestCapture(t, producer))
	raw := readFile(t, filepath.Join(original, "raw", "raw.jsonl"))
	history := readFile(t, filepath.Join(original, "history", "runtime", "config", "sessions", "conformance-history.jsonl"))
	fixtureDir := prepareFixture(t, env, "--recording", original)
	descriptorPath := filepath.Join(fixtureDir, "fixture.json")
	descriptor := readFile(t, descriptorPath)
	source := str(obj(readJSON(t, descriptorPath)["source"])["path"])
	require.Equal(t, "source/plan.json", source)
	require.FileExists(t, resolveFixtureReference(t, fixtureDir, source))
	sourceRoot := fixtureMaterialRootByID(t, fixtureDir, currentMaterialID(t, fixtureDir))
	require.Equal(t, raw, readFile(t, filepath.Join(sourceRoot, "raw", "raw.jsonl")))
	require.Equal(t, history, readFile(t, filepath.Join(sourceRoot, "history", "runtime", "config", "sessions", "conformance-history.jsonl")))
	current := readFile(t, filepath.Join(fixtureDir, "current.json"))
	materialDescriptor := readFile(t, filepath.Join(sourceRoot, "material.json"))
	require.NoError(t, os.RemoveAll(producer))

	result := runPreparedMock(t, env, fixtureDir, "", requestOne)
	require.JSONEq(t, `{"id":1,"result":{"synthetic":true}}`, result.stdout)
	require.Equal(t, "source/plan.json", source)
	require.Equal(t, currentMaterialID(t, fixtureDir), obj(latestExecution(t, fixtureDir, "mock")["artifact"])["id"])
	require.Equal(t, descriptor, readFile(t, descriptorPath))
	require.Equal(t, current, readFile(t, filepath.Join(fixtureDir, "current.json")))
	require.Equal(t, materialDescriptor, readFile(t, filepath.Join(sourceRoot, "material.json")))
	info, err := os.Stat(descriptorPath)
	require.NoError(t, err)
	require.Zero(t, info.Mode().Perm()&0o222)
	require.FileExists(t, filepath.Join(sourceRoot, "raw", "raw.jsonl"))
	require.Equal(t, descriptor, readFile(t, descriptorPath))
}

func TestPrepareWithoutCurrent(t *testing.T) {
	for _, source := range []string{"case", "plan"} {
		t.Run(source, func(t *testing.T) {
			root := t.TempDir()
			_, _, env := isolatedCommands(t, root, "codex")
			args := []string{"--agent", "codex", "--case", "decision.accept-elicitation[url]"}
			if source == "plan" {
				args = []string{"--plan", writeConsumerPlan(t, root, "empty-current")}
			}
			fixtureDir := prepareFixture(t, env, args...)
			require.Empty(t, readJSON(t, filepath.Join(fixtureDir, "current.json"))["materialId"])
			descriptor := readFile(t, filepath.Join(fixtureDir, "fixture.json"))
			index := readFile(t, filepath.Join(fixtureDir, "executions", "index.json"))
			for _, action := range []string{"mock", "verify"} {
				result := runTool(t, env, t.TempDir(), "", append(publicAction(action), "--fixture-dir", fixtureDir)...)
				require.NotZero(t, result.code)
				if source == "case" && action == "verify" {
					require.Contains(t, result.stderr, "no material for codex/decision.accept-elicitation[url]")
				} else {
					require.Contains(t, result.stderr, "no current recording")
				}
				require.Equal(t, index, readFile(t, filepath.Join(fixtureDir, "executions", "index.json")))
				require.Equal(t, descriptor, readFile(t, filepath.Join(fixtureDir, "fixture.json")))
				entries, err := os.ReadDir(filepath.Join(fixtureDir, "executions"))
				require.NoError(t, err)
				require.Len(t, entries, 1)
			}
		})
	}
}

func TestPrepareUsesCurrentAcceptanceScopeAlongsideFrozenMaterial(t *testing.T) {
	root := t.TempDir()
	_, _, env := isolatedCommands(t, root, "codex")
	fixtureDir := prepareFixture(t, env, "--case", "SDK-CASE-033", "--agent", "codex")

	source := readJSON(t, filepath.Join(fixtureDir, "source", "plan.json"))
	current := currentMaterialID(t, fixtureDir)
	require.NotEmpty(t, current)
	adopted := readJSON(t, filepath.Join(fixtureMaterialRootByID(t, fixtureDir, current), "plan.json"))
	require.Equal(t, "metadata", obj(obj(adopted["scenario"])["parameters"])["historyTarget"])
	frozen, err := filepath.Abs("../../../replay/data/codex/SDK-US-008/SDK-CASE-033/a52a948d1d6b813a81105151")
	require.NoError(t, err)
	imported := prepareFixture(t, env, "--recording", frozen)
	material := readJSON(t, filepath.Join(fixtureMaterialRootByID(t, imported, currentMaterialID(t, imported)), "plan.json"))
	require.Contains(t, str(obj(source["case"])["scope"]), "独立发现")
	require.NotContains(t, str(obj(source["case"])["scope"]), "主会话内容")
	require.Equal(t, "metadata", obj(obj(source["scenario"])["parameters"])["historyTarget"])
	require.Contains(t, str(obj(material["case"])["scope"]), "主会话内容")
	require.Equal(t, "messages", obj(obj(material["scenario"])["parameters"])["historyTarget"])
}

func TestPrepareCurrentFormCaseWithFrozenCombinedMaterial(t *testing.T) {
	for _, provider := range []string{"codex", "claude"} {
		t.Run(provider, func(t *testing.T) {
			root := t.TempDir()
			_, _, env := isolatedCommands(t, root, provider)
			fixture := prepareFixture(t, env, "--case", "decision.accept-elicitation[form]", "--agent", provider)
			source := readJSON(t, filepath.Join(fixture, "source", "plan.json"))
			require.Equal(t, "form", obj(obj(source["scenario"])["parameters"])["elicitationMode"])
			require.Equal(t, "form", obj(source["behavior"])["variant"])
			var frozen string
			if provider == "codex" {
				current := currentMaterialID(t, fixture)
				require.NotEmpty(t, current)
				adopted := readJSON(t, filepath.Join(fixtureMaterialRootByID(t, fixture, current), "plan.json"))
				require.Equal(t, "form", obj(obj(adopted["scenario"])["parameters"])["elicitationMode"])
				var err error
				frozen, err = filepath.Abs("../../../replay/data/codex/SDK-US-004/SDK-CASE-042/b1d8f963fe5a0b529fb4f77d")
				require.NoError(t, err)
			} else {
				require.Empty(t, currentMaterialID(t, fixture))
				_, frozen = builtintest.BuiltinTranscript(t, provider, "SDK-CASE-042", "main")
			}
			imported := prepareFixture(t, env, "--recording", frozen)
			materialRoot := fixtureMaterialRootByID(t, imported, currentMaterialID(t, imported))
			recorded := readJSON(t, filepath.Join(materialRoot, "plan.json"))
			require.NotContains(t, obj(obj(recorded["scenario"])["parameters"]), "elicitationMode")
			require.Contains(t, str(obj(recorded["case"])["scope"]), "form 和 URL")
		})
	}
}

func TestPrepareCapabilityBacklogUsesExplicitBindingWithoutMaterial(t *testing.T) {
	root := t.TempDir()
	_, _, env := isolatedCommands(t, root, "codex")
	fixture := prepareFixture(t, env, "--case", "decision.accept-elicitation[url]", "--agent", "codex")

	plan := readJSON(t, filepath.Join(fixture, "source", "plan.json"))
	scenario := obj(plan["scenario"])
	require.Equal(t, "live-selected-path", scenario["mode"])
	require.Equal(t, "url", obj(scenario["parameters"])["elicitationMode"])
	require.Equal(t, []any{"mcpServer/elicitation/request"}, scenario["requiredRequests"])
	require.Empty(t, currentMaterialID(t, fixture))
	require.Empty(t, array(materialIndex(t, fixture)["materials"]))

	unsupported := filepath.Join(root, "unsupported")
	result := runTool(t, env, root, "", "prepare", "--fixture-dir", unsupported, "--case", "decision.accept-elicitation[url]", "--agent", "pi")
	require.NotZero(t, result.code)
	require.Contains(t, result.stderr, "official case binding is unsupported")
	require.NoDirExists(t, unsupported)
}

func TestPrepareAdmissionCasesWithAdoptedMaterial(t *testing.T) {
	evidence, err := replay.BuiltinEvidence()
	require.NoError(t, err)
	for _, tc := range []struct {
		provider    string
		caseID      string
		selector    string
		model       string
		connections []any
	}{
		{"claude", "SDK-CASE-044", "session.resume-with-context", "", []any{"main", "probe"}},
		{"antigravity", "SDK-CASE-043", "history.read-main-messages", "gemini-4-neon", []any{"main", "probe"}},
		{"antigravity", "SDK-CASE-044", "session.resume-with-context", "gemini-4-neon", []any{"main", "probe"}},
		{"antigravity", "SDK-CASE-045", "config.append-system-instruction-at-open", "gemini-4-neon", []any{"main", "probe"}},
		{"antigravity", "SDK-CASE-045", "config.replace-system-instruction-at-resume", "gemini-4-neon", []any{"main", "probe"}},
		{"antigravity", "SDK-CASE-046", "tools.call-external-mcp[stdio]", "gemini-4-neon", []any{"main"}},
		{"antigravity", "SDK-CASE-047", "tools.call-external-mcp[streamable-http]", "gemini-4-neon", []any{"main"}},
	} {
		key := tc.provider + "/" + tc.caseID
		t.Run(tc.provider+"/"+tc.selector, func(t *testing.T) {
			_, _, env := isolatedCommands(t, t.TempDir(), tc.provider)
			args := []string{"--case", tc.selector, "--agent", tc.provider}
			if tc.model != "" {
				args = append(args, "--model", tc.model)
			}
			fixture := prepareFixture(t, env, args...)
			plan := readJSON(t, filepath.Join(fixture, "source", "plan.json"))
			scenario := obj(plan["scenario"])
			require.Equal(t, "live-selected-path", scenario["mode"])
			require.Equal(t, tc.connections, scenario["recordingConnections"])

			proof := evidence[key]
			require.Equal(t, "passed", proof.Verification)
			require.Equal(t, "admitted", proof.Adoption)
			current := readJSON(t, filepath.Join(fixture, "current.json"))
			id := str(current["materialId"])
			materialRoot := fixtureMaterialRootByID(t, fixture, id)
			descriptor := filepath.Join(materialRoot, "material.json")
			material := readJSON(t, descriptor)
			require.Equal(t, id, material["id"])
			require.Equal(t, tc.connections, material["connections"])
			require.Equal(t, digestFile(t, descriptor), current["materialSHA256"])
			require.Equal(t, proof.ManifestSHA256, current["manifestSHA256"])
			assertFileHashes(t, materialRoot, object{
				"plan.json": proof.PlanSHA256, "manifest.json": proof.ManifestSHA256,
				"raw/raw.jsonl": proof.RecordingSHA256,
			})
		})
	}
}

func TestPreparedMaterialTamperFailsBeforeExecution(t *testing.T) {
	for _, name := range []string{"plan.json", "manifest.json", "raw/raw.jsonl", "raw/stderr.raw", "material.json", "unexpected.txt"} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			_, _, env := isolatedCommands(t, root, "codex")
			fixtureDir := prepareFixture(t, env, "--agent", "codex", "--case", "SDK-CASE-001")
			material := obj(array(materialIndex(t, fixtureDir)["materials"])[0])
			path := filepath.Join(fixtureMaterialRoot(t, fixtureDir, material), filepath.FromSlash(name))
			require.NoError(t, os.WriteFile(path, []byte("{}\n"), 0o600))
			index := readFile(t, filepath.Join(fixtureDir, "executions", "index.json"))
			for _, action := range []string{"mock", "verify"} {
				result := runTool(t, env, t.TempDir(), "", append(publicAction(action), "--fixture-dir", fixtureDir)...)
				require.NotZero(t, result.code)
				require.Equal(t, index, readFile(t, filepath.Join(fixtureDir, "executions", "index.json")))
				entries, err := os.ReadDir(filepath.Join(fixtureDir, "executions"))
				require.NoError(t, err)
				require.Len(t, entries, 1)
			}
		})
	}
}

func TestPlanAndSeedSurviveOriginalRemoval(t *testing.T) {
	root := t.TempDir()
	agent, _, env := isolatedCommands(t, root, "codex")
	plan := writeConsumerPlan(t, root, "deleted-plan")
	seed := filepath.Join(root, "seed")
	seedFixture := prepareFixture(t, env, "--agent", "codex", "--case", "SDK-CASE-001")
	require.NoError(t, tool.CopyTree(fixtureMaterialRootByID(t, seedFixture, currentMaterialID(t, seedFixture)), seed))
	fixtureDir := prepareFixture(t, env, "--plan", plan, "--history-seed", seed)
	descriptor := readFile(t, filepath.Join(fixtureDir, "fixture.json"))
	require.NoError(t, os.Remove(plan))
	require.NoError(t, os.RemoveAll(seed))
	recordConsumer(t, env, fixtureDir, agent, requestOne)
	runPreparedMock(t, env, fixtureDir, "", requestOne)
	require.Equal(t, descriptor, readFile(t, filepath.Join(fixtureDir, "fixture.json")))
}

func TestIncompatibleCurrentFailsBeforeExecution(t *testing.T) {
	root := t.TempDir()
	_, _, env := isolatedCommands(t, root, "codex")
	material := syntheticReplayMaterial(t, "codex", "{\"ordinal\":1,\"direction\":\"c2s\",\"channel\":\"protocol\",\"epoch\":1,\"wire\":{\"id\":1,\"method\":\"ping\"}}\n")
	writeJSON(t, filepath.Join(material, "raw", "manifest.json"), object{
		"recordingFormat": object{"name": "agent-mock-jsonl", "version": 999, "transport": "stdio-jsonl"},
		"files":           object{"raw.jsonl": digestFile(t, filepath.Join(material, "raw", "raw.jsonl"))},
	})
	fixtureDir := prepareFixture(t, env, "--recording", material)
	index := readFile(t, filepath.Join(fixtureDir, "executions", "index.json"))
	result := runTool(t, env, t.TempDir(), requestOne, "agent", "mock", "--fixture-dir", fixtureDir)
	require.NotZero(t, result.code)
	require.Contains(t, result.stderr, "unsupported recording format")
	require.Equal(t, index, readFile(t, filepath.Join(fixtureDir, "executions", "index.json")))
	entries, err := os.ReadDir(filepath.Join(fixtureDir, "executions"))
	require.NoError(t, err)
	require.Len(t, entries, 1)
}
