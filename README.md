# agent-sdk-go

Go clients for the Codex app-server, Claude Code CLI, and Pi RPC. The SDKs use the
`github.com/zoumo/agent-sdk-go` module and require Go 1.27 or newer.

| If you need | Use | Get started |
|---|---|---|
| Codex protocol types, turn operations, or saved thread queries | `github.com/zoumo/agent-sdk-go/client/codex` | [Codex SDK](client/codex/README.md) |
| Claude protocol types, CLI options, or saved session queries | `github.com/zoumo/agent-sdk-go/client/claude` | [Claude SDK](client/claude/README.md) |
| Pi native RPC commands, responses, and events | `github.com/zoumo/agent-sdk-go/client/pi` | [Pi SDK](client/pi/README.md) |
| Replay a capture, record a fixture, or install the Replay CLI | `github.com/zoumo/agent-sdk-go/replay` | [Replay](replay/README.md) |
| Browse SDK behaviors, admission checks, and provider coverage | `github.com/zoumo/agent-sdk-go/replay` | [SDK behavior catalog](replay/docs/behavior-catalog.md) |
| The same live session API for Codex, Claude, and Pi | `github.com/zoumo/agent-sdk-go/agent` and one adapter per Core | [Unified Agent and examples](agent/README.md) |

The native SDKs have separate `client/codex/types` and `client/claude/types` packages. Use the
native SDK for protocol-specific controls and saved history even when your
application uses `agent` for live sessions. See the [dependency rules](docs/architecture.md).

See the [Agent version support list](docs/agent-support.md) for runtime requirements and verified version ranges.

## Configure an Agent process environment

Set `Env` on the process options to load literal values or file
references. The SDK reads local paths before launch. For example, use
`codex.StdioOptions.Env` to configure the app-server.

```go
declaration := processenv.Declaration{
	EnvFrom: []processenv.ImportSource{
		{FileRef: &processenv.FileRef{Path: "/etc/agents/defaults.env"}},
	},
	Env: []processenv.NamedValue{
		processenv.Literal("CODEX_HOME", "/srv/agents/codex"),
		{
			Name: "OPENAI_API_KEY",
			ValueFrom: &processenv.ValueSource{
				FileKeyRef: &processenv.FileKeyRef{Path: "/run/secrets/agent.env", Key: "API_KEY"},
			},
		},
	},
}
```

Import `github.com/zoumo/agent-sdk-go/processenv`. Use `claude.Options.Env`,
`pi.Options.Env`, or `antigravity.ProcessOptions.Env` for the other native
clients.

For all four [unified adapters](agent/README.md#launch-and-connect), move
the process environment declaration to `Config.Launch.Env`. Leave `Env` unset
to inherit the host environment. Codex `Config.Connect` attaches to an
existing app-server and cannot change its environment.

If your application also needs to inspect the environment, call
`declaration.ResolveForDir(workDir)` to resolve once. Use `Snapshot.LookupEnv`
for lookups and `Snapshot.Declaration()` as the complete `Env` for launch. For
caller-owned streams, use `Snapshot.Entries()` to start the peer and pass the
same snapshot to the client.
See the [process environment contract](harness/modules/client/design.md#process-environment-declarations).

This is a breaking Go API change. Move `Environment` declarations to `Env`.
Replace inherited `KEY=value` overlays with `Env` literals or
`processenv.Declaration{}.WithOverrides(entries...)`. Replace a full `Env`
slice or an `Env` slice with `ReplaceEnv: true` with `processenv.Complete(entries)`.
Use `processenv.Complete(nil)` for an explicitly empty environment.
On Windows, include `SYSTEMROOT` in a complete environment for a local
launch. An empty snapshot is still valid for offline use and caller-owned
streams.

| If you are | Read |
|---|---|
| Testing an SDK or Replay change | [Test execution guide](docs/testing.md) |
| Running an SDK against a recorded case | [Simulation guide](tests/simulation/README.md) |
| Looking up contracts or terms | [SDK design harness](harness/index.md), [documentation index](docs/index.md), [glossary](GLOSSARY.md) |
| Preparing a release | [Release checks](docs/testing.md#release-preparation), [licenses and attribution](NOTICE) |
