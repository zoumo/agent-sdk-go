---
type: Module Design
title: Codex 原生协议
description: 定义 app-server schema 的来源、可重复生成的范围及逐方法的兼容边界。
status: stable
---

# Codex 原生协议

## 协议来源与生成

输入基线为官方 Codex app-server **0.177.3**，提交 `58a34cdec07973026e933ce8ee6d436df11d22b9`。客户端请求、服务端反向请求与通知分别取自官方注册表。每项方法记录稳定与实验 schema 的覆盖、所需实验开关及 SDK 支持方式。

1. 校验官方预计算实验导出包的 Git blob 和聚合 schema 摘要。选择 SDK 支持的根定义，递归收齐引用并冻结完整输入。稳定导出用于比较方法覆盖范围。
2. 从同一份输入生成原生值类型和合成编解码往返用例。离线重复生成应得到相同结果。变更根定义或类型映射时，同时更新两类产物。
3. 原生客户端单独维护传输、封包、请求关联与 Session 控制。解码保留缺省、显式空值、未知变体、扩展字段和数字字面量。adapter 将有明确语义的原生事实映射到[统一事件](../agent/events.md)。

## 兼容性

0.177.3 标识生成输入。真实运行结果以对应执行报告为准，固定录制保留各自的采集版本。SDK 按方法与场景说明支持范围，未声明连续的 CLI 或 app-server 版本区间。注册表也包含导出包省略的方法。判断某项操作能否使用，需要分别确认 SDK 是否提供类型或工作流、连接是否启用所需实验能力，以及目标服务器是否接受请求。

`ThreadTurnsListResponse.Data` 使用 `[]ThreadTurnsListTurn`。分页条目和普通 `Turn` 都以原生 `ID` 关联，均可带 `ClientTurnID`。分页条目以扁平字段保留 turn 内容，另以 `Metadata` 表达可选的记录页和独立游标。0.177.3 仅在实验导出中包含分页 `metadata` 及启动与恢复的 `useSearchMcp`。

启动与恢复参数提供 `UseSearchMCP`。独立和命名空间内的动态函数以 `OutputSchema` 接受任意 JSON。消息审核结果提供 `PromptWellbeingResults`。以上具名字段均区分缺省、显式 null 和有效值。图像生成条目的 `ImageMetadata` 可缺省，存在时必须为对象。`UnknownFields` 只保留当前对象未识别的成员。编码时其中任何键与已知成员重名均报错，即使具名字段缺省。未知联合变体仍由 `Unknown` 保留。

## 初始化实验 API

`NewStdio`、`NewStreams`、`NewRemote` 和统一 Codex Core 对连接使用同一初始化规则。SDK 在 `initialize` 中补齐省略的 `capabilities.experimentalApi` 为 `true`，并保留显式 `false` 与其他握手字段。该值适用于连接上的全部 thread 和实验 API。会话级工具注册仍由调用方在打开或恢复时指定。 [会话级 DynamicTools](../agent/session-options.md#会话级-dynamictools)

## 本地 app-server 的退出与释放

`NewStdio` 启动并拥有一个 app-server。原生 Client 和使用该 Client 的统一 Codex Core 通过 `LocalProcess` 提供同一进程的证据，即使 Core 从未打开 Session。Core 成功启动后可取得证据，停止后仍可读取结果。`NewStreams` 和 `NewRemote` 不拥有子进程，不提供此证据。

`WaitExit` 返回进程所有者唯一一次 `Wait` 的结果。进程所有者先接纳主动关闭、后记录退出时，`Expected` 为 `true`。零退出码不代表主动关闭。关闭单条 Session 不登记关闭共享进程的意图。打开或清理中的 Session 仍会阻止 `Core.Stop`。输出 EOF 与事件流终止不证明进程已退出。

`WaitRelease` 返回共享连接的清理结果。成功表示 SDK 已回收共享连接的句柄，并已把连接接纳的输出交给各 Session 的事件路径。各 Session 仍通过自己的流完成观察和交付。此结果不替代 `Session.Close` 或 `Core.Stop`。[本地子进程生命周期](../agent/design.md#本地子进程生命周期)定义重复读取及取消语义。

## 升级验收

登记新提交、材料摘要及许可。比较稳定与实验导出中的增删和变更，核对方法覆盖与生成差异，对缺省、空值和未知分支执行往返检查。用固定录制核对请求、反向回答及通知的顺序。声明服务器行为时，须给出相应 CLI 或远端目标与传输场景。[测试分层](../../principles/testing.md)

## 附着历史读取

`ResumeWithReplay` 使用已启动 Core 的同一连接。恢复前读 metadata，验证指定 ID、cwd、持久主 thread、来源和初始化 home 范围。冷恢复允许 notLoaded 转为 idle 及其已知的加载字段变化。仅在此转换期间，允许此前缺省或为 null 的 `daybreakProgramPropagationEnrolled` 变为原生布尔值。恢复响应与之后的 metadata 读取须一致。恢复后确认原生响应和 metadata 对应同一来源。返回的来源对象保留 nativeHome 和恢复后的 thread，供宿主保存恢复材料。

- 分页源提供 `itemsBackwardsCursor` 时，从该游标降序读一条以定位包含的上界，再按原生升序读取。正向读取遇到相同 turn ID 和 item ID 时，先核对完整原生条目，含扩展字段。一致时交付该条目并结束。内容变化时立即失败，消费者只保留此前已交付的前缀。游标无法解析、分页失败或在到达上界前耗尽均失败。显式 null 表示分页源无保留条目。
- 缺少游标，或源未声明分页模式且游标为 null 时，以 full 视图升序分页枚举已结算的 turns 及其 items。每级分页以显式 null 证明结束，重复、空或缺失游标失败。第二次读取核对有序页面及扩展字段。明确的 legacy 源通过两次包含 turns 的完整 thread/read 核实有序内容。
- 读取完成前再核对 thread metadata。接纳记录的范围限于保留的 userMessage、agentMessage、reasoning、commandExecution、mcpToolCall 和 dynamicToolCall。contextCompaction 作为原生控制证据，其余缺少转换的内容导致读取失败。
- 单条记录的原生 JSON 为 ThreadItemEntry，legacy 读取用原生 turn ID 和原生 item 组成同一结构。记录附带分页、原生 home 及时间来源。存在时优先使用 completedAtMs，其次使用 startedAtMs。保留内容与摘要两种 reasoning 表达的原文。工具调用与结果共享 item ID，按保存的状态和输出生成。
