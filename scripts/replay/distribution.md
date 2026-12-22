# Agent Replay

归档包含 `agent-replay` 和 Codex 官方 driver `agent-sdk-testify-codex`。解压到目标平台上的私有目录，在该目录中运行以下命令，把两个程序加入当前 shell 的 `PATH`，并离线验证一个内置录制。

```sh
export PATH="$PWD:$PATH"
agent-replay version
work=$(mktemp -d)
agent-replay prepare --agent codex --case conversation.follow-up --fixture-dir "$work/fixture"
agent-replay official verify --fixture-dir "$work/fixture"
```

`official verify` 成功后，可以删除临时目录。归档内的 `builtin-manifest.json` 列出内置材料。使用 Antigravity、Claude 或 Pi 时，从同一 SDK Release 下载相应的 driver 安装包。[安装官方 driver](https://github.com/zoumo/agent-sdk-go/blob/main/replay/drivers/README.md#官方-sdk-环境)

在自己的 SDK 测试中接入 mock，或导入、导出录制时，查阅[回放指南](https://github.com/zoumo/agent-sdk-go/blob/main/replay/docs/using-mock.md)和[Replay 文档](https://github.com/zoumo/agent-sdk-go/blob/main/replay/README.md)。
