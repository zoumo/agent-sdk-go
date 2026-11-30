// Encode explicitly set, null and omitted native Codex options.
package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/zoumo/agent-sdk-go/client/codex/types"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run() error {
	return json.NewEncoder(os.Stdout).Encode(types.ThreadStartParams{
		Model:       types.Some("configured-model"),
		ServiceTier: types.Null[string](),
		Ephemeral:   types.Some(false),
	})
}
