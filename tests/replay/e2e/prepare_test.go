package conformance

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/internal/replay/tool"
	"github.com/zoumo/agent-sdk-go/replay"
)

func TestSelfContainedRecordingPrepare(t *testing.T) {
	root := t.TempDir()
	agent, _, env := IsolatedCommands(t, root, "codex")
	producer := PrepareFixture(t, env, "--plan", WriteConsumerPlan(t, root, "self-contained"))
	RecordConsumer(t, env, producer, agent, requestOne)
	original := FixtureMaterialRoot(t, producer, LatestCapture(t, producer))
	raw := ReadFile(t, filepath.Join(original, "raw", "raw.jsonl"))
	history := ReadFile(t, filepath.Join(original, "history", "runtime", "config", "sessions", "conformance-history.jsonl"))
	fixtureDir := PrepareFixture(t, env, "--recording", original)
	descriptorPath := filepath.Join(fixtureDir, "fixture.json")
	descriptor := ReadFile(t, descriptorPath)
	source := Str(Obj(ReadJSON(t, descriptorPath)["source"])["path"])
	require.Equal(t, "source/plan.json", source)
	require.FileExists(t, ResolveFixtureReference(t, fixtureDir, source))
	sourceRoot := fixtureMaterialRootByID(t, fixtureDir, CurrentMaterialID(t, fixtureDir))
	require.Equal(t, raw, ReadFile(t, filepath.Join(sourceRoot, "raw", "raw.jsonl")))
	require.Equal(t, history, ReadFile(t, filepath.Join(sourceRoot, "history", "runtime", "config", "sessions", "conformance-history.jsonl")))
	current := ReadFile(t, filepath.Join(fixtureDir, "current.json"))
	materialDescriptor := ReadFile(t, filepath.Join(sourceRoot, "material.json"))
	require.NoError(t, os.RemoveAll(producer))

	result := RunPreparedMock(t, env, fixtureDir, "", requestOne)
	require.JSONEq(t, `{"id":1,"result":{"synthetic":true}}`, result.Stdout)
	require.Equal(t, "source/plan.json", source)
	require.Equal(t, CurrentMaterialID(t, fixtureDir), Obj(LatestExecution(t, fixtureDir, "mock")["artifact"])["id"])
	require.Equal(t, descriptor, ReadFile(t, descriptorPath))
	require.Equal(t, current, ReadFile(t, filepath.Join(fixtureDir, "current.json")))
	require.Equal(t, materialDescriptor, ReadFile(t, filepath.Join(sourceRoot, "material.json")))
	info, err := os.Stat(descriptorPath)
	require.NoError(t, err)
	require.Zero(t, info.Mode().Perm()&0o222)
	require.FileExists(t, filepath.Join(sourceRoot, "raw", "raw.jsonl"))
	require.Equal(t, descriptor, ReadFile(t, descriptorPath))
}

func TestPrepareWithoutCurrent(t *testing.T) {
	for _, source := range []string{"case", "plan"} {
		t.Run(source, func(t *testing.T) {
			root := t.TempDir()
			_, _, env := IsolatedCommands(t, root, "codex")
			args := []string{"--agent", "codex", "--case", "decision.accept-elicitation[url]"}
			if source == "plan" {
				args = []string{"--plan", WriteConsumerPlan(t, root, "empty-current")}
			}
			fixtureDir := PrepareFixture(t, env, args...)
			require.Empty(t, ReadJSON(t, filepath.Join(fixtureDir, "current.json"))["materialId"])
			descriptor := ReadFile(t, filepath.Join(fixtureDir, "fixture.json"))
			index := ReadFile(t, filepath.Join(fixtureDir, "executions", "index.json"))
			for _, action := range []string{"mock", "verify"} {
				result := RunTool(t, env, t.TempDir(), "", append(publicAction(action), "--fixture-dir", fixtureDir)...)
				require.NotZero(t, result.Code)
				if source == "case" && action == "verify" {
					require.Contains(t, result.Stderr, "no material for codex/decision.accept-elicitation[url]")
				} else {
					require.Contains(t, result.Stderr, "no current recording")
				}
				require.Equal(t, index, ReadFile(t, filepath.Join(fixtureDir, "executions", "index.json")))
				require.Equal(t, descriptor, ReadFile(t, filepath.Join(fixtureDir, "fixture.json")))
				entries, err := os.ReadDir(filepath.Join(fixtureDir, "executions"))
				require.NoError(t, err)
				require.Len(t, entries, 1)
			}
		})
	}
}

