---
type: Development Standard
title: SDK 测试规则
status: stable
description: "Defines test layers, isolation requirements, and the evidence that Go tests must provide for SDK acceptance."
tags: [testing, acceptance, development]
sources:
  - id: acceptance-guide
    resource: "sdk/validation-cases.md"
    title: "SDK acceptance guide"
  - id: istqb-test-levels
    resource: "https://istqb.org/wp-content/uploads/2024/11/ISTQB_CTFL_Syllabus_v4.0.1.pdf#page=29"
    title: "ISTQB CTFL v4.0.1 §2.2.1"
---

# Testing standards

Apply these rules to Go tests and generated Go tests. Execution commands and
validation results are maintained separately and must reference these rules.
Map each acceptance target to native evidence and public SDK checks. Report
the outcomes from the corresponding test runs. [SDK acceptance guide](sdk/validation-cases.md)

## 测试层级

本规范覆盖原生客户端、统一 `agent` 接口、各 provider adapter 和共用的 MCP 配置。
按用例的被测对象和主要断言选定主测层。通过公开接口验证局部交接的用例归组件集成测试。
回放、仿真、冒烟和 E2E 描述执行方式或流程范围。
[ISTQB CTFL v4.0.1 §2.2.1](https://istqb.org/wp-content/uploads/2024/11/ISTQB_CTFL_Syllabus_v4.0.1.pdf#page=29)

| 层级 | 被测范围与依赖 | 时机与通过证据 |
|---|---|---|
| 组件测试（Component Testing） | 隔离验证协议类型、配置校验、事件投影和交互状态规则。使用局部数据或受控替身。 | 开发和常规 CI。预期值、错误分类和状态断言通过。 |
| 组件集成测试（Component Integration Testing） | 验证 adapter、client、传输和本地资源的交接。用受控协议对端或本地进程检查配置传递、EOF、取消、背压和错误传播。 | 开发和常规 CI。核对映射后的请求、业务事件、交接结果和资源清理。 |
| 系统测试（System Testing） | 从公开 SDK 接口运行完整用户流程和离线示例。固定录制仿真由 Replay 提供协议对端，当前 Go SDK 执行流程。 | 开发和常规 CI。核对业务目标、严格协议匹配、完整消费和清理。必需仿真用例缺材料或目标未验证时，门禁失败。 |
| 系统集成测试（System Integration Testing） | 使用已安装的 Agent CLI 或外部服务验证实际接点。例如 Codex WebSocket 鉴权和重连、Claude 启动和会话身份、Pi CLI 对接回环模型。 | 按场景显式执行。记录 CLI 与版本、是否调用真实模型、触发的断言和清理结果。未执行或跳过时报告未验证。 |
| 验收测试（Acceptance Testing） | 从独立消费者验证候选 SDK 提交或版本。获取指定版本，编译公开 import 和示例，用合成输入检查可观察行为。 | 同仓 PR 和发布候选使用适用的消费者门禁。结果绑定检出的 SHA 和实际获取的模块。若发布目标要求真实 Agent 短闭环，单独记录实际执行证据。 |

默认测试覆盖前三层。CI 先准备工具链和依赖，离线执行测试并关闭真实 CLI
开关。race 是执行模式。格式、lint、vet、生成一致性、构建和依赖检查各自保留结果。
公开命令和 CI 条件见[测试指南](testing.md)。Replay 的测试边界见[开发规范](../replay/docs/development.md#测试层级)。

## 录制与仿真证据

用户故事的验证 case 描述真实可执行、可录制的使用流程。仿真和真实执行共享用户目标、
前置条件和验收语义。人工故障、极限边界和竞态由组件或组件集成测试覆盖。合成输入与回执
保留 synthetic 身份，独立于用户故事的录制证据。[共同验收](sdk/validation-cases.md)

仿真由被测 SDK 的公共接口发起请求。把已录制的客户端帧直接送入 mock 只证明协议自回放。
固定门禁由 Go 测试进程执行，并构建与当前 SDK 同版本的 driver。driver 在独立进程中
保留自己的环境和工作区。门禁按[固定索引与采用规则](../tests/simulation/docs/design.md#审核采用与固定回归门禁)
核对录制资格和覆盖。材料缺失、损坏或必需目标未达成时保留失败证据。归档失败时门禁报错，
并保留短物理运行目录。显式输出目录由调用方管理。

分别记录源录制、实际官方 driver 的回放结果、当前 Go SDK 的仿真结果和当前真实 Agent
接点的结果。录制证据要分别核对业务目标、采集完整性和清理。官方 SDK 的合格录制可以
成为 Go SDK 仿真的输入。当前 Go SDK 的兼容结论需要相应的业务断言和实际执行范围。
真实检查缺前置条件、被跳过或未触发目标时，记录未执行或未验证及原因。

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
