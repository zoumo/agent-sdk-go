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
	ct "github.com/zoumo/agent-sdk-go/client/codex/types"
)

func TestCodexZeroSubmitSharedRootWebSocket(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	var outboundWrites atomic.Int32
	ready := make(chan *websocket.Conn, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer conn.CloseNow()
		for {
			_, data, err := conn.Read(ctx)
			if err != nil {
				return
			}
			var frame struct {
				ID     json.RawMessage `json:"id"`
				Method string          `json:"method"`
			}
			if json.Unmarshal(data, &frame) != nil {
				return
			}
			var result string
			switch frame.Method {
			case "initialize":
				result = `{"userAgent":"codex-cli 0.179.0","codexHome":"/synthetic","platformFamily":"unix","platformOs":"linux"}`
			case "initialized":
				continue
			case "config/read":
				result = configuredCodexFeature
			case "thread/start":
				result = codexThreadStartResult("root-a")
				_ = conn.Write(ctx, websocket.MessageText, []byte(fmt.Sprintf(`{"id":%s,"result":%s}`, frame.ID, result)))
				ready <- conn
				continue
			case "turn/start", "turn/steer", "thread/inject_items":
				outboundWrites.Add(1)
				return
			case "thread/unsubscribe":
				result = `{"status":"unsubscribed"}`
			default:
				return
			}
			_ = conn.Write(ctx, websocket.MessageText, []byte(fmt.Sprintf(`{"id":%s,"result":%s}`, frame.ID, result)))
		}
	}))
	defer server.Close()

	core := agentcodex.New(agentcodex.Config{Connect: agentcodex.Endpoint("ws" + strings.TrimPrefix(server.URL, "http"))})
	_, err := core.Start(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, core.Stop(context.Background())) })

	session, err := core.Open(ctx, agent.OpenOptions{Cwd: "/synthetic", DisableNativeEvents: true})
	require.NoError(t, err)
	defer func() { assert.NoError(t, session.Close(context.Background())) }()
	stream, err := session.Events()
	require.NoError(t, err)

	reporter, ok := session.(agent.UserCapabilityReporter)
	require.True(t, ok)
	caps := reporter.UserCapabilities(agent.UserInputOperationSubmit)
	assert.Equal(t, agent.UserCapabilitySupported, caps.Echo.Status)
	assert.Equal(t, agent.UserCapabilitySupported, caps.External.Status)
	assert.Equal(t, agent.UserCapabilitySupported, caps.Correlation.Status)

	conn := <-ready
	frames := []string{
		`{"method":"item/completed","params":{"threadId":"wrong-root","turnId":"ext","completedAtMs":100,"item":{"type":"userMessage","id":"u0","content":[{"type":"text","text":"same"}]}}}`,
		`{"method":"item/completed","params":{"threadId":"root-a","turnId":"ext","completedAtMs":101,"item":{"type":"userMessage","id":"u1","clientId":"00000000-0000-4000-8000-000000000041","content":[{"type":"text","text":"same"}]}}}`,
		`{"method":"item/completed","params":{"threadId":"root-a","turnId":"ext","completedAtMs":101,"item":{"type":"userMessage","id":"u1","clientId":"00000000-0000-4000-8000-000000000041","content":[{"type":"text","text":"same"}]}}}`,
		`{"method":"item/completed","params":{"threadId":"root-a","turnId":"ext","completedAtMs":102,"item":{"type":"userMessage","id":"u2","clientId":"00000000-0000-4000-8000-000000000042","content":[{"type":"text","text":"same"}]}}}`,
	}
	for _, f := range frames {
		require.NoError(t, conn.Write(ctx, websocket.MessageText, []byte(f)))
	}

	var known agent.UserCorrelationMap
	distinct := make(map[string]*agent.DialogueUser)
	// Two external observations survive duplicate suppression and root filtering.
	// Neither their text nor the other client's identifiers prove authorship.
	for range 2 {
		ev := nextEvent(t, ctx, stream)
		assert.Nil(t, ev.Native)
		assert.Equal(t, agent.EventUserMessage, ev.Type())
		row, projErr := agent.ProjectUser(agent.UserObservation{Event: &ev}, known)
		require.NoError(t, projErr)
		require.NotNil(t, row)
		assert.Equal(t, agent.DialogueUserSourceNative, row.Source)
		assert.Equal(t, "same", row.Content[0].Text.Text)
		assert.Equal(t, "unknown", row.Author)
		assert.Equal(t, agent.DialogueUserKindUnverified, row.Kind)
		assert.False(t, row.CountsAsMainlineHuman())
		assert.Empty(t, row.AliasOf)
		assert.Empty(t, row.InputID)
		distinct[row.Key] = row
		known.Record(agent.UserCorrelationEntry{Key: row.Key, Root: row.Root, Domain: row.NativeDomain, Source: row.Source})
	}
	assert.Len(t, distinct, 2)
	assert.Equal(t, int32(0), outboundWrites.Load())

	links := make(map[string]string)
	for _, row := range distinct {
		links[row.NativeItemID] = row.Link
	}
	assert.Equal(t, map[string]string{
		"u1": "00000000-0000-4000-8000-000000000041",
		"u2": "00000000-0000-4000-8000-000000000042",
	}, links)
}

