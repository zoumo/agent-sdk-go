package lifecycle

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/internal/replay/tool"
	"github.com/zoumo/agent-sdk-go/internal/testsupport/replaytest/conformance"
	"github.com/zoumo/agent-sdk-go/replay"
)

func TestSelfContainedRecordingPrepare(t *testing.T) {
	root := t.TempDir()
	agent, _, env := conformance.IsolatedCommands(t, root, "codex")
	producer := conformance.PrepareFixture(t, env, "--plan", conformance.WriteConsumerPlan(t, root, "self-contained"))
	conformance.RecordConsumer(t, env, producer, agent, conformance.RequestOne)
	original := conformance.FixtureMaterialRoot(t, producer, conformance.LatestCapture(t, producer))
	raw := conformance.ReadFile(t, filepath.Join(original, "raw", "raw.jsonl"))
	history := conformance.ReadFile(t, filepath.Join(original, "history", "runtime", "config", "sessions", "conformance-history.jsonl"))
	fixtureDir := conformance.PrepareFixture(t, env, "--recording", original)
	descriptorPath := filepath.Join(fixtureDir, "fixture.json")
	descriptor := conformance.ReadFile(t, descriptorPath)
	source := conformance.Str(conformance.Obj(conformance.ReadJSON(t, descriptorPath)["source"])["path"])
	require.Equal(t, "source/plan.json", source)
	require.FileExists(t, conformance.ResolveFixtureReference(t, fixtureDir, source))
	sourceRoot := conformance.FixtureMaterialRootByID(t, fixtureDir, conformance.CurrentMaterialID(t, fixtureDir))
	require.Equal(t, raw, conformance.ReadFile(t, filepath.Join(sourceRoot, "raw", "raw.jsonl")))
	require.Equal(t, history, conformance.ReadFile(t, filepath.Join(sourceRoot, "history", "runtime", "config", "sessions", "conformance-history.jsonl")))
	current := conformance.ReadFile(t, filepath.Join(fixtureDir, "current.json"))
	materialDescriptor := conformance.ReadFile(t, filepath.Join(sourceRoot, "material.json"))
	require.NoError(t, os.RemoveAll(producer))

	result := conformance.RunPreparedMock(t, env, fixtureDir, "", conformance.RequestOne)
	require.JSONEq(t, `{"id":1,"result":{"synthetic":true}}`, result.Stdout)
	require.Equal(t, "source/plan.json", source)
	require.Equal(t, conformance.CurrentMaterialID(t, fixtureDir), conformance.Obj(conformance.LatestExecution(t, fixtureDir, "mock")["artifact"])["id"])
	require.Equal(t, descriptor, conformance.ReadFile(t, descriptorPath))
	require.Equal(t, current, conformance.ReadFile(t, filepath.Join(fixtureDir, "current.json")))
	require.Equal(t, materialDescriptor, conformance.ReadFile(t, filepath.Join(sourceRoot, "material.json")))
	info, err := os.Stat(descriptorPath)
	require.NoError(t, err)
	require.Zero(t, info.Mode().Perm()&0o222)
	require.FileExists(t, filepath.Join(sourceRoot, "raw", "raw.jsonl"))
	require.Equal(t, descriptor, conformance.ReadFile(t, descriptorPath))
}