func TestPrepareUsesCurrentAcceptanceScopeAlongsideFrozenMaterial(t *testing.T) {
	root := t.TempDir()
	_, _, env := IsolatedCommands(t, root, "codex")
	fixtureDir := PrepareFixture(t, env, "--case", "SDK-CASE-033", "--agent", "codex")

	source := ReadJSON(t, filepath.Join(fixtureDir, "source", "plan.json"))
	current := CurrentMaterialID(t, fixtureDir)
	require.NotEmpty(t, current)
	adopted := ReadJSON(t, filepath.Join(fixtureMaterialRootByID(t, fixtureDir, current), "plan.json"))
	require.Equal(t, "metadata", Obj(Obj(adopted["scenario"])["parameters"])["historyTarget"])
	frozen, err := filepath.Abs("../../../replay/data/codex/SDK-US-008/SDK-CASE-033/a52a948d1d6b813a81105151")
	require.NoError(t, err)
	imported := PrepareFixture(t, env, "--recording", frozen)
	material := ReadJSON(t, filepath.Join(fixtureMaterialRootByID(t, imported, CurrentMaterialID(t, imported)), "plan.json"))
	require.Contains(t, Str(Obj(source["case"])["scope"]), "独立发现")
	require.NotContains(t, Str(Obj(source["case"])["scope"]), "主会话内容")
	require.Equal(t, "metadata", Obj(Obj(source["scenario"])["parameters"])["historyTarget"])
	require.Contains(t, Str(Obj(material["case"])["scope"]), "主会话内容")
	require.Equal(t, "messages", Obj(Obj(material["scenario"])["parameters"])["historyTarget"])
}

func TestPrepareCurrentFormCaseWithFrozenCombinedMaterial(t *testing.T) {
	for _, tc := range []struct{ provider, combined string }{
		{"codex", "../../../replay/data/codex/SDK-US-004/SDK-CASE-042/b1d8f963fe5a0b529fb4f77d"},
		{"claude", "../../../replay/data/claude/SDK-US-004/SDK-CASE-042/e8bce9846c51167668ca0f6f"},
	} {
		t.Run(tc.provider, func(t *testing.T) {
			provider := tc.provider
			root := t.TempDir()
			_, _, env := IsolatedCommands(t, root, provider)
			fixture := PrepareFixture(t, env, "--case", "decision.accept-elicitation[form]", "--agent", provider)
			source := ReadJSON(t, filepath.Join(fixture, "source", "plan.json"))
			require.Equal(t, "form", Obj(Obj(source["scenario"])["parameters"])["elicitationMode"])
			require.Equal(t, "form", Obj(source["behavior"])["variant"])
			current := CurrentMaterialID(t, fixture)
			require.NotEmpty(t, current)
			adopted := ReadJSON(t, filepath.Join(fixtureMaterialRootByID(t, fixture, current), "plan.json"))
			require.Equal(t, "form", Obj(Obj(adopted["scenario"])["parameters"])["elicitationMode"])
			require.Equal(t, "form", Obj(adopted["behavior"])["variant"])
			frozen, err := filepath.Abs(tc.combined)
			require.NoError(t, err)
			imported := PrepareFixture(t, env, "--recording", frozen)
			materialRoot := fixtureMaterialRootByID(t, imported, CurrentMaterialID(t, imported))
			recorded := ReadJSON(t, filepath.Join(materialRoot, "plan.json"))
			require.NotContains(t, Obj(Obj(recorded["scenario"])["parameters"]), "elicitationMode")
			require.Contains(t, Str(Obj(recorded["case"])["scope"]), "form 和 URL")
		})
	}
}

