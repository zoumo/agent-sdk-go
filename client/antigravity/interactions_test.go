package antigravity

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPermissionRequests(t *testing.T) {
	fixtures := samples(t, "wire2")
	params := string(fixtures["session/request_permission"])
	c, peer, ctx := attachPeer(t, ConnectionOptions{})
	updateRaw := peer.notify(string(fixtures["tool_call_update"]))
	received, err := c.Receive(ctx)
	require.NoError(t, err)
	require.NotNil(t, received.Update)
	assert.Equal(t, updateRaw, string(received.Raw))
	assert.Equal(t, "tool_call_update", received.Update.Kind)
	assert.Equal(t, "run_command", received.Update.Name)
	assert.JSONEq(t, `{"CommandLine":"echo example","WaitMsBeforeAsync":1000,"toolSummary":"Sample tool"}`, string(received.Update.Args))
	assert.JSONEq(t, string(received.Update.Args), string(received.Update.RawInput))
	assert.JSONEq(t, `{"output":"example","exit_code":0}`, string(received.Update.RawOutput))

	for i, tc := range []struct {
		name   string
		answer func(*PermissionRequest) error
		want   string
	}{
		{"allow once", (*PermissionRequest).AllowOnce, `{"outcome":{"outcome":"selected","optionId":"allow"}}`},
		{"reject once", (*PermissionRequest).RejectOnce, `{"outcome":{"outcome":"selected","optionId":"deny"}}`},
		{"raw option", func(r *PermissionRequest) error { return r.Select("deny") }, `{"outcome":{"outcome":"selected","optionId":"deny"}}`},
		{"cancel", (*PermissionRequest).Cancel, `{"outcome":{"outcome":"cancelled"}}`}, //nolint:misspell // ACP spelling
	} {
		t.Run(tc.name, func(t *testing.T) {
			id := fmt.Sprintf(`"permission-%d"`, i)
			raw := peer.request(id, "session/request_permission", params)
			event, err := c.Receive(ctx)
			require.NoError(t, err)
			r := event.Permission
			require.NotNil(t, r)
			assert.Equal(t, raw, string(r.Raw))
			assert.Equal(t, testSession, r.SessionID)
			assert.Equal(t, "run_command", r.ToolCall.Name)
			assert.JSONEq(t, string(received.Update.Args), string(r.ToolCall.Args))
			require.Error(t, r.Select("invalid-option"))
			require.NoError(t, tc.answer(r))
			canceled, cancel := context.WithCancel(ctx)
			cancel()
			require.ErrorIs(t, r.WaitSent(canceled), context.Canceled)
			require.ErrorIs(t, r.Cancel(), ErrInteractionResolved)
			response := peer.read("")
			assert.Equal(t, id, string(response.ID))
			assert.JSONEq(t, tc.want, string(response.Result))
			require.NoError(t, r.WaitSent(ctx))
		})
	}
}

func TestIdenticalConcurrentPermissionsKeepTheirOriginalIDs(t *testing.T) {
	params := string(samples(t, "wire2")["session/request_permission"])
	c, peer, ctx := attachPeer(t, ConnectionOptions{})
	a := peer.request(`"a"`, "session/request_permission", params)
	b := peer.request(`"b"`, "session/request_permission", params)
	byRaw := make(map[string]*PermissionRequest)
	for range 2 {
		event, err := c.Receive(ctx)
		require.NoError(t, err)
		require.NotNil(t, event.Permission)
		byRaw[string(event.Raw)] = event.Permission
	}
	require.Contains(t, byRaw, a)
	require.Contains(t, byRaw, b)
	require.NoError(t, byRaw[b].AllowOnce())
	assert.Equal(t, `"b"`, string(peer.read("").ID))
	require.NoError(t, byRaw[a].RejectOnce())
	assert.Equal(t, `"a"`, string(peer.read("").ID))
}

func TestPeerCancelsPermission(t *testing.T) {
	params := string(samples(t, "wire2")["session/request_permission"])
	c, peer, ctx := attachPeer(t, ConnectionOptions{})
	peer.request("17", "session/request_permission", params)
	event, err := c.Receive(ctx)
	require.NoError(t, err)
	require.NotNil(t, event.Permission)
	peer.raw(`{"jsonrpc":"2.0","method":"$/cancel_request","params":{"requestId":17}}`)
	response := peer.read("")
	require.NotNil(t, response.Error)
	assert.Equal(t, -32800, response.Error.Code)
	require.ErrorIs(t, event.Permission.AllowOnce(), ErrInteractionResolved)
	require.ErrorIs(t, event.Permission.WaitSent(ctx), ErrInteractionResolved)
}

