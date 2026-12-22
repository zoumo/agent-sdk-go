package conformance

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/stretchr/testify/require"
)

const remoteReply = `{ "id":1, "result":{"synthetic":true,"large":9007199254740993,"exponent":1e+09} }`

type controlledRemote struct {
	server       *httptest.Server
	Token        string
	tokenFile    string
	requests     chan string
	disconnected chan struct{}
}

func NewControlledRemote(t *testing.T) *controlledRemote {
	t.Helper()
	r := &controlledRemote{
		Token:     "synthetic-private-websocket-bearer-" + filepath.Base(t.TempDir()),
		tokenFile: filepath.Join(t.TempDir(), "private-bearer"),
		requests:  make(chan string, 32), disconnected: make(chan struct{}, 32),
	}
	require.NoError(t, os.WriteFile(r.tokenFile, []byte(r.Token+"\n"), 0o600))
	r.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path == "/health" {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if req.Header.Get("Authorization") != "Bearer "+r.Token {
			http.Error(w, "authentication required", http.StatusUnauthorized)
			return
		}
		conn, err := websocket.Accept(w, req, nil)
		if err != nil {
			return
		}
		defer func() { _ = conn.CloseNow(); r.disconnected <- struct{}{} }()
		ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
		defer cancel()
		for {
			kind, data, err := conn.Read(ctx)
			if err != nil {
				return
			}
			r.requests <- string(data)
			if kind != websocket.MessageText {
				return
			}
			payload, replyKind := remoteReply, websocket.MessageText
			switch req.URL.Path {
			case "/binary":
				replyKind = websocket.MessageBinary
			case "/multiline":
				payload = "{\n\"id\":1}"
			case "/oversized":
				payload = `{"text":"` + strings.Repeat("x", 4096) + `"}`
			}
			// Two writes in one WebSocket message exercise message reassembly.
			writer, err := conn.Writer(ctx, replyKind)
			if err != nil {
				return
			}
			if _, err = io.WriteString(writer, payload[:len(payload)/2]); err != nil {
				return
			}
			if _, err = io.WriteString(writer, payload[len(payload)/2:]); err != nil {
				return
			}
			if err = writer.Close(); err != nil || req.URL.Path == "/early" {
				return
			}
		}
	}))
	t.Cleanup(r.server.Close)
	return r
}

func (r *controlledRemote) Args(path string) []string {
	return []string{"--url", "ws" + strings.TrimPrefix(r.server.URL, "http") + path, "--token-file", r.tokenFile}
}

func (r *controlledRemote) AssertAlive(t *testing.T) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, r.server.URL+"/health", http.NoBody)
	require.NoError(t, err)
	response, err := r.server.Client().Do(req)
	require.NoError(t, err)
	defer response.Body.Close()
	require.Equal(t, http.StatusNoContent, response.StatusCode)
}
