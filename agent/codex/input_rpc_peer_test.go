package agentcodex_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"testing"
	"testing/synctest"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
)

type formalInputRPC struct {
	ID     json.RawMessage
	Method string
	Params struct {
		ThreadID, TurnID string
		Input            []struct{ Text string }
		Items            []struct{ Content []struct{ Text string } }
	}
}

type formalInputPeer struct {
	agent.Session
	stream  agent.EventStream
	frames  chan formalInputRPC
	output  *io.PipeWriter
	onFrame func(formalInputRPC)
}

func (peer *formalInputPeer) serve(ctx context.Context, input *io.PipeReader) error {
	defer peer.output.Close()
	defer input.Close()
	decoder := json.NewDecoder(input)
	encoder := json.NewEncoder(peer.output)
	for {
		var frame formalInputRPC
		if err := decoder.Decode(&frame); err != nil {
			return err
		}
		if peer.onFrame != nil {
			peer.onFrame(frame)
		}
		var result string
		switch frame.Method {
		case "initialize":
			result = `{"userAgent":"synthetic","codexHome":"/synthetic","platformFamily":"unix","platformOs":"linux"}`
		case "initialized":
			continue
		case "config/read":
			result = configuredCodexFeature
		case "thread/start":
			result = codexThreadStartResult("root-a")
		case "thread/unsubscribe":
			result = `{"status":"unsubscribed"}`
		default:
			select {
			case peer.frames <- frame:
			case <-ctx.Done():
				return ctx.Err()
			}
			continue
		}
		if err := encoder.Encode(map[string]json.RawMessage{"id": frame.ID, "result": json.RawMessage(result)}); err != nil {
			return err
		}
	}
}

type formalInputResult struct {
	agent.InputReceipt
	err error
}

func (peer *formalInputPeer) write(ctx context.Context, inject bool, text string) <-chan formalInputResult {
	result := make(chan formalInputResult, 1)
	go func() {
		if inject {
			receipt, err := peer.Session.(agent.Injector).Inject(ctx, textInput(text))
			result <- formalInputResult{agent.InputReceipt{Acceptance: receipt.Acceptance}, err}
			return
		}
		receipt, err := peer.StartOrSteer(ctx, textInput(text))
		result <- formalInputResult{receipt, err}
	}()
	return result
}

func (peer *formalInputPeer) request(t *testing.T, method, text string) formalInputRPC {
	t.Helper()
	synctest.Wait()
	require.Len(t, peer.frames, 1, "expected native %s for %s", method, text)
	frame := <-peer.frames
	require.Equal(t, method, frame.Method)
	require.Equal(t, peer.ID(), frame.Params.ThreadID)
	switch method {
	case "turn/start":
		require.Len(t, frame.Params.Input, 1)
		require.Equal(t, text, frame.Params.Input[0].Text)
	case "thread/inject_items":
		require.Len(t, frame.Params.Items, 1)
		require.Len(t, frame.Params.Items[0].Content, 1)
		require.Equal(t, text, frame.Params.Items[0].Content[0].Text)
	case "turn/interrupt":
		require.Equal(t, text, frame.Params.TurnID)
	}
	return frame
}

func (peer *formalInputPeer) reply(t *testing.T, frame formalInputRPC, body string) {
	t.Helper()
	_, err := fmt.Fprintf(peer.output, "{\"id\":%s,%s}\n", frame.ID, body)
	require.NoError(t, err)
}

func (peer *formalInputPeer) finish(t *testing.T, result <-chan formalInputResult) formalInputResult {
	t.Helper()
	synctest.Wait()
	if len(peer.frames) != 0 {
		frame := <-peer.frames
		require.FailNowf(t, "unexpected native input", "method=%s params=%+v", frame.Method, frame.Params)
	}
	require.Len(t, result, 1, "write did not return")
	return <-result
}