func TestCodexOptOutIsObservationGapAndSubmitForwardsClientID(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	gotClientID := make(chan string, 1)
	gotText := make(chan string, 1)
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
					ClientUserMessageID string `json:"clientUserMessageId"`
					Input               []struct {
						Text string `json:"text"`
					} `json:"input"`
				} `json:"params"`
			}
			if json.Unmarshal(data, &frame) != nil {
				return
			}
			var result string
			switch frame.Method {
			case "initialize":
				result = `{"userAgent":"codex-cli 0.179.0","codexHome":"/synthetic","platformFamily":"unix","platformOs":"linux"}`
			case "initialized":
				continue
			case "config/read":
				result = configuredCodexFeature
			case "thread/start":
				result = codexThreadStartResult("root-a")
			case "turn/start":
				gotClientID <- frame.Params.ClientUserMessageID
				if len(frame.Params.Input) > 0 {
					gotText <- frame.Params.Input[0].Text
				}
				result = `{"turn":{"id":"turn-1","items":[],"status":"inProgress"}}`
			case "thread/unsubscribe":
				result = `{"status":"unsubscribed"}`
			default:
				return
			}
			_ = conn.Write(sctx, websocket.MessageText, []byte(fmt.Sprintf(`{"id":%s,"result":%s}`, frame.ID, result)))
		}
	}))
	defer server.Close()

	// Opting out of item/completed is an observation gap (unknown), never unsupported.
	core := agentcodex.New(agentcodex.Config{
		Connect: agentcodex.Endpoint("ws" + strings.TrimPrefix(server.URL, "http")),
		Initialize: ct.InitializeParams{
			Capabilities: ct.Some(ct.InitializeCapabilities{
				OptOutNotificationMethods: ct.Some([]string{"item/completed"}),
			}),
		},
	})
	_, err := core.Start(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, core.Stop(context.Background())) })

	session, err := core.Open(ctx, agent.OpenOptions{Cwd: "/synthetic", DisableNativeEvents: true})
	require.NoError(t, err)
	defer func() { assert.NoError(t, session.Close(context.Background())) }()

	caps := session.(agent.UserCapabilityReporter).UserCapabilities(agent.UserInputOperationSubmit)
	assert.Equal(t, agent.UserCapabilityUnknown, caps.Echo.Status)
	assert.Equal(t, agent.UserCapabilityUnknown, caps.External.Status)

	submitter := session.(agent.UserInputSubmitter)
	res, err := submitter.SubmitUserInput(ctx, agent.UserSubmitRequest{
		InputID:   "q2",
		AttemptID: "00000000-0000-4000-8000-000000000022",
		Purpose:   agent.UserInputPurposeUser,
		Original:  []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: "final question"}}},
		Prefix:    "history prefix\n",
	})
	require.NoError(t, err)
	assert.Equal(t, agent.InputApplied, res.Receipt.Result)
	assert.Nil(t, res.Submitted) // Codex never synthesizes local input.submitted.
	assert.Equal(t, "00000000-0000-4000-8000-000000000022", <-gotClientID)
	assert.Equal(t, "history prefix\nfinal question", <-gotText)
}

