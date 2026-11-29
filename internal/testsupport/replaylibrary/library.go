// Package replaylibrary provides fixtures shared by the public Replay library
// test packages. Helpers use only the public replay API and caller-owned paths.
package replaylibrary

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	agenttestify "github.com/zoumo/agent-sdk-go/replay"
)

const (
	LibraryModule    = "github.com/zoumo/agent-sdk-go"
	LibraryModuleSum = "h1:47DEQpj8HBSa+/TImW+5JCeuQeRkm5NMpJWZG3hSuFU="
)

func IsolateLibraryTest(t *testing.T, root string) {
	t.Helper()
	path := filepath.Join(root, "empty-path")
	require.NoError(t, os.Mkdir(path, 0o700))
	t.Setenv("PATH", path)
	t.Setenv("HOME", filepath.Join(root, "host-home"))
	t.Setenv("CODEX_HOME", filepath.Join(root, "host-codex"))
	_, err := exec.LookPath("agent-replay")
	require.Error(t, err, "library tests must not have the CLI on PATH")
}

func WorkingDirectory(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	require.NoError(t, err)
	return dir
}

func TreeHashes(t *testing.T, root string) map[string]string {
	t.Helper()
	hashes := map[string]string{}
	require.NoError(t, filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(ReadFile(t, path))
		hashes[filepath.ToSlash(rel)] = hex.EncodeToString(sum[:])
		return nil
	}))
	return hashes
}

func ReadFile(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	return data
}

func WriteFile(t *testing.T, path, value string) {
	t.Helper()
	require.NoError(t, os.WriteFile(path, []byte(value), 0o600))
}

func WriteLibraryPlan(t *testing.T, root string) string {
	t.Helper()
	data, err := json.Marshal(map[string]any{
		"version":       1,
		"agentType":     "codex",
		"caseId":        "library-ticket-03",
		"driverProfile": "consumer",
		"project":       filepath.Join(root, "project"),
		"scenario": map[string]any{
			"files": map[string]string{"fixture.txt": "fixture\n"},
		},
	})
	require.NoError(t, err)
	path := filepath.Join(root, "plan.json")
	require.NoError(t, os.WriteFile(path, append(data, '\n'), 0o600))
	return path
}

func RunLibraryMock(
	t *testing.T,
	fixture *agenttestify.Fixture,
	options agenttestify.MockAgentOptions,
	input string,
) (*agenttestify.MockAgentResult, string, string, error) {
	t.Helper()
	output := &TestWriteCloser{}
	var errorsOutput bytes.Buffer
	run, err := fixture.StartMockAgent(t.Context(), options, agenttestify.StartMockAgentStreams{
		Reader: io.NopCloser(strings.NewReader(input)),
		Writer: output,
		Stderr: &errorsOutput,
	})
	if run == nil {
		return nil, "", errorsOutput.String(), err
	}
	result, runErr := run.Wait(t.Context())
	return result, output.String(), errorsOutput.String(), runErr
}

type Streams struct {
	IO     agenttestify.Streams
	out    *os.File
	errOut *os.File
}

func NewStreams(t *testing.T, root, input string) Streams {
	t.Helper()
	out, err := os.CreateTemp(root, "stdout-*")
	require.NoError(t, err)
	t.Cleanup(func() { _ = out.Close() })
	errOut, err := os.CreateTemp(root, "stderr-*")
	require.NoError(t, err)
	t.Cleanup(func() { _ = errOut.Close() })
	return Streams{
		IO: agenttestify.Streams{
			In:  writeLibraryStream(t, root, "stdin", input),
			Out: out,
			Err: errOut,
		},
		out:    out,
		errOut: errOut,
	}
}

func (s Streams) Output(t *testing.T) string {
	t.Helper()
	return readOpenFile(t, s.out)
}

func (s Streams) Errors(t *testing.T) string {
	t.Helper()
	return readOpenFile(t, s.errOut)
}

