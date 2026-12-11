package codex

import (
	"context"
	"fmt"
	"io"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/client/codex/types"
	"github.com/zoumo/agent-sdk-go/client/internal/lineage"
)

func bindObserver(t testing.TB, c *Client, root string) *Session {
	t.Helper()
	graph, err := lineage.New[string](lineage.Limits{MaxNodes: 8, MaxRelations: 8, MaxDepth: 8})
	require.NoError(t, err)
	lifetime, cancel := context.WithCancel(t.Context())
	s := &Session{client: c, parents: graph, cancel: cancel, done: lifetime.Done(), maxMembers: 8, members: make(map[string]struct{})}
	require.NoError(t, c.ownership.bindLocked(s, root))
	t.Cleanup(func() { require.NoError(t, s.Abort()) })
	return s
}

func TestNotificationRoutingAcrossObservers(t *testing.T) {
	c := newClient(DefaultLimits())
	t.Cleanup(func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.quarantineTimer != nil {
			c.quarantineTimer.Stop()
		}
	})
	a := bindObserver(t, c, "root")
	b := bindObserver(t, c, "other")
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	send := func(raw string) {
		t.Helper()
		require.NoError(t, c.routeFrame([]byte(raw)))
	}
	next := func(s *Session) Received {
		t.Helper()
		v, err := s.Receive(ctx)
		require.NoError(t, err)
		return v
	}
	checkRaw := func(want string, raw []byte) {
		t.Helper()
		require.Equal(t, want, string(raw))
	}
	const early = `{"method":"future","params":{"threadId":"child"}}`
	const spawn = `{"method":"item/completed","params":{"threadId":"root","turnId":"t","completedAtMs":1,"item":{"type":"collabAgentToolCall","id":"spawn","tool":"spawnAgent","status":"completed","senderThreadId":"root","receiverThreadIds":["child"],"agentsStates":{}}}}`
	const request = `{"id":1,"method":"future/request","params":{"threadId":"child"}}`
	const resolved = `{"method":"serverRequest/resolved","params":{"threadId":"child","requestId":1}}`
	const start = `{"method":"thread/started","params":{"thread":{"id":"child","parentThreadId":"other"}}}`
	const ambiguous = `{"id":2,"method":"future/request","params":{"threadId":"child"}}`
	const delta = `{"method":"item/agentMessage/delta","params":{"threadId":"child","turnId":"t","itemId":"i","delta":"original"}}`
	const conflict = `{"method":"item/agentMessage/delta","params":{"threadId":"child","thread":{"id":"other"},"turnId":"t","itemId":"i","delta":"ambiguous"}}`
	for _, frame := range []string{early, spawn, request, resolved, start, ambiguous, delta, conflict} {
		send(frame)
	}

	// Drain the first observer only after the entire burst. Resolution must
	// apply even if nobody has read the request yet.
	checkRaw(spawn, next(a).Raw)
	require.Equal(t, "member-confirmed", next(a).Observation.Reason)
	require.Equal(t, "parent-confirmed", next(a).Observation.Reason)
	req := next(a)
	checkRaw(request, req.Raw)
	require.ErrorIs(t, req.Request.Handle().Err(), ErrRequestResolved)
	checkRaw(resolved, next(a).Raw)
	checkRaw(start, next(a).Raw)
	require.Equal(t, ReceivedObservation, next(a).Kind)
	first := next(a)
	checkRaw(delta, first.Raw)
	first.Raw[0] = '!'
	first.Params[0] = '!'
	first.Event.Data.(*types.AgentMessageDeltaNotification).Delta = "edited"

	require.Equal(t, "member-confirmed", next(b).Observation.Reason)
	checkRaw(start, next(b).Raw)
	require.Equal(t, "parent-confirmed", next(b).Observation.Reason)
	second := next(b)
	checkRaw(delta, second.Raw)
	require.Equal(t, byte('{'), second.Params[0])
	require.Equal(t, "original", second.Event.Data.(*types.AgentMessageDeltaNotification).Delta)
	var quarantined []string
	for _, r := range c.Unattributed().Records {
		quarantined = append(quarantined, string(r.Raw))
	}
	require.Equal(t, []string{early, ambiguous, conflict}, quarantined)

	require.NoError(t, a.Close())
	reopened := bindObserver(t, c, "root")
	send(delta)
	send(`{"method":"future","params":{"threadId":"root"}}`)
	checkRaw(delta, next(b).Raw)
	require.Equal(t, "root", next(reopened).Source.ThreadID)
	for _, s := range []*Session{a, b, reopened} {
		require.NoError(t, s.Close())
		_, err := s.Receive(ctx)
		require.ErrorIs(t, err, io.EOF)
	}
}