func TestCodexResumeWithCoverageScenarios(t *testing.T) {
	threadJSON := func(mode, status, turns string) string {
		modeField := ""
		if mode != "" {
			modeField = fmt.Sprintf(`,"historyMode":%q`, mode)
		}
		return fmt.Sprintf(`{"id":"root-a","sessionId":"sess-1","cliVersion":"0.179.0","createdAt":10,"updatedAt":20,"cwd":"/synthetic","ephemeral":false,"modelProvider":"openai","preview":"","projectId":null,"source":"appServer","status":{"type":%q}%s,"turns":[%s]}`,
			status, modeField, turns)
	}
	resumeResult := func(thread, initialPage string) string {
		pageField := ""
		if initialPage != "" {
			pageField = `,"initialTurnsPage":` + initialPage
		}
		return fmt.Sprintf(`{"thread":%s%s,"approvalPolicy":"never","approvalsReviewer":"user","cwd":"/synthetic","model":"gpt-5","modelProvider":"openai","sandbox":{"type":"dangerFullAccess"}}`, thread, pageField)
	}
	turnItem := func(id, text, clientID string) string {
		cid := ""
		if clientID != "" {
			cid = fmt.Sprintf(`,"clientId":%q`, clientID)
		}
		return fmt.Sprintf(`{"type":"userMessage","id":%q%s,"content":[{"type":"text","text":%q}]}`, id, cid, text)
	}

	itemAnchor := &agent.HistoryCoverageAnchor{SourceDomain: "/synthetic", SessionID: "root-a", HistoryMode: "paginated", TurnID: "T1", ItemID: "u1"}
	tests := []struct {
		name            string
		mode            string
		anchor          *agent.HistoryCoverageAnchor
		initialPage     func(conn *websocket.Conn) string
		turnsList       func(cursor string) string
		finalRead       func() string
		wantStatus      agent.HistoryCoverageStatus
		wantGapReason   string
		wantRebuilt     bool
		wantNextTurn    string
		wantNextAnchor  *agent.HistoryCoverageAnchor
		wantUserContent []string
	}{
		{
			name: "full rebuild saves turn and item",
			mode: "paginated",
			initialPage: func(*websocket.Conn) string {
				return fmt.Sprintf(`{"data":[{"id":"T1","status":"completed","itemsView":"full","items":[%s]}],"nextCursor":null}`, turnItem("u1", "first", ""))
			},
			wantStatus:      agent.HistoryCoverageComplete,
			wantRebuilt:     true,
			wantNextTurn:    itemAnchor.TurnID,
			wantNextAnchor:  itemAnchor,
			wantUserContent: []string{"first"},
		},
		{
			name:   "saved turn is empty",
			mode:   "paginated",
			anchor: itemAnchor,
			initialPage: func(*websocket.Conn) string {
				return fmt.Sprintf(`{"data":[{"id":"T2","status":"completed","itemsView":"full","items":[%s]},{"id":"T1","status":"completed","itemsView":"full","items":[]}],"nextCursor":null}`, turnItem("u2", "second", ""))
			},
			wantStatus:    agent.HistoryCoverageGap,
			wantGapReason: "anchor_item_lost",
		},
		{
			name:   "item in another turn cannot cover saved turn",
			mode:   "paginated",
			anchor: itemAnchor,
			initialPage: func(*websocket.Conn) string {
				return fmt.Sprintf(`{"data":[{"id":"T2","status":"completed","itemsView":"full","items":[%s]}],"nextCursor":"p2"}`, turnItem("u1", "first", ""))
			},
			turnsList: func(string) string {
				return fmt.Sprintf(`"result":{"data":[{"id":"T1","status":"completed","itemsView":"full","items":[%s]}],"nextCursor":null}`, turnItem("other", "first", ""))
			},
			wantStatus:    agent.HistoryCoverageGap,
			wantGapReason: "anchor_item_lost",
		},
		{
			name:   "saved item revised before another item and live overlap",
			mode:   "paginated",
			anchor: itemAnchor,
			initialPage: func(conn *websocket.Conn) string {
				for _, text := range []string{"second", "edited"} {
					frame := fmt.Sprintf(`{"method":"item/completed","params":{"threadId":"root-a","turnId":"T2","completedAtMs":500,"item":%s}}`, turnItem("u2", text, ""))
					if err := conn.Write(t.Context(), websocket.MessageText, []byte(frame)); err != nil {
						return ""
					}
				}
				return fmt.Sprintf(`{"data":[{"id":"T2","status":"completed","itemsView":"full","items":[%s]}],"nextCursor":"p2"}`, turnItem("u2", "second", ""))
			},
			turnsList: func(string) string {
				return fmt.Sprintf(`"result":{"data":[{"id":"T1","status":"completed","itemsView":"full","items":[%s,%s]}],"nextCursor":"older"}`, turnItem("u1", "revised", ""), turnItem("extra", "appended", ""))
			},
			wantStatus:      agent.HistoryCoverageComplete,
			wantNextTurn:    "T2",
			wantNextAnchor:  &agent.HistoryCoverageAnchor{SourceDomain: "/synthetic", SessionID: "root-a", HistoryMode: "paginated", TurnID: "T2", ItemID: "u2"},
			wantUserContent: []string{"revised", "appended", "second", "edited"},
		},
		{
			name:   "anchor found with revision and overlap",
			mode:   "paginated",
			anchor: &agent.HistoryCoverageAnchor{SourceDomain: "/synthetic", SessionID: "root-a", HistoryMode: "paginated", TurnID: "T1"},
			initialPage: func(conn *websocket.Conn) string {
				// Push a live event BEFORE returning thread/resume to prove buffering.
				_ = conn.Write(context.Background(), websocket.MessageText, []byte(`{"method":"item/completed","params":{"threadId":"root-a","turnId":"T2","completedAtMs":500,"item":{"type":"userMessage","id":"u2","content":[{"type":"text","text":"turn2-msg"}]}}}`))
				return fmt.Sprintf(`{"data":[{"id":"T2","status":"completed","itemsView":"full","items":[%s]}],"nextCursor":"p2"}`, turnItem("u2", "turn2-msg", "c2"))
			},
			turnsList: func(cursor string) string {
				if cursor == "p2" {
					return fmt.Sprintf(`"result":{"data":[{"id":"T1","status":"completed","itemsView":"full","items":[%s]}],"nextCursor":null}`, turnItem("u1", "turn1-revised", ""))
				}
				return `"error":{"code":-32000,"message":"unexpected cursor"}`
			},
			wantStatus:      agent.HistoryCoverageComplete,
			wantNextTurn:    "T2",
			wantUserContent: []string{"turn1-revised", "turn2-msg"},
		},
		{
			name:   "no anchor full rebuild",
			mode:   "paginated",
			anchor: nil,
			initialPage: func(*websocket.Conn) string {
				return fmt.Sprintf(`{"data":[{"id":"T2","status":"completed","itemsView":"full","items":[%s]}],"nextCursor":"p2"}`, turnItem("u2", "second", ""))
			},
			turnsList: func(string) string {
				return fmt.Sprintf(`"result":{"data":[{"id":"T1","status":"completed","itemsView":"full","items":[%s]}],"nextCursor":null}`, turnItem("u1", "first", ""))
			},
			wantStatus:      agent.HistoryCoverageComplete,
			wantRebuilt:     true,
			wantNextTurn:    "T2",
			wantUserContent: []string{"first", "second"},
		},
		{
			name:   "anchor lost",
			mode:   "paginated",
			anchor: &agent.HistoryCoverageAnchor{SessionID: "root-a", TurnID: "T-missing"},
			initialPage: func(*websocket.Conn) string {
				return `{"data":[{"id":"T2","status":"completed","itemsView":"full","items":[]}],"nextCursor":null}`
			},
			wantStatus:    agent.HistoryCoverageGap,
			wantGapReason: "anchor_lost",
		},
		{
			name:   "missing page error",
			mode:   "paginated",
			anchor: &agent.HistoryCoverageAnchor{SessionID: "root-a", TurnID: "T1"},
			initialPage: func(*websocket.Conn) string {
				return `{"data":[{"id":"T2","status":"completed","itemsView":"full","items":[]}],"nextCursor":"p2"}`
			},
			turnsList: func(string) string {
				return `"error":{"code":-32000,"message":"page missing"}`
			},
			wantStatus:    agent.HistoryCoverageGap,
			wantGapReason: "page_read_failed",
		},
		{
			name: "initial page without itemsView",
			mode: "paginated",
			initialPage: func(*websocket.Conn) string {
				return fmt.Sprintf(`{"data":[{"id":"T1","status":"completed","items":[%s]}],"nextCursor":null}`, turnItem("u1", "first", ""))
			},
			wantStatus:    agent.HistoryCoverageGap,
			wantGapReason: "incomplete_item_view",
		},
		{
			name:   "anchor page without itemsView",
			mode:   "paginated",
			anchor: itemAnchor,
			initialPage: func(*websocket.Conn) string {
				return `{"data":[{"id":"T2","status":"completed","itemsView":"full","items":[]}],"nextCursor":"p2"}`
			},
			turnsList: func(string) string {
				return fmt.Sprintf(`"result":{"data":[{"id":"T1","status":"completed","items":[%s]}],"nextCursor":null}`, turnItem("u1", "first", ""))
			},
			wantStatus:    agent.HistoryCoverageGap,
			wantGapReason: "incomplete_item_view",
		},
		{
			name:   "saved history mode cannot be verified",
			anchor: itemAnchor,
			initialPage: func(*websocket.Conn) string {
				return fmt.Sprintf(`{"data":[{"id":"T1","status":"completed","itemsView":"full","items":[%s]}],"nextCursor":null}`, turnItem("u1", "first", ""))
			},
			wantStatus:    agent.HistoryCoverageGap,
			wantGapReason: "history_mode_unverified",
		},
		{
			name: "idle thread conflicts with inProgress tail",
			mode: "paginated",
			initialPage: func(*websocket.Conn) string {
				return fmt.Sprintf(`{"data":[{"id":"T1","status":"inProgress","itemsView":"full","items":[%s]}],"nextCursor":null}`, turnItem("u1", "first", ""))
			},
			wantStatus:    agent.HistoryCoverageGap,
			wantGapReason: "turn_status_conflict",
		},
		{
			name:   "legacy full reads without itemsView and turn-only anchor",
			mode:   "legacy",
			anchor: &agent.HistoryCoverageAnchor{SessionID: "root-a", TurnID: "T1"},
			finalRead: func() string {
				turn := fmt.Sprintf(`{"id":"T1","status":"completed","items":[%s]}`, turnItem("u1", "first", ""))
				return fmt.Sprintf(`{"thread":%s}`, threadJSON("legacy", "idle", turn))
			},
			wantStatus:      agent.HistoryCoverageComplete,
			wantNextTurn:    "T1",
			wantNextAnchor:  &agent.HistoryCoverageAnchor{SourceDomain: "/synthetic", SessionID: "root-a", HistoryMode: "legacy", TurnID: "T1", ItemID: "u1"},
			wantUserContent: []string{"first"},
		},
		{
			name:   "summary view gap",
			mode:   "paginated",
			anchor: &agent.HistoryCoverageAnchor{SessionID: "root-a", TurnID: "T1"},
			initialPage: func(*websocket.Conn) string {
				return `{"data":[{"id":"T2","status":"completed","itemsView":"summary","items":[]}],"nextCursor":null}`
			},
			wantStatus:    agent.HistoryCoverageGap,
			wantGapReason: "incomplete_item_view",
		},
		{
			name:   "cursor cycle gap",
			mode:   "paginated",
			anchor: &agent.HistoryCoverageAnchor{SessionID: "root-a", TurnID: "T1"},
			initialPage: func(*websocket.Conn) string {
				return `{"data":[{"id":"T2","status":"completed","itemsView":"full","items":[]}],"nextCursor":"loop"}`
			},
			turnsList: func(string) string {
				return `"result":{"data":[],"nextCursor":"loop"}`
			},
			wantStatus:    agent.HistoryCoverageGap,
			wantGapReason: "nonadvancing_cursor",
		},
		{
			name:   "metadata drift gap",
			mode:   "paginated",
			anchor: &agent.HistoryCoverageAnchor{SessionID: "root-a", TurnID: "T1"},
			initialPage: func(*websocket.Conn) string {
				return `{"data":[{"id":"T1","status":"completed","itemsView":"full","items":[]}],"nextCursor":null}`
			},
			finalRead: func() string {
				return fmt.Sprintf(`{"thread":%s}`, strings.Replace(threadJSON("paginated", "idle", ""), `"updatedAt":20`, `"updatedAt":99`, 1))
			},
			wantStatus:    agent.HistoryCoverageGap,
			wantGapReason: "metadata_drifted",
		},
		{
			name: "legacy idle thread conflicts with inProgress tail",
			mode: "legacy",
			finalRead: func() string {
				turn := fmt.Sprintf(`{"id":"T1","status":"inProgress","items":[%s]}`, turnItem("u1", "first", ""))
				return fmt.Sprintf(`{"thread":%s}`, threadJSON("legacy", "idle", turn))
			},
			wantStatus:    agent.HistoryCoverageGap,
			wantGapReason: "turn_status_conflict",
		},
		{
			name:   "legacy full reads missing saved item",
			mode:   "legacy",
			anchor: &agent.HistoryCoverageAnchor{SourceDomain: "/synthetic", SessionID: "root-a", HistoryMode: "legacy", TurnID: "T1", ItemID: "item-1"},
			finalRead: func() string {
				return fmt.Sprintf(`{"thread":%s}`, threadJSON("legacy", "idle", `{"id":"T1","status":"completed","items":[]}`))
			},
			wantStatus:    agent.HistoryCoverageGap,
			wantGapReason: "anchor_item_lost",
		},
		{
			name:          "history mode changed renumbered ids",
			mode:          "legacy",
			anchor:        &agent.HistoryCoverageAnchor{SessionID: "root-a", HistoryMode: "paginated", TurnID: "T1"},
			wantStatus:    agent.HistoryCoverageGap,
			wantGapReason: "history_mode_changed",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()

			var readCalls, outboundWrites atomic.Int32
			t.Cleanup(func() { assert.Zero(t, outboundWrites.Load()) })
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
							Cursor string `json:"cursor"`
						} `json:"params"`
					}
					if json.Unmarshal(data, &frame) != nil {
						return
					}
					var body string
					switch frame.Method {
					case "initialize":
						body = `"result":{"userAgent":"codex-cli 0.179.0","codexHome":"/synthetic","platformFamily":"unix","platformOs":"linux"}`
					case "initialized":
						continue
					case "config/read":
						body = `"result":` + configuredCodexFeature
					case "thread/read":
						n := readCalls.Add(1)
						if n >= 3 && tc.finalRead != nil {
							body = `"result":` + tc.finalRead()
						} else {
							body = fmt.Sprintf(`"result":{"thread":%s}`, threadJSON(tc.mode, "idle", ""))
						}
					case "thread/resume":
						page := ""
						if tc.initialPage != nil {
							page = tc.initialPage(conn)
						}
						body = `"result":` + resumeResult(threadJSON(tc.mode, "idle", ""), page)
					case "thread/turns/list":
						body = tc.turnsList(frame.Params.Cursor)
					case "turn/start", "turn/steer", "thread/inject_items":
						outboundWrites.Add(1)
						return
					case "thread/unsubscribe":
						body = `"result":{"status":"unsubscribed"}`
					default:
						return
					}
					_ = conn.Write(sctx, websocket.MessageText, []byte(fmt.Sprintf(`{"id":%s,%s}`, frame.ID, body)))
				}
			}))
			defer server.Close()

			core := agentcodex.New(agentcodex.Config{Connect: agentcodex.Endpoint("ws" + strings.TrimPrefix(server.URL, "http"))})
			_, err := core.Start(ctx)
			require.NoError(t, err)
			t.Cleanup(func() { assert.NoError(t, core.Stop(context.Background())) })

			session, err := core.ResumeWithCoverage(ctx, agent.RecoveryOptions{
				ResumeOptions: agent.ResumeOptions{
					SessionID:   "root-a",
					OpenOptions: agent.OpenOptions{Cwd: "/synthetic", DisableNativeEvents: true},
				},
				Anchor: tc.anchor,
			})
			require.NoError(t, err)
			defer func() { assert.NoError(t, session.Close(context.Background())) }()

			report := session.Coverage()
			assert.Equal(t, tc.wantStatus, report.Status)
			assert.Equal(t, tc.wantGapReason, report.GapReason)
			assert.Equal(t, tc.wantRebuilt, report.Rebuilt)
			assert.Equal(t, tc.anchor, report.Anchor)
			if tc.wantStatus != agent.HistoryCoverageComplete {
				assert.Nil(t, report.NextAnchor)
				require.Equal(t, agent.HistoryCoverageGap, report.Status)
				stream, err := session.Events()
				require.NoError(t, err)
				gap := nextEvent(t, ctx, stream)
				assert.Equal(t, "history_coverage_gap", sessionErrorReason(t, gap))
				return
			}
			require.NotNil(t, report.NextAnchor)
			assert.Equal(t, tc.wantNextTurn, report.NextAnchor.TurnID)
			if tc.wantNextAnchor != nil {
				assert.Equal(t, tc.wantNextAnchor, report.NextAnchor)
			}
			stream, err := session.Events()
			require.NoError(t, err)
			var got []string
			for range len(tc.wantUserContent) {
				ev := nextEvent(t, ctx, stream)
				require.Equal(t, agent.EventUserMessage, ev.Type())
				got = append(got, ev.Payload.(agent.UserMessage).Content[0].Text.Text)
			}
			assert.Equal(t, tc.wantUserContent, got)
		})
	}
}

