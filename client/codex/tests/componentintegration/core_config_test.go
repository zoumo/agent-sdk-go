package componentintegration

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/agent/codex"
)

func TestCoreConfigUnixAndWebSocket(t *testing.T) {
	for _, network := range []string{"unix", "websocket", "wss"} {
		t.Run(network, func(t *testing.T) {
			peer := func(ctx context.Context, conn *websocket.Conn, request *http.Request) error {
				if len(request.Header.Values("Authorization")) != 0 {
					return errors.New("unexpected authorization")
				}
				for {
					frame, err := securityRead(ctx, conn)
					if err != nil {
						return err
					}
					var result string
					switch frame.Method {
					case "config/read":
						result = `{"config":{"features":{"multi_agent_v2":false}},"origins":{}}`
					case "thread/start":
						result = strings.Replace(startResult, "readOnly", "dangerFullAccess", 1)
					case "thread/unsubscribe":
						result = `{"status":"unsubscribed"}`
					default:
						return errors.New("unexpected method: " + frame.Method)
					}
					if err := conn.Write(ctx, websocket.MessageText, securityResponse(frame.ID, result)); err != nil {
						return err
					}
					if frame.Method == "thread/unsubscribe" {
						_, _, _ = conn.Read(ctx)
						return ctx.Err()
					}
				}
			}
			var connection *agentcodex.ConnectOptions
			if network == "unix" {
				connection = agentcodex.Endpoint((&url.URL{Scheme: "unix", Path: unixPeer(t, securityHandler(t, peer)).Path}).String())
			} else {
				_, remote := securityServer(t, network == "wss", peer)
				connection = &agentcodex.ConnectOptions{URL: remote.URL, TLSConfig: remote.TLSConfig}
				if network == "wss" {
					_, err := agentcodex.New(agentcodex.Config{Connect: agentcodex.Endpoint(remote.URL)}).Start(t.Context())
					require.Error(t, err)
				}
			}
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			for range 2 {
				core := agentcodex.New(agentcodex.Config{Connect: connection})
				_, err := core.Start(ctx)
				require.NoError(t, err)
				_, owned := core.LocalProcess()
				require.False(t, owned)
				session, err := core.Open(ctx, agent.OpenOptions{Cwd: "/synthetic"})
				require.NoError(t, err)
				require.Equal(t, "native-thread-42", session.ID())
				require.NoError(t, session.Close(ctx))
				require.NoError(t, core.Stop(ctx))
				require.NoError(t, core.Wait(ctx))
			}
		})
	}
}
