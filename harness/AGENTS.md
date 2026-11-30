---
type: Agent Instructions
title: SDK harness 维护规则
description: 规定设计的权威来源、agent 的写入授权、合同表达和验收边界。
status: stable
sources:
  - id: okf
    resource: https://github.com/open-knowledge-format/open-knowledge-format/blob/main/SPEC.md
    title: Open Knowledge Format v0.3
generated: { by: "codex/gpt-6", at: "2026-11-30T15:19:28Z" }
---

# SDK harness 维护规则

## 设计权威

[harness 索引](index.md)是本仓设计的权威入口。先读所属模块的设计，再读它引用的 TypeSpec。模块正文定义责任、行为、失败语义和验收条件；TypeSpec 精确定义操作、输入输出和事件分支。两者必须一致。

SDK 定义的公共行为、类型和验收条件写在所属模块内。涉及上游协议时，可用外部链接标明依据，并写清 SDK 接受的版本、消息与兼容范围。下游项目直接引用相应的 SDK 合同。调用示例归使用指南。构建与验证命令、工具版本、发布步骤归开发指南。实现差距、实际运行版本和检查结果归验证记录。

代码和测试用于检查实现是否符合设计。发现差异时，向负责人说明规则、观察和影响。待决事项保持待决；不得按当前实现反写合同。

## 写入授权

对 harness 的只读检索与核对可以直接进行。写入须满足以下任一条件：

- 人类明确要求修改 harness 中的相应内容。
- agent 事先说明拟修改的范围，并取得人类同意。

授权覆盖该范围及完成变更所需的相邻合同和索引同步。扩大范围前再次确认。普通开发、修复、测试和评审请求不会自动授权写入。未获授权的建议留在对话或本目录之外。

这项限制覆盖新增、编辑、移动、删除，以及格式化、生成、导出、安装依赖等可能改写本目录的工具操作。编译成功、文档状态和自动检查均不能代替人类的写入授权。

## 合同维护

同一项规则在 harness 内只维护一份正文。修改公共行为时，同时核对操作签名、值类型、顺序、失败与验收场景。TypeSpec 变更遵循[合同维护规则](typespec/AGENTS.md)。编译检查类型结构，语义核对还需覆盖类型可以表达而行为合同禁止的组合。具体执行结果留在本目录之外。

## OKF 文档与引用

本目录采用 Open Knowledge Format 0.3。[^okf] 根 `index.md` 保留 bundle 元数据，子目录索引和 `log.md` 使用无 frontmatter 的 Markdown。更新记录按 `YYYY-MM-DD` 分组，最新日期在前。概念页以 YAML 映射开头，必须有非空的 `type`。本仓还为概念页填写 `title`、`description` 和 `status`。修改已有元数据时保留未知字段。TypeSpec 和图片作为附件维护。

设计待确认时标为 `draft`，负责人确认的设计可标为 `stable`。被替代的设计标为 `deprecated` 并指向后继合同。待决事项单独标明。ADR 的决策状态和日期分别记录在 `x-agent-sdk-go-decision-status` 和 `x-agent-sdk-go-decision-date`。实现验收以对应运行的证据为准。

本地引用须落在 harness 内。相对路径以当前文档所在目录为起点，以 `/` 开头的路径以 harness 根目录为起点。正文优先用相对链接，便于在仓库页面直接打开。来源可以填写外部 URI。

引用边界检查覆盖 harness 下 Git 已跟踪和未忽略的新增 Markdown 文件。检查范围是正文和来源元数据中的本地引用是否越界。外部链接和目录内尚未创建的目标都可通过。TypeSpec 导入随合同编译验证。

[^okf]: Open Knowledge Format v0.3，第 3、4、6、8、9 节。
