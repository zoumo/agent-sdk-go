package e2e_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/client/opencode"
)

func TestLiveChildInteractions(t *testing.T) {
	ctx, dir, client, core := liveServer(t)
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	opts := agent.OpenOptions{Cwd: dir, DisableNativeEvents: true}
	root, err := core.Open(ctx, opts)
	require.NoError(t, err)
	t.Cleanup(func() { _ = root.Close(context.Background()) })
	parent := root.ID()
	next := func(s agent.Session) agent.InteractionRequestedPayload {
		t.Helper()
		stream, err := s.Events()
		require.NoError(t, err)
		e, err := stream.Next(ctx)
		require.NoError(t, err)
		require.Equal(t, parent, e.SessionID)
		require.Equal(t, agent.EventInteractionRequested, e.Type())
		require.Equal(t, agent.StateIdle, s.Status().State)
		return e.Payload.(agent.InteractionRequestedPayload)
	}
	child, err := client.CreateSession(ctx, &opencode.SessionCreateRequest{ParentID: &parent})
	require.NoError(t, err)
	require.Equal(t, &parent, child.ParentID)
	var form opencode.FormCreateRequest
	require.NoError(t, json.Unmarshal([]byte(`{"title":"Child","fields":[{"key":"q","type":"string","required":true}]}`), &form))
	_, err = client.CreateForm(ctx, child.ID, &form)
	require.NoError(t, err)
	old := next(root)
	require.NoError(t, root.Close(ctx))
	resumed, err := core.Resume(ctx, agent.ResumeOptions{SessionID: parent, OpenOptions: opts})
	require.NoError(t, err)
	t.Cleanup(func() { _ = resumed.Close(context.Background()) })
	fresh := next(resumed)
	require.NotEqual(t, old.Interaction, fresh.Interaction)
	answer := agent.FormAnswer{Outcome: agent.FormAccept, Content: map[string]any{"q": "ok"}}
	_, err = resumed.Answer(ctx, old.Interaction, answer)
	require.Error(t, err)
	_, err = resumed.Answer(ctx, fresh.Interaction, answer)
	require.NoError(t, err)
	forms, err := client.ListForms(ctx, child.ID)
	require.NoError(t, err)
	require.Empty(t, forms)
}
