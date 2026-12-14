package antigravity_test

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
	adapter "github.com/zoumo/agent-sdk-go/agent/antigravity"
	native "github.com/zoumo/agent-sdk-go/client/antigravity"
)

const sessionID = "synthetic-session"

type frame struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
	Result json.RawMessage `json:"result"`
	Error  json.RawMessage `json:"error"`
}

type peer struct {
	conn   net.Conn
	writer sync.Mutex
	in     chan frame
	done   chan struct{}
}

func startPeer(conn net.Conn, auto bool) *peer {
	return startNegotiatingPeer(conn, auto, nil)
}

func startNegotiatingPeer(conn net.Conn, auto bool, promptCapabilities map[string]bool, beforeAttachment ...string) *peer {
	p := &peer{conn: conn, in: make(chan frame, 64), done: make(chan struct{})}
	go func() {
		defer close(p.done)
		defer close(p.in)
		defer conn.Close()

		scanner := bufio.NewScanner(conn)
		for scanner.Scan() {
			var f frame
			if json.Unmarshal(scanner.Bytes(), &f) != nil {
				return
			}
			p.in <- f
			var result any
			switch f.Method {
			case "initialize":
				capabilities := map[string]any{"loadSession": true}
				if promptCapabilities != nil {
					capabilities["promptCapabilities"] = promptCapabilities
				}
				result = map[string]any{"protocolVersion": 1, "agentCapabilities": capabilities}
			case "session/new", "session/resume":
				for _, raw := range beforeAttachment {
					if p.write(json.RawMessage(raw)) != nil {
						return
					}
				}
				modes := []map[string]string{{"id": "default", "name": "Default"}}
				if auto {
					modes = append(modes, map[string]string{"id": "auto", "name": "Auto"})
				}
				result = map[string]any{"sessionId": sessionID, "modes": map[string]any{"availableModes": modes}}
			case "session/set_mode":
				result = struct{}{}
			default:
				continue
			}
			if p.write(map[string]any{"jsonrpc": "2.0", "id": f.ID, "result": result}) != nil {
				return
			}
		}
	}()
	return p
}

func (p *peer) write(value any) error {
	p.writer.Lock()
	defer p.writer.Unlock()
	return json.NewEncoder(p.conn).Encode(value)
}

func (p *peer) send(t *testing.T, value any) {
	t.Helper()
	require.NoError(t, p.write(value))
}

func (p *peer) raw(t *testing.T, raw string) {
	t.Helper()
	p.writer.Lock()
	defer p.writer.Unlock()
	_, err := p.conn.Write([]byte(raw + "\n"))
	require.NoError(t, err)
}

func (p *peer) reply(t *testing.T, request frame, result any) {
	t.Helper()
	p.send(t, map[string]any{"jsonrpc": "2.0", "id": request.ID, "result": result})
}

func (p *peer) update(t *testing.T, update map[string]any) {
	t.Helper()
	p.send(t, map[string]any{
		"jsonrpc": "2.0", "method": "session/update",
		"params": map[string]any{"sessionId": sessionID, "update": update},
	})
}

func (p *peer) request(t *testing.T, id, method string, params map[string]any) {
	t.Helper()
	p.send(t, map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params})
}

func (p *peer) next(t *testing.T, ctx context.Context, method string) frame {
	t.Helper()
	f := p.nextFrame(t, ctx)
	require.Equal(t, method, f.Method)
	return f
}

func (p *peer) nextFrame(t *testing.T, ctx context.Context) frame {
	t.Helper()
	select {
	case f, ok := <-p.in:
		require.True(t, ok, "peer ended before the next frame")
		return f
	case <-ctx.Done():
		require.NoError(t, ctx.Err(), "waiting for the next frame")
		return frame{}
	}
}

type launched struct {
	options native.ProcessOptions
	peer    *peer
}

func newProvider(t *testing.T, auto bool) (*adapter.Core, <-chan launched, context.Context) {
	t.Helper()
	return newConfiguredProvider(t, auto, adapter.Config{})
}

func newConfiguredProvider(t *testing.T, auto bool, config adapter.Config) (*adapter.Core, <-chan launched, context.Context) {
	t.Helper()
	return newNegotiatingProvider(t, auto, config, nil)
}

func newNegotiatingProvider(t *testing.T, auto bool, config adapter.Config, promptCapabilities map[string]bool, beforeAttachment ...string) (*adapter.Core, <-chan launched, context.Context) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	t.Cleanup(cancel)
	launches := make(chan launched, 16)
	config.ClientFactory = func(_ context.Context, opts native.ProcessOptions) (*native.Client, error) {
		local, remote := net.Pipe()
		if err := remote.SetDeadline(time.Now().Add(10 * time.Second)); err != nil {
			return nil, errors.Join(err, local.Close(), remote.Close())
		}
		p := startNegotiatingPeer(remote, auto, promptCapabilities, beforeAttachment...)
		launches <- launched{opts, p}
		return native.Attach(local, local, opts.ConnectionOptions)
	}
	core := adapter.New(config)
	t.Cleanup(func() { require.NoError(t, core.Stop(context.Background())) })
	return core, launches, ctx
}

func nextLaunch(t *testing.T, ctx context.Context, launches <-chan launched) launched {
	t.Helper()
	select {
	case l := <-launches:
		return l
	case <-ctx.Done():
		require.NoError(t, ctx.Err(), "waiting for client launch")
		return launched{}
	}
}

func runningSession(t *testing.T) (agent.Session, *peer, context.Context) {
	t.Helper()
	core, launches, ctx := newProvider(t, false)
	_, err := core.Start(ctx)
	require.NoError(t, err)
	s, err := core.Open(ctx, agent.OpenOptions{Cwd: t.TempDir()})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, s.Close(context.Background())) })
	p := nextLaunch(t, ctx, launches).peer
	p.next(t, ctx, "initialize")
	p.next(t, ctx, "session/new")
	return s, p, ctx
}

func textInput(text string) agent.Input {
	return agent.Input{Content: []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: text}}}}
}

func nextEvent(t *testing.T, ctx context.Context, stream agent.EventStream, want agent.EventType) agent.Event {
	t.Helper()
	event, err := stream.Next(ctx)
	require.NoError(t, err)
	require.Equal(t, want, event.Type())
	require.NoError(t, event.Validate())
	return event
}

func nextNativeEvent(t *testing.T, ctx context.Context, stream agent.EventStream, reason agent.NativeEventReason) agent.Event {
	t.Helper()
	event := nextEvent(t, ctx, stream, agent.EventSessionNativeEvent)
	require.Equal(t, agent.NativeEventPayload{Reason: reason}, event.Payload)
	require.Equal(t, "antigravity", event.Native.AgentType)
	return event
}