func writeLibraryStream(t *testing.T, root, name, value string) *os.File {
	t.Helper()
	file, err := os.CreateTemp(root, name+"-*")
	require.NoError(t, err)
	t.Cleanup(func() { _ = file.Close() })
	_, err = file.WriteString(value)
	require.NoError(t, err)
	_, err = file.Seek(0, 0)
	require.NoError(t, err)
	return file
}

func readOpenFile(t *testing.T, file *os.File) string {
	t.Helper()
	_, err := file.Seek(0, 0)
	require.NoError(t, err)
	data, err := os.ReadFile(file.Name())
	require.NoError(t, err)
	return string(data)
}

func ReadLibraryJSON(t *testing.T, path string) map[string]any {
	t.Helper()
	var value map[string]any
	require.NoError(t, json.Unmarshal(ReadFile(t, path), &value))
	return value
}

func MainClientFrames(t *testing.T, fixture *agenttestify.Fixture) string {
	t.Helper()
	require.NotNil(t, fixture.Current)
	return ClientFrames(t, filepath.Join(fixture.Current.Path, "raw", "raw.jsonl"))
}

func ClientFrames(t *testing.T, path string) string {
	t.Helper()
	var frames strings.Builder
	for line := range strings.SplitSeq(strings.TrimSpace(string(ReadFile(t, path))), "\n") {
		var frame struct {
			Direction string          `json:"direction"`
			Wire      json.RawMessage `json:"wire"`
		}
		require.NoError(t, json.Unmarshal([]byte(line), &frame))
		if frame.Direction == "c2s" {
			frames.Write(frame.Wire)
			frames.WriteByte('\n')
		}
	}
	require.NotEmpty(t, frames.String())
	return frames.String()
}

func CleanupMockRun(t *testing.T, run *agenttestify.MockRun) {
	t.Helper()
	t.Cleanup(func() {
		if run == nil {
			return
		}
		_ = run.Abort()
		select {
		case <-run.Done():
		case <-time.After(5 * time.Second):
			t.Errorf("mock run did not stop during cleanup")
		}
	})
}

func AwaitFullConsumption(t *testing.T, run *agenttestify.MockRun) {
	t.Helper()
	select {
	case <-run.FullConsumption():
	case <-run.Done():
		t.Fatal("run finished before full consumption")
	case <-time.After(5 * time.Second):
		t.Fatal("full consumption did not arrive")
	}
}

func TestContext(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	t.Cleanup(cancel)
	return ctx
}

type ControlledInput struct {
	mu     sync.Mutex
	data   *bytes.Reader
	eof    chan struct{}
	closed bool
}

func NewControlledInput(value string) *ControlledInput {
	return &ControlledInput{
		data: bytes.NewReader([]byte(value)),
		eof:  make(chan struct{}),
	}
}

func (r *ControlledInput) Read(buffer []byte) (int, error) {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return 0, io.ErrClosedPipe
	}
	if r.data.Len() > 0 {
		n, err := r.data.Read(buffer)
		r.mu.Unlock()
		return n, err
	}
	r.mu.Unlock()
	<-r.eof
	r.mu.Lock()
	closed := r.closed
	r.mu.Unlock()
	if closed {
		return 0, io.ErrClosedPipe
	}
	return 0, io.EOF
}

func (r *ControlledInput) Close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.closed = true
	select {
	case <-r.eof:
	default:
		close(r.eof)
	}
	return nil
}

func (r *ControlledInput) CloseEOF() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	select {
	case <-r.eof:
	default:
		close(r.eof)
	}
	return nil
}

func (r *ControlledInput) Closed() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.closed
}

type TestWriteCloser struct {
	mu       sync.Mutex
	content  bytes.Buffer
	closed   bool
	CloseErr error
}

func (w *TestWriteCloser) Write(value []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return 0, io.ErrClosedPipe
	}
	return w.content.Write(value)
}

func (w *TestWriteCloser) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.closed = true
	return w.CloseErr
}

