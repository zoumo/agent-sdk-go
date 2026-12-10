---
type: Guide
title: 从 SDK 测试使用 mock
description: "说明如何从 SDK 测试准备回放材料、启动 mock、检查 execution 并清理 fixture。"
tags: [replay, fixture, testing]
---

# 从 SDK 测试使用 mock

用 `agent mock` 在 SDK 测试中回放 current recording。SDK 发送原生协议请求。Replay 严格匹配请求并回放帧，你在 SDK 测试中检查业务结果。使用进程内 Go 流时，按 Go 库入口接入。[Go 库入口](../README.md#go-库入口)

## 准备材料与 fixture

前置条件是 `PATH` 包含 `agent-replay`，fixture 使用尚不存在的绝对路径，且父目录已存在。已有录制须位于目标 fixture 外。内置材料随二进制分发。

1. 选择内置 case 或已有 recording。两个命令都准备后续步骤使用的 `/reports/replay-fixture`，运行其中一个。

	```sh
	agent-replay prepare --agent codex --case 'tools.call-external-mcp[stdio]' \
		--fixture-dir /reports/replay-fixture
	```

	```sh
	agent-replay prepare --recording /captures/attempt \
		--fixture-dir /reports/replay-fixture
	```

	旧 ID 只有一个后继时可以继续使用，例如 `--case SDK-CASE-001`。有多个后继时，用 `agent-replay catalog --query SDK-CASE-045 --agent codex` 查找各自的语义键。回放原冻结材料时，将原录制目录传给 `--recording`。

2. 确认 `prepare` 成功。Replay 复制并校验材料，随后将材料选为 current recording。用 `agent-replay resolve` 查看内置执行项绑定的材料。[查看选择器用法](../README.md#查找行为与材料)

## SDK 宿主环境

每个 fixture 同一时间只运行一次独立的 SDK 测试。使用同一 fixture 时，从读取 route 起持有调用方自己的协调，直到所有 SDK 宿主和 mock 退出、结果结算、route 恢复。独立测试需要并行时，为每个测试准备不同 fixture。

1. 在启动 SDK 宿主前，读取 `/reports/replay-fixture/runtime/routes/mock.json`。
2. 核对 route 的 `fixtureId`、`action`、`materialId` 和运行目录。发现快照过期或缺失时，停止本次启动。
3. 将 `env` 应用到 SDK 宿主，历史 API 也使用这个环境。用 `workspace` 设置宿主工作目录。Codex 使用 `protocolCwd` 配置协议项目。Claude 使用 `workspace` 配置 `WorkDir` 和历史查询。

## 启动连接

1. 将 SDK 的 Agent 启动命令设为 `connection.command` 和 `connection.args`。如果 SDK 只接受可执行文件，设置为 `connection.launcher`。单连接的默认 ID 为 `main`，命令形式如下。

	```sh
	agent-replay agent mock --fixture-dir /reports/replay-fixture --
	```

2. 启动 SDK，运行测试中的业务操作。若 SDK 会探测 Agent 版本，在测试配置中处理探测。Replay 的 `--version` 报告工具版本。
3. 对于声明多个连接的材料，给每个 SDK 客户端配置自己的连接。每条连接在同一 execution 中启动一次。材料声明 `probe` 时，在该客户端使用 `--connection probe`。
4. 完成业务调用后，关闭 SDK 发往 mock 的协议输入并继续读出站协议帧。若 SDK 需要获知何时半关闭，使用 `--progress-fd` 提供的完整消费通知。等待 SDK 和 mock 退出。

launcher 和 `connection.args` 在 Replay 选项后加 `--`，供 SDK 在末尾追加原生启动参数。添加 `--result-fd` 等 Replay 选项时，使用 `connection.command` 并在 `connection.args` 的 `--` 前插入选项。

### 使用完整消费通知

`--progress-fd` 接收一个可写描述符，编号须至少为 `3`。Replay 在完整消费录制后、等待协议输入 EOF 前写一个字节 `1`。省略该选项时，Replay 仍执行严格回放并写入持久结果，调用方按自己的协议流程关闭输入。

在 Linux 和 macOS 上，CLI 启动器和调用 `replay/cli.Execute` 的 Go 宿主如果传入匿名管道，须在启动 CLI 或调用 `Execute` 前为写端设置 `O_NONBLOCK`，并保持到进程退出或 `Execute` 返回。Replay 不修改调用方的文件状态标志。写端是阻塞匿名管道时，Replay 在开始协议回放前报 `--progress-fd anonymous pipe write end must have O_NONBLOCK set by the caller`，进程退出码为 `1`。非阻塞匿名管道写满时，通知等待受回放超时和取消约束。命名 FIFO、普通文件和其他描述符继续使用原有写入语义。

若 Go 启动器原来把 `os.Pipe()` 的写端直接传给 `ExtraFiles`，先取一个带 `CLOEXEC` 的副本，再设置非阻塞并用 `os.NewFile` 包装。这样 `os/exec` 取出 FD 时会保留非阻塞模式。

```go
import (
	"os"

	"golang.org/x/sys/unix"
)

func progressPipe() (reader, writer *os.File, err error) {
	reader, original, err := os.Pipe()
	if err != nil {
		return nil, nil, err
	}
	defer original.Close()
	fd, err := unix.FcntlInt(original.Fd(), unix.F_DUPFD_CLOEXEC, 0)
	if err != nil {
		reader.Close()
		return nil, nil, err
	}
	if err := unix.SetNonblock(fd, true); err != nil {
		unix.Close(fd)
		reader.Close()
		return nil, nil, err
	}
	return reader, os.NewFile(uintptr(fd), "replay-progress"), nil
}
```

- 启动 CLI 时，将 `writer` 追加到 `cmd.ExtraFiles`。若此前没有额外文件，传入 `--progress-fd 3`。否则传入 `3` 加上 `writer` 在 `ExtraFiles` 中的下标。`Start` 成功后可以关闭父进程的 `writer`，继续从 `reader` 读通知。
- 嵌入调用时，将 `writer.Fd()` 返回的编号通过 `--progress-fd` 交给 `replay/cli.Execute`，保持 `writer` 打开到调用返回。调用方负责关闭写端，期间可从另一 goroutine 读取通知。直接使用 Go 流入口 `Fixture.StartMockAgent` 时，使用 `MockRun.FullConsumption()`。

### MockAgent 的匿名管道

在 Linux 和 macOS 上，如果把匿名管道交给 `Fixture.MockAgent` 的 `Streams.In` 或 `Streams.Out`，必须在调用前设置该端的 `O_NONBLOCK`，并保持到 `MockAgent` 返回。Replay 不修改这些端点的状态标志，也不关闭调用方的文件。等待管道输入或输出时，取消上下文可结束等待。

如果此前传入阻塞管道，升级后需要调整调用方，否则 `MockAgent` 会在开始回放前报错。对 `os.Pipe` 返回的端点，可通过 `file.SyscallConn()` 的 `Control` 回调调用 `unix.SetNonblock(int(fd), true)`，并检查两处错误。不要在设置后调用可能让文件恢复阻塞模式的 `file.Fd()`。

此变更不影响独立 `agent-replay agent mock` 的标准输入和输出，也不影响 `Fixture.StartMockAgent`。

## 持久结果

1. 检查 SDK 的业务断言。
2. 检查 mock 进程的退出码和本次连接回执。通过时，Replay 完成严格匹配、完整消费、客户端 EOF 和自身资源清理。
3. 若 execution 有多条连接，检查全部连接的回执和 execution 汇总状态。汇总 `passed` 表示全部声明连接通过。

若测试通过 `--result-fd` 接收通知，用通知的 `materialId`、`executionId` 和 `connectionId` 定位持久结果。

若握手失败，先比较 SDK 实际发送的第一条请求与录制帧，核对客户端身份、协议版本和参数。

## 导出与复用

1. 如果要跨 fixture 保留当前材料，在下一次 `agent record` 或删除 fixture 前执行 `export`。导出目录必须位于 fixture 外，父目录必须存在，目标目录必须尚不存在。

	```sh
	agent-replay export --fixture-dir /reports/replay-fixture \
		--output /captures/exported-recording
	```

2. 导入新 fixture 后，使用新 fixture 的 route 运行 SDK 测试。

	```sh
	agent-replay prepare --recording /captures/exported-recording \
		--fixture-dir /reports/imported-fixture
	```

导出目录包含当前 material core。执行回执和官方验证结果保留在原 fixture。

## 释放 fixture

1. 关闭 SDK 宿主，等待全部 mock 进程退出并完成结果结算。
2. 如需保留材料，先导出 current recording。需要保留原 package 和执行证据时，只删除 `runtime/`。
3. 如无需保留 fixture 内的数据，删除 fixture 根目录。
