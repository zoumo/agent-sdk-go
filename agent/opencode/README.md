# OpenCode Server

OpenCode 2.6.4 是首次登记支持区间的候选版本。[原生客户端生成脚本](../../client/opencode/internal/wire/generate.sh)校验并使用该版本的[官方 OpenAPI](https://raw.githubusercontent.com/anomalyco/opencode/v2.6.4/packages/protocol/openapi.json)。

OpenCode 尚未列入[正式支持列表](../../docs/agent-support.md)。首次登记需按[升级流程](../../docs/agent-upgrade.md)补齐 Replay 准入清单中的 OpenCode 场景和官方 driver，在候选下限全量录制所有有效场景与变体，通过官方 driver 严格回放和当前 Go SDK 固定录制仿真，并完成真实入口验收。

## 运行示例

[公开 Go 示例](../examples/opencode/main.go) 要求服务端已配置 `magpie/group/free-worker`。从 SDK 根目录运行，`-cwd` 指向服务端项目的绝对路径。示例将原生会话 ID 写入标准错误，将回复增量写入标准输出。

```sh
go run ./agent/examples/opencode -bin /path/to/opencode -cwd /absolute/project
go run ./agent/examples/opencode -connect http://127.0.0.1:4096 -cwd /absolute/project -resume "$SESSION_ID"
```

- `agentopencode.New(agentopencode.Config{})` 默认启动本地 opencode。通过 `Config.Launch` 指定可执行文件、目录和环境。Core.Stop 结束子进程。
- `Config.Connect` 接受 `agentopencode.Endpoint(url)` 返回的指针。远端使用 HTTPS，回环地址也支持 HTTP。示例从 `OPENCODE_SERVER_PASSWORD` 读取 Basic 认证密码。外部服务由宿主管理。
- 两种入口都支持省略 `-resume` 创建会话，或指定 ID 恢复。跨进程恢复要求服务能读取同一份原生会话存储。示例只处理单轮文本，遇到交互请求会退出。需要处理审批或表单时，从唯一的 Events 消费者取得新引用并调用 Session.Answer。

## 表单归属

OpenCode 2.6.4 将 MCP 提问绑定到 Location 下的 `global`，缺少实际调用会话的标识。即使已关闭内置 `question` 工具，MCP 仍可发起提问。SDK 仅向同目录内注册该服务的附着发送 `session.error`（`mcp_elicitation_unattributed`），省略原文和回答引用。请在对应 Location 的原生客户端处理请求。

Core 和 Session 均省略 `elicitation.form` 能力。带明确会话 ID 的普通表单仍可通过 `Session.Answer` 回答。遇到条件字段、外部链接等无法完整映射的表单时，SDK 发送 `session.error`（`form_schema_unsupported`）。

## 审批

统一接口只提供单次允许选项 `once`。OpenCode 2.6.4 的 `reject` 会一并拒绝同一会话中来源消息相同的其他待答请求，缺少来源消息的请求也会被归为一组。传入 `cancelled` 返回 `unsupported_answer`，请求仍可回答。关闭或断流时，尚未回答的引用在事件流结束前以 `expired` 结算。

## 恢复契约

断流会终止旧附着。保存 Session.ID，启动新 Core，调用 Resume 并传入完整的 OpenOptions。相同 Core 上先关闭已有附着。服务端必须返回相同 ID 和目录。RequireUnarchived 会拒绝已归档会话。

Resume 在订阅后读取会话、消息分页、inbox、待答权限和表单。历史消息仅用于核对身份。待答请求获得新的 InteractionRef。流中断期间丢失的增量无法补齐，Provider 仅支持普通恢复。提交结果未知时保留原 Submission 供核对，恢复过程不会重投。

OpenCode 通过 `session.created` 或恢复时的 `parentID` 分页查询确认同目录的子会话。子输出及待答请求沿根会话事件流交付，`SessionID` 保持根 ID，`_meta.opencode.sessionID` 和 `parentID` 标明来源与直接父级。调用方用该流交付的 `InteractionRef` 答复，SDK 在所属子会话复核待答请求。子会话执行和待答状态独立于根会话。

仅凭忙碌时间无法定位 execution 时，状态为 unknown，根会话有待答请求时显示 requires_action。Interrupt 需要观察到原生 execution.started，且发送前再次核对忙碌时间。服务端的中断按会话生效，严格定向中断要求单一写入者。活动执行期间需要更换模型、权限、指令或重新注册工具时，等待空闲后再恢复。

模型格式为 provider/model，首个斜杠之后的内容属于模型 ID。首次追加指令进入 system，后续显式替换的位置由原生端决定，省略保留已有指令。每次恢复重新解析 MCP 文件来源。关闭只清理当前附着创建的注册项。失败时检查 agent.OpenFailure.Released 和 Close 错误。原生会话配置可能已经写入，重试时传入完整期望配置。

## 真实验证

本地 Magpie 需在 `http://127.0.0.1:3425/v1` 提供 `group/free-worker`。以下测试使用临时 HOME、项目和测试凭据，分别覆盖重启恢复、完整 Provider 入口和原生客户端配置。

```sh
OPENCODE_PROVIDER_BIN=/path/to/opencode go test -count=1 -v ./agent/opencode/tests/e2e -run TestLiveResumeAfterRestart
OPENCODE_PROVIDER_BIN=/path/to/opencode go test -count=1 -v ./agent/opencode/tests/e2e
OPENCODE_CONFIG_BIN=/path/to/opencode go test -count=1 -v ./client/opencode/tests/e2e -run TestLiveConfig
```

验证原生对话时，先启动启用密码认证的独立 OpenCode 2.6.4 服务，在服务端项目中配置 `magpie/group/free-worker`，并设置环境变量 `OPENCODE_LIVE_PASSWORD` 为服务密码。

```sh
OPENCODE_LIVE=1 OPENCODE_LIVE_URL=http://127.0.0.1:4096 OPENCODE_LIVE_DIR=/absolute/project go test -count=1 -v ./client/opencode/tests/e2e -run TestLiveConversation
```
