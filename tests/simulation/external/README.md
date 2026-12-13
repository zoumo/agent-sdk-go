# Background work consumer recordings

The catalog has no official driver binding for these specific native timelines.
Use the consumer recorder and strict mock for external evidence. The native
driver below calls JSON-RPC or stream-JSON directly. The SDK simulation and
adapter tests provide separate evidence for the Go contracts.

| Scenario | Native assertions |
| --- | --- |
| `codex-cross-turn` | Originating Turn completes with its command still active. The late command result retains the original thread, Turn, item, output and exit code. |
| `codex-terminal-stop` | A and B have distinct process IDs in the native list. Native terminate targets A during foreground work. A reaches its stop terminal, B stays listed and completes naturally, and the foreground emits its marker and completes. |
| `claude-bash-idle` | A background Bash call returns. The foreground becomes Idle while the same task remains listed. The matching task reaches its terminal, the list clears, and the automatic continuation reaches Running and settles. |
| `claude-bash-stop` | Stop targets one of two live Bash tasks during foreground Bash. A stops, B remains listed and completes naturally, and the foreground completes with its marker. |
| `claude-agent-stop` | Two native background Agent tasks use a bounded fixture gate. Stop targets A during a separate foreground Bash. After the foreground emits its marker and B is confirmed live, the host releases B to finish. |
| `pi-bash` | Ordinary and detached Bash both return their tool result before `agent_settled`. A separate OS receipt confirms the detached process outlives settlement and exits naturally. |
| `antigravity-async` | ACP delivers text while the exact async command is pending, then delivers the tool terminal before the `session/prompt` response. |

## Collect and verify

Use Codex CLI 0.177.3, Claude Code 2.1.341, Pi 1.9.1 or Antigravity 1.5.27.
Route inference to `group/worker`. Use an isolated
Codex configuration with just the selected Magpie provider and an isolated
Claude configuration with just its model endpoint and credentials. Set
`CLAUDE_CODE_SUBAGENT_MODEL=group/worker` for the Agent scenario during
`prepare`. Keep configuration and evidence in private storage. For reproducible
input use an empty, disposable project with no project instructions.

Create a consumer plan per scenario with the matching `agentType`, the scenario
name as `caseId`, `driverProfile: "consumer"`, `model: "group/worker"`, and the
absolute `project` path. For Pi use an isolated provider named `worker-fixture`
with model `group/worker` and the existing worker endpoint. Use
`worker-fixture/group/worker` as the Pi plan model. For Antigravity use
`antigravity-async-command` as the case ID and `magpie/group/worker` as the model.
The plan schema and credential handling are in the
[consumer recording guide](../../../replay/docs/consumer-recording.md).

```sh
umask 077
agent-replay prepare --agent "$provider" --plan "$plan" --fixture-dir "$fixture"
python3 tests/simulation/external/background.py "$scenario" \
  "$fixture/runtime/routes/record.json" "$evidence/record.jsonl" "$native_cli"
agent-replay export --fixture-dir "$fixture" --output "$evidence/export"
python3 tests/simulation/external/background.py "$scenario" \
  "$fixture/runtime/routes/mock.json" "$evidence/mock.jsonl"
```

Pass `--gate-dir /absolute/new/gate` to Claude Agent record and the same path
to mock. The gate directory is created by the recorder. Pass a new
`--os-evidence /absolute/new/process.jsonl` to Pi record and leave it outside the
fixture. Antigravity record accepts `--settings /absolute/magpie-settings.json`.
Capture the backend route alongside the ACP receipt if the CLI uses a
test-only loopback relay to select the worker model.

Keep the driver output alongside the launcher receipts. For record, require
`publicationCommitted: true`. For mock, follow the final receipt to the
connection report and require `fullConsumption`, `clientEOF` and
`cleanupComplete`. Compare the material identity and hashes against the export.
A business check failure or credential quarantine invalidates the attempt.
Release the fixture after retaining the reviewed evidence.

For SDK simulation, use the external export selector from the
[simulation runbook](../README.md). A native stop receipt alone grants no
unified cancellation authority for Codex terminals.

The opt-in `TestUnifiedBackgroundAgentCancel` consumes `Status()` and
`Events()`, round-trips the live token through JSON, calls
`CancelBackground`, and verifies the foreground result and B's continued
presence. It uses a disposable Claude configuration and session. Enable
`SDK_REAL_AGENT_E2E=1`, `CLAUDE_E2E=1`, and set `CLAUDE_E2E_CLI` and
`CLAUDE_E2E_MODEL` before running it.
