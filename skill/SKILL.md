---
name: reqboard
description: 用需求锚点、DAG、路径剪枝与符号归因组织单仓或多仓开发。提供 CLI 预制 Prompt、调度派发、批量回收和交付审计。
---

# ReqBoard

调度者通过 CLI 维护 `.reqboard/`。实现与审查子代理只接收对应简报，回报代码、符号与证据。Agent 自行完成复核和节点完结，人类验收最终产物并补充确实缺失的业务决策。

## 规划

- `reqboard init` 后用 `prd init|sync` 和 `source add|sync` 导入依据。按可独立验收的功能拆节点，继承相关 `prd_refs`。业务口径变更写来源或 `ref add --kind decision`。歧义写明，过期段落用 `prd ignore`。`prd ignore` 仅用于背景/目录/版本记录/名词解释；其他团队但有契约耦合的段落应挂粗粒度 `external`/`collaborator` 前置节点（保留 `prd sync` 变更传导），无关章节归 `out_of_scope`。
- 用 `plan import|patch` 写图。只建真实依赖，明确范围外行为用 `out_of_scope`。技术路径有分歧时用 `constraint add --rule "<选定路径>" (--avoid "<剪枝路径>" | --forbid <repo:glob>)`。全局规则适用于整图，`--node` 或 `--tag` 限定局部规则。
- 节点 `description` 只写所关联 PRD/来源的纯业务功能总结（不写技术方案、接口/字段清单、测试手段或进展记事）；路径约束走 `constraints`，进展/阻塞写 `summary`，实测写 `evidence`，执行态改 `description` 须 `--redefine`。

## 执行

1. 用 `reqboard dispatch-preview --json` 查看当前波次。领取整波用 `reqboard dispatch --prepare-dir <临时目录> --compact --json`，只选部分节点时按节点领取简报。
2. 每个子代理只领一份简报。实现回报改动导读、生产文件/符号/归因理由、实测证据及遗留问题。审查回报来源或符号定位、缺陷和期望。
3. 调度者复验后用 `reqboard settle --batch -` 回收。绑定和 `complete` 可同批提交，已验证的修复或审查使用 `review.pass` 加 `auto_done`，失败用 `fail`。协议见 `settle --help`。
4. `RUNNING` 时等待活跃任务回收。到 `QUIESCENT` 后运行 `reqboard check --all`，核对终态、验收证据和剩余阻塞。

单节点直推用 `claim → bind → done --evidence ...`。部分批注修复并验证后用 `node review <id> --resolve <批注ID,...>` 逐条关闭，全部通过用 `node review <id> --pass` 收口。客观门禁检查上游、Mock、来源与批注、代码归因与禁改路径。验收节点还需要实测证据。完成重核后由 Agent 清除 `stale`。

## 查阅

- 预制指令用 `reqboard prompt list` 与 `prompt render <action> [--node <id>]`。工作区覆写放在 `.reqboard/prompts/<action>.md`。
- 用 `status --compact --json` 看总览，`node show <id>` 看节点，用 `review-pack <id> --out <file>` 导出审查简报。全仓审计、改图、解绑和回滚参数见各命令的 `--help`。
