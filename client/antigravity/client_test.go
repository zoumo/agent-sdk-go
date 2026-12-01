package antigravity

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const testSession = "test-session"

type testRPC struct {
	Version string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
	Result  json.RawMessage `json:"result"`
	Error   *RPCError       `json:"error"`
}

type testPeer struct {
	t     *testing.T
	conn  net.Conn
	input *bufio.Reader
}

func attachPeer(t *testing.T, opts ConnectionOptions) (*Client, *testPeer, context.Context) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	t.Cleanup(cancel)
	local, remote := net.Pipe()
	deadline, _ := ctx.Deadline()
	require.NoError(t, remote.SetDeadline(deadline))
	client, err := Attach(local, local, opts)
	require.NoError(t, err)
	t.Cleanup(func() {
		assert.NoError(t, remote.Close())
		assert.NoError(t, client.Close())
	})
	return client, &testPeer{t: t, conn: remote, input: bufio.NewReader(remote)}, ctx
}

func (p *testPeer) read(method string) testRPC {
	p.t.Helper()
	line, err := p.input.ReadBytes('\n')
	require.NoError(p.t, err)
	var msg testRPC
	require.NoError(p.t, json.Unmarshal(line, &msg))
	assert.Equal(p.t, "2.0", msg.Version)
	assert.Equal(p.t, method, msg.Method)
	return msg
}

func (p *testPeer) raw(frame string) string {
	p.t.Helper()
	_, err := io.WriteString(p.conn, frame+"\n")
	require.NoError(p.t, err)
	return frame
}

func (p *testPeer) reply(msg testRPC, result string) string {
	p.t.Helper()
	require.NotEmpty(p.t, msg.ID)
	return p.raw(fmt.Sprintf(`{ "jsonrpc":"2.0", "id":%s, "result":%s }`, msg.ID, result))
}

func (p *testPeer) notify(params string) string {
	p.t.Helper()
	return p.raw(`{ "jsonrpc":"2.0", "method":"session/update", "params": ` + params + ` }`)
}

func (p *testPeer) request(id, method, params string) string {
	p.t.Helper()
	return p.raw(fmt.Sprintf(`{ "jsonrpc":"2.0", "id":%s, "method":%q, "params": %s }`, id, method, params))
}

func samples(t *testing.T, source string) map[string]json.RawMessage {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", source+"-samples.json"))
	require.NoError(t, err)
	var raw map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(data, &raw))
	// The fixture file is pretty printed. ACP stdio frames occupy one line.
	for key, value := range raw {
		var flat json.RawMessage
		var err error
		flat, err = json.Marshal(value)
		require.NoError(t, err)
		raw[key] = flat
	}
	return raw
}

type outcome[T any] struct {
	result T
	err    error
}

func async[T any](call func() (T, error)) <-chan outcome[T] {
	done := make(chan outcome[T], 1)
	go func() {
		value, err := call()
		done <- outcome[T]{value, err}
	}()
	return done
}

func await[T any](t *testing.T, ctx context.Context, ch <-chan T) T {
	t.Helper()
	select {
	case value := <-ch:
		return value
	case <-ctx.Done():
		t.Fatal(ctx.Err())
		var zero T
		return zero
	}
}