func (w *TestWriteCloser) CloseWithError(_ error) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.closed = true
	return w.CloseErr
}

func (w *TestWriteCloser) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.content.String()
}

func (w *TestWriteCloser) Closed() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.closed
}

func RunLibraryRecord(
	t *testing.T,
	fixture *agenttestify.Fixture,
	options agenttestify.RecordAgentOptions,
	input string,
) (*agenttestify.RecordAgentResult, string, string, error) {
	t.Helper()
	streams := NewStreams(t, t.TempDir(), input)
	result, runErr := fixture.RecordAgent(t.Context(), options, streams.IO)
	return result, streams.Output(t), streams.Errors(t), runErr
}

func WriteLibraryRecordPeer(t *testing.T, root, mode string) string {
	t.Helper()
	self, err := os.Executable()
	require.NoError(t, err)
	script := "#!/bin/sh\n"
	if race := os.Getenv("GORACE"); race != "" {
		script += "export GORACE=" + ShellQuote(race) + "\n"
	}
	script += "exec " + ShellQuote(self) + " library-record-peer " + ShellQuote(mode) + " \"$@\"\n"
	path := filepath.Join(root, "synthetic-peer-"+mode)
	require.NoError(t, os.WriteFile(path, []byte(script), 0o700))
	return path
}

func ShellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "'\"'\"'") + "'"
}

func AssertPublishedLibraryRecord(t *testing.T, prepared *agenttestify.Fixture, result *agenttestify.RecordAgentResult) *agenttestify.Material {
	t.Helper()
	require.NotNil(t, result)
	require.Equal(t, agenttestify.ConnectionStatusPassed, result.ConnectionStatus)
	require.Equal(t, agenttestify.ExecutionStatusPassed, result.ExecutionStatus)
	require.True(t, result.ExecutionComplete)
	require.Equal(t, prepared.FixtureID, result.FixtureID)
	require.Equal(t, "main", result.ConnectionID)
	require.NotEmpty(t, result.ExecutionID)
	require.NotNil(t, result.Material)
	require.Len(t, result.Material.PlanSHA256, 64)
	require.Len(t, result.Material.ManifestSHA256, 64)
	require.Len(t, result.Material.RecordingSHA256, 64)
	require.Equal(t, filepath.Join(prepared.FixtureDir, "packages", result.Material.ID, "material"), result.Material.Path)
	require.FileExists(t, result.ExecutionPath)
	require.FileExists(t, result.ReceiptPath)
	require.FileExists(t, result.ResultPath)

	materialHashes := TreeHashes(t, result.Material.Path)
	require.Equal(t, result.Material.PlanSHA256, materialHashes["plan.json"])
	require.Equal(t, result.Material.ManifestSHA256, materialHashes["manifest.json"])
	require.Equal(t, result.Material.RecordingSHA256, materialHashes[filepath.Join("raw", "raw.jsonl")])
	material := ReadLibraryJSON(t, filepath.Join(result.Material.Path, "material.json"))
	require.Equal(t, result.Material.ID, material["id"])
	require.Equal(t, result.Material.RecordingSHA256, material["recordingSHA256"])
	return result.Material
}

func LibraryRecordPeer(args []string) int {
	if len(args) == 0 {
		return 2
	}
	reader := bufio.NewReader(os.Stdin)
	if _, err := reader.ReadString('\n'); err != nil {
		return 2
	}
	switch args[0] {
	case "success":
		if _, err := fmt.Fprintln(os.Stdout, `{"id":1,"result":{"synthetic":true}}`); err != nil {
			return 3
		}
		if _, err := fmt.Fprintln(os.Stderr, "synthetic library record peer"); err != nil {
			return 3
		}
		_, _ = io.Copy(io.Discard, reader)
		return 0
	case "failure":
		if _, err := fmt.Fprintln(os.Stderr, "synthetic library record failure"); err != nil {
			return 3
		}
		return 7
	default:
		return 2
	}
}