func TestPrepareWithoutCurrent(t *testing.T) {
	for _, source := range []string{"case", "plan"} {
		t.Run(source, func(t *testing.T) {
			root := t.TempDir()
			_, _, env := conformance.IsolatedCommands(t, root, "codex")
			args := []string{"--agent", "codex", "--case", "decision.accept-elicitation[url]"}
			if source == "plan" {
				args = []string{"--plan", conformance.WriteConsumerPlan(t, root, "empty-current")}
			}
			fixtureDir := conformance.PrepareFixture(t, env, args...)
			require.Empty(t, conformance.ReadJSON(t, filepath.Join(fixtureDir, "current.json"))["materialId"])
			descriptor := conformance.ReadFile(t, filepath.Join(fixtureDir, "fixture.json"))
			index := conformance.ReadFile(t, filepath.Join(fixtureDir, "executions", "index.json"))
			for _, action := range []string{"mock", "verify"} {
				result := conformance.RunTool(t, env, t.TempDir(), "", append(publicAction(action), "--fixture-dir", fixtureDir)...)
				require.NotZero(t, result.Code)
				if source == "case" && action == "verify" {
					require.Contains(t, result.Stderr, "no material for codex/decision.accept-elicitation[url]")
				} else {
					require.Contains(t, result.Stderr, "no current recording")
				}
				require.Equal(t, index, conformance.ReadFile(t, filepath.Join(fixtureDir, "executions", "index.json")))
				require.Equal(t, descriptor, conformance.ReadFile(t, filepath.Join(fixtureDir, "fixture.json")))
				entries, err := os.ReadDir(filepath.Join(fixtureDir, "executions"))
				require.NoError(t, err)
				require.Len(t, entries, 1)
			}
		})
	}
}

func TestPrepareUsesCurrentAcceptanceScopeAlongsideFrozenMaterial(t *testing.T) {
	root := t.TempDir()
	_, _, env := conformance.IsolatedCommands(t, root, "codex")
	fixtureDir := conformance.PrepareFixture(t, env, "--case", "history.discover-session-metadata", "--agent", "codex")

	source := conformance.ReadJSON(t, filepath.Join(fixtureDir, "source", "plan.json"))
	current := conformance.CurrentMaterialID(t, fixtureDir)
	require.NotEmpty(t, current)
	adopted := conformance.ReadJSON(t, filepath.Join(conformance.FixtureMaterialRootByID(t, fixtureDir, current), "plan.json"))
	require.Equal(t, "metadata", conformance.Obj(conformance.Obj(adopted["scenario"])["parameters"])["historyTarget"])
	frozen := conformance.ReplayPath(t, "data/codex/SDK-US-008/SDK-CASE-033/a52a948d1d6b813a81105151")
	imported := conformance.PrepareFixture(t, env, "--recording", frozen)
	material := conformance.ReadJSON(t, filepath.Join(conformance.FixtureMaterialRootByID(t, imported, conformance.CurrentMaterialID(t, imported)), "plan.json"))
	require.Contains(t, conformance.Str(conformance.Obj(source["case"])["scope"]), "独立发现")
	require.NotContains(t, conformance.Str(conformance.Obj(source["case"])["scope"]), "主会话内容")
	require.Equal(t, "metadata", conformance.Obj(conformance.Obj(source["scenario"])["parameters"])["historyTarget"])
	require.Contains(t, conformance.Str(conformance.Obj(material["case"])["scope"]), "主会话内容")
	require.Equal(t, "messages", conformance.Obj(conformance.Obj(material["scenario"])["parameters"])["historyTarget"])
}

func TestPrepareCurrentFormCaseWithFrozenCombinedMaterial(t *testing.T) {
	for _, tc := range []struct{ provider, combined string }{
		{"codex", "data/codex/SDK-US-004/SDK-CASE-042/b1d8f963fe5a0b529fb4f77d"},
		{"claude", "data/claude/SDK-US-004/SDK-CASE-042/e8bce9846c51167668ca0f6f"},
	} {
		t.Run(tc.provider, func(t *testing.T) {
			provider := tc.provider
			root := t.TempDir()
			_, _, env := conformance.IsolatedCommands(t, root, provider)
			fixture := conformance.PrepareFixture(t, env, "--case", "decision.accept-elicitation[form]", "--agent", provider)
			source := conformance.ReadJSON(t, filepath.Join(fixture, "source", "plan.json"))
			require.Equal(t, "form", conformance.Obj(conformance.Obj(source["scenario"])["parameters"])["elicitationMode"])
			require.Equal(t, "form", conformance.Obj(source["behavior"])["variant"])
			current := conformance.CurrentMaterialID(t, fixture)
			require.NotEmpty(t, current)
			adopted := conformance.ReadJSON(t, filepath.Join(conformance.FixtureMaterialRootByID(t, fixture, current), "plan.json"))
			require.Equal(t, "form", conformance.Obj(conformance.Obj(adopted["scenario"])["parameters"])["elicitationMode"])
			require.Equal(t, "form", conformance.Obj(adopted["behavior"])["variant"])
			frozen := conformance.ReplayPath(t, tc.combined)
			imported := conformance.PrepareFixture(t, env, "--recording", frozen)
			materialRoot := conformance.FixtureMaterialRootByID(t, imported, conformance.CurrentMaterialID(t, imported))
			recorded := conformance.ReadJSON(t, filepath.Join(materialRoot, "plan.json"))
			require.NotContains(t, conformance.Obj(conformance.Obj(recorded["scenario"])["parameters"]), "elicitationMode")
			require.Contains(t, conformance.Str(conformance.Obj(recorded["case"])["scope"]), "form 和 URL")
		})
	}
}