func TestInitializeAndSessionOperations(t *testing.T) {
	baseline := samples(t, "wire")
	controls := samples(t, "wire2")
	c, peer, ctx := attachPeer(t, ConnectionOptions{ElicitationForm: true})

	init := async(func() (InitializeResponse, error) {
		return c.Initialize(ctx, &Implementation{Name: "test-client", Version: "1"})
	})
	req := peer.read("initialize")
	assert.JSONEq(t, `{"protocolVersion":1,"clientInfo":{"name":"test-client","version":"1"},"clientCapabilities":{"elicitation":{"form":{}}}}`, string(req.Params))
	raw := peer.reply(req, string(baseline["initialize"]))
	initialized := await(t, ctx, init)
	require.NoError(t, initialized.err)
	r := initialized.result
	assert.True(t, r.Sent)
	assert.Equal(t, raw, string(r.Raw))
	require.NotNil(t, r.AgentInfo)
	assert.Equal(t, "1.5.20", r.AgentInfo.Version)
	require.Len(t, r.AuthMethods, 1)
	assert.Equal(t, "test-auth", r.AuthMethods[0].ID)
	assert.True(t, r.AgentCapabilities.LoadSession)
	assert.True(t, r.AgentCapabilities.Prompt.Image)
	assert.False(t, r.AgentCapabilities.Prompt.Audio)
	assert.True(t, r.AgentCapabilities.Prompt.EmbeddedContext)
	assert.JSONEq(t, "{}", string(r.AgentCapabilities.Session.AdditionalDirectories))
	assert.True(t, r.AgentCapabilities.Antigravity.Tier)
	assert.True(t, r.AgentCapabilities.Antigravity.SystemPrompt.Append)

	auth := async(func() (Response, error) { return c.Authenticate(ctx, "test-auth") })
	req = peer.read("authenticate")
	assert.JSONEq(t, `{"methodId":"test-auth"}`, string(req.Params))
	peer.reply(req, `{"_meta":{"test":true}}`)
	authed := await(t, ctx, auth)
	require.NoError(t, authed.err)
	assert.JSONEq(t, `{"test":true}`, string(authed.result.Meta))

	dir := t.TempDir()
	extra := t.TempDir()
	opts := SessionOptions{
		Cwd: dir, AdditionalDirectories: []string{extra}, AdditionalSystemPrompt: "First\nSecond",
		MCPServers: []MCPServer{
			{Name: "local", Command: "mcp-test"},
			{Name: "remote", Type: "http", URL: "https://example.invalid/mcp", Headers: []NameValue{{Name: "X-Test", Value: "example"}}},
		},
	}
	opened := async(func() (SessionResponse, error) { return c.NewSession(ctx, opts) })
	req = peer.read("session/new")
	assert.JSONEq(t, fmt.Sprintf(`{
		"cwd":%q, "additionalDirectories":[%q],
		"_meta":{"antigravity":{"systemPrompt":{"append":"First\nSecond"}}},
		"mcpServers":[{"name":"local","command":"mcp-test","args":[],"env":[]},
			{"name":"remote","type":"http","url":"https://example.invalid/mcp","headers":[{"name":"X-Test","value":"example"}]}]
	}`, dir, extra), string(req.Params))
	raw = peer.reply(req, string(baseline["session/new"]))
	s := await(t, ctx, opened)
	require.NoError(t, s.err)
	assert.Equal(t, raw, string(s.result.Raw))
	assert.Equal(t, testSession, s.result.SessionID)
	require.NotNil(t, s.result.Models)
	require.NotNil(t, s.result.Modes)
	assert.Equal(t, "model-test", s.result.Models.CurrentModelID)
	assert.Equal(t, "default", s.result.Modes.CurrentModeID)
	require.Len(t, s.result.ConfigOptions, 1)
	assert.JSONEq(t, `"model-test"`, string(s.result.ConfigOptions[0].CurrentValue))
	_, err := c.NewSession(ctx, opts)
	require.ErrorIs(t, err, ErrSessionAlreadyOpened)

	mode := async(func() (Response, error) { return c.SetSessionMode(ctx, testSession, "auto") })
	req = peer.read("session/set_mode")
	assert.JSONEq(t, `{"sessionId":"test-session","modeId":"auto"}`, string(req.Params))
	peer.reply(req, "{}")
	require.NoError(t, await(t, ctx, mode).err)

	config := async(func() (ConfigResponse, error) {
		return c.SetSessionConfigOption(ctx, testSession, "model", "model-test")
	})
	req = peer.read("session/set_config_option")
	assert.JSONEq(t, `{"sessionId":"test-session","configId":"model","value":"model-test"}`, string(req.Params))
	peer.reply(req, string(controls["session/set_config_option"]))
	configured := await(t, ctx, config)
	require.NoError(t, configured.err)
	assert.True(t, configured.result.Sent)
	require.Len(t, configured.result.ConfigOptions, 1)

	rejected := async(func() (ConfigResponse, error) { return c.SetSessionConfigOption(ctx, testSession, "model", "invalid") })
	req = peer.read("session/set_config_option")
	raw = peer.raw(fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"error":{"code":-32602,"message":"peer-private-value","data":{"detail":"value"}}}`, req.ID))
	rejection := await(t, ctx, rejected)
	var rpc *RPCError
	require.ErrorAs(t, rejection.err, &rpc)
	assert.True(t, rejection.result.Sent)
	assert.Equal(t, raw, string(rejection.result.Raw))
	assert.Equal(t, raw, string(rpc.Raw))
	assert.Equal(t, -32602, rpc.Code)
	assert.Equal(t, "peer-private-value", rpc.Message)
	assert.NotContains(t, rpc.Error(), rpc.Message)

	list := async(func() (ListSessionsResponse, error) {
		return c.ListSessions(ctx, ListSessionsOptions{Cwd: dir, Cursor: "page-1"})
	})
	req = peer.read("session/list")
	assert.JSONEq(t, fmt.Sprintf(`{"cwd":%q,"cursor":"page-1"}`, dir), string(req.Params))
	peer.reply(req, fmt.Sprintf(`{"sessions":[{"sessionId":"test-session","cwd":%q,"title":"Example","updatedAt":"2026-12-01T00:00:00Z"}],"nextCursor":"page-2"}`, dir))
	listed := await(t, ctx, list)
	require.NoError(t, listed.err)
	require.Len(t, listed.result.Sessions, 1)
	assert.Equal(t, testSession, listed.result.Sessions[0].SessionID)
	assert.Equal(t, "page-2", listed.result.NextCursor)

	closed := async(func() (Response, error) { return c.CloseSession(ctx, testSession) })
	req = peer.read("session/close")
	assert.JSONEq(t, `{"sessionId":"test-session"}`, string(req.Params))
	peer.reply(req, "{}")
	require.NoError(t, await(t, ctx, closed).err)
}

func TestInitializeLegacyCapabilities(t *testing.T) {
	c, peer, ctx := attachPeer(t, ConnectionOptions{})
	pending := async(func() (InitializeResponse, error) { return c.Initialize(ctx, nil) })
	req := peer.read("initialize")
	assert.JSONEq(t, `{"protocolVersion":1}`, string(req.Params))
	peer.reply(req, `{"protocolVersion":1,"agentCapabilities":{"load_session":true,"session_capabilities":{"resume":{}}}}`)
	got := await(t, ctx, pending)
	require.NoError(t, got.err)
	assert.True(t, got.result.AgentCapabilities.LoadSession)
	assert.JSONEq(t, "{}", string(got.result.AgentCapabilities.Session.Resume))
}

func TestRestoreSession(t *testing.T) {
	for _, tc := range []struct {
		name string
		open func(*Client, context.Context, string, SessionOptions) (SessionResponse, error)
	}{
		{"resume", (*Client).ResumeSession},
		{"load", (*Client).LoadSession},
	} {
		t.Run(tc.name, func(t *testing.T) {
			baseline := samples(t, "wire")
			c, peer, ctx := attachPeer(t, ConnectionOptions{})
			dir, extra := t.TempDir(), t.TempDir()
			pending := async(func() (SessionResponse, error) {
				return tc.open(c, ctx, testSession, SessionOptions{
					Cwd: dir, AdditionalDirectories: []string{extra}, AdditionalSystemPrompt: "continued\n",
				})
			})
			req := peer.read("session/" + tc.name)
			assert.JSONEq(t, fmt.Sprintf(`{"sessionId":"test-session","cwd":%q,"additionalDirectories":[%q],
				"mcpServers":[],"_meta":{"antigravity":{"systemPrompt":{"append":"continued\n"}}}}`, dir, extra), string(req.Params))
			if tc.name == "load" {
				first := peer.notify(`{"sessionId":"test-session","update":{"sessionUpdate":"user_message_chunk","content":{"type":"text","text":"earlier"}}}`)
				second := peer.notify(`{"sessionId":"test-session","update":{"sessionUpdate":"future_event","future":{"a":1}}}`)
				peer.reply(req, "{}")
				for _, raw := range []string{first, second} {
					event, err := c.Receive(ctx)
					require.NoError(t, err)
					require.NotNil(t, event.Update)
					assert.Equal(t, raw, string(event.Update.Raw))
				}
			} else {
				peer.reply(req, string(baseline["session/new"]))
			}
			got := await(t, ctx, pending)
			require.NoError(t, got.err)
			assert.Equal(t, testSession, got.result.SessionID)
		})
	}
}

func TestConcurrentPromptAndCancel(t *testing.T) {
	baseline := samples(t, "wire")
	c, peer, ctx := attachPeer(t, ConnectionOptions{})
	submitCtx, cancelSubmit := context.WithCancel(ctx)
	defer cancelSubmit()
	firstWritten, secondWritten := make(chan struct{}), make(chan struct{})
	first := async(func() (PromptResponse, error) {
		return c.Prompt(submitCtx, testSession, []ContentBlock{{Type: "text", Text: "start"}}, PromptOptions{
			OnSent: func() { close(firstWritten) },
		})
	})
	req1 := peer.read("session/prompt")
	assert.JSONEq(t, `{"sessionId":"test-session","prompt":[{"type":"text","text":"start"}]}`, string(req1.Params))
	await(t, ctx, firstWritten)
	cancelSubmit()
	second := async(func() (PromptResponse, error) {
		return c.Prompt(ctx, testSession, []ContentBlock{
			{Type: "text", Text: ""},
			{Type: "image", MIMEType: "image/png", Data: "YQ=="},
			{Type: "resource", Resource: json.RawMessage(`{"uri":"file:///example","text":"example"}`)},
			{Type: "resource_link", URI: "https://example.invalid/doc", Name: "doc", Title: "Example"},
		}, PromptOptions{OnSent: func() { close(secondWritten) }})
	})
	req2 := peer.read("session/prompt")
	assert.JSONEq(t, `{"sessionId":"test-session","prompt":[{"type":"text","text":""},
		{"type":"image","mimeType":"image/png","data":"YQ=="},{"type":"resource","resource":{"uri":"file:///example","text":"example"}},
		{"type":"resource_link","uri":"https://example.invalid/doc","name":"doc","title":"Example"}]}`, string(req2.Params))
	await(t, ctx, secondWritten)
	assert.NotEqual(t, string(req1.ID), string(req2.ID))
	raw := peer.reply(req2, string(baseline["session/prompt"]))
	got2 := await(t, ctx, second)
	require.NoError(t, got2.err)
	assert.True(t, got2.result.Sent)
	assert.Equal(t, "end_turn", got2.result.StopReason)
	assert.Equal(t, raw, string(got2.result.Raw))
	require.NotNil(t, got2.result.Usage)
	assert.Equal(t, uint64(21), got2.result.Usage.TotalTokens)
	require.NotNil(t, got2.result.Usage.CachedReadTokens)
	assert.Zero(t, *got2.result.Usage.CachedReadTokens)

	interrupt := async(func() (struct{}, error) { return struct{}{}, c.CancelSession(ctx, testSession) })
	req := peer.read("session/cancel")
	assert.Empty(t, req.ID)
	assert.JSONEq(t, `{"sessionId":"test-session"}`, string(req.Params))
	require.NoError(t, await(t, ctx, interrupt).err)
	peer.reply(req1, `{"stopReason":"cancelled"}`) //nolint:misspell // ACP spelling
	got1 := await(t, ctx, first)
	require.NoError(t, got1.err)
	assert.True(t, got1.result.Sent)
	assert.Equal(t, "cancelled", got1.result.StopReason) //nolint:misspell // ACP spelling

	third := async(func() (PromptResponse, error) {
		return c.Prompt(ctx, testSession, []ContentBlock{{Type: "text", Text: "next turn"}}, PromptOptions{})
	})
	peer.reply(peer.read("session/prompt"), `{"stopReason":"end_turn"}`)
	require.NoError(t, await(t, ctx, third).err)
}

func TestUnsupportedProtocolVersionClosesTheConnection(t *testing.T) {
	c, peer, ctx := attachPeer(t, ConnectionOptions{})
	pending := async(func() (InitializeResponse, error) { return c.Initialize(ctx, nil) })
	peer.reply(peer.read("initialize"), `{"protocolVersion":2}`)
	result := await(t, ctx, pending)
	require.ErrorIs(t, result.err, ErrProtocol)
	assert.Equal(t, 2, result.result.ProtocolVersion)
	await(t, ctx, c.Done())
	require.ErrorIs(t, c.Err(), ErrProtocol)
}
