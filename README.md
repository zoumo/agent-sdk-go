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

## Configure an Agent process environment

Set `Environment` on the process options to load literal values or file
references. The SDK reads local paths before launch. For example, use
`codex.StdioOptions.Environment` to configure the app-server.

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

Import `github.com/zoumo/agent-sdk-go/processenv`. Use `claude.Options.Environment`,
`pi.Options.Environment`, or `antigravity.ProcessOptions.Environment` for the
other native clients. For unified adapters, set `codex.Config.Stdio.Environment`
or the Claude, Pi, or Antigravity `Config.Environment` field.

If your application also needs to inspect the environment, call
`declaration.Resolve(nil)` to inherit and resolve once. Use `Snapshot.LookupEnv`
for lookups and `Snapshot.Entries` as the complete `Env` for launch. For Pi
and Antigravity, set `ReplaceEnv` when passing a complete environment. For
caller-owned streams, use the same snapshot to launch the process and connect.
See the [process environment contract](harness/modules/client/design.md#process-environment-declarations).

| If you are | Read |
|---|---|
| Testing an SDK or Replay change | [Test execution guide](docs/testing.md) |
| Running an SDK against a recorded case | [Simulation guide](tests/simulation/README.md) |
| Looking up contracts or terms | [SDK design harness](harness/index.md), [documentation index](docs/index.md), [glossary](GLOSSARY.md) |
| Preparing a release | [Release checks](docs/testing.md#release-preparation), [licenses and attribution](NOTICE) |
