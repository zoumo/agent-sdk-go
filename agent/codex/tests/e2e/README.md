# Codex MCP wire matrix

With authorization to run Codex, use an absolute path to the Codex CLI
`0.174.0`. The check is disabled by default and forbidden in CI.

```sh
CODEX_E2E_MODERN_MCP=1 CODEX_E2E_CLI=/absolute/path/to/codex \
  mise run sdk:test:system-integration -- codex modern-mcp
```

Run a single cell by selecting a transport (`stdio` or `http`), server mode
(`modern-only` or `dual`), and operation (`open`, `cold-resume`, or `warm-attach`).

```sh
CODEX_E2E_MODERN_MCP=1 CODEX_E2E_CLI=/absolute/path/to/codex \
  mise exec -- go test -count=1 -v ./agent/codex/tests/e2e \
    -run '^TestCodexModernMCP$/^http$/^dual$/^cold-resume$'
```

Each cell launches an SDK-owned app-server with a temporary Codex home, a
loopback Responses endpoint, and an MCP test peer. It does not load a model
credential or use Replay. The Responses endpoint asks Codex to call a tool that
Codex advertised and checks its returned value before completing the turn.
The MCP peer logs the requests it sees, including rejected requests. The test
checks the first request and the fresh `tools/call` for version `2026-07-28`. It
also checks header and body agreement over Streamable HTTP. The loopback HTTP
fixture closes each connection after a response. This probe does not cover
HTTP keep-alive behavior or output from a hosted model.

For a cold resume, the test stops the first core and checks that the new
app-server has no loaded threads before resuming the original ID. For a warm
attach, the original app-server must still list the thread after SDK `Close`.
The first request may belong to the existing MCP peer if Codex reuses that peer.
Neither resume path creates a replacement thread.

To check the peers without running Codex or recording anything, run:

```sh
mise exec -- go test -count=1 -v ./agent/codex/tests/e2e \
  -run '^TestCodexMCP(FixtureWire|ControlledResponses)$'
```