func TestElicitationForms(t *testing.T) {
	fixtures := samples(t, "ticket01-wire")
	for _, enabled := range []bool{true, false} {
		t.Run(fmt.Sprintf("enabled=%t", enabled), func(t *testing.T) {
			c, peer, ctx := attachPeer(t, ConnectionOptions{ElicitationForm: enabled})
			pending := async(func() (InitializeResponse, error) { return c.Initialize(ctx, nil) })
			req := peer.read("initialize")
			if enabled {
				assert.JSONEq(t, `{"protocolVersion":1,"clientCapabilities":{"elicitation":{"form":{}}}}`, string(req.Params))
			} else {
				assert.JSONEq(t, `{"protocolVersion":1}`, string(req.Params))
			}
			peer.reply(req, `{"protocolVersion":1}`)
			require.NoError(t, await(t, ctx, pending).err)

			raw := peer.notify(string(fixtures["tool_call"]))
			event, err := c.Receive(ctx)
			require.NoError(t, err)
			require.NotNil(t, event.Update)
			assert.Equal(t, raw, string(event.Update.Raw))
			assert.Equal(t, "ask_question", event.Update.Name)
			assert.JSONEq(t, `{"questions":[{"options":["Green","Red"],"question":"Choose one color"}]}`, string(event.Update.Args))

			raw = peer.request("19", "elicitation/create", string(fixtures["elicitation/create"]))
			if !enabled {
				resp := peer.read("")
				require.NotNil(t, resp.Error)
				assert.Equal(t, -32601, resp.Error.Code)
				sentinel := peer.notify(`{"sessionId":"test-session","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"fallback"}}}`)
				fallback, err := c.Receive(ctx)
				require.NoError(t, err)
				assert.Equal(t, sentinel, string(fallback.Raw))
				require.Nil(t, fallback.Elicitation)
				return
			}
			event, err = c.Receive(ctx)
			require.NoError(t, err)
			request := event.Elicitation
			require.NotNil(t, request)
			assert.Equal(t, raw, string(request.Raw))
			assert.Equal(t, testSession, request.SessionID)
			assert.Equal(t, "test-question", request.ToolCallID)
			assert.Contains(t, string(request.RequestedSchema), "q1_other")
			require.Error(t, request.Accept(map[string]any{"q1": struct{}{}}))
			require.NoError(t, request.Accept(map[string]any{"q1": "1", "q1_other": "free form"}))
			require.ErrorIs(t, request.Decline(), ErrInteractionResolved)
			response := peer.read("")
			assert.Equal(t, "19", string(response.ID))
			assert.JSONEq(t, `{"action":"accept","content":{"q1":"1","q1_other":"free form"}}`, string(response.Result))
			require.NoError(t, request.WaitSent(ctx))

			for _, tc := range []struct {
				action string
				answer func(*ElicitationRequest) error
			}{
				{"decline", (*ElicitationRequest).Decline},
				{"cancel", (*ElicitationRequest).Cancel},
			} {
				peer.request(fmt.Sprintf("%q", tc.action), "elicitation/create", string(fixtures["elicitation/create"]))
				event, err := c.Receive(ctx)
				require.NoError(t, err)
				require.NotNil(t, event.Elicitation)
				require.NoError(t, tc.answer(event.Elicitation))
				assert.JSONEq(t, fmt.Sprintf(`{"action":%q}`, tc.action), string(peer.read("").Result))
			}
		})
	}
}

func TestEofSettlesPromptAndPermission(t *testing.T) {
	c, peer, ctx := attachPeer(t, ConnectionOptions{})
	written := make(chan struct{})
	prompt := async(func() (PromptResponse, error) {
		return c.Prompt(ctx, testSession, []ContentBlock{{Type: "text", Text: "start"}}, PromptOptions{OnSent: func() { close(written) }})
	})
	peer.read("session/prompt")
	await(t, ctx, written)
	peer.request("1", "session/request_permission", string(samples(t, "wire2")["session/request_permission"]))
	event, err := c.Receive(ctx)
	require.NoError(t, err)
	require.NotNil(t, event.Permission)
	require.NoError(t, peer.conn.Close())
	await(t, ctx, c.Done())
	received := await(t, ctx, prompt)
	assert.True(t, received.result.Sent)
	require.ErrorIs(t, received.err, ErrDisconnected)
	require.ErrorIs(t, event.Permission.AllowOnce(), ErrInteractionResolved)
	require.ErrorIs(t, event.Permission.WaitSent(ctx), ErrDisconnected)
	_, err = c.Receive(context.Background())
	require.ErrorIs(t, err, ErrDisconnected)
}
