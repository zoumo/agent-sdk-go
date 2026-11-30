# SDK harness 更新记录

## 2026-12-01

* [统一历史回放](modules/agent/events.md#历史回放流)通过同一事件流交付历史、完成标记和实时事件。

## 2026-12-01

* [统一历史回放](modules/agent/design.md#恢复并读取历史)定义可选的两阶段恢复、内容记录和完成证据。[Codex](modules/codex/native-protocol.md#附着历史读取)定义读取边界及兼容路径。

## 2026-11-30

* [维护规则](AGENTS.md)区分协议兼容范围、设计确认与运行证据。SDK 仿真按 [Replay 执行报告](modules/replay/mock.md#executionreport)读取回放结论，并单独验证 SDK 业务结果。

* SDK 通过包名公开合同和示例入口，供下游从 GitHub 安装。

* [维护规则](AGENTS.md#okf-文档与引用)采用 OKF 0.3 的路径解析规则，允许注明外部来源。仓库检查 Git 可见的 Markdown 本地引用边界。
* [统一实时事件](modules/agent/events.md)提供由 SDK 维护的分支示例和供宿主扩展的信封字段。
