// Public API signatures and configuration, without opening a client.
package codex_test

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	codex "github.com/zoumo/agent-sdk-go/client/codex"
	"github.com/zoumo/agent-sdk-go/client/codex/types"
)

func TestUnixOptionsBeforeDial(t *testing.T) {
	for name, path := range map[string]string{
		"empty": "", "relative": "relative.sock", "abstract": "@abstract", "nul": "/bad\x00path",
	} {
		t.Run(name, func(t *testing.T) {
			client, err := codex.NewUnix(t.Context(), codex.UnixOptions{Path: path})
			assert.Nil(t, client)
			assert.ErrorContains(t, err, "absolute Unix socket path")
		})
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	client, err := codex.NewUnix(ctx, codex.UnixOptions{Path: "/cancelled.sock"})
	assert.Nil(t, client)
	assert.ErrorIs(t, err, context.Canceled)
}

func TestPublicAPIConfiguration(t *testing.T) {
	opts := codex.StdioOptions{Initialize: types.InitializeParams{
		ClientInfo: types.ClientInfo{Name: "publicconsumer", Version: "1"},
	}}
	params := types.ThreadStartParams{Ephemeral: types.Some(true)}
	_ = codex.Open
	_ = codex.SessionOptions{ChildDetailPolicy: codex.ChildDetailSuppress}
	_ = codex.SessionOptions{ChildDetailPolicy: codex.ChildDetailPreserve}
	_ = (*codex.Session).Submit
	_ = (*codex.Session).Receive
	_ = (*codex.Client).IsThreadArchived
	_ = (*codex.Client).SetThreadArchived
	_ = (*codex.Client).ThreadArchivedForResume
	_ = (*codex.Client).UnarchiveThreadForResume
	_ = (*codex.Session).Archive
	_ = (*codex.Session).Unarchive
	_ = codex.IncomingRequest.Answer

	_ = (*codex.Client).ListThreads
	_ = (*codex.Client).ReadThread
	_ = (*codex.Client).ListThreadTurns
	_ = (*codex.Client).ListThreadItems

	_ = types.Event{}
	assert.Equal(t, "github.com/zoumo/agent-sdk-go/client/codex/types", reflect.TypeOf(params).PkgPath())
	_, err := json.Marshal(params)
	require.NoError(t, err)
	assert.Equal(t, "publicconsumer", opts.Initialize.ClientInfo.Name)
}
