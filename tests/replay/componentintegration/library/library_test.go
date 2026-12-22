package library_test

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	agenttestify "github.com/zoumo/agent-sdk-go/replay"
)

func TestLibraryPrepareAcceptsExplicitEmbeddedIdentity(t *testing.T) {
	root := t.TempDir()
	isolateLibraryTest(t, root)
	first, err := agenttestify.Prepare(agenttestify.PrepareOptions{
		FixtureDir: filepath.Join(root, "first"),
		Agent:      "codex",
		Case:       "conversation.follow-up",
	})
	require.NoError(t, err)

	identity := &agenttestify.EmbeddedIdentity{
		Version:   first.Tool.Version,
		Sum:       libraryModuleSum,
		Revision:  first.Tool.ModuleRevision,
		Time:      first.Tool.ModuleTime,
		GoVersion: first.Tool.GoVersion,
	}
	second, err := agenttestify.Prepare(agenttestify.PrepareOptions{
		FixtureDir:       filepath.Join(root, "second"),
		Agent:            "codex",
		Case:             "conversation.follow-up",
		EmbeddedIdentity: identity,
	})
	require.NoError(t, err)
	require.Equal(t, first.Tool, second.Tool)

	identity.GoVersion = ""
	invalidDir := filepath.Join(root, "invalid")
	_, err = agenttestify.Prepare(agenttestify.PrepareOptions{
		FixtureDir:       invalidDir,
		Agent:            "codex",
		Case:             "conversation.follow-up",
		EmbeddedIdentity: identity,
	})
	require.ErrorContains(t, err, "requires the Go version")
	require.NoDirExists(t, invalidDir)
}

func TestLibraryMockFailureRetainsEvidence(t *testing.T) {
	root := t.TempDir()
	isolateLibraryTest(t, root)
	cwd := workingDirectory(t)
	fixtureDir := filepath.Join(root, "fixture")

	prepared, err := agenttestify.Prepare(agenttestify.PrepareOptions{
		FixtureDir: fixtureDir,
		Agent:      "codex",
		Case:       "conversation.follow-up",
	})
	require.NoError(t, err)
	currentBefore := readFile(t, filepath.Join(fixtureDir, "current.json"))

	mockResult, stdout, stderr, mockErr := runLibraryMock(t, prepared, agenttestify.MockAgentOptions{}, "")
	require.ErrorContains(t, mockErr, "early client EOF")
	require.Empty(t, stdout)
	require.Contains(t, stderr, "early client EOF")
	require.Equal(t, cwd, workingDirectory(t))
	require.Equal(t, currentBefore, readFile(t, filepath.Join(fixtureDir, "current.json")))

	require.NotNil(t, mockResult)
	require.Equal(t, agenttestify.ConnectionStatusFailed, mockResult.ConnectionStatus)
	require.Equal(t, agenttestify.ExecutionStatusFailed, mockResult.ExecutionStatus)
	require.True(t, mockResult.ExecutionComplete)
	require.Equal(t, prepared.FixtureID, mockResult.FixtureID)
	require.Equal(t, "main", mockResult.ConnectionID)
	require.NotEmpty(t, mockResult.ExecutionID)
	require.Equal(t, prepared.Current, mockResult.Material)
	receipt := readLibraryJSON(t, mockResult.ReceiptPath)
	require.Equal(t, "failed", receipt["status"])
	require.Equal(t, false, receipt["fullConsumption"])
	require.Equal(t, false, receipt["clientEOF"])
	require.Equal(t, prepared.Current.RecordingSHA256, receipt["recordingSHA256"])
	require.Contains(t, receipt["error"], "early client EOF")
	require.Equal(t, "strict-replay", receipt["failureClass"])
	require.Empty(t, mockResult.ProcessReceiptPath)
	require.NoFileExists(t, filepath.Join(filepath.Dir(mockResult.ExecutionPath), "receipts", "main.process.json"))
	require.NotNil(t, mockResult.Execution)
	require.Equal(t, agenttestify.FailureClassStrictReplay, mockResult.Execution.Connections[0].Failure)

	failurePath := filepath.Join(filepath.Dir(mockResult.ExecutionPath), "receipts", "main.failure.json")
	require.FileExists(t, failurePath)
	failure := readLibraryJSON(t, failurePath)
	require.Equal(t, "failed", failure["status"])
	require.Contains(t, failure["error"], "early client EOF")
}

