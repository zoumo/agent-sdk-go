package application

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestApplicationRecordPreflightOwnsTargetAndFixtureInputs(t *testing.T) {
	root := t.TempDir()
	isolateApplicationEnvironment(t, root)
	fixtureDir := prepareApplicationPlanFixture(t, root)
	fixtureDir, err := filepath.EvalSymlinks(fixtureDir)
	require.NoError(t, err)
	executable := filepath.Join(root, "agent")
	require.NoError(t, os.WriteFile(executable, []byte("#!/bin/sh\nexit 0\n"), 0o700))
	resolvedExecutable, err := filepath.EvalSymlinks(executable)
	require.NoError(t, err)

	nativeArgs := []string{"app-server", "--listen", "stdio://", "--future-flag", "value with spaces"}
	prepared, err := prepareRecord(RecordOptions{
		FixtureDir: fixtureDir,
		Command:    executable,
		NativeArgs: nativeArgs,
		Timeout:    time.Second,
		ResultFD:   -1,
	})
	require.NoError(t, err)
	require.Equal(t, fixtureDir, prepared.FixtureDir)
	require.Equal(t, "main", prepared.Connection)
	require.Equal(t, resolvedExecutable, prepared.Command)
	require.Equal(t, "local", prepared.Target)
	require.Equal(t, []string{"--fixture-dir", fixtureDir, "--cmd", resolvedExecutable, "--"}, prepared.Args)
	require.Equal(t, nativeArgs, prepared.NativeArgs)

	_, err = prepareRecord(RecordOptions{
		FixtureDir: fixtureDir,
		Connection: "probe",
		Command:    executable,
		NativeArgs: []string{"app-server", "--listen", "stdio://"},
		ResultFD:   -1,
	})
	require.EqualError(t, err, "undeclared record connection probe")

	tokenFile := filepath.Join(root, "token")
	require.NoError(t, os.WriteFile(tokenFile, []byte("synthetic-token\n"), 0o600))
	remote, err := prepareRecord(RecordOptions{
		FixtureDir: fixtureDir,
		URL:        "ws://example.invalid",
		TokenFile:  tokenFile,
		ResultFD:   -1,
	})
	require.NoError(t, err)
	require.NotNil(t, remote.Remote)
	require.Equal(t, "ws://example.invalid", remote.Remote.URL)
	require.Empty(t, remote.Command)
	require.Len(t, remote.Target, 64)
	require.Equal(t, []string{"--fixture-dir", fixtureDir, "--url", "<private>", "--token-file", "<private>"}, remote.Args)
}

func TestApplicationMockPreflightSelectsCurrentAndValidatesConnection(t *testing.T) {
	root := t.TempDir()
	isolateApplicationEnvironment(t, root)
	fixtureDir := filepath.Join(root, "fixture")
	_, err := Prepare(PrepareOptions{FixtureDir: fixtureDir, Agent: "codex", Case: "conversation.follow-up"})
	require.NoError(t, err)
	fixtureDir, err = filepath.EvalSymlinks(fixtureDir)
	require.NoError(t, err)

	prepared, err := prepareMock(MockOptions{
		FixtureDir: fixtureDir,
		NativeArgs: []string{"app-server", "--listen", "stdio://"},
		ResultFD:   -1,
		ProgressFD: -1,
	})
	require.NoError(t, err)
	require.Equal(t, fixtureDir, prepared.FixtureDir)
	require.Equal(t, "main", prepared.Connection)
	require.Equal(t, "codex", prepared.Agent)
	require.NotEmpty(t, prepared.Artifact.RecordingSHA256)

	_, err = prepareMock(MockOptions{
		FixtureDir: fixtureDir,
		Connection: "probe",
		NativeArgs: []string{"app-server", "--listen", "stdio://"},
		ResultFD:   -1,
		ProgressFD: -1,
	})
	require.EqualError(t, err, "undeclared mock connection probe")

	_, err = prepareMock(MockOptions{
		FixtureDir: fixtureDir,
		NativeArgs: []string{"unsupported"},
		ResultFD:   -1,
		ProgressFD: -1,
	})
	require.ErrorContains(t, err, `unsupported native startup argument "unsupported"`)

	emptyFixture := filepath.Join(root, "empty-fixture")
	plan := filepath.Join(root, "plan.json")
	data, err := json.Marshal(map[string]any{
		"version":       1,
		"agentType":     "codex",
		"caseId":        "application-boundary",
		"driverProfile": "consumer",
		"project":       filepath.Join(root, "project"),
	})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(plan, append(data, '\n'), 0o600))
	_, err = Prepare(PrepareOptions{FixtureDir: emptyFixture, Plan: plan})
	require.NoError(t, err)
	_, err = prepareMock(MockOptions{FixtureDir: emptyFixture, ResultFD: -1, ProgressFD: -1})
	require.EqualError(t, err, "fixture has no current recording")
}

func isolateApplicationEnvironment(t *testing.T, root string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Join(root, "home"), 0o700))
	require.NoError(t, os.MkdirAll(filepath.Join(root, "config"), 0o700))
	t.Setenv("HOME", filepath.Join(root, "home"))
	t.Setenv("CODEX_HOME", filepath.Join(root, "config"))
}

func prepareApplicationPlanFixture(t *testing.T, root string) string {
	t.Helper()
	plan := filepath.Join(root, "record-plan.json")
	data, err := json.Marshal(map[string]any{
		"version":       1,
		"agentType":     "codex",
		"caseId":        "application-record",
		"driverProfile": "consumer",
		"project":       filepath.Join(root, "project"),
		"scenario": map[string]any{
			"files": map[string]string{"fixture.txt": "fixture\n"},
		},
	})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(plan, append(data, '\n'), 0o600))
	fixtureDir := filepath.Join(root, "fixture")
	_, err = Prepare(PrepareOptions{FixtureDir: fixtureDir, Plan: plan})
	require.NoError(t, err)
	return fixtureDir
}
