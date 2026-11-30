---
type: Contract
title: SDK TypeSpec 合同
description: 统一运行时操作、值类型与实时事件的声明入口及校验方式。
status: stable
---

# SDK TypeSpec 合同

从 [main.tsp](main.tsp) 编译完整合同。以下声明共同位于 `AgentSDK` 命名空间。

| 声明 | 用途 |
| --- | --- |
| [运行时接口](../modules/agent/runtime.tsp) | Core 启停与打开 Session、当前附着上的操作、能力与回执。句柄上的调用表示进程内逻辑操作。 |
| [事件](../modules/agent/events.tsp) | 实时事件信封及按 type 绑定的 payload 分支。 |
| [值类型](../modules/agent/values.tsp) | JSON 值、内容块和交互请求与回答。 |

Markdown 模块设计补充身份归属、排序、结算和跨字段校验。TypeSpec 表达逻辑接口和已经定义的 JSON 值；它不指定网络传输。原生协议按[提供方的维护方式](../modules/native-protocol/design.md)演进。

在仓库根执行以下命令，使用 TypeSpec 1.17.0 验证所有导入，把警告视为错误，并禁用生成输出。

```sh
npm exec --yes --package=@typespec/compiler@1.17.0 -- tsp compile harness/typespec/main.tsp --no-emit --warn-as-error
```
