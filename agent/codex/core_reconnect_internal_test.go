package agentcodex

import (
	"context"
	"encoding/json"
	"io"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/client/codex"
	"github.com/zoumo/agent-sdk-go/internal/codexbridge"
)

func reconnectClient(ctx context.Context) (*codex.Client, error) {
	output, replies := io.Pipe()
	requests, input := io.Pipe()
	go func() {
		defer requests.Close()
		defer replies.Close()
		var request struct{ ID json.RawMessage }
		if json.NewDecoder(requests).Decode(&request) == nil {
			_, _ = io.WriteString(replies, `{"id":`+string(request.ID)+`,"result":{"userAgent":"test","codexHome":"/test","platformFamily":"unix","platformOs":"linux"}}`+"\n")
			_, _ = io.Copy(io.Discard, requests)
		}
	}()
	open := codexbridge.NewClient.(func(context.Context, codex.StdioOptions, codexbridge.Transport) (*codex.Client, error))
	return open(ctx, codex.StdioOptions{}, codexbridge.Transport{Reader: output, Writer: input})
}

func TestCoreReconnectDeadline(t *testing.T) {
	for name, options := range map[string]*ConnectOptions{"unix": Endpoint("unix:///tmp/test.sock"), "websocket": Endpoint("ws://127.0.0.1")} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				core := New(Config{Connect: options})
				var attempts []time.Duration
				start := time.Now()
				core.dial = func(ctx context.Context) (*codex.Client, error) {
					attempts = append(attempts, time.Since(start))
					switch len(attempts) {
					case 1:
						return nil, codex.ErrRemoteTransport
					case 2:
						return reconnectClient(ctx)
					case 4:
						dead, err := reconnectClient(ctx)
						if err == nil {
							_ = dead.Close()
						}
						return dead, err
					}
					return nil, codex.ErrRemoteTransport
				}
				_, err := core.Start(t.Context())
				require.ErrorIs(t, err, codex.ErrRemoteTransport)
				require.Len(t, attempts, 1)
				_, err = core.Start(t.Context())
				require.NoError(t, err)
				first, err := core.NativeClient()
				require.NoError(t, err)
				require.NoError(t, first.Close())
				synctest.Wait()
				_, err = core.Start(t.Context())
				require.NoError(t, err)
				_, err = core.Open(t.Context(), agent.OpenOptions{Cwd: "/test"})
				require.Equal(t, agent.ErrorUnavailable, agent.CodeOf(err))
				_, err = core.NativeClient()
				require.Equal(t, agent.ErrorUnavailable, agent.CodeOf(err))
				wait, cancel := context.WithTimeout(t.Context(), 119*time.Second)
				defer cancel()
				require.ErrorIs(t, core.Wait(wait), context.DeadlineExceeded)
				synctest.Wait()
				want := []time.Duration{0, 0, 0, time.Second, 3 * time.Second, 7 * time.Second}
				for seconds := 15; seconds < 120; seconds += 8 {
					want = append(want, time.Duration(seconds)*time.Second)
				}
				require.Equal(t, want, attempts)
				terminal := core.Wait(t.Context())
				require.Equal(t, 120*time.Second, time.Since(start))
				require.ErrorIs(t, terminal, context.DeadlineExceeded)
				require.Equal(t, agent.ErrorUnavailable, agent.CodeOf(terminal))
				require.NoError(t, core.Stop(t.Context()))
				require.Same(t, terminal, core.Wait(t.Context()))
				_, err = core.Start(t.Context())
				require.Equal(t, agent.ErrorClosed, agent.CodeOf(err))
			})
		})
	}
}

func TestCoreReconnectCancellation(t *testing.T) {
	for _, mode := range []string{"stop", "deadline", "permanent", "backoff"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				core := New(Config{Connect: Endpoint("unix:///tmp/test.sock")})
				attempts := 0
				var late *codex.Client
				core.dial = func(ctx context.Context) (*codex.Client, error) {
					attempts++
					if attempts == 1 {
						return reconnectClient(ctx)
					}
					switch mode {
					case "backoff":
						return nil, codex.ErrRemoteTransport
					case "permanent":
						return nil, &codex.RPCError{Code: -32602}
					}
					var err error
					late, err = reconnectClient(ctx)
					<-ctx.Done()
					return late, err
				}
				_, err := core.Start(t.Context())
				require.NoError(t, err)
				client, err := core.NativeClient()
				require.NoError(t, err)
				require.NoError(t, client.Close())
				synctest.Wait()
				start := time.Now()
				if mode == "permanent" || mode == "deadline" {
					err = core.Wait(t.Context())
					require.Equal(t, agent.ErrorUnavailable, agent.CodeOf(err))
					if mode == "deadline" {
						assert.Equal(t, 120*time.Second, time.Since(start))
					} else {
						assert.Zero(t, time.Since(start))
					}
				}
				require.NoError(t, core.Stop(t.Context()))
				if mode == "stop" || mode == "backoff" {
					assert.NoError(t, core.Wait(t.Context()))
					assert.Zero(t, time.Since(start))
				}
				if late != nil {
					assert.Error(t, late.Err())
				}
				time.Sleep(121 * time.Second)
				assert.Equal(t, 2, attempts)
				_, err = core.NativeClient()
				assert.Equal(t, agent.ErrorClosed, agent.CodeOf(err))
			})
		})
	}
}

func TestCoreReconnectReadyBeforeAttachments(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		core := New(Config{Connect: Endpoint("ws://127.0.0.1")})
		attempts := 0
		core.dial = func(ctx context.Context) (*codex.Client, error) {
			attempts++
			if attempts > 1 {
				time.Sleep(119 * time.Second)
			}
			return reconnectClient(ctx)
		}
		_, err := core.Start(t.Context())
		require.NoError(t, err)
		held, err := core.leases.Open(t.Context(), func(context.Context, *codex.Client) (*session, error) {
			return &session{}, nil
		})
		require.NoError(t, err)
		defer core.leases.SessionClosed(held)
		first, generation, err := core.leases.AwaitResource(t.Context())
		require.NoError(t, err)
		for range 2 {
			start := time.Now()
			require.NoError(t, first.Close())
			synctest.Wait()
			require.Equal(t, agent.ErrorFailedPrecondition, agent.CodeOf(core.Stop(t.Context())))
			wait, cancel := context.WithTimeout(t.Context(), time.Second)
			_, _, err = core.leases.AwaitResource(wait)
			cancel()
			require.ErrorIs(t, err, context.DeadlineExceeded)
			next, nextGeneration, err := core.leases.AwaitResource(t.Context())
			require.NoError(t, err)
			assert.Equal(t, 119*time.Second, time.Since(start))
			assert.NotSame(t, first, next)
			assert.Equal(t, generation+1, nextGeneration)
			require.NoError(t, first.Close())
			current, err := core.NativeClient()
			require.NoError(t, err)
			assert.Same(t, next, current)
			first, generation = next, nextGeneration
		}
		require.Equal(t, 3, attempts)
		core.leases.SessionClosed(held)
		require.NoError(t, core.Stop(t.Context()))
		require.NoError(t, core.Wait(t.Context()))
	})
}
