package opencode_test

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/client/opencode"
)

func TestNativeConfiguration(t *testing.T) {
	const dir = "/work/a + b&c"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		body, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		switch r.Method + " " + r.URL.Path {
		case "PATCH /api/session/s":
			assert.JSONEq(t, `{"permissions":[]}`, string(body))
		case "POST /api/session/s/permission":
			assert.JSONEq(t, `{"action":"probe","resources":["*"]}`, string(body))
			fmt.Fprint(w, `{"data":{"id":"p","effect":"deny"}}`)
			return
		case "GET /api/session/s/permission":
			fmt.Fprint(w, `{"data":[{"id":"p","sessionID":"other","action":"probe","resources":["*"]}]}`)
			return
		case "PUT /api/experimental/session/s/instructions/entries/sdk.extra":
			assert.JSONEq(t, `{"value":"one\ntwo"}`, string(body))
		case "GET /api/experimental/session/s/instructions/entries":
			fmt.Fprint(w, `{}`)
			return
		case "DELETE /api/experimental/session/s/instructions/entries/sdk.extra":
			assert.Empty(t, body)
		case "PUT /api/experimental/mcp/demo":
			assert.Equal(t, dir, r.URL.Query().Get("location[directory]"))
			assert.JSONEq(t, `{"config":{"type":"remote","url":"https://example.org","oauth":false}}`, string(body))
		case "GET /api/mcp":
			assert.Equal(t, dir, r.URL.Query().Get("location[directory]"))
			fmt.Fprint(w, `{"location":{"directory":"/another"},"data":[]}`)
			return
		case "DELETE /api/experimental/mcp/demo":
			assert.Equal(t, dir, r.URL.Query().Get("location[directory]"))
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	c := connect(t, opencode.ConnectOptions{URL: server.URL})
	ctx := t.Context()
	require.NoError(t, c.UpdateSession(ctx, "s", &opencode.SessionUpdateRequest{Permissions: &opencode.PermissionRuleset{}}))
	decision, err := c.CreatePermission(ctx, "s", &opencode.PermissionCreateRequest{Action: "probe", Resources: []string{"*"}})
	require.NoError(t, err)
	assert.EqualValues(t, "deny", decision.Effect)
	_, err = c.ListPermissions(ctx, "s")
	assert.ErrorIs(t, err, opencode.ErrProtocol)
	require.NoError(t, c.PutInstruction(ctx, "s", "sdk.extra", "one\ntwo"))
	_, err = c.ListInstructions(ctx, "s")
	assert.ErrorIs(t, err, opencode.ErrProtocol)
	require.NoError(t, c.RemoveInstruction(ctx, "s", "sdk.extra"))
	var cfg opencode.MCPConfig
	assert.ErrorIs(t, c.AddMCP(ctx, dir, "demo", &cfg), opencode.ErrRequest)
	var oauth opencode.MCPOAuth
	require.NoError(t, oauth.FromMcpRemoteConfigEncodedOauth1(false))
	require.NoError(t, cfg.FromMcpRemoteConfigEncoded(opencode.MCPRemoteConfig{Type: "remote", URL: "https://example.org", Oauth: &oauth}))
	require.NoError(t, c.AddMCP(ctx, dir, "demo", &cfg))
	_, err = c.ListMCP(ctx, dir)
	assert.ErrorIs(t, err, opencode.ErrProtocol)
	require.NoError(t, c.RemoveMCP(ctx, dir, "demo"))
	assert.ErrorIs(t, c.RemoveMCP(ctx, dir, "../demo"), opencode.ErrRequest)
	assert.ErrorIs(t, c.PutInstruction(ctx, "s", "../key", true), opencode.ErrRequest)
	assert.ErrorIs(t, c.RemoveInstruction(ctx, "../s", "key"), opencode.ErrRequest)
}