func TestLibraryMockOmitsProcessEvidenceAndPreservesCallerCWD(t *testing.T) {
	root := t.TempDir()
	isolateLibraryTest(t, root)
	fixtureDir := filepath.Join(root, "fixture")
	prepared, err := agenttestify.Prepare(agenttestify.PrepareOptions{
		FixtureDir: fixtureDir,
		Agent:      "codex",
		Case:       "conversation.follow-up",
	})
	require.NoError(t, err)

	callerCWD := t.TempDir()
	t.Chdir(callerCWD)
	mockResult, _, stderr, mockErr := runLibraryMock(t, prepared, agenttestify.MockAgentOptions{
		NativeArgs: []string{"app-server", "--listen", "stdio://"},
	}, mainClientFrames(t, prepared))
	require.NoError(t, mockErr, stderr)
	require.Equal(t, callerCWD, workingDirectory(t))

	require.Empty(t, mockResult.ProcessReceiptPath)
	require.NotNil(t, mockResult.Execution)
	require.Nil(t, mockResult.Execution.Connections[0].ExitCode)
	require.False(t, mockResult.Execution.Connections[0].NativeLaunched)

	execution := readLibraryJSON(t, mockResult.ExecutionPath)
	for _, key := range []string{"workspace", "home", "config", "tmp", "artifactRoot"} {
		require.NotContains(t, execution, key)
	}
	overlay := filepath.Join(prepared.FixtureDir, "runtime", "executions", mockResult.ExecutionID)
	require.DirExists(t, filepath.Join(overlay, "workspace"))
	protocolCwd, ok := execution["protocolCwd"].(string)
	require.True(t, ok)
	require.True(t, filepath.IsAbs(protocolCwd))
}

func TestLibraryMockFirstConnectionLeavesMultiConnectionExecutionOpen(t *testing.T) {
	root := t.TempDir()
	isolateLibraryTest(t, root)
	fixtureDir := filepath.Join(root, "fixture")
	prepared, err := agenttestify.Prepare(agenttestify.PrepareOptions{
		FixtureDir: fixtureDir,
		Agent:      "codex",
		Case:       "session.disconnect-remote",
	})
	require.NoError(t, err)
	require.NotNil(t, prepared.Current)
	require.Equal(t, []string{"main", "probe"}, prepared.Current.Connections)

	input := clientFrames(t, filepath.Join(prepared.Current.Path, "raw", "raw.jsonl"))
	result, _, stderr, mockErr := runLibraryMock(t, prepared, agenttestify.MockAgentOptions{
		Connection: "main",
		NativeArgs: []string{"app-server", "--listen", "stdio://"},
	}, input)
	require.NoError(t, mockErr, stderr)
	require.Equal(t, agenttestify.ConnectionStatusPassed, result.ConnectionStatus)
	require.Equal(t, agenttestify.ExecutionStatusOpen, result.ExecutionStatus)
	require.False(t, result.ExecutionComplete)

	index := readLibraryJSON(t, filepath.Join(fixtureDir, "executions", "index.json"))
	executions := index["executions"].([]any)
	require.Len(t, executions, 1)
	execution := executions[0].(map[string]any)
	require.Equal(t, "open", execution["status"])
	connections := execution["connections"].([]any)
	require.Equal(t, "passed", connections[0].(map[string]any)["status"])
	require.Equal(t, "pending", connections[1].(map[string]any)["status"])
}

func TestLibraryConcurrentMockDoesNotChangeWorkingDirectory(t *testing.T) {
	root := t.TempDir()
	isolateLibraryTest(t, root)
	cwd := workingDirectory(t)
	options := agenttestify.MockAgentOptions{NativeArgs: []string{"app-server", "--listen", "stdio://"}}

	type call struct {
		fixture *agenttestify.Fixture
		input   string
	}
	var calls []call
	for index := range 2 {
		fixtureDir := filepath.Join(root, "fixture-"+strconv.Itoa(index))
		prepared, err := agenttestify.Prepare(agenttestify.PrepareOptions{
			FixtureDir: fixtureDir,
			Agent:      "codex",
			Case:       "conversation.follow-up",
		})
		require.NoError(t, err)
		calls = append(calls, call{
			fixture: prepared,
			input:   mainClientFrames(t, prepared),
		})
	}

	type outcome struct {
		result *agenttestify.MockAgentResult
		err    error
	}
	start := make(chan struct{})
	done := make(chan outcome, len(calls))
	for _, configured := range calls {
		go func() {
			<-start
			run, err := configured.fixture.StartMockAgent(t.Context(), options, agenttestify.StartMockAgentStreams{
				Reader: io.NopCloser(strings.NewReader(configured.input)),
				Writer: &testWriteCloser{},
				Stderr: &bytes.Buffer{},
			})
			if err != nil {
				done <- outcome{err: err}
				return
			}
			result, err := run.Wait(t.Context())
			done <- outcome{result: result, err: err}
		}()
	}
	close(start)
	for range calls {
		result := <-done
		require.NoError(t, result.err)
		require.NotNil(t, result.result)
		require.Equal(t, agenttestify.ConnectionStatusPassed, result.result.ConnectionStatus)
		require.Equal(t, agenttestify.ExecutionStatusPassed, result.result.ExecutionStatus)
		require.True(t, result.result.ExecutionComplete)
	}
	require.Equal(t, cwd, workingDirectory(t))
}

