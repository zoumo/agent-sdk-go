// Start an ephemeral thread on a caller-provided Codex WebSocket endpoint.
package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/zoumo/agent-sdk-go/client/codex"
	"github.com/zoumo/agent-sdk-go/client/codex/types"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run() error {
	if len(os.Args) != 2 {
		return errors.New("usage: connect-remote /absolute/socket/path or wss://host/path (URL requires CODEX_BEARER_TOKEN)")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	client, err := connect(ctx, os.Args[1])
	if err != nil {
		return err
	}
	defer client.Close()
	started, err := client.StartThread(ctx, types.ThreadStartParams{Ephemeral: types.Some(true)})
	if err != nil {
		return err
	}
	fmt.Println(started.Thread.ID)
	return nil
}

func connect(ctx context.Context, endpoint string) (*codex.Client, error) {
	initialize := types.InitializeParams{ClientInfo: types.ClientInfo{Name: "connect-remote", Version: "1"}}
	if filepath.IsAbs(endpoint) {
		return codex.NewUnix(ctx, codex.UnixOptions{Path: endpoint, Initialize: initialize})
	}
	return codex.NewWebSocket(ctx, codex.WebSocketOptions{
		URL: endpoint, BearerToken: os.Getenv("CODEX_BEARER_TOKEN"), Initialize: initialize,
	})
}
