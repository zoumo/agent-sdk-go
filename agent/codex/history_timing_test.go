package agentcodex_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
	agentcodex "github.com/zoumo/agent-sdk-go/agent/codex"
	"github.com/zoumo/agent-sdk-go/client/codex"
	"github.com/zoumo/agent-sdk-go/internal/testsupport/codexstream"
)

func TestResumeWithReplayStartsEnumerationOnFirstNext(t *testing.T) {
	testReplayEnumeration(t, "success")
}

func TestResumeWithReplayFinalMetadataFailure(t *testing.T) {
	for _, mode := range []string{"rejected", "timeout"} {
		t.Run(mode, func(t *testing.T) { testReplayEnumeration(t, mode) })
	}
}

func testReplayEnumeration(t *testing.T, finalRead string) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		sdkInput, peerOutput := io.Pipe()
		peerInput, sdkOutput := io.Pipe()
		config := agentcodex.Config{Limits: codex.Limits{CallTimeout: time.Second}}
		core := codexstream.NewCore(config, codexstream.Transport{Reader: sdkInput, Writer: sdkOutput}, nil)
		const lastMessage = `{"turnId":"t","item":{"id":"last","type":"agentMessage","text":"last saved reply"}}`
		resume := strings.Replace(codexThreadStartResult("saved"), `"thread": {`, `"itemsBackwardsCursor":"bound","thread":{"historyMode":"paginated",`, 1)
		var metadata struct {
			Thread json.RawMessage `json:"thread"`
		}
		require.NoError(t, json.Unmarshal([]byte(resume), &metadata))

		type call struct {
			Method string
			Params string
		}
		var observed []call
		allowBoundaryResponse := make(chan struct{})
		peerDone := make(chan error, 1)
		go func() {
			defer peerOutput.Close()
			defer peerInput.Close()
			decoder := json.NewDecoder(peerInput)
			encoder := json.NewEncoder(peerOutput)
			boundary := true
			for {
				var request struct {
					ID     json.RawMessage `json:"id"`
					Method string          `json:"method"`
					Params json.RawMessage `json:"params"`
				}
				if err := decoder.Decode(&request); err != nil {
					if err == io.EOF {
						err = nil
					}
					peerDone <- err
					return
				}
				if request.Method == "thread/read" || request.Method == "thread/resume" || request.Method == "thread/items/list" {
					observed = append(observed, call{request.Method, string(request.Params)})
				}
				var result string
				switch request.Method {
				case "initialize":
					result = `{"userAgent":"synthetic","codexHome":"/synthetic","platformFamily":"unix","platformOs":"linux"}`
				case "initialized":
					continue
				case "config/read":
					result = configuredCodexFeature
				case "thread/read":
					if !boundary {
						switch finalRead {
						case "timeout":
							continue
						case "rejected":
							if _, err := fmt.Fprintf(peerOutput, `{"id":%s,"error":{"code":-32600,"message":"private history path"}}`+"\n", request.ID); err != nil {
								peerDone <- err
								return
							}
							continue
						}
					}
					result = `{"thread":` + string(metadata.Thread) + `}`
				case "thread/resume":
					result = resume
				case "thread/items/list":
					result = historyPage("null", savedMessage, lastMessage)
					if boundary {
						boundary = false
						select {
						case <-allowBoundaryResponse:
						case <-ctx.Done():
							peerDone <- ctx.Err()
							return
						}
						result = historyPage("null", lastMessage)
					}
				case "thread/unsubscribe":
					result = `{"status":"unsubscribed"}`
				default:
					peerDone <- fmt.Errorf("unexpected request %s", request.Method)
					return
				}
				if err := encoder.Encode(struct {
					ID     json.RawMessage `json:"id"`
					Result json.RawMessage `json:"result"`
				}{request.ID, json.RawMessage(result)}); err != nil {
					peerDone <- err
					return
				}
			}
		}()
		t.Cleanup(func() {
			assert.NoError(t, core.Stop(context.Background()))
			_ = sdkOutput.Close()
			_ = sdkInput.Close()
			assert.NoError(t, <-peerDone)
		})
		_, err := core.Start(ctx)
		require.NoError(t, err)
		session, err := core.ResumeWithReplay(ctx, agent.ResumeOptions{SessionID: "saved", OpenOptions: agent.OpenOptions{Cwd: "/synthetic"}})
		require.NoError(t, err)
		closeSessionOnCleanup(t, session)
		require.Equal(t, "saved", session.ID())
		expectedCalls := []call{
			{"thread/read", readParams},
			{Method: "thread/resume"},
			{"thread/read", readParams},
		}
		assertCalls := func(want []call) {
			t.Helper()
			require.Len(t, observed, len(want), "%+v", observed)
			for index, expected := range want {
				assert.Equal(t, expected.Method, observed[index].Method)
				if expected.Params != "" {
					assert.JSONEq(t, expected.Params, observed[index].Params)
				}
			}
		}
		synctest.Wait()
		assertCalls(expectedCalls)
		stream, err := session.Events()
		require.NoError(t, err)
		_, err = fmt.Fprintln(peerOutput, `{"method":"item/agentMessage/delta","params":{"threadId":"saved","turnId":"live","itemId":"new","delta":"live only"}}`)
		require.NoError(t, err)
		synctest.Wait()
		assertCalls(expectedCalls)

		type nextResult struct {
			event agent.Event
			err   error
		}
		first := make(chan nextResult, 1)
		go func() {
			event, err := stream.Next(ctx)
			first <- nextResult{event, err}
		}()
		synctest.Wait()
		expectedCalls = append(expectedCalls, call{"thread/items/list", boundaryParams})
		assertCalls(expectedCalls)
		require.Empty(t, first, "Next must wait for the history response")
		close(allowBoundaryResponse)
		history := <-first
		require.NoError(t, history.err)
		require.Equal(t, agent.EventAgentMessage, history.event.Type())
		assert.Equal(t, "reply", history.event.Meta["codex"].(map[string]any)["itemId"].(string))
		assert.Equal(t, "saved", history.event.Payload.(agent.AgentMessage).Content[0].Text.Text)
		last, err := stream.Next(ctx)
		require.NoError(t, err)
		require.Equal(t, agent.EventAgentMessage, last.Type())
		assert.Equal(t, "last", last.Meta["codex"].(map[string]any)["itemId"].(string))
		assert.Equal(t, "last saved reply", last.Payload.(agent.AgentMessage).Content[0].Text.Text)
		completed, err := stream.Next(ctx)
		if finalRead != "success" {
			require.Error(t, err)
			assert.NotContains(t, err.Error(), "private history path")
			if finalRead == "rejected" {
				var rpc *codex.RPCError
				require.ErrorAs(t, err, &rpc)
				assert.EqualValues(t, -32600, rpc.Code)
				assert.Equal(t, "private history path", rpc.Message)
			} else {
				require.ErrorIs(t, err, context.DeadlineExceeded)
				require.NoError(t, ctx.Err())
			}
			assert.Equal(t, agent.ErrorUnavailable, agent.CodeOf(err))
			var classified *agent.Error
			require.ErrorAs(t, err, &classified)
			assert.Equal(t, "read_historyfailed", classified.Reason)
			_, again := stream.Next(ctx)
			assert.Equal(t, err, again)
			require.NoError(t, session.Close(ctx))
			return
		}
		require.NoError(t, err)
		require.Equal(t, agent.EventReplayCompleted, completed.Type())
		live, err := stream.Next(ctx)
		require.NoError(t, err)
		require.Equal(t, agent.EventAgentMessageChunk, live.Type())
		assert.Equal(t, "new", live.Meta["codex"].(map[string]any)["itemId"].(string))
		assert.Equal(t, "live only", live.Payload.(agent.MessageChunk).Content[0].Text.Text)
		require.NoError(t, session.Close(ctx))
		_, err = stream.Next(ctx)
		require.ErrorIs(t, err, io.EOF)
		synctest.Wait()
		expectedCalls = append(expectedCalls, call{"thread/items/list", itemParams}, call{"thread/read", readParams})
		assertCalls(expectedCalls)
	})
}
