package agentcodex_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
	agentcodex "github.com/zoumo/agent-sdk-go/agent/codex"
)

type heldResume struct {
	conn *websocket.Conn
	id   json.RawMessage
}

func TestSessionRecoveryLiveAuthority(t *testing.T) {
	testSessionRecoveryLiveAuthority(t, false)
}

func TestCheckpointLiveAuthority(t *testing.T) {
	testSessionRecoveryLiveAuthority(t, true)
}

func testSessionRecoveryLiveAuthority(t *testing.T, checkpoint bool) {
	t.Helper()
	for _, network := range []string{"unix", "tcp"} {
		t.Run(network, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			const tool = `{"id":"tool","method":"item/tool/call","params":{"threadId":"root-a","turnId":"turn-a","callId":"lookup-1","namespace":"sdk_dynamic","tool":"lookup","arguments":{}}}`
			approval := strings.TrimPrefix(commandApprovalRequest("approval"), "<")
			var starts, calls, connections, answers atomic.Int32
			resumes := make(chan heldResume, 4)
			executed := make(chan struct{}, 2)
			toolReplies := make(chan bool, 4)
			peer := http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				conn, err := websocket.Accept(writer, request, nil)
				if err != nil {
					return
				}
				defer conn.CloseNow()
				connections.Add(1)
				send := func(body string) error {
					return conn.Write(ctx, websocket.MessageText, []byte(body))
				}
				for {
					_, data, err := conn.Read(ctx)
					if err != nil {
						return
					}
					var frame struct {
						Method string
						ID     json.RawMessage
						Result struct{ Success bool }
					}
					if json.Unmarshal(data, &frame) != nil {
						return
					}
					var result string
					switch frame.Method {
					case "initialize":
						result = `{"userAgent":"test","codexHome":"/synthetic","platformFamily":"unix","platformOs":"linux"}`
					case "initialized":
						continue
					case "config/read":
						result = configuredCodexFeature
					case "thread/start":
						result = codexThreadStartResult("root-a")
					case "turn/start":
						if starts.Add(1) != 1 {
							return
						}
						if send(`{"method":"turn/started","params":{"threadId":"root-a","turn":{"id":"turn-a","items":[],"status":"inProgress"}}}`) != nil ||
							send(approval) != nil || send(tool) != nil {
							return
						}
						result = `{"turn":{"id":"turn-a","items":[],"status":"inProgress"}}`
					case "thread/resume":
						resumes <- heldResume{conn, frame.ID}
						continue
					case "thread/unsubscribe":
						result = `{"status":"unsubscribed"}`
					case "turn/interrupt", "synthetic/resume-write-barrier":
						result = `{}`
					case "":
						switch string(frame.ID) {
						case `"tool"`:
							toolReplies <- frame.Result.Success
						case `"approval"`:
							answers.Add(1)
						}
						continue
					default:
						return
					}
					if send(fmt.Sprintf(`{"id":%s,"result":%s}`, frame.ID, result)) != nil {
						return
					}
				}
			})
			address := "127.0.0.1:0"
			if network == "unix" {
				t.Setenv("TMPDIR", "/tmp")
				address = filepath.Join(t.TempDir(), "recover.sock")
			}
			server := reconnectListener(t, network, address, peer)
			options := agentcodex.Endpoint("unix://" + server.Addr)
			if network == "tcp" {
				options = agentcodex.Endpoint("ws://" + server.Addr)
			}
			core := agentcodex.New(agentcodex.Config{Connect: options})
			defer core.Stop(ctx)
			_, err := core.Start(ctx)
			require.NoError(t, err)
			opened, err := core.Open(ctx, codexDynamicToolOptions(func(ctx context.Context, _ json.RawMessage) (string, error) {
				calls.Add(1)
				executed <- struct{}{}
				<-ctx.Done()
				return "late", nil
			}))
			require.NoError(t, err)
			defer opened.Close(ctx)
			stream, err := opened.Events()
			require.NoError(t, err)
			submitInteractionTurn(t, ctx, opened)
			require.Equal(t, agent.StateRunning, nextState(t, ctx, stream))
			require.Equal(t, agent.StateRequiresAction, nextState(t, ctx, stream))
			old := nextInteractionRequested(t, ctx, stream).Interaction
			toolEvent := nextEvent(t, ctx, stream)
			require.Equal(t, agent.NativeEventPayload{Reason: agent.NativeEventConsumed}, toolEvent.Payload)
			requireCodexRaw(t, toolEvent, tool)
			select {
			case <-executed:
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			drop := func() heldResume {
				t.Helper()
				client, err := core.NativeClient()
				require.NoError(t, err)
				require.Error(t, client.Call(ctx, "synthetic/drop", nil, nil))
				select {
				case held := <-resumes:
					return held
				case <-ctx.Done():
					t.Fatal(ctx.Err())
					return heldResume{}
				}
			}
			held := drop()
			require.Equal(t, old, nextInteractionClosed(t, ctx, stream).Interaction)
			require.Empty(t, pendingInteractionEvents(t, opened))
			answer := agent.PermissionAnswer{Outcome: agent.PermissionSelected, OptionID: "allow-once"}
			reply, err := opened.Answer(ctx, old, answer)
			require.Equal(t, agent.ErrorUnavailable, agent.CodeOf(err))
			require.Equal(t, new(false), reply.Acceptance.Sent)
			input, err := opened.StartOrSteer(ctx, textInput("must not queue"))
			require.Equal(t, agent.ErrorUnavailable, agent.CodeOf(err))
			require.Equal(t, new(false), input.Acceptance.Sent)
			unsent, err := opened.Interrupt(ctx, agent.InterruptOptions{})
			require.Equal(t, agent.ErrorUnavailable, agent.CodeOf(err))
			require.Equal(t, agent.Acceptance{Sent: new(false)}, unsent.Acceptance)
			_, err = opened.Events()
			require.Error(t, err)
			wait, stop := context.WithTimeout(ctx, 10*time.Millisecond)
			defer stop()
			_, err = stream.Next(wait)
			require.ErrorIs(t, err, context.DeadlineExceeded)
			require.ErrorIs(t, opened.Wait(wait), context.DeadlineExceeded)
			result := strings.Replace(codexThreadStartResult("root-a"), `{"type": "idle"}`, `{"type":"active","activeFlags":[]}`, 1)
			result = strings.Replace(result, `"thread":`, `"initialTurnsPage":{"data":[{"id":"turn-a","items":[],"status":"inProgress"}]},"thread":`, 1)
			frames := []string{approval, tool}
			if checkpoint {
				const retained = `{"id":"saved","type":"dynamicToolCall","namespace":"sdk_dynamic","tool":"lookup","arguments":{},"status":"completed","contentItems":[],"success":true}`
				const preview = `{"id":"msg","type":"agentMessage","text":"incomplete"}`
				result = strings.Replace(result, `"items":[]`, `"itemsView":"full","items":[`+retained+`,`+preview+`]`, 1)
				frames = append(frames, `{"method":"item/completed","params":{"threadId":"root-a","turnId":"turn-a","completedAtMs":1234,"item":{"type":"agentMessage","id":"msg","text":"complete"}}}`)
			}
			for _, frame := range append(frames, fmt.Sprintf(`{"id":%s,"result":%s}`, held.id, result)) {
				require.NoError(t, held.conn.Write(ctx, websocket.MessageText, []byte(frame)))
			}
			if checkpoint {
				for _, kind := range []agent.EventType{agent.EventAgentToolCall, agent.EventAgentToolResult} {
					event, err := stream.Next(ctx)
					require.NoError(t, err)
					require.Equal(t, kind, event.Type())
					require.Equal(t, "saved", event.Meta["codex"].(map[string]any)["itemId"].(string))
					require.Equal(t, "thread/resume", event.Meta["codex"].(map[string]any)["method"])
					require.Nil(t, event.Native)
				}
			}
			require.Equal(t, agent.StateRequiresAction, nextState(t, ctx, stream))
			fresh := nextInteractionRequested(t, ctx, stream).Interaction
			toolEvent = nextEvent(t, ctx, stream)
			require.Equal(t, agent.NativeEventPayload{Reason: agent.NativeEventConsumed}, toolEvent.Payload)
			requireCodexRaw(t, toolEvent, tool)
			if checkpoint {
				event, err := stream.Next(ctx)
				require.NoError(t, err)
				require.Equal(t, agent.EventAgentMessage, event.Type())
				require.Equal(t, "complete", event.Payload.(agent.AgentMessage).Content[0].Text.Text)
			}
			require.NotEqual(t, old, fresh)
			require.Equal(t, "root-a", opened.ID())
			ticker := time.NewTicker(time.Millisecond)
			defer ticker.Stop()
			pending := pendingInteractionEvents(t, opened)
			for len(pending) == 0 {
				select {
				case <-ctx.Done():
					t.Fatalf("waiting for recovered approval %v: %v", fresh, ctx.Err())
				case <-ticker.C:
					pending = pendingInteractionEvents(t, opened)
				}
			}
			require.Len(t, pending, 1)
			require.Equal(t, fresh, pending[0].Payload.(agent.InteractionRequestedPayload).Interaction)
			_, err = opened.Answer(ctx, old, answer)
			require.Equal(t, agent.ErrorInvalidArgument, agent.CodeOf(err))
			_, err = opened.Answer(ctx, fresh, answer)
			require.NoError(t, err)
			select {
			case success := <-toolReplies:
				require.False(t, success)
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			receipt, err := opened.Interrupt(ctx, agent.InterruptOptions{})
			require.NoError(t, err)
			require.Equal(t, agent.InterruptAcknowledged, receipt.Result)
			assertAccepted(t, receipt.Acceptance)
			drop()
			client, err := core.NativeClient()
			require.NoError(t, err)
			require.NoError(t, client.Call(ctx, "synthetic/resume-write-barrier", nil, nil))
			require.NoError(t, opened.Close(ctx))
			require.NoError(t, opened.Wait(ctx))
			require.Equal(t, fresh, nextInteractionClosed(t, ctx, stream).Interaction)
			_, err = stream.Next(ctx)
			require.ErrorIs(t, err, io.EOF)
			require.EqualValues(t, 1, calls.Load())
			require.EqualValues(t, 1, starts.Load())
			require.EqualValues(t, 1, answers.Load())
			require.EqualValues(t, 3, connections.Load())
			require.NoError(t, core.Stop(ctx))
		})
	}
}
