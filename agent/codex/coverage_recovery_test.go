package agentcodex_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
	agentcodex "github.com/zoumo/agent-sdk-go/agent/codex"
)

const coverageTestThread = `{"id":"root-a","sessionId":"sess-1","cliVersion":"0.179.0","createdAt":10,"updatedAt":20,"cwd":"/synthetic","ephemeral":false,"modelProvider":"openai","preview":"","projectId":null,"source":"appServer","status":{"type":"idle"},"historyMode":"paginated","turns":[]}`

const coverageInternalAttempt = "00000000-0000-4000-8000-000000000074"

type coverageTestPeer struct {
	core    *agentcodex.Core
	conns   chan *websocket.Conn
	pages   []string
	resumes atomic.Int32
	writes  atomic.Int32
}

func coverageTestItem(id, text, clientID string) string {
	link := ""
	if clientID != "" {
		link = fmt.Sprintf(`,"clientId":%q`, clientID)
	}
	return fmt.Sprintf(`{"type":"userMessage","id":%q%s,"content":[{"type":"text","text":%q}]}`, id, link, text)
}

func coverageTestTurn(turn, itemID, text, clientID string) string {
	return fmt.Sprintf(`{"id":%q,"status":"completed","itemsView":"full","items":[%s]}`, turn, coverageTestItem(itemID, text, clientID))
}

func newCoverageTestPeer(t *testing.T, ctx context.Context, pages []string, buffered ...string) *coverageTestPeer {
	t.Helper()
	peer := &coverageTestPeer{conns: make(chan *websocket.Conn, 4), pages: pages}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer conn.CloseNow()
		sctx := r.Context()
		for {
			_, data, err := conn.Read(sctx)
			if err != nil {
				return
			}
			var frame struct {
				ID     json.RawMessage `json:"id"`
				Method string          `json:"method"`
				Params struct {
					ClientUserMessageID string                  `json:"clientUserMessageId"`
					Input               []struct{ Text string } `json:"input"`
				} `json:"params"`
			}
			if json.Unmarshal(data, &frame) != nil {
				return
			}
			var body string
			switch frame.Method {
			case "initialize":
				body = `"result":{"userAgent":"codex-cli 0.179.0","codexHome":"/synthetic/","platformFamily":"unix","platformOs":"linux"}`
			case "initialized":
				continue
			case "config/read":
				body = `"result":` + configuredCodexFeature
			case "thread/read":
				body = `"result":{"thread":` + coverageTestThread + `}`
			case "thread/resume":
				index := int(peer.resumes.Add(1)) - 1
				if index >= len(peer.pages) {
					return
				}
				if index == 0 {
					for _, notification := range buffered {
						if conn.Write(sctx, websocket.MessageText, []byte(notification)) != nil {
							return
						}
					}
				}
				body = `"result":{"thread":` + coverageTestThread + `,"initialTurnsPage":{"data":[` + peer.pages[index] +
					`],"nextCursor":null},"approvalPolicy":"never","approvalsReviewer":"user","cwd":"/synthetic","model":"gpt-5","modelProvider":"openai","sandbox":{"type":"dangerFullAccess"}}`
			case "thread/unsubscribe":
				body = `"result":{"status":"unsubscribed"}`
			case "turn/start":
				peer.writes.Add(1)
				if frame.Params.ClientUserMessageID != coverageInternalAttempt || len(frame.Params.Input) != 1 {
					return
				}
				// Echo before the receipt, deliberately omitting the outbound ID.
				echo := coverageNotification("T2", "u2", frame.Params.Input[0].Text, "")
				if conn.Write(sctx, websocket.MessageText, []byte(echo)) != nil {
					return
				}
				body = `"result":{"turn":{"id":"T2","status":"inProgress","items":[]}}`
			case "turn/steer", "thread/inject_items":
				peer.writes.Add(1)
				return
			default:
				return
			}
			if conn.Write(sctx, websocket.MessageText, []byte(fmt.Sprintf(`{"id":%s,%s}`, frame.ID, body))) != nil {
				return
			}
			if frame.Method == "thread/resume" {
				peer.conns <- conn
			}
		}
	}))
	t.Cleanup(server.Close)
	peer.core = agentcodex.New(agentcodex.Config{Connect: agentcodex.Endpoint("ws" + strings.TrimPrefix(server.URL, "http"))})
	_, err := peer.core.Start(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, peer.core.Stop(context.Background())) })
	return peer
}

