// Open an Antigravity session over ACP using a synthetic peer.
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"time"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/agent/antigravity"
	native "github.com/zoumo/agent-sdk-go/client/antigravity"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run() (err error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	core := antigravity.New(antigravity.Config{ClientFactory: func(_ context.Context, opts native.ProcessOptions) (*native.Client, error) {
		local, remote := net.Pipe()
		go serveACP(remote)
		return native.Attach(local, local, opts.ConnectionOptions) //nolint:contextcheck // Transport loop runs for the connection lifetime, not the open call.
	}})
	_, err = core.Start(ctx)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, core.Stop(ctx)) }()

	cwd, err := os.Getwd()
	if err != nil {
		return err
	}
	session, err := core.Open(ctx, agent.OpenOptions{Cwd: cwd})
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, session.Close(ctx)) }()
	events, err := session.Events()
	if err != nil {
		return err
	}
	receipt, err := session.StartOrSteer(ctx, agent.Input{Content: []agent.ContentBlock{
		{Text: &agent.ContentBlockText{Text: "Hello"}},
	}})
	if err != nil {
		return err
	}
	fmt.Println(receipt.Result)

	for {
		event, err := events.Next(ctx)
		if err != nil {
			return err
		}
		switch payload := event.Payload.(type) {
		case agent.MessageChunk:
			fmt.Println(payload.Content[0].Text.Text)
		case agent.StateUpdatePayload:
			if payload.State != agent.StateIdle {
				continue
			}
			fmt.Println(payload.StopReason)
			return nil
		}
	}
}

func serveACP(conn net.Conn) {
	defer conn.Close()
	input := bufio.NewScanner(conn)
	output := json.NewEncoder(conn)
	for input.Scan() {
		var request struct {
			Method string          `json:"method"`
			ID     json.RawMessage `json:"id"`
		}
		if json.Unmarshal(input.Bytes(), &request) != nil {
			return
		}
		var result any
		switch request.Method {
		case "initialize":
			result = map[string]int{"protocolVersion": 1}
		case "session/new":
			result = map[string]string{"sessionId": "offline-demo"}
		case "session/prompt":
			if err := output.Encode(json.RawMessage(`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"offline-demo","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"Hello from the synthetic ACP peer."}}}}`)); err != nil {
				return
			}
			result = map[string]string{"stopReason": "end_turn"}
		default:
			return
		}
		if err := output.Encode(map[string]any{"jsonrpc": "2.0", "id": request.ID, "result": result}); err != nil {
			return
		}
	}
}
