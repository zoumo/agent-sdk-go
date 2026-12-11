package agentclaude_test

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
	agentclaude "github.com/zoumo/agent-sdk-go/agent/claude"
	"github.com/zoumo/agent-sdk-go/client/claude"
	"github.com/zoumo/agent-sdk-go/internal/testsupport/historytest"
	"github.com/zoumo/agent-sdk-go/mcp"
	"github.com/zoumo/agent-sdk-go/processenv"
)

const (
	dynamicReadSchema = `{"type":"object","properties":{"count":{"type":"integer"}}}`
	dynamicReadList   = `{"tools":[{"name":"read","description":"Read a value","inputSchema":` + dynamicReadSchema + `}]}`
)

func TestClaudeDynamicToolsOpenResumeAndReplay(t *testing.T) {
	for _, mode := range []string{"assigned", "claim", "resume", "replay"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			cwd := t.TempDir()
			config := agentclaude.Config{DisableContextSampling: true}
			if mode == "resume" || mode == "replay" {
				configDir := newResumeConfigDir(t)
				versionPeer := newClaudeResumePeer(t, claudeResumePeerScenario{CWD: cwd})
				config.CLIPath, config.Env = versionPeer.CLIPath, processenv.Complete(withClaudeConfigDir(versionPeer.Env, configDir))
				history := retainedRoot + "\n" +
					`{"type":"assistant","uuid":"old-call","parentUuid":"root","sessionId":"SID","message":{"id":"past","role":"assistant","content":[{"type":"tool_use","id":"past-call","name":"mcp__sdk_dynamic__read","input":{}}]}}` + "\n" +
					`{"type":"user","uuid":"old-result","parentUuid":"old-call","sessionId":"SID","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"past-call","content":"saved value"}]}}` + "\n"
				history = strings.NewReplacer("SID", claudeResumePeerSessionID, `"CWD"`, jsonString(t, cwd)).Replace(history)
				writeResumeSource(t, configDir, resumeProjectKey(t, cwd), claudeResumePeerSessionID, history)
			}

			peer := newDynamicToolsPeer(t, ctx)
			core := dynamicToolsCore(t, ctx, config, mode, peer)
			options := dynamicReadOptions(cwd, func(_ context.Context, raw json.RawMessage) (string, error) {
				peer.args <- string(raw)
				switch string(raw) {
				case `{"count":-1}`:
					panic("private handler panic")
				case "{}":
					return "retry with a count", errors.New("private implementation error")
				default:
					return "forty-two", nil
				}
			})
			open := attachDynamicTools(ctx, core, mode, options)
			peer.start(mode, cwd)
			session := finishDynamicAttachment(t, ctx, open)
			assert.True(t, session.Capabilities().Supports(agent.CapabilityToolDynamicTools))
			// A live tools/list after the caller changes its originals sees the opening snapshot.
			options.DynamicTools[0].Name = "other"
			options.DynamicTools[0].InputSchema[0] = '['
			options.DynamicTools[0].Handler = nil
			peer.mcp("list-again", "tools/list", "77", "")
			peer.expectMCP("list-again", "77", dynamicReadList)

			if mode == "replay" {
				stream, err := session.Events()
				require.NoError(t, err)
				var oldCallSeen bool
				_, err = historytest.Drain(ctx, stream, func(_ context.Context, event agent.Event) error {
					if event.Type() == agent.EventAgentToolCall {
						oldCallSeen = true
					}
					return nil
				})
				require.NoError(t, err)
				assert.True(t, oldCallSeen)
				assert.Empty(t, peer.args)
				runDynamicToolsTurn(t, ctx, session, stream, peer)
			} else {
				runDynamicToolsTurn(t, ctx, session, nil, peer)
			}
			require.NoError(t, session.Close(ctx))
		})
	}
}

