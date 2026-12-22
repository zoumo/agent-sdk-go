package conformance

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/internal/testsupport/replaytest"
	"github.com/zoumo/agent-sdk-go/internal/testsupport/replaytest/fixturetest"
)

func ReplayPath(t *testing.T, relative string) string {
	t.Helper()
	root, err := testutil.RepositoryRoot()
	require.NoError(t, err)
	return filepath.Join(root, "replay", relative)
}

type Object = map[string]any

const (
	RequestOne = `{"id":1,"method":"ping"}` + "\n"
	RequestTwo = `{"id":2,"method":"ping"}` + "\n"
)

type CommandResult struct {
	Stdout string
	Stderr string
	Code   int
}

func RunTool(t *testing.T, env []string, dir, input string, args ...string) CommandResult {
	return RunToolWithFiles(t, env, dir, input, nil, args...)
}

func RunToolWithFiles(t *testing.T, env []string, dir, input string, extraFiles []*os.File, args ...string) CommandResult {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	t.Cleanup(cancel)
	cmd := exec.CommandContext(ctx, os.Getenv("AGENT_REPLAY_BIN"), args...)
	cmd.Dir = dir
	cmd.Env = env
	cmd.WaitDelay = 5 * time.Second
	cmd.Stdin = strings.NewReader(input)
	cmd.ExtraFiles = extraFiles
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	result := CommandResult{Stdout: stdout.String(), Stderr: stderr.String()}
	if err == nil {
		return result
	}
	var exit *exec.ExitError
	require.ErrorAs(t, err, &exit, stderr.String())
	result.Code = exit.ExitCode()
	return result
}

func MustRun(t *testing.T, env []string, dir, input string, args ...string) CommandResult {
	t.Helper()
	result := RunTool(t, env, dir, input, args...)
	require.Zero(t, result.Code, "stdout:\n%s\nstderr:\n%s", result.Stdout, result.Stderr)
	return result
}

func IsolatedCommands(t *testing.T, root, provider string) (agent, driverDir string, env []string) {
	t.Helper()
	home := filepath.Join(root, "host-home")
	config := filepath.Join(root, "host-config")
	driverDir = filepath.Join(root, "drivers")
	commands := filepath.Join(root, "commands")
	for _, dir := range []string{home, config, driverDir, commands} {
		require.NoError(t, os.MkdirAll(dir, 0o700))
	}
	agent = filepath.Join(commands, "synthetic-"+provider)
	WriteExecutable(t, agent, os.Executable, "conformance-agent")
	configKey := "CODEX_HOME"
	if provider == "claude" {
		configKey = "CLAUDE_CONFIG_DIR"
	}
	env = []string{
		"PATH=" + driverDir + string(os.PathListSeparator) + os.Getenv("PATH"),
		"HOME=" + home,
		configKey + "=" + config,
		"GORACE=" + os.Getenv("GORACE"),
	}
	return agent, driverDir, env
}

func InstallDriver(t *testing.T, dir, provider, mode string) {
	t.Helper()
	WriteExecutable(t, filepath.Join(dir, "agent-sdk-testify-"+provider), os.Executable, "conformance-driver", mode)
}

func WriteExecutable(t *testing.T, path string, executable func() (string, error), args ...string) {
	t.Helper()
	self, err := executable()
	require.NoError(t, err)
	WriteLauncher(t, path, self, args...)
}

func WriteLauncher(t *testing.T, path, executable string, args ...string) {
	t.Helper()
	words := []string{ShellQuote(executable)}
	for _, arg := range args {
		words = append(words, ShellQuote(arg))
	}
	script := "#!/bin/sh\n" + testutil.RaceShellExport() + "exec " + strings.Join(words, " ") + " \"$@\"\n"
	require.NoError(t, os.WriteFile(path, []byte(script), 0o700))
}

func ShellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "'\"'\"'") + "'"
}

func WriteJSON(t *testing.T, path string, value any) {
	t.Helper()
	data, err := json.MarshalIndent(value, "", "  ")
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	require.NoError(t, os.WriteFile(path, append(data, '\n'), 0o600))
}