func (p *coverageTestPeer) open(t *testing.T, ctx context.Context) (agent.RecoverableSession, agent.EventStream) {
	t.Helper()
	session, err := p.core.ResumeWithCoverage(ctx, agent.RecoveryOptions{
		ResumeOptions: agent.ResumeOptions{
			SessionID:   "root-a",
			OpenOptions: agent.OpenOptions{Cwd: "/synthetic", DisableNativeEvents: true},
		},
	})
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, session.Close(context.Background())) })
	stream, err := session.Events()
	require.NoError(t, err)
	return session, stream
}

func (p *coverageTestPeer) nextConn(t *testing.T, ctx context.Context) *websocket.Conn {
	t.Helper()
	select {
	case conn := <-p.conns:
		return conn
	case <-ctx.Done():
		t.Fatal(ctx.Err())
		return nil
	}
}

func coverageNotification(turn, itemID, text, clientID string) string {
	return fmt.Sprintf(`{"method":"item/completed","params":{"threadId":"root-a","turnId":%q,"completedAtMs":500,"item":%s}}`, turn, coverageTestItem(itemID, text, clientID))
}

func coveragePushUser(t *testing.T, ctx context.Context, conn *websocket.Conn, turn, itemID, text, clientID string) {
	t.Helper()
	frame := coverageNotification(turn, itemID, text, clientID)
	require.NoError(t, conn.Write(ctx, websocket.MessageText, []byte(frame)))
}

func coverageUserRow(t *testing.T, ctx context.Context, stream agent.EventStream, known agent.UserCorrelationState) (agent.Event, *agent.DialogueUser) {
	t.Helper()
	event := nextEvent(t, ctx, stream)
	require.Equal(t, agent.EventUserMessage, event.Type())
	row, err := agent.ProjectUser(agent.UserObservation{Event: &event}, known)
	require.NoError(t, err)
	require.NotNil(t, row)
	return event, row
}

func TestCodexCoverageReattachDelivery(t *testing.T) {
	for _, tc := range []struct {
		name     string
		keepOld  bool
		buffered []string
	}{
		{name: "retain T1", keepOld: true},
		{name: "drop T1"},
		{name: "T2 buffered between T1 duplicates", buffered: []string{
			coverageNotification("T1", "u1", "one", ""),
			coverageNotification("T2", "u2", "two", ""),
			coverageNotification("T1", "u1", "one", ""),
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			first := coverageTestTurn("T1", "u1", "one", "")
			page := coverageTestTurn("T3", "u3", "three", "") + "," + coverageTestTurn("T2", "u2", "two", "")
			if tc.keepOld {
				page += "," + first
			}
			peer := newCoverageTestPeer(t, ctx, []string{first, page}, tc.buffered...)
			session, stream := peer.open(t, ctx)
			require.Equal(t, agent.HistoryCoverageComplete, session.Coverage().Status)
			var delivered []string
			_, row := coverageUserRow(t, ctx, stream, nil)
			delivered = append(delivered, row.TurnID)
			assert.Equal(t, "T1", row.TurnID)

			conn := peer.nextConn(t, ctx)
			if len(tc.buffered) == 0 {
				coveragePushUser(t, ctx, conn, "T2", "u2", "two", "")
			}
			_, row = coverageUserRow(t, ctx, stream, nil)
			delivered = append(delivered, row.TurnID)
			assert.Equal(t, "T2", row.TurnID)
			require.NoError(t, conn.CloseNow())

			conn = peer.nextConn(t, ctx)
			coveragePushUser(t, ctx, conn, "T4", "u4", "barrier", "")
			for {
				_, row = coverageUserRow(t, ctx, stream, nil)
				delivered = append(delivered, row.TurnID)
				if row.TurnID == "T4" {
					break
				}
			}
			assert.Equal(t, []string{"T1", "T2", "T3", "T4"}, delivered)
			assert.EqualValues(t, 2, peer.resumes.Load())
			assert.Zero(t, peer.writes.Load())
		})
	}
}

