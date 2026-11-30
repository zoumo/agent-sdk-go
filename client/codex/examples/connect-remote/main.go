// Start an ephemeral thread on a caller-provided Codex WebSocket endpoint.
package main

import (
	"context"
	"errors"
	"fmt"
	"os"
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
		return errors.New("usage: connect-remote wss://host/path (optional token in CODEX_BEARER_TOKEN)")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	client, err := codex.NewRemote(ctx, codex.RemoteOptions{
		URL: os.Args[1], BearerToken: os.Getenv("CODEX_BEARER_TOKEN"),
		Initialize: types.InitializeParams{ClientInfo: types.ClientInfo{Name: "connect-remote", Version: "1"}},
	})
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