func runDynamicToolsTurn(t *testing.T, ctx context.Context, session agent.Session, stream agent.EventStream, peer *dynamicToolsPeer) {
	t.Helper()
	input := make(chan error, 1)
	go func() {
		_, err := session.StartOrSteer(ctx, agent.Input{Content: []agent.ContentBlock{
			{Text: &agent.ContentBlockText{Text: "Read a value"}},
		}})
		input <- err
	}()
	peer.expectFrame("user")
	require.NoError(t, <-input)

	// A replayed native control and a JSON-RPC notification cannot execute a tool.
	peer.send(`{"type":"control_request","request_id":"replayed","isReplay":true,"request":{"subtype":"mcp_message","server_name":"sdk_dynamic","message":{"jsonrpc":"2.0","id":8,"method":"tools/call","params":{"name":"read"}}}}`)
	peer.send(`{"type":"control_request","request_id":"notify","request":{"subtype":"mcp_message","server_name":"sdk_dynamic","message":{"jsonrpc":"2.0","ID":8,"method":"tools/call","params":{"name":"read"}}}}`)
	peer.expectMCP("notify", "", `{}`)
	peer.send(`{"type":"control_request","request_id":"foreign","request":{"subtype":"mcp_message","server_name":"other","message":{"jsonrpc":"2.0","id":8,"method":"tools/call","params":{"name":"read"}}}}`)
	foreign := peer.expectFrame("control_response")
	assert.JSONEq(t, `{"subtype":"error","request_id":"foreign","error":"Unsupported control request subtype: mcp_message"}`, string(foreign.Response))
	peer.mcp("unknown", "tools/call", "9", `{"name":"missing","arguments":{}}`)
	peer.expectRPCError("unknown", "9", `{"code":-32602,"message":"Unknown tool"}`)
	peer.mcp("invalid", "tools/call", "10", `{"name":"read","arguments":null}`)
	peer.expectRPCError("invalid", "10", `{"code":-32602,"message":"Tool arguments must be a JSON object"}`)
	assert.Empty(t, peer.args)

	peer.mcp("read-panic", "tools/call", `"call<panic>"`, `{"name":"read","arguments":{"count":-1}}`)
	peer.expectMCP("read-panic", `"call<panic>"`, `{"content":[{"type":"text","text":"Tool execution failed."}],"isError":true}`)
	peer.mcp("read-failed", "tools/call", `"call<failure>"`, `{"name":"read"}`)
	peer.expectMCP("read-failed", `"call<failure>"`, `{"content":[{"type":"text","text":"retry with a count"}],"isError":true}`)
	peer.mcp("read-ok", "tools/call", "9007199254740993", `{"name":"read","arguments":{"count":9007199254740993}}`)
	peer.expectMCP("read-ok", "9007199254740993", `{"content":[{"type":"text","text":"forty-two"}],"isError":false}`)
	assert.Equal(t, `{"count":-1}`, <-peer.args)
	assert.Equal(t, "{}", <-peer.args)
	assert.Equal(t, `{"count":9007199254740993}`, <-peer.args)
	assert.Empty(t, peer.args)
	peer.send(`{"type":"assistant","session_id":%q,"message":{"id":"after-tool","content":[{"type":"text","text":"tool ran","apiBlockIndex":0}]}}`, session.ID())
	peer.send(`{"type":"result","session_id":%q,"subtype":"success","is_error":false,"result":"tool ran"}`, session.ID())
	peer.send(`{"type":"system","subtype":"session_state_changed","session_id":%q,"state":"idle"}`, session.ID())
	if stream == nil {
		var err error
		stream, err = session.Events()
		require.NoError(t, err)
	}
	var messageSeen bool
	for {
		event, err := stream.Next(ctx)
		require.NoError(t, err)
		switch payload := event.Payload.(type) {
		case agent.AgentMessage:
			messageSeen = true
			assert.Equal(t, "after-tool:0", event.ItemID)
		case agent.StateUpdatePayload:
			if payload.State != nil && *payload.State == agent.StateIdle {
				assert.True(t, messageSeen)
				return
			}
		}
	}
}

