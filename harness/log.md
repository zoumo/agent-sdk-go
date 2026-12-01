# SDK harness 更新记录

## 2026-12-02

* [Antigravity ACP 原生协议](modules/antigravity/native-protocol.md)成为稳定合同。[Provider 能力矩阵](modules/agent/provider-matrix.md)和 [Session 配置](modules/agent/session-options.md)记录适配器能力与配置映射。[统一事件](modules/agent/events.md#事件信封)和 [TypeSpec](modules/agent/events.tsp)加入可选的 `native` 实时帧。

## 2026-12-01

* [Provider 能力矩阵](modules/agent/provider-matrix.md)按 A/B/C/D 四组汇总 Codex、Claude、Pi 的能力差异，并收录 Antigravity ACP 的 `draft` 候选评估。[统一 Agent](modules/agent/design.md#能力接口)采用 7 域 `Capabilities`、`ToolOptions` 和 `EffectiveTools`。

* [统一历史回放](modules/agent/events.md#历史回放流)通过同一事件流交付历史、完成标记和实时事件。

## 2026-12-01

* [统一历史回放](modules/agent/design.md#恢复并读取历史)定义可选的两阶段恢复、内容记录和完成证据。[Codex](modules/codex/native-protocol.md#附着历史读取)定义读取边界及兼容路径。

## 2026-11-30

* [维护规则](AGENTS.md)区分协议兼容范围、设计确认与运行证据。SDK 仿真按 [Replay 执行报告](modules/replay/mock.md#executionreport)读取回放结论，并单独验证 SDK 业务结果。

* SDK 通过包名公开合同和示例入口，供下游从 GitHub 安装。

* [维护规则](AGENTS.md#okf-文档与引用)采用 OKF 0.3 的路径解析规则，允许注明外部来源。仓库检查 Git 可见的 Markdown 本地引用边界。
* [统一实时事件](modules/agent/events.md)提供由 SDK 维护的分支示例和供宿主扩展的信封字段。
