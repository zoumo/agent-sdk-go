package lifecycle

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/internal/replay/tool"
	"github.com/zoumo/agent-sdk-go/replay/internal/history"
)

func TestPrepareClaudeStartupHistoryUsesPublishedRoute(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	target := filepath.Join(t.TempDir(), "fixture")
	var staging string
	fixture, err := prepare(PrepareOptions{FixtureDir: target, Agent: "claude", Case: "history.discover-session-metadata"}, func(stage, _ string) error {
		staging = stage
		return nil
	})
	require.NoError(t, err)
	current, present, err := CurrentArtifact(fixture.dir, fixture)
	require.NoError(t, err)
	require.True(t, present)
	before, err := history.HashTree(current.Path)
	require.NoError(t, err)

	for _, phase := range []string{"published", "refreshed"} {
		t.Run(phase, func(t *testing.T) {
			if phase == "refreshed" {
				require.NoError(t, RefreshRoutes(fixture))
			}
			route, err := ResolveRoute(fixture, "mock")
			require.NoError(t, err)
			workspace, err := filepath.EvalSymlinks(route.Workspace)
			require.NoError(t, err)
			key := regexp.MustCompile(`[^a-zA-Z0-9]`).ReplaceAllString(workspace, "-")
			project := filepath.Join(route.Env["CLAUDE_CONFIG_DIR"], "projects", key)
			require.DirExists(t, project, "the published route must discover history before claiming an execution")
			files, err := filepath.Glob(filepath.Join(project, "*.jsonl"))
			require.NoError(t, err)
			require.NotEmpty(t, files)
			var cwdRows int
			for _, name := range files {
				data, err := os.ReadFile(name)
				require.NoError(t, err)
				require.NotContains(t, string(data), staging)
				for line := range bytes.SplitSeq(data, []byte{'\n'}) {
					if len(bytes.TrimSpace(line)) == 0 {
						continue
					}
					var row tool.Object
					require.NoError(t, json.Unmarshal(line, &row))
					if cwd := tool.Str(row["cwd"]); cwd != "" {
						require.Equal(t, workspace, cwd)
						cwdRows++
					}
				}
			}
			require.Positive(t, cwdRows)
			var snapshot struct {
				HistoryFiles map[string]string `json:"historyFiles"`
			}
			require.NoError(t, tool.ReadJSON(filepath.Join(ResourceRoot(fixture.dir), "routes", "mock.json"), &snapshot))
			require.NoError(t, history.Check(TemplateRoot(fixture.dir, "mock"), snapshot.HistoryFiles))
		})
	}
	after, err := history.HashTree(current.Path)
	require.NoError(t, err)
	require.Equal(t, before, after)
}

func TestPreparePublishesOnlyCompleteFixture(t *testing.T) {
	for _, fault := range []string{"before-publish", "concurrent-target", "success"} {
		t.Run(fault, func(t *testing.T) {
			target := filepath.Join(t.TempDir(), "fixture")
			var stagePath string
			fixture, err := prepare(PrepareOptions{FixtureDir: target, Agent: "codex", Case: "conversation.follow-up"}, func(stage, final string) error {
				stagePath = stage
				require.Equal(t, filepath.Dir(stage), filepath.Dir(final))
				_, err := OpenFixture(final)
				require.Error(t, err, "the target must remain invisible until publication")
				for _, name := range []string{"fixture.json", "current.json", "executions/index.json", "packages/index.json", "runtime/routes/mock.json", "locks/action.lock"} {
					require.FileExists(t, filepath.Join(stage, name))
				}
				for _, action := range []string{"record", "mock"} {
					data, err := os.ReadFile(filepath.Join(stage, "runtime", "routes", action+".json"))
					require.NoError(t, err)
					require.NotContains(t, string(data), stage)
					for _, name := range routeEnvironmentEntries {
						link, err := os.Readlink(filepath.Join(RouteRoot(stage, action), name))
						require.NoError(t, err)
						require.Equal(t, filepath.Join(TemplateRoot(final, action), name), link)
					}
				}
				launcher, err := os.ReadFile(LauncherPath(stage, "main"))
				require.NoError(t, err)
				require.NotContains(t, string(launcher), stage)
				require.Contains(t, string(launcher), final)
				if fault == "before-publish" {
					return errors.New("injected publication failure")
				}
				if fault == "concurrent-target" {
					require.NoError(t, os.Mkdir(final, 0o700))
					require.NoError(t, os.WriteFile(filepath.Join(final, "other-owner"), []byte("preserve"), 0o600))
				}
				return nil
			})
			require.NoDirExists(t, stagePath)
			if fault != "success" {
				require.Error(t, err)
				_, err := OpenFixture(target)
				require.Error(t, err)
				if fault == "concurrent-target" {
					require.FileExists(t, filepath.Join(target, "other-owner"))
				}
				return
			}
			require.NoError(t, err)
			final, err := filepath.EvalSymlinks(target)
			require.NoError(t, err)
			require.Equal(t, final, fixture.dir)
			require.NotContains(t, fixture.Workspace, stagePath)
			_, err = OpenFixture(target)
			require.NoError(t, err)
			_, err = Prepare(PrepareOptions{FixtureDir: target, Agent: "codex", Case: "conversation.follow-up"})
			require.ErrorContains(t, err, "already exists")
		})
	}
}

func TestMockPreparationSealsWithExecution(t *testing.T) {
	fixtureDir := prepareMockTransactionFixture(t, "conversation.follow-up")
	fixture, err := OpenFixture(fixtureDir)
	require.NoError(t, err)
	material, err := LatestArtifact(fixtureDir, fixture)
	require.NoError(t, err)
	result, err := RunMock(t.Context(), MockRequest{FixtureDir: fixtureDir, Connection: "main", Artifact: *material, ProgressFD: -1}, mockPolicyFunc(func(_ context.Context, run MockContext) error {
		for _, name := range []string{"prepared-plan.json", "isolation.json"} {
			if _, err := os.Stat(filepath.Join(run.ExecutionDir(), name)); err != nil {
				return err
			}
		}
		return nil
	}))
	require.NoError(t, err)
	dir := filepath.Dir(result.ExecutionPath)
	var aggregate tool.Object
	require.NoError(t, tool.ReadJSON(filepath.Join(dir, "result.json"), &aggregate))
	for _, name := range []string{"prepared-plan.json", "isolation.json"} {
		path := filepath.Join(dir, name)
		hash, err := tool.FileDigest(path)
		require.NoError(t, err)
		require.Equal(t, hash, tool.Obj(aggregate["files"])["executions/"+result.ExecutionID+"/"+name])
		original, err := os.ReadFile(path)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(path, []byte("{}\n"), 0o600))
		require.Error(t, validateExecutionAggregate(fixtureDir, result.MaterialID, result.ExecutionID, tool.Str(aggregate["executionSHA256"])))
		require.NoError(t, os.WriteFile(path, original, 0o600))
	}
}