func BenchmarkNotificationRouting(b *testing.B) {
	for _, n := range []int{1, 4, 16, 32} {
		b.Run(fmt.Sprintf("sessions=%d", n), func(b *testing.B) {
			c := newClient(DefaultLimits())
			sessions := make([]*Session, n)
			for i := range sessions {
				sessions[i] = bindObserver(b, c, strconv.Itoa(i))
			}
			delta := []byte(`{"method":"item/agentMessage/delta","params":{"threadId":"0","turnId":"t","itemId":"i","delta":"` + strings.Repeat("d", 2048) + `"}}`)
			complete := []byte(`{"method":"item/completed","params":{"threadId":"0","turnId":"t","completedAtMs":1,"item":{"type":"commandExecution","command":"fixture","id":"i","cwd":"/tmp","processId":null,"status":"completed","commandActions":[],"aggregatedOutput":"` + strings.Repeat("r", 8192) + `","exitCode":0,"durationMs":1}}}`)
			for b.Loop() {
				for _, frame := range [][]byte{delta, delta, delta, delta, complete} {
					if err := c.routeFrame(frame); err != nil {
						b.Fatal(err)
					}
					value, err := sessions[0].Receive(b.Context())
					if err != nil || value.Event == nil || value.Event.DecodeError != nil {
						b.Fatal(err, value)
					}
				}
			}
		})
	}
}

func TestDecodedNotificationCannotCrossReopen(t *testing.T) {
	c := newClient(DefaultLimits())
	old := bindObserver(t, c, "root")
	generation := c.ownership.generation
	const method = "item/agentMessage/delta"
	params := []byte(`{"threadId":"root","turnId":"t","itemId":"i","delta":"old"}`)
	raw := []byte(`{"method":"item/agentMessage/delta","params":` + string(params) + `}`)
	event := decodeEvent(method, params)
	require.NoError(t, event.DecodeError)
	require.NoError(t, old.Close())
	current := bindObserver(t, c, "root")
	c.mu.Lock()
	c.publishSessionsLocked(method, params, raw, notificationIdentity(event), &event, generation)
	c.mu.Unlock()
	t.Cleanup(func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.quarantineTimer != nil {
			c.quarantineTimer.Stop()
		}
	})
	require.Equal(t, uint64(1), c.Unattributed().Received)
	require.NoError(t, current.Close())
	_, err := current.Receive(t.Context())
	require.ErrorIs(t, err, io.EOF)
}

func TestNotificationIdentityMatchesWire(t *testing.T) {
	for _, tc := range []struct{ name, method, params string }{
		{"escaped", "item/agentMessage/delta", `{"threadId":"a\ud834\udd1e","turnId":"t","itemId":"x","delta":"a"}`},
		{"malformed", "item/agentMessage/delta", `{"threadId":"a\ud834","turnId":"t","itemId":"x","delta":"a"}`},
		{"missing delta", "item/agentMessage/delta", `{"threadId":"a","turnId":"t","itemId":"x"}`},
		{"duplicate", "item/agentMessage/delta", `{"threadId":"a","threadId":"b","turnId":"t","itemId":"x","delta":"a"}`},
		{"future", "item/completed", `{"threadId":"a","turnId":"t","completedAtMs":1,"item":{"type":"future","id":"x"}}`},
		{"conflicting item", "item/completed", `{"threadId":"a","turnId":"t","itemId":"other","completedAtMs":1,"item":{"type":"commandExecution","id":"x","command":"ls","cwd":"/tmp","status":"completed","commandActions":[]}}`},
		{"command", "item/completed", `{"threadId":"a","turnId":"t","completedAtMs":1,"item":{"type":"commandExecution","id":"x","command":"ls","cwd":"/tmp","status":"completed","commandActions":[]}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			event := decodeEvent(tc.method, []byte(tc.params))
			require.Equal(t, treeIdentity([]byte(tc.params)), notificationIdentity(event))
		})
	}
}
