package opencode

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func sourceText(testingT *testing.T, path string) string {
	testingT.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		testingT.Fatal("runtime caller unavailable")
	}
	data, err := os.ReadFile(filepath.Join(filepath.Dir(file), "..", "..", path))
	if err != nil {
		testingT.Fatal(err)
	}
	return string(data)
}

func requireSource(testingT *testing.T, path, snippet string) {
	testingT.Helper()
	if !strings.Contains(sourceText(testingT, path), snippet) {
		testingT.Fatalf("missing OpenCode lifecycle contract %q in %s", snippet, path)
	}
}

func TestFormalOpenCodeLifecycleStart(testingT *testing.T) {
	requireSource(testingT, "agent/opencode/core.go", "func (c *Core) Start")
	requireSource(testingT, "agent/opencode/core.go", "corelease.NewShared")
	requireSource(testingT, "agent/opencode/launch.go", "launch(ctx")
	requireSource(testingT, "agent/opencode/session.go", "if s.promptID != \"\"")
}

func TestFormalOpenCodeLifecycleCancel(testingT *testing.T) {
	requireSource(testingT, "agent/opencode/launch.go", "startup.Done()")
	requireSource(testingT, "agent/opencode/launch.go", "child.stop()")
	requireSource(testingT, "agent/opencode/core.go", "releaseConnection")
}

func TestFormalOpenCodeLifecycleDisconnect(testingT *testing.T) {
	requireSource(testingT, "client/opencode/events.go", "func (s *Stream) Recv")
	requireSource(testingT, "agent/opencode/core.go", "defer conn.finishRead()")
	requireSource(testingT, "agent/opencode/core.go", "s.incoming.Close(conn.cause)")
	requireSource(testingT, "agent/opencode/core.go", "close(conn.done)")
	requireSource(testingT, "agent/opencode/events.go", "s.incoming.Pop(s.lifetime)")
	requireSource(testingT, "agent/opencode/events.go", "s.stream.ObservationEnded(s.receive())")
	requireSource(testingT, "agent/opencode/session.go", "BeginClose")
	requireSource(testingT, "agent/opencode/session.go", "s.incoming.Abort(end.Cause)")
	requireSource(testingT, "client/opencode/client.go", "events:   pool(0)")
	requireSource(testingT, "client/opencode/client.go", "wire.WithHTTPClient(client.control)")
}

func TestFormalOpenCodeLifecycleRecovery(testingT *testing.T) {
	requireSource(testingT, "agent/opencode/core.go", "func (c *Core) Resume")
	requireSource(testingT, "agent/opencode/resume.go", "Location.Directory != s.dir")
	requireSource(testingT, "agent/opencode/resume.go", "resume(ctx")
}

func TestFormalOpenCodeLifecycleLateResponse(testingT *testing.T) {
	requireSource(testingT, "agent/opencode/events.go", "func owner")
	requireSource(testingT, "agent/opencode/events.go", "if id != s.id")
	requireSource(testingT, "agent/opencode/session.go", "if !s.findSubmission(ctx, id) && !s.promptRecorded()")
	requireSource(testingT, "client/opencode/session.go", "item.SessionID != sessionID")
}

func TestFormalOpenCodeLifecycleClose(testingT *testing.T) {
	requireSource(testingT, "agent/opencode/session.go", "Release:            func() { c.leases.SessionClosed(s) }")
	requireSource(testingT, "client/opencode/client.go", "func (c *Client) Close")
	requireSource(testingT, "client/opencode/client.go", "ErrClosed")
}