func TestCodexResumeWithCoverageDomainStableKeys(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	const thread = `{"id":"root-a","sessionId":"sess-1","cliVersion":"0.179.0","createdAt":10,"updatedAt":20,"cwd":"/synthetic","ephemeral":false,"modelProvider":"openai","preview":"","projectId":null,"source":"appServer","status":{"type":"idle"},"turns":[],"historyMode":"paginated"}`
	item := func(id, text string) string {
		return fmt.Sprintf(`{"type":"userMessage","id":%q,"content":[{"type":"text","text":%q}]}`, id, text)
	}
	var outboundWrites atomic.Int32
	t.Cleanup(func() { assert.Zero(t, outboundWrites.Load()) })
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
					Cursor string `json:"cursor"`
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
				body = `"result":{"thread":` + thread + `}`
			case "thread/resume":
				for _, text := range []string{"second", "edited"} {
					live := fmt.Sprintf(`{"method":"item/completed","params":{"threadId":"root-a","turnId":"T2","completedAtMs":500,"item":%s}}`, item("u2", text))
					if conn.Write(sctx, websocket.MessageText, []byte(live)) != nil {
						return
					}
				}
				body = `"result":{"thread":` + thread + `,"initialTurnsPage":{"data":[{"id":"T2","status":"completed","itemsView":"full","items":[` +
					item("u2", "second") + `]}],"nextCursor":"p2"},"approvalPolicy":"never","approvalsReviewer":"user","cwd":"/synthetic","model":"gpt-5","modelProvider":"openai","sandbox":{"type":"dangerFullAccess"}}`
			case "thread/turns/list":
				if frame.Params.Cursor != "p2" {
					body = `"error":{"code":-32000,"message":"unexpected cursor"}`
					break
				}
				body = `"result":{"data":[{"id":"T1","status":"completed","itemsView":"full","items":[` +
					item("u1", "revised") + `]}],"nextCursor":null}`
			case "turn/start", "turn/steer", "thread/inject_items":
				outboundWrites.Add(1)
				return
			case "thread/unsubscribe":
				body = `"result":{"status":"unsubscribed"}`
			default:
				return
			}
			_ = conn.Write(sctx, websocket.MessageText, []byte(fmt.Sprintf(`{"id":%s,%s}`, frame.ID, body)))
		}
	}))
	defer server.Close()

	core := agentcodex.New(agentcodex.Config{Connect: agentcodex.Endpoint("ws" + strings.TrimPrefix(server.URL, "http"))})
	_, err := core.Start(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, core.Stop(context.Background())) })

	session, err := core.ResumeWithCoverage(ctx, agent.RecoveryOptions{
		ResumeOptions: agent.ResumeOptions{
			SessionID:   "root-a",
			OpenOptions: agent.OpenOptions{Cwd: "/synthetic", DisableNativeEvents: true},
		},
		Anchor: &agent.HistoryCoverageAnchor{
			SourceDomain: "/synthetic", SessionID: "root-a", HistoryMode: "paginated", TurnID: "T1", ItemID: "u1",
		},
	})
	require.NoError(t, err)
	defer func() { assert.NoError(t, session.Close(context.Background())) }()
	report := session.Coverage()
	require.Equal(t, agent.HistoryCoverageComplete, report.Status, report.GapDetail)
	require.NotNil(t, report.NextAnchor)
	assert.Equal(t, "/synthetic", report.NextAnchor.SourceDomain)
	assert.Equal(t, "T2", report.NextAnchor.TurnID)
	assert.Equal(t, "u2", report.NextAnchor.ItemID)

	stream, err := session.Events()
	require.NoError(t, err)
	var automatic, scoped agent.UserCorrelationMap
	var u2Keys []string
	u2Origins := make(map[string]int)
	for range 3 {
		ev := nextEvent(t, ctx, stream)
		require.Equal(t, agent.EventUserMessage, ev.Type())
		assert.Equal(t, "/synthetic", ev.Meta["nativeHome"])
		auto, err := agent.ProjectUser(agent.UserObservation{Event: &ev}, automatic)
		require.NoError(t, err)
		require.NotNil(t, auto)
		explicit, err := agent.ProjectUser(agent.UserObservation{Event: &ev, NativeDomain: "/synthetic"}, scoped)
		require.NoError(t, err)
		require.NotNil(t, explicit)
		isolated, err := agent.ProjectUser(agent.UserObservation{Event: &ev, NativeDomain: "/other"}, scoped)
		require.NoError(t, err)
		require.NotNil(t, isolated)
		assert.Equal(t, "/synthetic", auto.NativeDomain)
		assert.Equal(t, auto.Key, explicit.Key)
		assert.Equal(t, auto.Revision, explicit.Revision)
		assert.Equal(t, "/other", isolated.NativeDomain)
		if auto.TurnID == "T2" && auto.NativeItemID == "u2" {
			assert.Equal(t, "native:/other:root-a:main:T2:u2", isolated.Key)
		}
		assert.NotEqual(t, auto.Key, isolated.Key)
		assert.False(t, isolated.Revision)
		if auto.NativeItemID == "u2" {
			u2Keys = append(u2Keys, auto.Key)
			u2Origins[auto.Origin]++
			assert.Equal(t, "native:/synthetic:root-a:main:T2:u2", auto.Key)
		}
		automatic.Record(agent.UserCorrelationEntry{Key: auto.Key, Root: auto.Root, Domain: auto.NativeDomain, Source: auto.Source})
		scoped.Record(agent.UserCorrelationEntry{Key: explicit.Key, Root: explicit.Root, Domain: explicit.NativeDomain, Source: explicit.Source})
	}
	require.Len(t, u2Keys, 2)
	assert.Equal(t, u2Keys[0], u2Keys[1])
	assert.Equal(t, map[string]int{"recovery": 1, "live": 1}, u2Origins)
	secondU2, err := agent.ProjectUser(agent.UserObservation{
		Event: &agent.Event{
			EventID: "00000000-0000-4000-8000-000000000099", SessionID: "root-a", ItemID: "T2:u2",
			Payload: agent.UserMessage{MessageID: "u2", Content: []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: "edited"}}}},
			Meta: map[string]any{
				"nativeHome": "/synthetic",
				"codex": map[string]any{
					"nativeType": "userMessage", "sourceThreadId": "root-a", "turnId": "T2", "itemId": "u2", "method": "item/completed",
				},
			},
		},
	}, automatic)
	require.NoError(t, err)
	assert.True(t, secondU2.Revision)
}