func TestPrepareCapabilityBacklogUsesExplicitBindingWithoutMaterial(t *testing.T) {
	root := t.TempDir()
	_, _, env := conformance.IsolatedCommands(t, root, "codex")
	fixture := conformance.PrepareFixture(t, env, "--case", "decision.accept-elicitation[url]", "--agent", "codex")

	plan := conformance.ReadJSON(t, filepath.Join(fixture, "source", "plan.json"))
	scenario := conformance.Obj(plan["scenario"])
	require.Equal(t, "live-selected-path", scenario["mode"])
	require.Equal(t, "url", conformance.Obj(scenario["parameters"])["elicitationMode"])
	require.Equal(t, []any{"mcpServer/elicitation/request"}, scenario["requiredRequests"])
	require.Empty(t, conformance.CurrentMaterialID(t, fixture))
	require.Empty(t, conformance.Array(conformance.MaterialIndex(t, fixture)["materials"]))

	unsupported := filepath.Join(root, "unsupported")
	result := conformance.RunTool(t, env, root, "", "prepare", "--fixture-dir", unsupported, "--case", "decision.accept-elicitation[url]", "--agent", "pi")
	require.NotZero(t, result.Code)
	require.Contains(t, result.Stderr, "official case binding is unsupported")
	require.NoDirExists(t, unsupported)
}

