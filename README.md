# ReqBoard

**本地、模型无关、IDE 无关的纯 Go CLI + 内置零依赖 Web UI 需求控制面与客观门禁真源**——纯 Go 标准库单二进制，以需求 DAG 串联需求依据与代码改动，防止 Coding Agent 偏离需求预期。ReqBoard 不绑定任何 VS Code 扩展或 LSP；通过 `reqboard ui` 内置三栏 PRD ↔ DAG 看板（`go:embed` 内嵌，无需 Node/CDN）即可同屏联动查看与编辑节点，也可由外部统一 Web 看板消费 `reqboard status --json` 只读快照旁观。

## 极简安装

### 安装 CLI（纯 Go 标准库，零外部依赖）

```bash
git clone https://github.com/EAFA0/reqboard.git
cd reqboard/cli && go build -o ../bin/reqboard . && cd ..
ln -sf "$PWD/bin/reqboard" ~/.local/bin/reqboard
```

### 在自己项目里使用

```bash
cd <your-worktree>
reqboard init --name <需求名>              # 扫描 git 子仓；无子仓时进入规划模式
reqboard prd init docs/prd.md              # 主 PRD 注入稳定锚点
reqboard source add notes.md --id review --title "评审补充口径" --kind meeting
reqboard plan import plan.json             # 实现步骤 DAG + PRD 覆盖率
reqboard constraint add --rule "..." --avoid "..." --forbid "repo:path/**"  # 全局/局部剪枝约束

# 调度闭环与客观门禁：
reqboard dispatch --max-parallel 4 --prepare-dir <临时目录> --compact --json
reqboard settle --batch -                  # 同批回收绑定、证据、审查结论和租约
reqboard check --all                       # Forbidden / Orphan Diff / To-Delete / Broken Binding
reqboard done <node-id> --evidence "..."   # 过 4 道完结硬门禁
reqboard status --json                     # 稳定只读快照契约，供外部 Web 看板消费

# 内置零依赖 Web UI（三栏 PRD ↔ DAG、节点编辑、撤销/重做、自动排版）：
reqboard ui                                # 默认 http://127.0.0.1:4318/
reqboard ui --addr 127.0.0.1:4318 --board demo=<workspace-root> \
  --boards-config boards.json              # 多工作区动态挂载（配置按 mtime 热重载）
reqboard ui --ssh-host dev                 # 远程开发机：点击文件走 IDE Remote-SSH URI（或 REQBOARD_SSH_HOST）
```

### 接入任意 Coding Agent

- 把 [`skill/SKILL.md`](skill/SKILL.md) 接入你的 coding agent，让它按 Planner / Goal Orchestrator / Node Worker 闭环工作；
- 直接使用 CLI `reqboard prompt list | render <action> [--node <id>]` 获取 6 个内置动作（规划/校准 DAG、推进完整任务、代码审查与精简、收尾审计与提测核验、推进选中节点、按批注修复节点），支持在 `.reqboard/prompts/<action>.md` 按工作区覆写。

## 核心能力

- **串联需求与代码实现的进度 DAG**：按独立业务功能与可独立验收意图拆分，硬依赖边默认卡开工（避免下游对着未完成上游盲写返工，确需并行时显式改为 `mocked` 边）；一等前置节点统一收纳 `external` / `collaborator` / `todo`，`out_of_scope` 作为红线隔离。
- **多来源依据与全局/局部剪枝约束**：主 PRD 覆盖率 + 补充来源独立命名空间 + 节点级拍板 `refs`；通过 `reqboard constraint` 定义全局或按节点/标签限定的路径剪枝约束（`rule` / `avoid` / `forbid_globs`），按作用域精准注入 `claim` / `review-pack`，禁改路径独立于 Diff 过滤，由 `check` 和完结门禁共用。
- **双侧 AST Diff 符号溯源**：代码改动与功能节点双向对账，`Unmapped PRD` / `Forbidden` / `Orphan Diff` / `To-Delete` / `Broken Binding` 全面拦截。
- **Agent 自闭环**：`dispatch-preview` 提供专用只读预览；`dispatch --prepare-dir` 批量领取实现、审查与验收任务并导出简报。调度者用 `settle --batch -` 回收证据与结果。人类验收最终产物，可通过 CLI 记录发现的问题。
- **内置零依赖 Web UI（`reqboard ui`）**：`go:embed` 内嵌原生 HTML/CSS/JS 到单个 Go 二进制，保留完整三栏 PRD ↔ DAG 同屏联动、节点详情编辑、前置依赖停靠栏、异常待确认胶囊、搜索定位、撤销/重做、自动左到右排版与 3 秒轻量自动刷新；写操作经进程内 `ui-action` 桥接复用全部客观门禁（`mine` 禁止绕过 `done`、尊重 `hold`、`decision` 强制非空 `quote`），支持单工作区与多工作区动态挂载，严格 CSP 无内联脚本，本地 PRD 图片经安全重写展示并拦截路径穿越。
- **稳定只读快照契约**：`reqboard status --json` 持续输出 `requirement_name`、`root`、`config`、`dag`、`bindings`、`leases`、`prd`（含 `coverage` / `blocks` / `ignored`）、`check`、`status_counts`、`constraints`、`sources`、`human_actions`，供外部统一 Web 看板只读消费。

## 仓库目录

| 路径 | 说明 |
| :--- | :--- |
| `cli/` | Go 纯标准库 CLI：AST/Hunk 符号对账、剪枝约束、门禁与调度 |
| `cli/internal/webui/` | 内置零依赖 Web UI：`go:embed` 静态资源、`reqboard ui` 服务与进程内 `ui-action` 桥接 |
| `skill/SKILL.md` | Planner / Goal Orchestrator / Node Worker 薄 Skill |
| `demo/` | 多仓 Go Demo 沙箱（`setup.sh` 可重建） |
| `docs/` | 架构设计、白皮书与日常使用手册 |

## 文档索引

- [需求白皮书](WHITEPAPER.md)
- [日常使用速查手册](docs/USER_RUNBOOK.md)
- [架构与协议设计](docs/DESIGN.md)
- [工程规范](AGENTS.md)

## 验证

```bash
(cd cli && go test -race ./...)
```
