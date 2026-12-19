package e2e_test

import (
	"context"
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/client/opencode"
)

// TestLiveConversation expects an isolated OpenCode 2.6.4 serve with
// magpie/group/free-worker configured in the specified remote directory.
func TestLiveConversation(t *testing.T) {
	if os.Getenv("OPENCODE_LIVE") != "1" {
		t.Skip("requires isolated OpenCode serve")
	}
	dir := os.Getenv("OPENCODE_LIVE_DIR")
	password := os.Getenv("OPENCODE_LIVE_PASSWORD")
	require.NotEmpty(t, dir)
	require.NotEmpty(t, password)
	opts := opencode.ConnectOptions{URL: os.Getenv("OPENCODE_LIVE_URL"), MaxConnsPerHost: 1}
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	anon, err := opencode.New(opts)
	require.NoError(t, err)
	defer anon.Close()
	_, err = anon.Info(ctx)
	var status *opencode.HTTPError
	require.ErrorAs(t, err, &status)
	require.Equal(t, 401, status.StatusCode)
	opts.Password = password
	client, err := opencode.New(opts)
	require.NoError(t, err)
	defer client.Close()
	info, err := client.Info(ctx)
	require.NoError(t, err)
	require.Equal(t, "2.6.4", info.Version)
	stream, err := client.Subscribe(ctx)
	require.NoError(t, err)
	defer stream.Close()
	session, err := client.CreateSession(ctx, &opencode.SessionCreateRequest{
		Location: &opencode.LocationPublicRef{Directory: dir},
		Model:    &opencode.ModelRef{ProviderID: "magpie", ID: "group/free-worker"},
	})
	require.NoError(t, err)
	require.Equal(t, dir, session.Location.Directory)
	delivery := opencode.SessionInboxDeliverySteer
	receipt, err := client.Prompt(ctx, session.ID, &opencode.SessionPromptRequest{Text: "Reply exactly ALPHA. No tools.", Delivery: &delivery})
	require.NoError(t, err)
	require.Equal(t, delivery, receipt.Delivery)
	var output string
consume:
	for {
		e, err := stream.Recv()
		require.NoError(t, err)
		if e.Type == "session.text.delta" {
			var delta struct {
				SessionID string `json:"sessionID"`
				Delta     string `json:"delta"`
			}
			require.NoError(t, json.Unmarshal(e.Data, &delta))
			if delta.SessionID == session.ID {
				output += delta.Delta
			}
		}
		if e.Durable == nil || e.Durable.AggregateID != session.ID {
			continue
		}
		switch e.Type {
		case "session.execution.failed", "session.execution.interrupted":
			t.Fatal(e.Type)
		case "session.execution.succeeded":
			require.Contains(t, output, "ALPHA")
			break consume
		}
	}
	require.NoError(t, client.Close())
	observer, err := opencode.New(opts)
	require.NoError(t, err)
	defer observer.Close()
	saved, err := observer.GetSession(ctx, session.ID)
	require.NoError(t, err)
	require.Equal(t, dir, saved.Location.Directory)
}
