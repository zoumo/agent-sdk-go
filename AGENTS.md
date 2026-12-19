# Agent guide

Read the standards relevant to the task:

- Agent upgrades, runtime support claims or recording baseline changes: [support policy](docs/agent-support.md) and [upgrade runbook](docs/agent-upgrade.md).
- SDK, protocol, module, dependency or path changes: [SDK design](harness/index.md) and [development standards](docs/architecture.md).
- Tests, helpers or generators: [test levels](harness/principles/testing.md) and [test implementation standards](docs/testing-standards.md).
- Test and build commands: [test execution guide](docs/testing.md).
- Recording evidence: [recording and fixture provenance](tests/simulation/README.md#fixtures-仿真录制与测试输入).

Use Go 1.27 or newer. Use mise for repository checks, builds, and release validation. Preserve native protocol contracts and recording
provenance. Default validation is offline. Real Agent checks and new recordings require
explicit authorization.

The [SDK harness](harness/index.md) is authoritative for repository design. Before writing under it, follow the [harness authorization rules](harness/AGENTS.md). For guides and implementation references, follow the [documentation rules](docs/AGENTS.md).
