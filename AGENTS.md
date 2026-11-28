# Agent guide

Read the standards relevant to the task:

- SDK, protocol, module, dependency or path changes: [development standards](docs/architecture.md).
- Tests, helpers or generators: [testing standards](docs/testing-standards.md).
- Test and build commands: [test execution guide](docs/testing.md).
- Recording evidence: [recording and fixture provenance](tests/simulation/README.md#fixtures-仿真录制与测试输入).

Use Go 1.26 or newer. Use mise for repository checks, builds, and release validation. Preserve native protocol contracts and recording
provenance. Default validation is offline. Real Agent checks and new recordings require
explicit authorization.

Documentation changes follow the [documentation rules](docs/AGENTS.md). Find design contracts in the [documentation index](docs/index.md).
