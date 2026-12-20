# 后台快照与按需采样

本场景对应 `agent/claude/background.go`、`agent/claude/context_sampling.go`、
`agent/codex/background_terminals.go` 和 `agent/internal/sessionstatus/background.go`。
模型把后台列表序号、取消凭证、采样 pending/inFlight 与前台执行权作为独立状态，
并检查旧代次不能覆盖当前快照，清空后同 ID 必须重新签发凭证，关闭释放采样占用，
采样不领取前台执行权。Go replay 通过真实 `Background.Replace`、`Snapshot`、
`Resolve` 以及采样状态边界复核这些原子操作。四条 mutation 只通过 overlay
修改唯一源码片段，分别覆盖凭证签发、旧凭证隔离、采样释放和关闭隔离。

运行 `mise run verify:formal:background`，结果写入 `FORMAL_RESULTS` 指定的证据目录。