func TestLibraryOpenWithoutCurrent(t *testing.T) {
	root := t.TempDir()
	isolateLibraryTest(t, root)
	cwd := workingDirectory(t)
	fixtureDir := filepath.Join(root, "fixture")
	plan := writeLibraryPlan(t, root)

	prepared, err := agenttestify.Prepare(agenttestify.PrepareOptions{
		FixtureDir: fixtureDir,
		Plan:       plan,
	})
	require.NoError(t, err)
	require.Nil(t, prepared.Current)
	require.Equal(t, cwd, workingDirectory(t))

	opened, err := agenttestify.Open(fixtureDir)
	require.NoError(t, err)
	require.Nil(t, opened.Current)
	require.Equal(t, prepared.FixtureID, opened.FixtureID)
	require.Equal(t, cwd, workingDirectory(t))

	output := filepath.Join(root, "exported")
	err = agenttestify.Export(agenttestify.ExportOptions{FixtureDir: fixtureDir, Output: output})
	require.ErrorContains(t, err, "no current recording")
	require.NoDirExists(t, output)
	require.Equal(t, cwd, workingDirectory(t))
}

func TestLibraryPrepareRejectsInvalidOptionsWithoutPartialFixture(t *testing.T) {
	root := t.TempDir()
	isolateLibraryTest(t, root)
	cwd := workingDirectory(t)

	for _, test := range []struct {
		name    string
		options func(string) agenttestify.PrepareOptions
	}{
		{
			name: "missing fixture directory",
			options: func(string) agenttestify.PrepareOptions {
				return agenttestify.PrepareOptions{Agent: "codex", Case: "conversation.follow-up"}
			},
		},
		{
			name: "relative fixture directory",
			options: func(string) agenttestify.PrepareOptions {
				return agenttestify.PrepareOptions{FixtureDir: "relative", Agent: "codex", Case: "conversation.follow-up"}
			},
		},
		{
			name: "missing source",
			options: func(fixtureDir string) agenttestify.PrepareOptions {
				return agenttestify.PrepareOptions{FixtureDir: fixtureDir, Agent: "codex"}
			},
		},
		{
			name: "negative limits",
			options: func(fixtureDir string) agenttestify.PrepareOptions {
				return agenttestify.PrepareOptions{
					FixtureDir: fixtureDir, Agent: "codex", Case: "conversation.follow-up", MaxFrames: -1,
				}
			},
		},
		{
			name: "unknown agent",
			options: func(fixtureDir string) agenttestify.PrepareOptions {
				return agenttestify.PrepareOptions{FixtureDir: fixtureDir, Agent: "unknown", Case: "conversation.follow-up"}
			},
		},
		{
			name: "missing plan",
			options: func(fixtureDir string) agenttestify.PrepareOptions {
				return agenttestify.PrepareOptions{
					FixtureDir: fixtureDir, Plan: filepath.Join(root, "missing-plan.json"),
				}
			},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			fixtureDir := filepath.Join(t.TempDir(), "fixture")
			_, err := agenttestify.Prepare(test.options(fixtureDir))
			require.Error(t, err)
			require.NoDirExists(t, fixtureDir)
			require.Equal(t, cwd, workingDirectory(t))
		})
	}
}

func TestLibraryOpenAndExportRejectInvalidInputs(t *testing.T) {
	root := t.TempDir()
	isolateLibraryTest(t, root)
	cwd := workingDirectory(t)

	for _, path := range []string{"", "relative", filepath.Join(root, "missing")} {
		_, err := agenttestify.Open(path)
		require.Error(t, err)
		require.Equal(t, cwd, workingDirectory(t))
	}

	existing := filepath.Join(root, "existing")
	require.NoError(t, os.Mkdir(existing, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(existing, "sentinel"), []byte("preserve\n"), 0o600))
	err := agenttestify.Export(agenttestify.ExportOptions{
		FixtureDir: filepath.Join(root, "missing-fixture"),
		Output:     existing,
	})
	require.Error(t, err)
	require.Equal(t, []byte("preserve\n"), readFile(t, filepath.Join(existing, "sentinel")))
	require.Equal(t, cwd, workingDirectory(t))
}