func TestCodexAutomaticRecoveryDefaultDomain(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	first := coverageTestTurn("T1", "u1", "one", "")
	second := coverageTestTurn("T2", "u2", "two", "")
	peer := newCoverageTestPeer(t, ctx, []string{first, second + "," + first})
	session, stream := peer.open(t, ctx)
	require.Equal(t, agent.HistoryCoverageComplete, session.Coverage().Status)
	_, row := coverageUserRow(t, ctx, stream, nil)
	assert.Equal(t, "T1", row.TurnID)
	conn := peer.nextConn(t, ctx)
	require.NoError(t, conn.CloseNow())
	_ = peer.nextConn(t, ctx)
	event, row := coverageUserRow(t, ctx, stream, nil)
	assert.Equal(t, "T2", row.TurnID)
	assert.Equal(t, "/synthetic", event.Meta["nativeHome"])
	assert.Equal(t, "/synthetic", row.NativeDomain)
	assert.Equal(t, "native:/synthetic:root-a:main:T2:u2", row.Key)
	assert.EqualValues(t, 2, peer.resumes.Load())
	assert.Zero(t, peer.writes.Load())
}

func TestCodexCoverageInternalEchoAcrossReconnect(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	first := coverageTestTurn("T1", "u1", "one", "")
	second := coverageTestTurn("T2", "u2", "automated job", coverageInternalAttempt)
	peer := newCoverageTestPeer(t, ctx, []string{first, second})
	session, stream := peer.open(t, ctx)
	require.Equal(t, agent.HistoryCoverageComplete, session.Coverage().Status)
	_, initial := coverageUserRow(t, ctx, stream, nil)
	require.Equal(t, "T1", initial.TurnID)
	conn := peer.nextConn(t, ctx)

	var known agent.UserCorrelationMap
	req := agent.UserSubmitRequest{
		InputID: "job", AttemptID: coverageInternalAttempt, Purpose: agent.UserInputPurposeInternal,
		Original: textInput("automated job").Content,
	}
	pending := agent.UserCorrelationEntry{
		Key: "local:/synthetic:root-a:job", Root: session.ID(), Domain: "/synthetic", Source: agent.DialogueUserSourceLocal,
		InputID: req.InputID, AttemptID: req.AttemptID, Purpose: req.Purpose, Original: req.Original,
	}
	known.Record(pending)
	result, err := session.(agent.UserInputSubmitter).SubmitUserInput(ctx, req)
	require.NoError(t, err)
	require.Equal(t, agent.InputApplied, result.Receipt.Result)
	require.Equal(t, new(true), result.Receipt.Acceptance.Sent)
	require.Nil(t, result.Submitted)
	_, echo := coverageUserRow(t, ctx, stream, known)
	assert.Equal(t, "T2", echo.TurnID)
	assert.Equal(t, "automated job", echo.Content[0].Text.Text)
	assert.Equal(t, agent.DialogueUserKindUnverified, echo.Kind)
	assert.False(t, echo.CountsAsMainlineHuman())
	assert.Empty(t, echo.InputID)
	assert.Empty(t, echo.Link)
	assert.Empty(t, echo.AliasOf)
	stored, ok := known.ByAttempt(session.ID(), req.AttemptID)
	require.True(t, ok)
	assert.Equal(t, pending, stored)
	known.Record(agent.UserCorrelationEntry{Key: echo.Key, Root: echo.Root, Domain: echo.NativeDomain, Source: echo.Source})

	// Only the replacement attachment supplies the ID, at the same coordinate.
	require.NoError(t, conn.CloseNow())
	conn = peer.nextConn(t, ctx)
	coveragePushUser(t, ctx, conn, "T3", "end", "barrier", "")
	_, revision := coverageUserRow(t, ctx, stream, known)
	require.Equal(t, echo.Key, revision.Key)
	assert.Equal(t, "recovery", revision.Origin)
	assert.True(t, revision.Revision)
	assert.Equal(t, pending.Key, revision.AliasOf)
	assert.Equal(t, req.AttemptID, revision.Link)
	assert.Equal(t, agent.DialogueUserKindSynthetic, revision.Kind)
	assert.False(t, revision.CountsAsMainlineHuman())
	_, end := coverageUserRow(t, ctx, stream, known)
	assert.Equal(t, "end", end.NativeItemID)
	assert.EqualValues(t, 2, peer.resumes.Load())
	assert.EqualValues(t, 1, peer.writes.Load())
}