func TestPrepareCapabilityBacklogUsesExplicitBindingWithoutMaterial(t *testing.T) {
	root := t.TempDir()
	_, _, env := IsolatedCommands(t, root, "codex")
	fixture := PrepareFixture(t, env, "--case", "decision.accept-elicitation[url]", "--agent", "codex")

	plan := ReadJSON(t, filepath.Join(fixture, "source", "plan.json"))
	scenario := Obj(plan["scenario"])
	require.Equal(t, "live-selected-path", scenario["mode"])
	require.Equal(t, "url", Obj(scenario["parameters"])["elicitationMode"])
	require.Equal(t, []any{"mcpServer/elicitation/request"}, scenario["requiredRequests"])
	require.Empty(t, CurrentMaterialID(t, fixture))
	require.Empty(t, Array(materialIndex(t, fixture)["materials"]))

	unsupported := filepath.Join(root, "unsupported")
	result := RunTool(t, env, root, "", "prepare", "--fixture-dir", unsupported, "--case", "decision.accept-elicitation[url]", "--agent", "pi")
	require.NotZero(t, result.Code)
	require.Contains(t, result.Stderr, "official case binding is unsupported")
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
			_, _, env := IsolatedCommands(t, t.TempDir(), tc.provider)
			args := []string{"--case", tc.selector, "--agent", tc.provider}
			if tc.model != "" {
				args = append(args, "--model", tc.model)
			}
			fixture := PrepareFixture(t, env, args...)
			plan := ReadJSON(t, filepath.Join(fixture, "source", "plan.json"))
			scenario := Obj(plan["scenario"])
			require.Equal(t, "live-selected-path", scenario["mode"])
			require.Equal(t, tc.connections, scenario["recordingConnections"])

			proof := evidence[key]
			require.Equal(t, "passed", proof.Verification)
			require.Equal(t, "admitted", proof.Adoption)
			current := ReadJSON(t, filepath.Join(fixture, "current.json"))
			id := Str(current["materialId"])
			materialRoot := fixtureMaterialRootByID(t, fixture, id)
			descriptor := filepath.Join(materialRoot, "material.json")
			material := ReadJSON(t, descriptor)
			require.Equal(t, id, material["id"])
			require.Equal(t, tc.connections, material["connections"])
			require.Equal(t, DigestFile(t, descriptor), current["materialSHA256"])
			require.Equal(t, proof.ManifestSHA256, current["manifestSHA256"])
			AssertFileHashes(t, materialRoot, Object{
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
			_, _, env := IsolatedCommands(t, root, "codex")
			fixtureDir := PrepareFixture(t, env, "--agent", "codex", "--case", "SDK-CASE-001")
			material := Obj(Array(materialIndex(t, fixtureDir)["materials"])[0])
			path := filepath.Join(FixtureMaterialRoot(t, fixtureDir, material), filepath.FromSlash(name))
			require.NoError(t, os.WriteFile(path, []byte("{}\n"), 0o600))
			index := ReadFile(t, filepath.Join(fixtureDir, "executions", "index.json"))
			for _, action := range []string{"mock", "verify"} {
				result := RunTool(t, env, t.TempDir(), "", append(publicAction(action), "--fixture-dir", fixtureDir)...)
				require.NotZero(t, result.Code)
				require.Equal(t, index, ReadFile(t, filepath.Join(fixtureDir, "executions", "index.json")))
				entries, err := os.ReadDir(filepath.Join(fixtureDir, "executions"))
				require.NoError(t, err)
				require.Len(t, entries, 1)
			}
		})
	}
}

func TestPlanAndSeedSurviveOriginalRemoval(t *testing.T) {
	root := t.TempDir()
	agent, _, env := IsolatedCommands(t, root, "codex")
	plan := WriteConsumerPlan(t, root, "deleted-plan")
	seed := filepath.Join(root, "seed")
	seedFixture := PrepareFixture(t, env, "--agent", "codex", "--case", "SDK-CASE-001")
	require.NoError(t, tool.CopyTree(fixtureMaterialRootByID(t, seedFixture, CurrentMaterialID(t, seedFixture)), seed))
	fixtureDir := PrepareFixture(t, env, "--plan", plan, "--history-seed", seed)
	descriptor := ReadFile(t, filepath.Join(fixtureDir, "fixture.json"))
	require.NoError(t, os.Remove(plan))
	require.NoError(t, os.RemoveAll(seed))
	RecordConsumer(t, env, fixtureDir, agent, requestOne)
	RunPreparedMock(t, env, fixtureDir, "", requestOne)
	require.Equal(t, descriptor, ReadFile(t, filepath.Join(fixtureDir, "fixture.json")))
}

func TestIncompatibleCurrentFailsBeforeExecution(t *testing.T) {
	root := t.TempDir()
	_, _, env := IsolatedCommands(t, root, "codex")
	material := syntheticReplayMaterial(t, "codex", "{\"ordinal\":1,\"direction\":\"c2s\",\"channel\":\"protocol\",\"epoch\":1,\"wire\":{\"id\":1,\"method\":\"ping\"}}\n")
	WriteJSON(t, filepath.Join(material, "raw", "manifest.json"), Object{
		"recordingFormat": Object{"name": "agent-mock-jsonl", "version": 999, "transport": "stdio-jsonl"},
		"files":           Object{"raw.jsonl": DigestFile(t, filepath.Join(material, "raw", "raw.jsonl"))},
	})
	fixtureDir := PrepareFixture(t, env, "--recording", material)
	index := ReadFile(t, filepath.Join(fixtureDir, "executions", "index.json"))
	result := RunTool(t, env, t.TempDir(), requestOne, "agent", "mock", "--fixture-dir", fixtureDir)
	require.NotZero(t, result.Code)
	require.Contains(t, result.Stderr, "unsupported recording format")
	require.Equal(t, index, ReadFile(t, filepath.Join(fixtureDir, "executions", "index.json")))
	entries, err := os.ReadDir(filepath.Join(fixtureDir, "executions"))
	require.NoError(t, err)
	require.Len(t, entries, 1)
}