func TestClaudeDynamicToolsCancellationAndDuplicate(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	peer := newDynamicToolsPeer(t, ctx)
	core := dynamicToolsCore(t, ctx, agentclaude.Config{DisableContextSampling: true}, "claim", peer)
	started := make(chan struct{}, 3)
	stopped := make(chan error, 3)
	options := dynamicReadOptions(t.TempDir(), func(ctx context.Context, _ json.RawMessage) (string, error) {
		started <- struct{}{}
		<-ctx.Done()
		stopped <- context.Cause(ctx)
		return "late result", nil
	})
	open := attachDynamicTools(ctx, core, "claim", options)
	peer.initialize()
	claim := peer.expectControl("claim_session")
	peer.mcp("cancel-during-claim", "tools/call", "2", `{"name":"read"}`)
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	peer.send(`{"type":"control_cancel_request","request_id":"cancel-during-claim"}`)
	select {
	case cause := <-stopped:
		require.ErrorIs(t, cause, claude.ErrPermissionCancelled)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	// The ping must be the next reply. The canceled request's text was discarded.
	peer.mcp("ping", "ping", "3", "")
	peer.expectMCP("ping", "3", `{}`)
	peer.confirmClaim(claim, options.Cwd)
	peer.confirmPermissions()
	session := finishDynamicAttachment(t, ctx, open)
	peer.mcp("duplicate", "tools/call", "4", `{"name":"read"}`)
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	peer.mcp("duplicate", "tools/call", "4", `{"name":"read"}`)
	select {
	case cause := <-stopped:
		require.ErrorIs(t, cause, claude.ErrProtocol)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	select {
	case <-session.Done():
		require.Error(t, session.Err())
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	assert.Empty(t, started)
}

func TestClaudeDynamicToolsCloseAndSessionIsolation(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	left, right := newDynamicToolsPeer(t, ctx), newDynamicToolsPeer(t, ctx)
	leftCwd, rightCwd := t.TempDir(), t.TempDir()
	core := agentclaude.NewWithStream(agentclaude.Config{DisableContextSampling: true}, func(_ context.Context, o claude.SessionOptions) (agentclaude.TestStreamOpen, error) {
		if o.WorkDir == leftCwd {
			return agentclaude.TestStreamOpen{Transport: left.transport}, nil
		}
		return agentclaude.TestStreamOpen{Transport: right.transport}, nil
	})
	_, err := core.Start(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, core.Stop(context.Background())) })
	leftHandler := make(chan context.Context, 1)
	returnLate := make(chan struct{})
	returning := make(chan struct{})
	release := sync.OnceFunc(func() { close(returnLate) })
	defer release()
	leftOpen := attachDynamicTools(ctx, core, "assigned", dynamicReadOptions(leftCwd, func(ctx context.Context, _ json.RawMessage) (string, error) {
		leftHandler <- ctx
		<-returnLate
		close(returning)
		return "late", nil
	}))
	left.start("assigned", leftCwd)
	first := finishDynamicAttachment(t, ctx, leftOpen)
	rightOpen := attachDynamicTools(ctx, core, "assigned", dynamicReadOptions(rightCwd, func(context.Context, json.RawMessage) (string, error) {
		return "", errors.New("private")
	}))
	right.start("assigned", rightCwd)
	second := finishDynamicAttachment(t, ctx, rightOpen)

	left.mcp("call", "tools/call", "1", `{"name":"read"}`)
	var handlerCtx context.Context
	select {
	case handlerCtx = <-leftHandler:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	right.mcp("call", "tools/call", "1", `{"name":"read"}`)
	right.expectMCP("call", "1", `{"content":[{"type":"text","text":"Tool execution failed."}],"isError":true}`)
	require.NoError(t, first.Close(ctx))
	require.ErrorIs(t, context.Cause(handlerCtx), claude.ErrClosed)
	release()
	select {
	case <-returning:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	_, err = left.read.ReadBytes('\n')
	require.ErrorIs(t, err, io.EOF)
	require.NoError(t, second.Close(ctx))
}

func TestClaudeRejectsInvalidDynamicToolsAndConflictingMCPBeforeLaunch(t *testing.T) {
	ctx := t.Context()
	var launches atomic.Int32
	core := agentclaude.NewWithStream(agentclaude.Config{DisableContextSampling: true}, func(context.Context, claude.SessionOptions) (agentclaude.TestStreamOpen, error) {
		launches.Add(1)
		return agentclaude.TestStreamOpen{}, errors.New("unexpected launch")
	})
	_, err := core.Start(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, core.Stop(context.Background())) })
	options := dynamicReadOptions(t.TempDir(), func(context.Context, json.RawMessage) (string, error) { return "", nil })
	options.MCPServers = []mcp.Server{{Name: "sdk_dynamic", Transport: mcp.TransportStdio, Command: "fixture"}}
	_, err = core.Open(ctx, options)
	var classified *agent.Error
	require.ErrorAs(t, err, &classified)
	assert.Equal(t, agent.ErrorInvalidArgument, classified.Code)
	assert.Equal(t, agentclaude.ErrorReasonDynamicToolsServerConflict, classified.Reason)
	_, err = core.Resume(ctx, agent.ResumeOptions{SessionID: claudeResumePeerSessionID, OpenOptions: options})
	require.ErrorAs(t, err, &classified)
	assert.Equal(t, agent.ErrorInvalidArgument, classified.Code)
	assert.Equal(t, agentclaude.ErrorReasonDynamicToolsServerConflict, classified.Reason)
	options.DynamicTools[0].Handler = nil
	_, err = core.Open(ctx, options)
	require.ErrorAs(t, err, &classified)
	assert.Equal(t, agent.ErrorReasonDynamicToolInvalid, classified.Reason)
	assert.Zero(t, launches.Load())
}

func dynamicReadOptions(cwd string, handler func(context.Context, json.RawMessage) (string, error)) agent.OpenOptions {
	return agent.OpenOptions{Cwd: cwd, DynamicTools: []agent.DynamicTool{{
		Name: "read", Description: "Read a value", InputSchema: json.RawMessage(dynamicReadSchema), Handler: handler,
	}}}
}

type dynamicAttachment struct {
	session agent.Session
	err     error
}

func attachDynamicTools(ctx context.Context, core *agentclaude.Core, mode string, options agent.OpenOptions) <-chan dynamicAttachment {
	done := make(chan dynamicAttachment, 1)
	go func() {
		var attachment dynamicAttachment
		resume := agent.ResumeOptions{OpenOptions: options, SessionID: claudeResumePeerSessionID}
		switch mode {
		case "resume":
			attachment.session, attachment.err = core.Resume(ctx, resume)
		case "replay":
			attachment.session, attachment.err = core.ResumeWithReplay(ctx, resume)
		default:
			attachment.session, attachment.err = core.Open(ctx, options)
		}
		done <- attachment
	}()
	return done
}

func finishDynamicAttachment(t *testing.T, ctx context.Context, attachment <-chan dynamicAttachment) agent.Session {
	t.Helper()
	select {
	case result := <-attachment:
		require.NoError(t, result.err)
		t.Cleanup(func() { _ = result.session.Close(context.Background()) })
		return result.session
	case <-ctx.Done():
		t.Fatal(ctx.Err())
		return nil
	}
}

type dynamicToolsPeer struct {
	t         *testing.T
	read      *bufio.Reader
	write     io.Writer
	transport claude.StreamTransport
	args      chan string
}

func newDynamicToolsPeer(t *testing.T, ctx context.Context) *dynamicToolsPeer {
	t.Helper()
	sdkReader, peerWriter := io.Pipe()
	peerReader, sdkWriter := io.Pipe()
	// Close the peer's output when the SDK closes its input, to finish shutdown.
	stop := context.AfterFunc(ctx, func() {
		_ = peerReader.Close()
		_ = peerWriter.Close()
	})
	t.Cleanup(func() { _ = peerReader.Close(); _ = peerWriter.Close(); stop() })
	return &dynamicToolsPeer{
		t: t, read: bufio.NewReader(peerReader), write: peerWriter, args: make(chan string, 8),
		transport: claude.StreamTransport{Reader: sdkReader, Writer: closeWithPeerOutput{sdkWriter, peerWriter}},
	}
}

type closeWithPeerOutput struct {
	*io.PipeWriter
	peerOutput *io.PipeWriter
}

func (w closeWithPeerOutput) Close() error {
	return errors.Join(w.PipeWriter.Close(), w.peerOutput.Close())
}

func dynamicToolsCore(t *testing.T, ctx context.Context, config agentclaude.Config, mode string, peer *dynamicToolsPeer) *agentclaude.Core {
	t.Helper()
	core := agentclaude.NewWithStream(config, func(_ context.Context, o claude.SessionOptions) (agentclaude.TestStreamOpen, error) {
		assert.Equal(t, []string{"sdk_dynamic"}, o.SDKMCPServers)
		return agentclaude.TestStreamOpen{Transport: peer.transport}, nil
	})
	if mode == "claim" {
		agentclaude.SetSessionIDGeneratorForTest(core, nil)
	}
	caps, err := core.Start(ctx)
	require.NoError(t, err)
	assert.True(t, caps.Supports(agent.CapabilityToolDynamicTools))
	t.Cleanup(func() { assert.NoError(t, core.Stop(context.Background())) })
	return core
}

func (p *dynamicToolsPeer) start(mode, cwd string) {
	p.t.Helper()
	p.initialize()
	if mode == "claim" {
		p.confirmClaim(p.expectControl("claim_session"), cwd)
	}
	p.confirmPermissions()
	if mode == "resume" || mode == "replay" {
		status := p.expectControl("get_status")
		p.reply(status.RequestID, resumeStatusBody(claudeResumePeerSessionID, cwd))
	}
}

func (p *dynamicToolsPeer) initialize() {
	p.t.Helper()
	init := p.expectControl("initialize")
	var manifest struct {
		Servers    []string `json:"sdkMcpServers"`
		MCPServers map[string]struct {
			Type string `json:"type"`
			Name string `json:"name"`
		} `json:"mcpServers"`
		Manifests map[string]struct {
			ToolsListResult json.RawMessage `json:"toolsListResult"`
		} `json:"sdkMcpServerManifests"`
		ForwardSubagentText bool `json:"forwardSubagentText"`
	}
	require.NoError(p.t, json.Unmarshal(init.Request, &manifest))
	require.Equal(p.t, []string{"sdk_dynamic"}, manifest.Servers)
	require.Equal(p.t, map[string]struct {
		Type string `json:"type"`
		Name string `json:"name"`
	}{"sdk_dynamic": {Type: "sdk", Name: "sdk_dynamic"}}, manifest.MCPServers)
	assert.JSONEq(p.t, dynamicReadList, string(manifest.Manifests["sdk_dynamic"].ToolsListResult))
	assert.True(p.t, manifest.ForwardSubagentText)
	p.mcp("mcp-init", "initialize", "0", `{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"claude-code","version":"2.1.293"}}`)
	p.expectMCP("mcp-init", "0", `{"protocolVersion":"2025-11-25","capabilities":{"tools":{"listChanged":false}},"serverInfo":{"name":"sdk_dynamic","version":"1.0.0"}}`)
	p.mcp("initialized", "notifications/initialized", "", "")
	p.expectMCP("initialized", "", `{}`)
	p.mcp("list", "tools/list", "1", "")
	p.expectMCP("list", "1", dynamicReadList)
	p.reply(init.RequestID, `{"current_permission_mode":"bypassPermissions"}`)
}

func (p *dynamicToolsPeer) confirmClaim(frame dynamicPeerFrame, cwd string) {
	p.t.Helper()
	var claim struct {
		Servers []string `json:"sdk_mcp_servers"`
		Cwd     string   `json:"cwd"`
	}
	require.NoError(p.t, json.Unmarshal(frame.Request, &claim))
	require.Equal(p.t, []string{"sdk_dynamic"}, claim.Servers)
	require.Equal(p.t, cwd, claim.Cwd)
	p.reply(frame.RequestID, fmt.Sprintf(`{"status":"ok","cwd":%q,"session_id":%q}`, cwd, claudeResumePeerSessionID))
}

func (p *dynamicToolsPeer) confirmPermissions() {
	p.t.Helper()
	p.reply(p.expectControl("get_settings").RequestID, mockClaudeStartupSettings)
}

type dynamicPeerFrame struct {
	Type      string          `json:"type"`
	RequestID string          `json:"request_id"`
	Request   json.RawMessage `json:"request"`
	Response  json.RawMessage `json:"response"`
}

func (p *dynamicToolsPeer) expectControl(subtype string) dynamicPeerFrame {
	p.t.Helper()
	frame := p.expectFrame("control_request")
	var request struct{ Subtype string }
	require.NoError(p.t, json.Unmarshal(frame.Request, &request))
	require.Equal(p.t, subtype, request.Subtype)
	require.NotEmpty(p.t, frame.RequestID)
	return frame
}

func (p *dynamicToolsPeer) expectFrame(kind string) dynamicPeerFrame {
	p.t.Helper()
	raw, err := p.read.ReadBytes('\n')
	require.NoError(p.t, err)
	var frame dynamicPeerFrame
	require.NoError(p.t, json.Unmarshal(raw, &frame))
	require.Equal(p.t, kind, frame.Type, "%s", raw)
	return frame
}

func (p *dynamicToolsPeer) reply(id, payload string) {
	p.t.Helper()
	p.send(`{"type":"control_response","response":{"subtype":"success","request_id":%q,"response":%s}}`, id, payload)
}

func (p *dynamicToolsPeer) mcp(outerID, method, innerID, params string) {
	p.t.Helper()
	fields := ""
	if innerID != "" {
		fields += `,"id":` + innerID
	}
	if params != "" {
		fields += `,"params":` + params
	}
	p.send(`{"type":"control_request","request_id":%q,"request":{"subtype":"mcp_message","server_name":"sdk_dynamic","message":{"jsonrpc":"2.0","method":%q%s}}}`, outerID, method, fields)
}

func (p *dynamicToolsPeer) expectMCP(outerID, innerID, result string) {
	p.t.Helper()
	p.expectMCPReply(outerID, innerID, "result", result)
}

func (p *dynamicToolsPeer) expectRPCError(outerID, innerID, payload string) {
	p.t.Helper()
	p.expectMCPReply(outerID, innerID, "error", payload)
}

func (p *dynamicToolsPeer) expectMCPReply(outerID, innerID, field, value string) {
	p.t.Helper()
	frame := p.expectFrame("control_response")
	var response struct {
		Subtype   string `json:"subtype"`
		RequestID string `json:"request_id"`
		Response  struct {
			MCP map[string]json.RawMessage `json:"mcp_response"`
		} `json:"response"`
	}
	require.NoError(p.t, json.Unmarshal(frame.Response, &response))
	require.Equal(p.t, "success", response.Subtype)
	require.Equal(p.t, outerID, response.RequestID)
	assert.Equal(p.t, `"2.0"`, string(response.Response.MCP["jsonrpc"]))
	var gotID, wantID any
	if innerID != "" && innerID[0] == '"' {
		require.NoError(p.t, json.Unmarshal([]byte(innerID), &wantID))
		require.NoError(p.t, json.Unmarshal(response.Response.MCP["id"], &gotID))
		assert.Equal(p.t, wantID, gotID)
	} else {
		assert.Equal(p.t, innerID, string(response.Response.MCP["id"]))
	}
	assert.JSONEq(p.t, value, string(response.Response.MCP[field]))
}

func (p *dynamicToolsPeer) send(format string, args ...any) {
	p.t.Helper()
	_, err := fmt.Fprintf(p.write, format+"\n", args...)
	require.NoError(p.t, err)
}
