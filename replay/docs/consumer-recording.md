---
type: Guide
title: 录制并回放消费者的 SDK 交互
description: "说明如何用 consumer plan 准备 fixture、通过 SDK 录制交互、回放 current recording 并释放资源。"
tags: [recording, replay, fixture]
---

# 录制并回放消费者的 SDK 交互

用自己的 SDK 启动 `agent record`，采集与原生 Agent 的交互。采集成功后，用同一 fixture 回放并检查 SDK 的业务结果。

## 用 consumer plan 准备 fixture

- `PATH` 包含 `agent-replay`。
- fixture 路径是尚不存在的绝对目录，父目录已存在。
- 本地录制使用可运行的 Codex、Claude 或 Pi CLI。远程录制使用已有的认证 WebSocket 服务。

1. 创建 `/absolute/consumer-plan.json`。将 `project` 填为客户端发给 Agent 的原始协议项目路径。`caseId` 由消费者指定。

	```json
	{
		"version": 1,
		"agentType": "codex",
		"caseId": "consumer-two-turns",
		"driverProfile": "consumer",
		"project": "/absolute/original-project"
	}
	```

2. 创建 fixture。如果测试使用已有会话，向 `prepare` 传入 `--history-seed` 和完整历史种子目录。

	```sh
	agent-replay prepare --agent codex \
		--plan /absolute/consumer-plan.json \
		--fixture-dir /absolute/fixture
	```

## 通过 SDK 录制

在同一 fixture 上串行运行独立的 SDK 使用过程。从读取 route 开始协调，直到所有进程退出、输出结算且 route 恢复。若需要独立并行，为每次使用创建一个 fixture。

1. 读取 `/absolute/fixture/runtime/routes/record.json`。使用 Go 库时，从 `Prepare` 或 `Open` 的返回值取得 route。
2. 核对 route 身份和运行目录。将 route 的 `env` 应用到 SDK 宿主，将宿主工作目录设为 `workspace`。认证使用允许的原生配置或 `runtimeEnv` 列出的变量。
3. 将 SDK 启动 Agent 的命令设为对应的 `agent record` 调用。两个命令都使用 SDK 的原生 stdio 协议来传输客户端帧。

Claude 在 `prepare` 时优先选用 `settings.json` 声明的端点，并将匹配的认证留在私有运行时文件中。变更 Claude 端点或凭据后，请重新准备 fixture；代理变量仍在录制启动时读取。Mock 和 verify 不使用这些凭据。

Pi 仅将 `auth.json` 和 `models.json` 导入私有配置，录制时复制到本次执行目录。Antigravity 使用隔离 HOME，不导入宿主设置或登录文件。两者在 `prepare` 时保存匹配的模型端点与环境凭据，变更任一项后需重新准备 fixture，避免混用不同端点的凭据。代理仍在录制启动时读取；mock 和 verify 不导入这些认证。

   - **本地 CLI**。提供真实 Agent 的绝对可执行路径，并将原生 stdio 参数放在 `--` 后。使用 CLI route 时，`connection.args` 已含 `--cmd`，在其后追加可执行路径、`--` 与原生参数。Replay 原样转发这些参数，生成的证据字段省略它们。

	 ```sh
	 agent-replay agent record --fixture-dir /absolute/fixture \
		 --cmd /absolute/codex -- app-server --listen stdio://
	 ```

   - **已有 WebSocket 服务**。使用 `--url` 和 `--token-file`，省略本地 CLI 参数。token 文件使用私有普通文件的绝对路径，例如权限为 `0600` 的文件。将文件放在 fixture 外或 fixture 的 `runtime/` 内。Replay 按 stdio 和 WebSocket 双向传输，结束时关闭自身的连接。你负责服务的生命周期。

	 ```sh
	 agent-replay agent record --fixture-dir /absolute/fixture \
		 --url ws://127.0.0.1:8765/agent \
		 --token-file /private/runtime/bearer-token --timeout 2m
	 ```

4. 执行 SDK 业务操作。完成后，关闭 SDK 写往 `agent record` 的协议流。继续读取录制代理的输出，直到 EOF。等待 SDK 宿主和录制进程退出。
5. 检查业务断言和本次采集结果。采集通过后，Replay 封存不可变 material，并更新 current recording。若交付或清理失败，读回持久结果中的 `publicationCommitted`，确认 current 是否已更新。

### 读取本次采集结果

在启动录制进程时，可用可写管道或文件描述符接收 `--result-fd` 通知。描述符值至少为 `3`。例如，将录制进程的描述符 `3` 重定向到结果文件。

```sh
agent-replay agent record --fixture-dir /absolute/fixture \
	--result-fd 3 --cmd /absolute/codex -- app-server --listen stdio:// \
	3>/absolute/record-result.jsonl
```

通知用 JSONL 写入独立描述符。使用通知中的 `materialId`、`executionId`、`connectionId` 定位本次结果。采集和业务结果分别核对。

## 回放 current recording

1. 读取同一 fixture 的 `runtime/routes/mock.json`，使用 mock route 配置 SDK。让 SDK 启动 `agent mock`。完整步骤见 mock 指南。[配置 SDK 宿主](using-mock.md#sdk-宿主环境)
2. 用相同输入运行 SDK 操作。为每次运行生成的 UUID 和业务字段提供确定性测试值。回放仅按原生协议规则重绑定关联 ID。
3. 检查业务断言及回放结果。建立消费者的回归基线时，连续回放 2 次，并核对每次都严格匹配。
4. 如果要在另一 fixture 使用材料，在下一次录制前导出 current recording。用 `prepare --recording` 将导出包导入新 fixture。[导出与导入](using-mock.md#导出与复用)

发布录制前检查原始协议和 stderr，其中可能包含提示词或私有环境信息。消费者自行保管录制材料和业务结果。

## 释放 fixture

按 [mock 指南的清理步骤](using-mock.md#释放-fixture)保留所需材料并释放 fixture。