func ReadAllFiles(t *testing.T, root string) []byte {
	t.Helper()
	var contents bytes.Buffer
	require.NoError(t, filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !entry.Type().IsRegular() {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		contents.WriteString(path)
		contents.WriteByte('\n')
		contents.Write(data)
		contents.WriteByte('\n')
		return nil
	}))
	return contents.Bytes()
}

func ReadJSON(t *testing.T, path string) Object {
	t.Helper()
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	var value Object
	require.NoError(t, json.Unmarshal(data, &value))
	require.NotNil(t, value)
	return value
}

func ReadFile(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	return data
}

func DigestBytes(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func DigestFile(t *testing.T, path string) string {
	t.Helper()
	return DigestBytes(ReadFile(t, path))
}

func Obj(value any) Object {
	if value == nil {
		return nil
	}
	valueObject, ok := value.(map[string]any)
	if !ok {
		return nil
	}
	return valueObject
}

func Array(value any) []any {
	if value == nil {
		return nil
	}
	values, _ := value.([]any)
	return values
}

func StringsOf(value any) []string {
	values := Array(value)
	result := make([]string, 0, len(values))
	for _, value := range values {
		result = append(result, Str(value))
	}
	return result
}

func Str(value any) string {
	valueString, _ := value.(string)
	return valueString
}

func FixtureIndex(t *testing.T, fixture string) Object {
	t.Helper()
	return ReadJSON(t, filepath.Join(fixture, "executions", "index.json"))
}

func executionByID(t *testing.T, fixture, id string) Object {
	t.Helper()
	for _, value := range Array(FixtureIndex(t, fixture)["executions"]) {
		row := Obj(value)
		if Str(row["id"]) == id {
			return ReadJSON(t, filepath.Join(fixture, "packages", Str(row["materialId"]), "executions", id, "execution.json"))
		}
	}
	t.Fatalf("execution %s absent from control index", id)
	return nil
}

// resolveFixtureReference resolves a persisted fixture-root-relative reference.
// Absolute values and non-clean references are rejected so tests cannot silently
// accept the machine-local fields schema 6 removed.
func ResolveFixtureReference(t *testing.T, fixture, reference string) string {
	t.Helper()
	require.NotEmpty(t, reference)
	require.False(t, filepath.IsAbs(reference), "reference must be fixture-relative: %s", reference)
	require.True(t, filepath.IsLocal(filepath.FromSlash(reference)), "reference must stay inside the fixture: %s", reference)
	require.Equal(t, filepath.ToSlash(filepath.Clean(filepath.FromSlash(reference))), reference)
	return filepath.Join(fixture, filepath.FromSlash(reference))
}

func FixtureRuntimeRoot(fixture string) string {
	return filepath.Join(fixture, "runtime")
}

func FixtureRouteRoot(fixture, action string) string {
	return filepath.Join(FixtureRuntimeRoot(fixture), "routes", action)
}

func FixtureMaterialRoot(t *testing.T, fixture string, material Object) string {
	t.Helper()
	id := Str(material["id"])
	return FixtureMaterialRootByID(t, fixture, id)
}

func FixtureMaterialRootByID(t *testing.T, fixture, id string) string {
	t.Helper()
	require.NotEmpty(t, id)
	return filepath.Join(fixture, "packages", id, "material")
}

func ExecutionPackageRoot(t *testing.T, fixture string, execution Object) string {
	t.Helper()
	id := Str(Obj(execution["artifact"])["id"])
	require.NotEmpty(t, id)
	return filepath.Join(fixture, "packages", id)
}

func ResultPackageRoot(t *testing.T, fixture string, result Object) string {
	t.Helper()
	id := Str(result["materialId"])
	require.NotEmpty(t, id)
	return filepath.Join(fixture, "packages", id)
}

func ExecutionOverlayRoot(t *testing.T, fixture string, execution Object) string {
	t.Helper()
	id := Str(execution["executionId"])
	require.NotEmpty(t, id)
	return filepath.Join(FixtureRuntimeRoot(fixture), "executions", id)
}

func ExecutionOverlayPath(t *testing.T, fixture string, execution Object, name string) string {
	t.Helper()
	return filepath.Join(ExecutionOverlayRoot(t, fixture, execution), name)
}

func ExecutionArtifactRoot(t *testing.T, fixture string, execution Object) string {
	t.Helper()
	require.NotEmpty(t, Str(execution["executionId"]))
	require.NotEmpty(t, Str(execution["command"]))
	packageRoot := ExecutionPackageRoot(t, fixture, execution)
	core := filepath.Join(packageRoot, "material")
	capture := filepath.Join(packageRoot, "executions", Str(execution["executionId"]), "capture")
	// A failed publication can retain a sealed core; otherwise the writer's
	// only capture remains in its execution. Both locations have this exact owner.
	if _, err := os.Stat(filepath.Join(core, "raw", "raw.jsonl")); err == nil {
		require.NoFileExists(t, filepath.Join(capture, "raw", "raw.jsonl"))
		return core
	}
	return capture
}

func ConnectionStatus(t *testing.T, fixture string, execution Object, id string) any {
	t.Helper()
	for _, value := range Array(FixtureIndex(t, fixture)["executions"]) {
		row := Obj(value)
		if Str(row["id"]) != Str(execution["executionId"]) {
			continue
		}
		for _, item := range Array(row["connections"]) {
			connection := Obj(item)
			if Str(connection["id"]) == id {
				return connection["status"]
			}
		}
	}
	t.Fatalf("execution index has no %s connection", id)
	return nil
}

func LatestExecution(t *testing.T, fixture, command string) Object {
	t.Helper()
	index := FixtureIndex(t, fixture)
	rows := Array(index["executions"])
	for i := range slices.Backward(rows) {
		row := Obj(rows[i])
		if Str(row["command"]) == command {
			return executionByID(t, fixture, Str(row["id"]))
		}
	}
	t.Fatalf("fixture has no %s execution", command)
	return nil
}

func ArtifactByID(t *testing.T, fixture, id string) Object {
	t.Helper()
	index := MaterialIndex(t, fixture)
	for _, value := range Array(index["materials"]) {
		artifact := Obj(value)
		if Str(artifact["id"]) == id {
			return artifact
		}
	}
	t.Fatalf("fixture has no artifact %s", id)
	return nil
}

func LatestCapture(t *testing.T, fixture string) Object {
	t.Helper()
	id := CurrentMaterialID(t, fixture)
	require.NotEmpty(t, id)
	return ArtifactByID(t, fixture, id)
}

func PrepareFixture(t *testing.T, env []string, args ...string) string {
	t.Helper()
	base := t.TempDir()
	fixture := filepath.Join(base, "fixture")
	args = append(args, "--fixture-dir", fixture)
	result := MustRun(t, env, base, "", append([]string{"prepare"}, args...)...)
	require.Empty(t, result.Stderr)
	t.Cleanup(func() {
		if t.Failed() {
			paths, err := fixturetest.OfficialStderr(fixture)
			if err != nil {
				t.Logf("official diagnostics: %v", err)
				return
			}
			for _, path := range paths {
				if data, err := os.ReadFile(path); err == nil {
					t.Logf("official driver diagnostics (%s): %s", path, data)
				}
			}
		}
	})
	return fixture
}

func WriteConsumerPlan(t *testing.T, base, caseID string) string {
	t.Helper()
	path := filepath.Join(base, "consumer-plan.json")
	WriteJSON(t, path, Object{
		"version":       1,
		"agentType":     "codex",
		"caseId":        caseID,
		"driverProfile": "consumer",
		"project":       filepath.Join(base, "consumer-project"),
		"model":         "synthetic-model",
		"cliVersion":    "synthetic-conformance-native",
		"scenario": Object{
			"files":      Object{"fixture.txt": "fixture\n"},
			"parameters": Object{"keep": 9007199254740993},
		},
	})
	return path
}

func RecordConsumer(t *testing.T, env []string, fixture, agent, request string) Object {
	t.Helper()
	result := MustRun(t, env, t.TempDir(), request,
		"agent", "record", "--fixture-dir", fixture, "--cmd", agent, "--",
		"app-server", "--listen", "stdio://",
	)
	var responses []Object
	for line := range strings.SplitSeq(strings.TrimSpace(result.Stdout), "\n") {
		if line == "" {
			continue
		}
		var response Object
		require.NoError(t, json.Unmarshal([]byte(line), &response))
		responses = append(responses, response)
	}
	require.Len(t, responses, 1)
	require.Equal(t, true, Obj(responses[0]["result"])["synthetic"])
	return LatestExecution(t, fixture, "record")
}

func RunPreparedMock(t *testing.T, env []string, fixture, connection, request string, extra ...string) CommandResult {
	t.Helper()
	args := []string{"agent", "mock", "--fixture-dir", fixture}
	if connection != "" {
		args = append(args, "--connection", connection)
	}
	args = append(args, extra...)
	args = append(args, "--", "app-server", "--listen", "stdio://")
	result := RunTool(t, env, t.TempDir(), request, args...)
	require.Zero(t, result.Code, "stdout:\n%s\nstderr:\n%s", result.Stdout, result.Stderr)
	return result
}

// builtinInputs reads the raw bytes imported by the installed prepare CLI.
func BuiltinInputs(t *testing.T, provider, caseID string) map[string]string {
	t.Helper()
	fixture := PrepareFixture(t, os.Environ(), "--agent", provider, "--case", caseID)
	material := FixtureMaterialRoot(t, fixture, Obj(Array(MaterialIndex(t, fixture)["materials"])[0]))
	inputs := map[string]string{}
	for _, phase := range []struct{ id, path string }{{"main", "raw/raw.jsonl"}, {"probe", "remote-probe/raw/raw.jsonl"}} {
		data, err := os.ReadFile(filepath.Join(material, phase.path))
		if os.IsNotExist(err) {
			continue
		}
		require.NoError(t, err)
		var input strings.Builder
		for line := range bytes.SplitSeq(bytes.TrimSpace(data), []byte("\n")) {
			var frame struct {
				Direction string          `json:"direction"`
				Wire      json.RawMessage `json:"wire"`
			}
			require.NoError(t, json.Unmarshal(line, &frame))
			if frame.Direction == "c2s" {
				input.Write(frame.Wire)
				input.WriteByte('\n')
			}
		}
		inputs[phase.id] = input.String()
	}
	require.NotEmpty(t, inputs)
	return inputs
}

type syntheticCorpus struct {
	Index, BehaviorDir, Archive string
}

func NewSyntheticCorpus(t *testing.T) syntheticCorpus {
	t.Helper()
	repository, err := testutil.RepositoryRoot()
	require.NoError(t, err)
	root := t.TempDir()
	index := ReadJSON(t, filepath.Join(repository, "replay", "data", "index.json"))
	for _, value := range Array(index["cases"]) {
		row := Obj(value)
		delete(row, "materials")
		delete(row, "adoptionSHA256")
		delete(row, "materialSHA256")
		delete(row, "officialSDK")
		delete(row, "qualification")
		row["adoption"] = "missing"
		row["verification"] = "unverified"
		row["verificationReason"] = "synthetic conformance suite has no admitted evidence"
	}
	corpus := syntheticCorpus{
		Index:       filepath.Join(root, "corpus", "index.json"),
		BehaviorDir: filepath.Join(repository, "replay", "data", "behavior"),
		Archive:     filepath.Join(root, "private-archive"),
	}
	WriteJSON(t, corpus.Index, index)
	return corpus
}

func AssertFileHashes(t *testing.T, root string, hashes Object) {
	t.Helper()
	require.NotEmpty(t, hashes)
	for name, value := range hashes {
		expected := Str(value)
		require.Len(t, expected, 64, name)
		require.Equal(t, expected, DigestFile(t, filepath.Join(root, filepath.FromSlash(name))), name)
	}
}

func MaterialIndex(t *testing.T, fixture string) Object {
	t.Helper()
	return ReadJSON(t, filepath.Join(fixture, "packages", "index.json"))
}

func CurrentMaterialID(t *testing.T, fixture string) string {
	t.Helper()
	return Str(ReadJSON(t, filepath.Join(fixture, "current.json"))["materialId"])
}

func LatestVerificationRoot(t *testing.T, fixture string) string {
	t.Helper()
	root, _ := LatestOfficialVerification(t, fixture)
	return root
}

// Runtime may contain private configuration; it is not durable evidence.
func ReadFixtureEvidence(t *testing.T, fixture string) []byte {
	t.Helper()
	var contents []byte
	for _, name := range []string{"fixture.json", "current.json", "source", "packages", "executions"} {
		path := filepath.Join(fixture, name)
		info, err := os.Stat(path)
		require.NoError(t, err)
		if info.IsDir() {
			contents = append(contents, ReadAllFiles(t, path)...)
		} else {
			contents = append(contents, ReadFile(t, path)...)
		}
	}
	return contents
}

func ResolvedPath(t *testing.T, path string) string {
	t.Helper()
	resolved, err := filepath.EvalSymlinks(path)
	require.NoError(t, err)
	return resolved
}

func OwnOfficialEvidence(t *testing.T, fixture string, paths []string) []string {
	t.Helper()
	own, err := fixturetest.OwnOfficialEvidence(fixture, paths)
	require.NoError(t, err)
	return own
}

// Each caller owns a separate result channel. Tests resolve the actual execution
// from that channel, never from the newest execution directory.
func RunAgentResult(t *testing.T, env []string, fixtureDir, input, action string, extra ...string) (CommandResult, Object) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "result.jsonl")
	file, err := os.Create(path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = file.Close() })
	args := []string{"agent", action, "--fixture-dir", fixtureDir, "--result-fd", "3"}
	args = append(args, extra...)
	result := RunToolWithFiles(t, env, t.TempDir(), input, []*os.File{file}, args...)
	require.NoError(t, file.Close())
	lines := strings.Split(strings.TrimSpace(string(ReadFile(t, path))), "\n")
	require.Len(t, lines, 2, result.Stderr)
	var started, completed Object
	require.NoError(t, json.Unmarshal([]byte(lines[0]), &started))
	require.NoError(t, json.Unmarshal([]byte(lines[1]), &completed))
	require.Equal(t, "running", started["status"])
	require.Equal(t, started["executionId"], completed["executionId"])
	require.Equal(t, started["connectionId"], completed["connectionId"])
	packageRoot := filepath.Join(fixtureDir, "packages", Str(completed["materialId"]))
	require.Equal(t, started["materialId"], completed["materialId"])
	require.Equal(t, started["executionSHA256"], completed["executionSHA256"])
	resultPath := ResolveFixtureReference(t, packageRoot, Str(completed["result"]))
	executionPath := ResolveFixtureReference(t, packageRoot, Str(completed["execution"]))
	require.Equal(t, completed, ReadJSON(t, resultPath))
	require.Equal(t, DigestFile(t, executionPath), completed["executionSHA256"])
	require.Equal(t, completed["executionId"], ReadJSON(t, executionPath)["executionId"])
	return result, completed
}

// syntheticReplayMaterial builds private synthetic input for the public CLI.
// It never changes the catalog, builtin snapshot or original recording bytes.
func SyntheticReplayMaterial(t *testing.T, provider, raw string) string {
	t.Helper()
	root := t.TempDir()
	planPath := WriteConsumerPlan(t, root, "synthetic-replay")
	plan := ReadJSON(t, planPath)
	plan["agentType"] = provider
	WriteJSON(t, filepath.Join(root, "plan.json"), plan)
	require.NoError(t, os.MkdirAll(filepath.Join(root, "raw"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(root, "raw", "raw.jsonl"), []byte(raw), 0o600))
	WriteJSON(t, filepath.Join(root, "manifest.json"), Object{
		"provenance": "consumer", "planSHA256": DigestFile(t, filepath.Join(root, "plan.json")),
		"files": Object{"raw.jsonl": DigestBytes([]byte(raw))},
	})
	return root
}
