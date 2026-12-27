package pi_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync"

	"github.com/zoumo/agent-sdk-go/client/pi"
)

func ExampleOpenSessionHistorySnapshot() {
	dir, err := os.MkdirTemp("", "pi-history-")
	if err != nil {
		panic(err)
	}
	defer os.RemoveAll(dir)

	scope := pi.HistoryScope{Cwd: dir, SessionDir: dir}
	path := filepath.Join(dir, "saved.jsonl")
	const id = "saved-session"
	header := fmt.Sprintf("{\"type\":\"session\",\"version\":3,\"id\":%q,\"cwd\":%q,\"timestamp\":\"2026-12-26T00:00:00Z\"}\n", id, scope.Cwd)

	var rewrites sync.RWMutex
	// Every in-place writer must hold this lock over the entire rewrite.
	// This example's mutex only coordinates writers in the same process.
	rewrite := func(body string) error {
		rewrites.Lock()
		defer rewrites.Unlock()
		return os.WriteFile(path, []byte(header+body), 0o600)
	}
	if err := rewrite("{\"type\":\"message\",\"id\":\"one\"}\n{\"type\":\"message\",\"id\":\"two\"}\n"); err != nil {
		panic(err)
	}

	ctx := context.Background()
	rewrites.RLock() // Wait for in-flight rewrites before starting lookup.
	snapshot, err := pi.OpenSessionHistorySnapshot(ctx, scope, id)
	rewrites.RUnlock() // Exclude new rewrites until creation returns.
	if err != nil {
		panic(err)
	}
	if err := rewrite("{\"type\":\"message\",\"id\":\"new\"}\n"); err != nil {
		panic(err)
	}

	// Pages are copied from memory and do not need the lock.
	for window := (pi.HistoryWindow{Limit: 1}); ; {
		page, err := snapshot.Read(ctx, window)
		if err != nil {
			panic(err)
		}
		for _, entry := range page.Entries {
			fmt.Println(entry.ID)
		}
		if !page.HasMore {
			break
		}
		window.Offset = page.NextOffset
	}
	// Output:
	// one
	// two
}
