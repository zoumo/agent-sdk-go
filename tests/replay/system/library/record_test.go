package library_test

import (
	"bufio"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/stretchr/testify/require"

	agenttestify "github.com/zoumo/agent-sdk-go/replay"
)

func TestLibraryRecordWithoutCLI(t *testing.T) {
	root := t.TempDir()
	isolateLibraryTest(t, root)
	cwd := workingDirectory(t)
	fixtureDir := filepath.Join(root, "fixture")
	prepared, err := agenttestify.Prepare(agenttestify.PrepareOptions{
		FixtureDir: fixtureDir,
		Plan:       writeLibraryPlan(t, root),
	})
	require.NoError(t, err)
	require.Nil(t, prepared.Current)

	peer := writeLibraryRecordPeer(t, root, "success")
	result, stdout, stderr, recordErr := runLibraryRecord(t, prepared, agenttestify.RecordAgentOptions{
		Command:    peer,
		NativeArgs: []string{"app-server", "--listen", "stdio://"},
		Timeout:    10 * time.Second,
	}, `{"id":1,"method":"synthetic"}`+"\n")
	require.NoError(t, recordErr)
	require.Empty(t, stderr)
	require.JSONEq(t, `{"id":1,"result":{"synthetic":true}}`, strings.TrimSpace(stdout))
	require.Equal(t, cwd, workingDirectory(t))

	assertPublishedLibraryRecord(t, prepared, result)
	require.FileExists(t, result.ProcessReceiptPath)

	receipt := readLibraryJSON(t, result.ReceiptPath)
	require.Equal(t, "complete", receipt["captureStatus"])
	require.Equal(t, true, receipt["cleanupComplete"])
	require.Contains(t, string(readFile(t, filepath.Join(result.Material.Path, "raw", "stderr.raw"))), "synthetic library record peer")

	opened, err := agenttestify.Open(fixtureDir)
	require.NoError(t, err)
	require.Equal(t, result.Material, opened.Current)
	require.Equal(t, cwd, workingDirectory(t))
}

func TestLibraryRemoteRecordWithoutCLI(t *testing.T) {
	root := t.TempDir()
	isolateLibraryTest(t, root)
	cwd := workingDirectory(t)
	token := "synthetic-library-remote-token"
	tokenFile := filepath.Join(root, "private-bearer")
	require.NoError(t, os.WriteFile(tokenFile, []byte(token), 0o600))
	requests := make(chan string, 1)
	serverErrors := make(chan error, 4)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Header.Get("Authorization") != "Bearer "+token {
			http.Error(w, "authentication required", http.StatusUnauthorized)
			serverErrors <- fmt.Errorf("unexpected authorization header: %q", req.Header.Get("Authorization"))
			return
		}
		conn, err := websocket.Accept(w, req, nil)
		if err != nil {
			serverErrors <- fmt.Errorf("accept websocket: %w", err)
			return
		}
		defer conn.CloseNow()
		_, payload, err := conn.Read(req.Context())
		if err != nil {
			serverErrors <- fmt.Errorf("read request: %w", err)
			return
		}
		requests <- string(payload)
		if err := conn.Write(req.Context(), websocket.MessageText, []byte(libraryRemoteReply)); err != nil {
			serverErrors <- fmt.Errorf("write response: %w", err)
			return
		}
		for {
			if _, _, err := conn.Read(req.Context()); err != nil {
				return
			}
		}
	}))
	t.Cleanup(server.Close)

	fixtureDir := filepath.Join(root, "fixture")
	prepared, err := agenttestify.Prepare(agenttestify.PrepareOptions{
		FixtureDir: fixtureDir,
		Plan:       writeLibraryPlan(t, root),
	})
	require.NoError(t, err)
	require.Nil(t, prepared.Current)

	input, inputWriter, err := os.Pipe()
	require.NoError(t, err)
	t.Cleanup(func() { _ = input.Close() })
	t.Cleanup(func() { _ = inputWriter.Close() })
	output, outputWriter, err := os.Pipe()
	require.NoError(t, err)
	t.Cleanup(func() { _ = output.Close() })
	t.Cleanup(func() { _ = outputWriter.Close() })
	errOutput, err := os.CreateTemp(t.TempDir(), "stderr-*")
	require.NoError(t, err)
	t.Cleanup(func() { _ = errOutput.Close() })
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()

	type outcome struct {
		result *agenttestify.RecordAgentResult
		err    error
	}
	done := make(chan outcome, 1)
	go func() {
		result, err := prepared.RecordAgent(ctx, agenttestify.RecordAgentOptions{
			URL:       "ws" + strings.TrimPrefix(server.URL, "http"),
			TokenFile: tokenFile,
			Timeout:   10 * time.Second,
		}, agenttestify.Streams{In: input, Out: outputWriter, Err: errOutput})
		done <- outcome{result: result, err: err}
	}()

	request := `{"id":1,"method":"synthetic"}` + "\n"
	_, err = inputWriter.WriteString(request)
	require.NoError(t, err)
	require.NoError(t, output.SetReadDeadline(time.Now().Add(10*time.Second)))
	response, err := bufio.NewReader(output).ReadString('\n')
	require.NoError(t, err)
	require.Equal(t, libraryRemoteReply+"\n", response) //nolint:testifylint // Exact raw JSON bytes are contractual.
	require.NoError(t, inputWriter.Close())

	var recorded outcome
	select {
	case recorded = <-done:
	case <-ctx.Done():
		t.Fatalf("remote record did not finish: %v", ctx.Err())
	}
	require.NoError(t, recorded.err)
	require.Equal(t, cwd, workingDirectory(t))
	material := assertPublishedLibraryRecord(t, prepared, recorded.result)
	require.Contains(t, string(readFile(t, filepath.Join(material.Path, "raw", "raw.jsonl"))), `"large":9007199254740993,"exponent":1e+09`)
	receipt := readLibraryJSON(t, recorded.result.ReceiptPath)
	require.Equal(t, "complete", receipt["captureStatus"])
	require.Equal(t, "remote-websocket", receipt["target"])
	require.Equal(t, true, receipt["remoteConnected"])
	require.Equal(t, true, receipt["remoteClosed"])
	require.Equal(t, false, receipt["nativeLaunched"])

	opened, err := agenttestify.Open(fixtureDir)
	require.NoError(t, err)
	require.Equal(t, recorded.result.Material, opened.Current)

	select {
	case received := <-requests:
		require.Equal(t, strings.TrimSuffix(request, "\n"), received)
	case <-ctx.Done():
		t.Fatalf("remote service did not receive the request: %v", ctx.Err())
	}
	select {
	case serverErr := <-serverErrors:
		require.NoError(t, serverErr)
	default:
	}
}
