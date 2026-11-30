---
type: Development Standard
title: SDK 测试规则
status: stable
description: "Defines test layers, isolation requirements, and the evidence that Go tests must provide for SDK acceptance."
tags: [testing, acceptance, development]
sources:
  - id: acceptance-guide
    resource: "../harness/acceptance/validation-cases.md"
    title: "SDK acceptance guide"
  - id: istqb-test-levels
    resource: "https://istqb.org/wp-content/uploads/2024/11/ISTQB_CTFL_Syllabus_v4.0.1.pdf#page=29"
    title: "ISTQB CTFL v4.0.1 §2.2.1"
---

# Testing standards

Apply these rules to Go tests and generated Go tests. Execution commands and
validation results are maintained separately and must reference these rules.
Map each acceptance target to native evidence and public SDK checks. Report
the outcomes from the corresponding test runs. [SDK acceptance guide](../harness/acceptance/validation-cases.md)

## 测试层级

[SDK 与 Replay 的测试分层](../harness/principles/testing.md)定义五个层级的被测对象、依赖和通过条件。执行命令见[测试指南](testing.md)。

## 录制与仿真证据

按[证据归属](../harness/principles/testing.md#证据如何归属)分别报告源录制、官方 driver 回放、当前 SDK 仿真和当前真实 Agent 接点。SDK 的用户目标与断言见[共同验收](../harness/acceptance/validation-cases.md)。

## 测试编写规则

- Use `github.com/stretchr/testify/assert` and `require` for assertions. Use
  `require` when later steps depend on the check; use `assert` for independent
  checks that can continue and report additional failures.
- Prefer `testify/suite` for shared setup/teardown, client lifecycle and related
  stateful scenarios. Use named table-driven cases for single-function checks;
  suite methods may contain table-driven subtests. Avoid wrapping a second
  lifecycle/assertion framework inside suite.
- Suite tests run sequentially: do not call `t.Parallel` inside them. Preserve
  concurrent, synctest and timing-sensitive coverage with native `testing`
  tables/subtests where needed. Keep internal worker concurrency and barriers.
- Never call `require`/`FailNow` from a worker goroutine. Collect worker and
  callback outcomes through channels, synchronization or a bounded collector,
  then assert on the owning test goroutine. Preserve cleanup and cancellation.
- Preserve all cases, expected values, error classifications, unknown-field
  checks, backpressure, cancellation and race assertions. Do not lower coverage,
  loosen deadlines or substitute mocks for recorded protocol replay to make a
  migration pass.
- Keep Go `Example` output contracts, `TestMain`/subprocess dispatch, testing
  entry points, helpers, cleanup, environment management and explicit live skips
  native where those APIs are required. Helpers should serve a concrete protocol
  or synchronization need; suite does not implement a fake agent or replay peer.
- Change the generator for generated tests, then regenerate and verify. Preserve
  every schema case and its native type/data; do not hand-edit only the output.
- Keep explicitly enabled real CLI/agent checks under the tested client or adapter
  in its `tests/e2e` directory.
  Retain opt-in gates and default skips. Document initialization/transport-only
  probes accurately; the directory name does not prove full model/task coverage.
- Keep capability, source inspection, offline/synthetic tests and real recording
  evidence separate. A skipped live check is not a live pass. Default tests and
  CI do not run real agents or collect recordings.

Cross-provider native assertions live in `client/tests/`. Cross-adapter assertions
for the unified contract live in `agent/tests/`. Keep provider-specific tests
with the tested client or adapter. Shared synthetic peers and fixture helpers
live in `internal/testsupport/`.

The SDK simulation process accepts a single request with supplied peers. Native
and adapter scenarios own their business assertions. The runner validates
provenance and checks typed reports. Each child-delivery policy and each remote
main or probe run needs its own complete report.

Keep pure protocol matching tests with Replay. Keep SDK integration checks for
original request handles, event delivery, cancellation, and transport cleanup
with the SDK code. Synthetic inputs establish code integration evidence.
