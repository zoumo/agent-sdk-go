package agentcodex_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
	agentcodex "github.com/zoumo/agent-sdk-go/agent/codex"
	"github.com/zoumo/agent-sdk-go/client/codex"
)

func reconnectListener(t *testing.T, network, address string, handler http.Handler) *http.Server {
	t.Helper()
	listener, err := (&net.ListenConfig{}).Listen(t.Context(), network, address)
	require.NoError(t, err)
	server := &http.Server{Addr: listener.Addr().String(), Handler: handler, ReadHeaderTimeout: time.Second}
	done := make(chan error, 1)
	go func() { done <- server.Serve(listener) }()
	t.Cleanup(func() {
		assert.NoError(t, server.Close())
		assert.ErrorIs(t, <-done, http.ErrServerClosed)
	})
	return server
}

func TestCoreReconnectListenerRestart(t *testing.T) {
	for _, network := range []string{"unix", "tcp"} {
		t.Run(network, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
			defer cancel()
			var connections, starts, initialized atomic.Int32
			drop := make(chan struct{})
			inFlight := make(chan struct{}, 1)
			peer := http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				attempt := connections.Add(1)
				if attempt == 4 {
					writer.WriteHeader(http.StatusForbidden)
					return
				}
				conn, err := websocket.Accept(writer, request, nil)
				if err != nil {
					return
				}
				defer conn.CloseNow()
				for {
					_, data, err := conn.Read(ctx)
					if err != nil {
						return
					}
					var frame struct {
						ID     json.RawMessage
						Method string
					}
					if json.Unmarshal(data, &frame) != nil {
						return
					}
					var result string
					switch frame.Method {
					case "initialize":
						if attempt == 2 {
							_ = conn.Write(ctx, websocket.MessageText, fmt.Appendf(nil, `{"id":%s,"error":{"code":-32000,"message":"starting"}}`, frame.ID))
							return
						}
						result = `{"userAgent":"synthetic","codexHome":"/synthetic","platformFamily":"unix","platformOs":"linux"}`
					case "initialized":
						initialized.Add(1)
						continue
					case "config/read":
						result = configuredCodexFeature
					case "thread/start":
						if starts.Add(1) == 1 {
							inFlight <- struct{}{}
							select {
							case <-ctx.Done():
							case <-drop:
							}
							return
						}
						result = codexThreadStartResult("new-thread")
					case "thread/unsubscribe":
						result = `{"status":"unsubscribed"}`
					case "synthetic/drop":
						return
					default:
						return
					}
					if conn.Write(ctx, websocket.MessageText, fmt.Appendf(nil, `{"id":%s,"result":%s}`, frame.ID, result)) != nil {
						return
					}
				}
			})
			address := "127.0.0.1:0"
			if network == "unix" {
				t.Setenv("TMPDIR", "/tmp")
				address = filepath.Join(t.TempDir(), "restart.sock")
			}
			server := reconnectListener(t, network, address, peer)
			var options agentcodex.ConnectionOptions = codex.UnixOptions{Path: server.Addr}
			if network == "tcp" {
				options = codex.WebSocketOptions{URL: "ws://" + server.Addr, BearerToken: "synthetic-token"}
			}
			core := agentcodex.New(agentcodex.Config{Connection: options})
			defer core.Stop(ctx)
			_, err := core.Start(ctx)
			require.NoError(t, err)
			old, err := core.NativeClient()
			require.NoError(t, err)
			open := agent.OpenOptions{Cwd: "/synthetic"}
			result := make(chan error, 1)
			go func() {
				_, err := core.Open(ctx, open)
				result <- err
			}()
			select {
			case <-inFlight:
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			require.Equal(t, agent.ErrorFailedPrecondition, agent.CodeOf(core.Stop(ctx)))
			require.NoError(t, server.Close())
			close(drop)
			require.Equal(t, agent.ErrorOutcomeUnknown, agent.CodeOf(<-result))
			_, err = core.NativeClient()
			require.Equal(t, agent.ErrorUnavailable, agent.CodeOf(err))
			_, err = core.Open(ctx, open)
			require.Equal(t, agent.ErrorUnavailable, agent.CodeOf(err))
			reconnectListener(t, network, server.Addr, peer)
			var current *codex.Client
			require.Eventually(t, func() bool {
				current, err = core.NativeClient()
				return err == nil && initialized.Load() == 2
			}, 7*time.Second, 10*time.Millisecond)
			require.NotSame(t, old, current)
			require.Error(t, old.Call(ctx, "synthetic/drop", nil, nil))
			require.EqualValues(t, 1, starts.Load())
			opened, err := core.Open(ctx, open)
			require.NoError(t, err)
			defer opened.Close(ctx)
			require.Equal(t, "new-thread", opened.ID())
			_, err = core.Resume(ctx, agent.ResumeOptions{SessionID: opened.ID(), OpenOptions: open})
			require.ErrorIs(t, err, codex.ErrOwnershipConflict)
			require.NoError(t, opened.Close(ctx))
			require.EqualValues(t, 2, starts.Load())
			require.Error(t, current.Call(ctx, "synthetic/drop", nil, nil))
			terminal := core.Wait(ctx)
			require.ErrorIs(t, terminal, codex.ErrRemoteTransport)
			require.Same(t, terminal, core.Wait(ctx))
			require.EqualValues(t, 4, connections.Load())
			require.NoError(t, core.Stop(ctx))
		})
	}
}