func TestPrepareAdmissionCasesWithAdoptedMaterial(t *testing.T) {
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
		t.Run(tc.provider+"/"+tc.selector, func(t *testing.T) {
			_, _, env := conformance.IsolatedCommands(t, t.TempDir(), tc.provider)
			args := []string{"--case", tc.selector, "--agent", tc.provider}
			if tc.model != "" {
				args = append(args, "--model", tc.model)
			}
			fixture := conformance.PrepareFixture(t, env, args...)
			plan := conformance.ReadJSON(t, filepath.Join(fixture, "source", "plan.json"))
			scenario := conformance.Obj(plan["scenario"])
			require.Equal(t, "live-selected-path", scenario["mode"])
			require.Equal(t, tc.connections, scenario["recordingConnections"])

			selected, err := replay.ResolveBehavior(tc.provider, tc.selector, "")
			require.NoError(t, err)
			proof, err := replay.BuiltinBehaviorEvidence(tc.provider, selected.BehaviorRef)
			require.NoError(t, err)
			require.Equal(t, tc.caseID, proof.MaterialID)
			require.Equal(t, "passed", proof.Verification)
			require.Equal(t, "admitted", proof.Adoption)
			current := conformance.ReadJSON(t, filepath.Join(fixture, "current.json"))
			id := conformance.Str(current["materialId"])
			materialRoot := conformance.FixtureMaterialRootByID(t, fixture, id)
			descriptor := filepath.Join(materialRoot, "material.json")
			material := conformance.ReadJSON(t, descriptor)
			require.Equal(t, id, material["id"])
			require.Equal(t, tc.connections, material["connections"])
			require.Equal(t, conformance.DigestFile(t, descriptor), current["materialSHA256"])
			require.Equal(t, proof.ManifestSHA256, current["manifestSHA256"])
			conformance.AssertFileHashes(t, materialRoot, conformance.Object{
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
			_, _, env := conformance.IsolatedCommands(t, root, "codex")
			fixtureDir := conformance.PrepareFixture(t, env, "--agent", "codex", "--case", "conversation.follow-up")
			material := conformance.Obj(conformance.Array(conformance.MaterialIndex(t, fixtureDir)["materials"])[0])
			path := filepath.Join(conformance.FixtureMaterialRoot(t, fixtureDir, material), filepath.FromSlash(name))
			require.NoError(t, os.WriteFile(path, []byte("{}\n"), 0o600))
			index := conformance.ReadFile(t, filepath.Join(fixtureDir, "executions", "index.json"))
			for _, action := range []string{"mock", "verify"} {
				result := conformance.RunTool(t, env, t.TempDir(), "", append(publicAction(action), "--fixture-dir", fixtureDir)...)
				require.NotZero(t, result.Code)
				require.Equal(t, index, conformance.ReadFile(t, filepath.Join(fixtureDir, "executions", "index.json")))
				entries, err := os.ReadDir(filepath.Join(fixtureDir, "executions"))
				require.NoError(t, err)
				require.Len(t, entries, 1)
			}
		})
	}
}

func TestPlanAndSeedSurviveOriginalRemoval(t *testing.T) {
	root := t.TempDir()
	agent, _, env := conformance.IsolatedCommands(t, root, "codex")
	plan := conformance.WriteConsumerPlan(t, root, "deleted-plan")
	seed := filepath.Join(root, "seed")
	seedFixture := conformance.PrepareFixture(t, env, "--agent", "codex", "--case", "conversation.follow-up")
	require.NoError(t, tool.CopyTree(conformance.FixtureMaterialRootByID(t, seedFixture, conformance.CurrentMaterialID(t, seedFixture)), seed))
	fixtureDir := conformance.PrepareFixture(t, env, "--plan", plan, "--history-seed", seed)
	descriptor := conformance.ReadFile(t, filepath.Join(fixtureDir, "fixture.json"))
	require.NoError(t, os.Remove(plan))
	require.NoError(t, os.RemoveAll(seed))
	conformance.RecordConsumer(t, env, fixtureDir, agent, conformance.RequestOne)
	conformance.RunPreparedMock(t, env, fixtureDir, "", conformance.RequestOne)
	require.Equal(t, descriptor, conformance.ReadFile(t, filepath.Join(fixtureDir, "fixture.json")))
}

func TestIncompatibleCurrentFailsBeforeExecution(t *testing.T) {
	root := t.TempDir()
	_, _, env := conformance.IsolatedCommands(t, root, "codex")
	material := conformance.SyntheticReplayMaterial(t, "codex", "{\"ordinal\":1,\"direction\":\"c2s\",\"channel\":\"protocol\",\"epoch\":1,\"wire\":{\"id\":1,\"method\":\"ping\"}}\n")
	conformance.WriteJSON(t, filepath.Join(material, "raw", "manifest.json"), conformance.Object{
		"recordingFormat": conformance.Object{"name": "agent-mock-jsonl", "version": 999, "transport": "stdio-jsonl"},
		"files":           conformance.Object{"raw.jsonl": conformance.DigestFile(t, filepath.Join(material, "raw", "raw.jsonl"))},
	})
	fixtureDir := conformance.PrepareFixture(t, env, "--recording", material)
	index := conformance.ReadFile(t, filepath.Join(fixtureDir, "executions", "index.json"))
	result := conformance.RunTool(t, env, t.TempDir(), conformance.RequestOne, "agent", "mock", "--fixture-dir", fixtureDir)
	require.NotZero(t, result.Code)
	require.Contains(t, result.Stderr, "unsupported recording format")
	require.Equal(t, index, conformance.ReadFile(t, filepath.Join(fixtureDir, "executions", "index.json")))
	entries, err := os.ReadDir(filepath.Join(fixtureDir, "executions"))
	require.NoError(t, err)
	require.Len(t, entries, 1)
}
