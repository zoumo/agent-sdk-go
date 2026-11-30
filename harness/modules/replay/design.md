---
type: Module Design
title: Replay 录制与回放架构
description: 定义 fixture、不可变材料、execution、官方验证与 SDK 消费者的归属和结算顺序。
status: stable
---

# Replay 录制与回放架构

Replay 为 SDK 提供可重复的原生协议对端。录制时，真实或受控对端处理请求，Replay 采集交互；回放时，Replay 根据固定材料核对请求、交付响应和通知。SDK 或官方 driver 发起业务操作并判断是否达成用户目标。SDK 的生产会话独立于 Replay。

## 一份材料，多次执行

| 对象 | 所有者与生命周期 |
| --- | --- |
| Fixture | 调用方创建和清理的隔离环境。prepare 恰好接收一个官方 case、消费者 plan 或已有 recording，将所需来源复制进 fixture。 |
| Material 与 current recording | Material 封存一次采集的 plan、来源、原始协议、历史材料及其身份清单。Current 指向 fixture 选中的完整 recording。消费者 plan 初始没有 current，已有 recording 可以直接成为 current。 |
| Execution | 一次 record 或 mock 拥有一组已声明连接、各自的运行环境、receipt 和终态。一个 fixture 内的不同 execution 串行；同一 execution 的多个连接可按声明并发加入。 |
| Verification | 官方 driver 对一份指定 material 的业务验证，绑定 driver 身份和实际参与的 mock execution。消费者的业务断言由消费者保存。 |

## 写入、读取与失败边界

1. **录制。** Record 采集双向原生帧和相关恢复材料。只有材料封闭且身份校验通过，才能原子发布新的 current。提交前失败保留旧 current；提交后通知或业务断言失败，保留已发生的发布事实并单独报告失败。
2. **严格回放。** Mock 从选定 material 派生独立的执行环境。原始帧保留方向、通道、顺序、连接时段及 wire JSON，保留未知字段和数字字面量。按录制顺序交付服务端帧，在依赖客户端请求的位置等待并比对完整消息。只有协议适配规则明确允许的关联 ID 可以重新绑定。缺帧、多余客户端字节、提前 EOF、超时和清理失败各自可见。失败的 mock 保留诊断，原 material 可供下一次独立执行。
3. **验证与采用。** 协议 execution 记录匹配、完整消费、退出和清理；官方 driver 或当前 SDK 另行记录业务目标。官方验证绑定精确材料和对应执行。审核采用需要材料来源、资格及完整证据；导出只复制 current material 的原字节。
4. **清理。** 调用方在所有已声明连接结算、进程与端点释放后清理自己创建的 fixture。部分成功、取消和未完成连接必须能区分；不能把某个连接成功当成整个 execution 成功。

## CLI、库和 SDK 的交接

CLI 和 Go 库共享 prepare、record、mock、export 的材料与执行语义。CLI 承载进程、标准流、退出状态和官方 driver 编排。库还支持调用方提供流，在同一进程内运行严格 mock。两种入口对同一份材料使用相同的匹配条件。

进程内 mock 启动时先返回 execution 身份和实际运行环境。SDK 使用这次 execution 的环境打开自己的读写端，持续消费输出。Replay 在必需帧及握手均已处理后发出完整消费信号；宿主这时半关闭 SDK 输入，并继续读取到 EOF。等待连接终态后，再核对所有声明连接的汇总报告。只有严格匹配、完整消费、客户端 EOF 和资源清理都满足，协议执行才通过。启动后发生错误或取消也要等待已经领取的连接结算。

用同一份材料做两次验收有不同含义：官方 driver 回放可验证材料适合该 driver；当前 SDK 从公开接口重新发请求并检查业务结果，才能证明本版本覆盖了该场景。[测试分层](../../principles/testing.md)