func TestCodexCoverageLateCorrelation(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	const (
		attempt  = "00000000-0000-4000-8000-000000000071"
		other    = "00000000-0000-4000-8000-000000000072"
		localKey = "local:/synthetic:root-a:intent"
	)
	peer := newCoverageTestPeer(t, ctx, []string{coverageTestTurn("T1", "u1", "one", "")})
	session, stream := peer.open(t, ctx)
	require.Equal(t, agent.HistoryCoverageComplete, session.Coverage().Status)
	_, initial := coverageUserRow(t, ctx, stream, nil)
	assert.Equal(t, agent.DialogueUserKindUnverified, initial.Kind)
	assert.False(t, initial.CountsAsMainlineHuman())
	assert.Equal(t, "native:/synthetic:root-a:main:T1:u1", initial.Key)

	var known agent.UserCorrelationMap
	original := textInput("original question").Content
	known.Record(agent.UserCorrelationEntry{
		Key: localKey, Root: "root-a", Domain: "/synthetic", InputID: "intent", AttemptID: attempt,
		Purpose: agent.UserInputPurposeUser, Original: original, Source: agent.DialogueUserSourceLocal,
	})
	conn := peer.nextConn(t, ctx)
	for _, notification := range []struct{ text, clientID string }{
		{"one", attempt},
		{"one", attempt},
		{"one", ""},
		{"one", attempt},
		{"two", ""},
		{"two", ""},
		{"two", attempt},
		{"two", ""},
		{"two", other},
		{"two", other},
	} {
		coveragePushUser(t, ctx, conn, "T1", "u1", notification.text, notification.clientID)
	}
	coveragePushUser(t, ctx, conn, "T1", "barrier", "end", "")

	// Compare the observed evidence before using the verified local original.
	for i, want := range []struct{ text, clientID string }{{"one", attempt}, {"two", ""}, {"two", attempt}} {
		event, row := coverageUserRow(t, ctx, stream, known)
		assert.Equal(t, want.text, event.Payload.(agent.UserMessage).Content[0].Text.Text)
		clientID, _ := eventCodexMeta(t, event)["clientId"].(string)
		assert.Equal(t, want.clientID, clientID)
		assert.Equal(t, initial.Key, row.Key)
		assert.Equal(t, attempt, row.Link)
		assert.Equal(t, "intent", row.InputID)
		assert.True(t, row.Revision)
		assert.True(t, row.CountsAsMainlineHuman())
		assert.Equal(t, original, row.Content)
		if i == 0 {
			require.Equal(t, localKey, row.AliasOf)
			entry, ok := known.ByAttempt(row.Root, row.Link)
			require.True(t, ok)
			entry.LinkedNativeKey = row.Key
			known.Record(entry)
		}
	}
	_, conflict := coverageUserRow(t, ctx, stream, known)
	assert.Equal(t, other, conflict.Link)
	assert.True(t, conflict.Conflict)
	assert.False(t, conflict.CountsAsMainlineHuman())
	assert.Empty(t, conflict.AliasOf)
	_, end := coverageUserRow(t, ctx, stream, known)
	assert.Equal(t, "barrier", end.NativeItemID)
	assert.Equal(t, agent.DialogueUserKindUnverified, end.Kind)
	assert.Zero(t, peer.writes.Load())
}