func TestCodexOrdinaryResumeDoesNotImplementRecoverable(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer conn.CloseNow()
		for {
			_, data, err := conn.Read(ctx)
			if err != nil {
				return
			}
			var frame struct {
				ID     json.RawMessage `json:"id"`
				Method string          `json:"method"`
			}
			if json.Unmarshal(data, &frame) != nil {
				return
			}
			var result string
			switch frame.Method {
			case "initialize":
				result = `{"userAgent":"codex-cli 0.179.0","codexHome":"/synthetic","platformFamily":"unix","platformOs":"linux"}`
			case "initialized":
				continue
			case "config/read":
				result = configuredCodexFeature
			case "thread/read":
				result = `{"thread":{"id":"root-a","sessionId":"sess-1","cliVersion":"0.179.0","createdAt":10,"updatedAt":20,"cwd":"/synthetic","ephemeral":false,"modelProvider":"openai","preview":"","projectId":null,"source":"appServer","status":{"type":"idle"},"turns":[]}}`
			case "thread/resume":
				result = `{"thread":{"id":"root-a","sessionId":"sess-1","cliVersion":"0.179.0","createdAt":10,"updatedAt":20,"cwd":"/synthetic","ephemeral":false,"modelProvider":"openai","preview":"","projectId":null,"source":"appServer","status":{"type":"idle"},"turns":[]},"approvalPolicy":"never","approvalsReviewer":"user","cwd":"/synthetic","model":"gpt-5","modelProvider":"openai","sandbox":{"type":"dangerFullAccess"}}`
			case "thread/unsubscribe":
				result = `{"status":"unsubscribed"}`
			default:
				return
			}
			_ = conn.Write(ctx, websocket.MessageText, []byte(fmt.Sprintf(`{"id":%s,"result":%s}`, frame.ID, result)))
		}
	}))
	defer server.Close()

	core := agentcodex.New(agentcodex.Config{Connect: agentcodex.Endpoint("ws" + strings.TrimPrefix(server.URL, "http"))})
	_, err := core.Start(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, core.Stop(context.Background())) })

	resumed, err := core.Resume(ctx, agent.ResumeOptions{
		SessionID:   "root-a",
		OpenOptions: agent.OpenOptions{Cwd: "/synthetic", DisableNativeEvents: true},
	})
	require.NoError(t, err)
	defer func() { assert.NoError(t, resumed.Close(context.Background())) }()
	_, ok := resumed.(agent.RecoverableSession)
	assert.False(t, ok)
}
