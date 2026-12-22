# ReqBoard 架构与协议设计稿（v1）

> **定位**：面向多仓复杂需求与多 `AI agent CLI` session 并发开发场景的**本地轻量级需求控制面与客观门禁真源（纯 Go CLI）**，以**串联 PRD 与代码实现的实现步骤 DAG** 为骨架。
> **核心理念**：把 AI 的代码变更权从“整仓自由发挥”收拢为**“先锚定功能点再挂载改动，挂不上不给变；实施不限序，完结卡硬门禁；Review 直接 by 功能点收敛”**。

---

## 1. 核心设计原则与边界

| 原则 | 具体落地要求 |
| :--- | :--- |
| **业务功能级拆解** | DAG 串联 PRD 与代码实现，按**独立业务功能与可独立验收意图**拆分（大需求整图宜控制在 15~35 个核心 `mine` 节点，严禁按代码分层/文件或符号数凑整机械拆碎；多仓大节点的审查降噪由 `status` / `review-pack` 的按仓分组与骨架/适配信息承载；拆分子节点须同步继承对应 `prd_refs`），清晰回答这批符号为何添加、是否忠实承载对应 PRD 要求。实现路径演进时允许同步调整 DAG；技术方案改了（如加枚举改拆接口、从 `service` 挪 `business`）只标 `stale` 并刷新挂载代码。 |
| **反碎片化** | 多段相关 PRD 锚定到同一个功能点节点（复用 `prd_refs`）；不为纯名词解释、纯复用老逻辑（0 代码改动）或并列枚举拆孤立开发节点；只为“有独立代码增量行为 / 独立验收路径”的规则建节点。真正阻塞编码/编译的前置依赖（外部接口、协作者、前置 TODO）统一为一等前置节点（`external` / `collaborator` / `todo`），不混入主业务开发网格；不阻塞编码的上线准备、配置发布、报警稽核与外部联调不建 `todo` 开发节点。 |
| **统一硬依赖卡开工，`mocked` 为唯一并行通道** | 任意未完结硬前置（`mine`/`external`/`collaborator` `--hard--> mine`）统一阻塞开工，防止下游对着未落地契约盲写返工；确需并行开发时显式将边改为 `mocked`（完结门禁仍要求拆 Mock 后过关）。`todo --hard--> mine` 默认只卡下游 `done`，带 `block-start` tag 时同时卡开工。 |
| **双向孤儿拦截** | ① **需求侧抓 `Unmapped PRD`**：PRD 段落没挂任何节点（含 `out_of_scope`）自动告警，防漏拆；② **代码侧抓 `Orphan Diff` & `To-Delete`**：代码改动挂不上合法功能点，或已废弃节点的旧代码没删干净，自动拎出拦截。 |
| **CLI 即规则注入** | 不依赖数百行易衰减的 Prompt；通过 `reqboard` CLI 的 stdout/stderr 在最新一轮工具调用中**实时注入 PRD 原文切片、禁区列表、人工最新标注与报错纠偏指令**。 |
| **单一 CLI 写入口** | 所有建节点、连边、改状态、写备注、Review 批注统一经 `reqboard` CLI 毫秒级原子直写本地文件；人类修改写 `actor: "human"` 事件，后台 Agent 下次调用 CLI 自动感知。 |
| **全局 / 局部路径剪枝** | 面对多条可达实现路径，通过一等 `constraints`（全局 `global` 或按节点/标签限定的局部 `partial`）明确选定路径（`rule`）、剪枝禁选路径（`avoid`）与路径禁区（`forbid_globs`），按作用域精准注入 `claim` / `review-pack`，命中禁区在 `done` Gate 4 直接硬拦截。 |
| **极薄自建、生态解耦** | 零数据库、零多机同步（不引入 Dolt）、不自建 LSP 守护进程、不绑定 IDE 扩展；核心仅纯 Go 标准库 CLI，单文件 Diff 查询由 `reqboard diff` 提供；可视化旁观由外部统一 Web 看板只读消费 `reqboard status --json` 快照。 |

---

## 2. 系统全景与三栏联动拓扑

```mermaid
flowchart LR
    subgraph Storage["工作区唯一事实源: <worktree>/.reqboard/"]
        PRD["prd.md (带稳定段落锚点)"]
        DAG["dag.json (节点 / 边 / 状态 / 人工标注)"]
        BIND["bindings.json (多仓符号与Hunk归因)"]
        EVT["events.jsonl (决策日志与热刷新流)"]
        CFG["config.json (多仓路径 / base_ref / 忽略规则)"]
    end

    subgraph Agents["coding agent /goal 持续推进编排"]
        PLAN["规划 Agent: 初版 PRD -> DAG"]
        ORCH["Goal Orchestrator Session (只调度不写码，持续推进至 QUIESCENT)"]
        DEV1["Worker Subagent A (claim N03)"]
        DEV2["Worker Subagent B (claim N05)"]
        AUD["Worker 快审: 局部PRD + 局部Diff"]
        ORCH -->|"并发扇出"| DEV1
        ORCH -->|"并发扇出"| DEV2
        ORCH -->|"触发快审"| AUD
    end

    subgraph CLI["reqboard CLI (Go 单二进制)"]
        GATE["规则注入 + dispatch 调度 + AST/Hunk 对账 + 完结门禁"]
    end

    subgraph WEB["外部统一 Web 看板 (只读旁观)"]
        W1["消费 reqboard status --json 规范快照"]
        W2["展示 PRD 覆盖、DAG、Diff 归属与告警桶"]
    end

    PLAN --> GATE
    ORCH <-->|"reqboard dispatch"| GATE
    DEV1 --> GATE
    DEV2 --> GATE
    AUD --> GATE
    GATE <-->|"flock 原子读写"| Storage
    GATE -->|"status --json 只读快照"| W1
    W1 --> W2
```

---

## 3. 本地数据底座与 Schema（`<worktree>/.reqboard/`）

所有状态以纯文本落在需求 worktree 根目录的 `.reqboard/` 下（可按需 `.gitignore` 或入库跟踪），文件物理拆分以消除人机并发写冲突：

### 3.1 `prd.md`（本地 PRD 原文 + 稳定锚点）
* 初始化命令 `reqboard prd init <src.md>` 自动按标题层级与语义段落/列表项/表格行注入不可见 HTML 锚点注释（例如 `<!-- @p:3.2.1 -->`），对阅读零干扰。
* PRD 更新时运行 `reqboard prd sync <new.md>`：按标题路径 + 文本相似度自动对齐保留旧锚点 ID，输出三类精准变更：
  1. **修改段落** → 关联节点及其全部下游自动置 `stale: true`（附变更摘要）；
  2. **新增段落** → 标为 `Unmapped PRD` 等待建节点或标忽略；
  3. **删除段落** → 关联节点标红提示“确认是否设为 `deprecated` 并触发残骸清理”。

### 3.1.1 `sources/<id>.md`（补充来源）与节点级 `refs`

主 `prd.md` 仍是强制覆盖考核的唯一口径；会议纪要、群聊拍板、补充规格等作为**补充来源**独立存放，避免把口头拍板塞进主 PRD 正文。

* **登记方式**：`reqboard source add <file.md> --id <slug> [--title "..."] [--kind doc|meeting|chat|spec] [--url "..."]`，也支持 `--text "..."` 或 `--file -` 从 stdin 直接粘贴。文件写入 `.reqboard/sources/<slug>.md`，并在 `dag.json` 的 `sources` 数组登记元数据。
* **独立锚点命名空间**：主 PRD 锚点保持 `@p:...` 不变；补充来源锚点为 `@<slug>:...`（如 `@meeting-review:1-3`）。`prd.Parse` 可无损识别任意合法前缀，`source sync <id> <new.md>` 用同一套标题 + 相似度对齐算法保留旧锚点，并把修改/删除段落关联的节点及下游级联 `stale`。
* **覆盖率分层**：`status` / `plan import` 的 `Unmapped PRD` 只统计主 `prd.md`；补充来源未被引用的段落保持安静灰条，**绝不产生 Unmapped 噪声**。
* **引用校验**：节点 `prd_refs` 同时接受主 PRD 锚点与已登记补充来源锚点；业务叶子只要拥有合法 `prd_refs`（含补充来源）或至少一条 `refs` 即可通过 `plan import` 校验。
* **节点级 `refs`**：`{ id, kind: "url"|"meeting"|"decision"|"chat", title, url?, quote?, added_at }`。用于挂外链、会议入口或拍板原话摘录；`plan.json` 节点也支持可选 `refs` 字段。`--kind decision`（拍板结论）用于记录已确认的业务结论。普通参考使用 `url|meeting|chat`。
* **规则注入**：`claim` 在主 PRD 原文之后追加节点引用的补充来源段落，明确标注 `[补充依据 — 若与主 PRD 存在业务口径或外部契约冲突，仅在已有明确人类拍板（decision）时按拍板覆写；否则禁止自行裁决或“等价替代”，须先列出冲突向人类确认]`，并注入 `refs` 的类型、标题、URL 与 `quote` 原话。
* **快照呈现**：`reqboard status --json` 输出主 PRD 段落块、覆盖率与各补充来源段落块（含 `@<source_id>:...` 锚点与 `node_ids`），供外部统一 Web 看板只读渲染；节点级 `refs` 通过 `reqboard ref add|remove` 维护。

### 3.2 `dag.json`（实现步骤图谱，人类直改与状态真值源）

```json
{
  "schema_version": 1,
  "revision": 42,
  "requirement_name": "issue-visibility",
  "nodes": [
    {
      "id": "rb-7a2c",
      "title": "草稿工单发布前仅创建者可见",
      "description": "公开工单提交后团队成员立即可见；草稿工单发布前仅创建者可见，排除草稿态。",
      "scope": "mine",
      "status": "implemented",
      "stale": false,
      "stale_reason": "",
      "prd_refs": ["p:3.3.4-2", "p:3.3.4-3", "meeting-review:1-3"],
      "refs": [
        {
          "id": "rf-01",
          "kind": "decision",
          "title": "评审拍板：草稿工单审核发布后可见",
          "url": "https://example.com/review/decision",
          "quote": "草稿工单审核发布后对团队立即可见，不再等待其他状态。",
          "added_at": "2026-11-21T10:00:00+08:00"
        }
      ],
      "tags": ["多仓", "需 feature flag"],
      "self_mocks": [],
      "review_notes": [
        {
          "id": "rv-1",
          "author": "human",
          "status": "open",
          "target": "issue_query:internal/repo/issue_visibility_filter.go:ExcludeDraftIssue",
          "comment": "改用排除语义而不是白名单 include，避免后续新增状态漏掉",
          "created_at": "2026-11-16T11:29:00+08:00"
        }
      ],
      "evidence": {
        "trace_ids": [],
        "test_cases": ["TC-041", "TC-042"]
      },
      "session_id": "01a1e3c6-...",
      "hold": false,
      "attempts": 0,
      "last_error": "",
      "human_version": 5,
      "position": { "x": 420, "y": 180 },
      "updated_at": "2026-11-18T18:31:00+08:00"
    }
  ],
  "orchestrator": {
    "session_id": "01a1f800-...",
    "state": "running",
    "max_parallel": 4,
    "last_dispatch_at": "2026-11-18T18:31:00+08:00"
  },
  "edges": [
    {
      "id": "ed-9c1f",
      "from": "rb-1b0e",
      "to": "rb-7a2c",
      "kind": "hard",
      "note": "",
      "updated_by": "human",
      "updated_at": "2026-11-16T10:00:00+08:00"
    },
    {
      "id": "ed-4e8a",
      "from": "rb-2d90",
      "to": "rb-9f11",
      "kind": "mocked",
      "note": "因 AuthService 权限接口方案未确认，这条链路先用 mock 绕过",
      "updated_by": "human",
      "updated_at": "2026-11-18T21:34:00+08:00"
    }
  ],
  "sources": [
    {
      "id": "meeting-review",
      "title": "评审补充口径",
      "kind": "meeting",
      "file": "sources/meeting-review.md",
      "url": "https://example.com/review",
      "added_at": "2026-11-21T09:50:00+08:00",
      "updated_at": "2026-11-21T10:20:00+08:00"
    }
  ],
  "constraints": [
    {
      "id": "cs-01",
      "scope": "partial",
      "nodes": ["rb-7a2c"],
      "tags": [],
      "rule": "查询过滤统一在 repo 层排除草稿态，禁止在 handler 层硬编码状态白名单",
      "avoid": "在每个 handler 单独拼装 status IN (...)",
      "forbid_globs": ["issue_api:internal/legacy/**"],
      "updated_at": "2026-11-21T10:30:00+08:00"
    }
  ],
  "ignored_prd_refs": ["p:1.1-1"]
}
```

* **全局 / 局部路径剪枝约束（`constraints`）**：
  * `scope: "global"` 作用于全图节点；`scope: "partial"` 按 `nodes`（指定节点 ID）或 `tags`（匹配节点标签）精准生效。
  * `reqboard node merge` 合并节点时会自动把受影响局部约束中的源节点 ID 重定向到目标节点；`reqboard plan patch` 支持 `constraint_add` / `constraint_update` / `constraint_remove`。
  * `claim` 与 `review-pack` 只注入当前节点适用的约束（全局 + 命中的局部），避免无用上下文污染；`forbid_globs`（支持 `repo:glob` 或通用 `glob`）在 `done` Gate 4 硬拦截。

* **节点 `scope` 枚举（防越界围栏）**：
  * `mine`：我方负责实现，允许 `claim` 和 `bind`。
  * `collaborator`：协作者负责（如同事 Alice），**禁止 Agent 修改代码**，可记录外部进度。
  * `external`：外部联调方依赖（如 AuthService / ProjectService / 外部项目），**禁止 Agent 修改代码**，用作上游依赖与 Mock 边起点。
  * `todo`：一等工程前置（DDL / 网关配置 / Feature Flag / 其他），**不是业务写码节点**；禁止 `claim` / `bind`，`done <todo-id>` 或 `node update <todo-id> --status done` 跳过代码门禁，直接完结并解锁下游。默认只阻塞下游 `done`；带 `block-start` tag 时同时阻塞 P1 开工。
  * `out_of_scope`：PRD 明确不在本期范围的红线项（如批量归档/永久删除），**硬拦截任何 `claim`/`bind`**，专门防止 AI 脑补。
* **短哈希 ID**：采用 4~6 位确定性短哈希（如 `rb-7a2c`），多 Agent 并发 `propose` 不撞车。
* **`todo` 一等前置**：`reqboard todo add "<title>" [--kind ddl|gateway|flag|other] [--blocks <n1,n2,...>] [--note "..."]` 创建 `scope: "todo"` 节点，`--kind` 自动写入 tags，`--blocks` 自动生成 `hard` 边；`reqboard todo list [--json]` 查看完成状态与阻塞下游。`external` / `collaborator` / `todo` 作为一等前置节点通过 `status --json` 暴露给外部看板。不阻塞编码的上线准备/配置发布/报警稽核项不建 `todo` 卡开发节点。
* **一等前置 TODO 示例**：
  ```json
  {
    "id": "rb-todo",
    "title": "DDL: issues add priority_level",
    "scope": "todo",
    "status": "pending",
    "tags": ["ddl"],
    "description": "上线前执行",
    "prd_refs": []
  }
  ```
  边 `rb-todo --hard--> rb-vis` / `rb-query` 表示 1→2 阻塞；默认只卡下游 `done`，`tags` 加 `block-start` 才同时卡 P1 开工。
* **误建节点删除**：`reqboard node delete <id>` 直接删除节点与关联边；若仍有 `bindings` 则默认拒绝并提示改用 `deprecate`（保留 To-Delete 残骸追踪），确认误建后加 `--force` 连同 bindings 删除。
* **撤销 / 重做**：每次写 `dag.json` / `bindings.json` / `config.json` / `prd.md` / `sources/*.md` 前自动把前态快照写入 `.reqboard/.undo/`（最多 20 步）；`undo` / `redo` 在 `flock` 内原子完成，`status --json` 返回 `undo_depth` / `redo_depth`。`reqboard init` 生成 `.reqboard/.gitignore` 忽略 `.undo/` 与 `.lock`，避免快照被当成代码改动。

### 3.3 `bindings.json`（多仓代码归因 + 并发软租约）

```json
{
  "schema_version": 1,
  "leases": [
    {
      "node_id": "rb-9f11",
      "session_id": "01a1f2bd-...",
      "patterns": ["issue_service:src/application/precheck/**"],
      "claimed_at": "2026-11-19T21:27:00+08:00"
    }
  ],
  "bindings": [
    {
      "id": "bd-01",
      "node_id": "rb-7a2c",
      "repo": "issue_query",
      "file": "internal/repo/issue_visibility_filter.go",
      "granularity": "symbol",
      "symbol": "buildIssueVisibilityFilter",
      "anchor_hint": "",
      "role": "impl",
      "why": "按 PRD 3.3.4 屏蔽草稿工单的对客查询",
      "session_id": "01a1d8af-...",
      "bound_at": "2026-11-16T18:35:00+08:00"
    },
    {
      "id": "bd-02",
      "node_id": "rb-7a2c",
      "repo": "issue_api",
      "file": "internal/handler/issue/search_issues.go",
      "granularity": "partial_symbol",
      "symbol": "SearchIssuesForCustomer",
      "anchor_hint": "ExcludeDraftIssue",
      "role": "impl",
      "why": "对客查询入口透传屏蔽开关",
      "session_id": "01a1d8af-...",
      "bound_at": "2026-11-16T18:40:00+08:00"
    }
  ]
}
```

* `role` 支持 `impl`（业务实现）、`mock`（临时 Mock 代码，便于拆弹定位）、`test`（单测/验收脚本）。
* 同一公共符号（如 `CreateIssue` 老函数或公共 `model` struct）允许被多个节点以 `partial_symbol` 共享挂载，不阻塞并发。

### 3.4 `config.json`（多仓与过滤基线）
* 记录当前 worktree 包含的子仓库列表、各仓独立 `base_ref`（未配置则回退 `origin/master`）。
* 配置**自动忽略/折叠的生成代码 glob**（默认：`**/*_mock.go`, `**/mock_*.go`, `**/*_gen.go`, `**/gen/**`, `go.sum`, `**/*.pb.go`），避免改 1 行 `.thrift` 引发几千行 `Orphan Diff` 噪声。
* 默认排除单测文件（`**/*_test.go`、`**/*.test.ts`、`**/*.spec.js`、`**/test_*.py` 等）；`exclude_tests: false` 可关闭，`include_globs` 非空时只审计命中路径（支持 `repo:path`）。
* **显式 bind 豁免默认噪声过滤**：某文件被显式 `bind`（`role: "mock"` 或 `"impl"`）后，不再被默认 `**/*_mock.go` / `**/mock_*.go` 吞掉，保证手写业务 mock 在 `status` / `check` 可见、可拆弹；显式绑定的测试文件同样豁免 `exclude_tests`。未显式 bind 的测试/生成文件仍按默认规则排除。用户自定义 ignore glob 与 include allow-list 仍然生效。
* 过滤规则通过 `reqboard filter show|set` 维护，`status --json` / `check --json` 会回显当前生效的 `filter` 供外部看板展示与回填。

---

## 4. 状态机、边语义与硬门禁设计

### 4.1 边（Edge）承载链路契约，节点（Node）承载自身进度

| 边类型 (`kind`) | 展示语义 | 语义与门禁行为 |
| :--- | :--- | :--- |
| **`hard`** | 灰色/蓝色实线 | 正常真实依赖。`mine --> mine` 不卡下游开工；`external|collaborator --hard--> mine` 且上游未 done 时卡 P1 开工；`todo --hard--> mine` 默认只卡下游完结（TODO 带 `block-start` tag 才卡 P1 开工）。无论哪种，`from` 未 `done` 时 `to` 锁死不能标 `done`。 |
| **`mocked`** | **橙色虚线 + `mock` 胶囊** | **“链路方案未定/外部未 ready，先靠 Mock 绕过”**。悬停/点击直接编辑备注（如*“因方案未确认，这条链路先 mock”*）。① Agent `claim` 下游时自动注入该备注；② **存在任意 `mocked` 入边时，下游锁死不能标 `done`**；③ 人类点击切回 `hard` 时，下游自动标 `stale` 提醒拆 Mock。 |
| **`stale`** | 黄色高亮虚线 | 上游节点方案刚改，该对接契约待重核；同样阻塞下游 `done`。 |
| **`discovered`** | 细灰点线 | 非阻断溯源边（记录 Agent 做 A 时发现的新边界 B）。 |

### 4.2 节点状态机与“实施自由、完结卡门禁”

```mermaid
stateDiagram-v2
    [*] --> proposed: Agent propose
    [*] --> pending: 规划初始化 / 人类新建
    proposed --> pending: 人类审批通过
    proposed --> deprecated: 人类驳回

    pending --> in_progress: claim
    in_progress --> mocked: 节点自身含未拆 self_mocks
    in_progress --> implemented: 代码绑定完成 + check通过
    mocked --> implemented: self_mocks 全部销账

    implemented --> changes_requested: 人类 Review 打回
    changes_requested --> in_progress: Agent 按批注修复
    implemented --> reviewed: 人类 Review 通过

    reviewed --> done: 完结硬门禁全部通过
    implemented --> done: 人类手动强覆盖

    in_progress --> deprecated: 人类砍需求 / 推翻方案
    implemented --> deprecated: 人类砍需求 / 推翻方案
    reviewed --> deprecated: 人类砍需求 / 推翻方案
```

> [!IMPORTANT]
> **`reqboard done <id>` 四道客观门禁**
> 1. **前置完结** 检查阻塞边的上游状态。
> 2. **零 Mock 债** 检查 `mocked` / `stale` 入边、未解决的 Mock 和 `role=mock` 绑定。
> 3. **来源与验收** 要求有效锚点或决策、已闭环批注。验收节点需附实测证据。Agent 用 `stale` 追踪重核。
> 4. **代码归因与剪枝** 检查仓库审计结果、未归属改动、失效绑定和实际命中的禁改路径。禁改规则覆盖 Diff 过滤掉的文件以及重命名前后的路径。
>
> **前置节点例外**：`external` / `collaborator` / `todo` 没有我方代码，`done <id>` 与 `node update <id> --status done` 跳过上述 4 道门禁，直接记录就绪并解锁下游；`--unmock-downstream` 可同时把 mocked 出边切回 hard 并标下游 `stale`。

### 4.3 废弃节点的“残骸回收”机制
当把一个节点标为 `deprecated`（例如推翻了 `VisibilityScope` 方案）：
* 系统**保留其历史 `bindings`**，不静默清空；
* 实时比对当前 `git diff`：只要这些 `(repo, file, symbol)` 相对 `base_ref` 仍有残留变动，它们就会一直出现在 `check` / `status` 的 **`To-Delete`** 桶里，直到代码真正回归干净才自动消红。

---

## 5. 规则注入型 `reqboard` CLI 契约

CLI 是 coding agent 与人类操作 ReqBoard 的唯一入口（纯 Go 标准库单二进制，放在 PATH 中；配合一段 ≤40 行的薄 Skill 即可驱动）。所有命令支持 `--json`，默认人类/Agent 友好的结构化文本输出，并**把操作红线内嵌在返回值和报错中**。

| 命令 | 典型用法 | 输出与规则注入设计 |
| :--- | :--- | :--- |
| **`prd init / sync`** | `reqboard prd sync ./new_prd.md` | 注入/对齐锚点；打印变动段落、自动标 `stale` 的受影响节点清单、新增的 `Unmapped PRD`。 |
| **`plan import`** | `reqboard plan import plan.json` | 校验 DAG 无环、无悬空边、每个业务叶子节点均有合法 `prd_refs`（可引用补充来源锚点）或 `refs`；节点支持可选 `refs` 数组；输出主 PRD 覆盖率报告（补充来源不计入 Unmapped）。 |
| **`constraint`** | `reqboard constraint list [--node <id>]` / `add --rule "..." [--avoid "..."] [--node ...] [--tag ...] [--forbid ...]` / `update` / `remove` / `set` | 维护全局或局部路径剪枝约束；按作用域精准注入 `claim` / `review-pack`，命中 `forbid_globs` 在 `done` Gate 4 硬拦截；`node merge` 自动重定向局部约束引用，`plan patch` 支持批量变更。 |
| **`prompt`** | `reqboard prompt list [--scope workspace\|node]` / `prompt render <action> [--node <id>]` | CLI 单一预制 Prompt 源，内置 6 个正交高频动作（`plan_dag` / `push_goal` / `review_simplify` / `verify_delivery` / `node_work` / `node_fix`），供 CLI、Coding Agent 与外部调度器直接调用；支持在 `.reqboard/prompts/<action>.md` 按工作区覆写。 |
| **`status`** | `reqboard status [--compact] [--json]` | 输出工作区聚合视图；`--compact --json` 裁剪 PRD/来源正文块、节点坐标、忽略文件与历史事件，专供调度 Agent 低 token 快速盘点。 |
| **`dispatch`** | `reqboard dispatch --max-parallel 4 [--prepare-dir /tmp/rb]` | **Goal Orchestrator 核心调度原语**：确定性计算当前可并发推进的节点队列（按 P0 残骸清理/绑定归属同步 `sync_bindings`/修复/重核 → P1 左侧优先开发 → P2 闭环快审排序，自动规避租约冲突与熔断节点）；传 `--prepare-dir` 时单次调用同步完成波次租约锁定与纯业务简报导出（`rb-<id>.md` / `rv-<id>.md`，零 `reqboard` 控制面命令）；无可推进项时返回 `QUIESCENT` 与分类阻塞清单。 |
| **`settle`** | `reqboard settle --batch <spec.json\|->` | **两步聚合回收原语**：单次加锁、单次审计与 undo 快照，原子批量完成 `unbind_broken` / `unbind` / `bind` / `complete`（自动跑 4 道门禁，过门禁置 `done`，否则释租置 `implemented`/`mocked`） / `review` / `fail`。 |
| **`claim`** | `reqboard claim <id> [--out <file>]` | 领取有有效来源的节点，注入原文、决策、适用约束、依赖和未闭环批注。 |
| **`source`** | `reqboard source add <file.md> --id <slug> [--title ...] [--kind doc\|meeting\|chat\|spec] [--url ...]`<br>`reqboard source add --text "..." --id <slug>` / `source sync <id> <new.md>` / `source list [--json]` / `source remove <id> [--force]` | 登记/更新补充来源 `.reqboard/sources/<id>.md`，锚点使用 `<id>:...` 命名空间；`sync` 对齐旧锚点并把修改/删除段落关联节点及下游级联 `stale`；`remove` 在有节点引用时默认拒绝，`--force` 连同引用清理。 |
| **`ref`** | `reqboard ref add <node_id> --title "..." [--kind url\|meeting\|decision\|chat] [--url ...] [--quote "..."] [--actor human]`<br>`reqboard ref remove <node_id> <ref_id>` | 节点级轻量外部依据/拍板摘录；`claim` 自动注入，通过 `ref add|remove` 增删。`--kind decision`（拍板结论）用于记录已确认的业务结论。 |
| **`bind`** | `reqboard bind rb-7a2c --repo issue_query --file ... --symbol ... [--partial "..."] [--role impl\|mock\|test\|helper] --why "..."`<br>`reqboard bind rb-7a2c --repo issue_query --file ... --all-symbols [--force] [--keep-status] [--mark-stale] --why "..."` | 写入 `bindings.json`；若 `--why` 为空或符号在当前文件不存在，**报错并提示真实可选符号名**。`--all-symbols` 对全新文件一键全绑；对存量已修改且改动超过 1 个符号的文件默认阻断并列出全部改动符号（防粗放误绑），确需整文件归属同一节点时传 `--force`；`--keep-status` 仅登记代码，不把 `pending` 隐式改为 `in_progress`；对已 `done`（非 `hold`）的 `mine` 节点同步本需求内新增归属须显式同时带 `--keep-status --mark-stale`（或 batch 顶层设 `keep_status: true, mark_stale: true`），保持 `done` 不变、不写 `done` 事件并自动标 `stale` 交后续 `refresh_stale` 独立复核，缺任一参数或节点 `hold` 仍拒绝。`helper` 用于辅助/胶水函数，仍归属当前业务节点（不放宽 Orphan Diff 门禁）。 |
| **`diff`** | `reqboard diff --repo issue_api --file ... [--symbol ...] [--context 5] --json` | 按三点 `merge-base` 语义计算单文件 Diff hunks 与目标符号定位行；供 CLI 与外部工具复用同一套 Go 实现。 |
| **`todo`** | `reqboard todo add "<title>" [--kind ddl\|gateway\|flag\|other] [--blocks <n1,n2,...>] [--note "..."]`<br>`reqboard todo list [--json]` | 创建一等 `scope: "todo"` 前置节点：`--kind` 写入 tags，`--blocks` 自动创建 `hard` 边；`todo list` 输出完成状态与阻塞下游。`done <todo-id>` / `node update <todo-id> --status done` 跳过代码门禁并解锁下游。 |
| **`node delete`** | `reqboard node delete <id> [--force]` | 删除误建节点及关联边。无 bindings 直接删；有 bindings 时默认拒绝并提示 `deprecate` 或 `--force`；`--force` 连同 bindings 与关联边一并删除。 |
| **`undo / redo`** | `reqboard undo` / `reqboard redo` | 在 `.reqboard/.undo/` 最多 20 步前态快照间回滚/恢复；写操作前自动快照，`status --json` 返回 `undo_depth` / `redo_depth`。 |
| **`propose`** | `reqboard propose --from rb-7a2c --prd-ref p:3.5-1 --title "..." --reason "..."` | 在 DAG 创建虚线 `proposed` 节点并连 `discovered` 边；输出明确指令：**“节点已提交待 owner 审批，请勿在审批前修改该部分代码”**。 |
| **`mock`** | `reqboard mock add/resolve rb-7a2c --desc "..." [--edge ed-4e8a]` | 显式登记或销账节点/边上的 Mock 债。 |
| **`filter`** | `reqboard filter show --json` / `reqboard filter set --include "src/**, *.go" --exclude "vendor/**" --exclude-tests=true` | 读写 `.reqboard/config.json` 的 Diff 过滤规则（单测排除、Include / Exclude glob），并追加 `events.jsonl`；供 CLI 与外部看板消费。 |
| **`check`** | `reqboard check --node rb-7a2c` / `reqboard check --all` | **多仓真实 Diff 对账**（详见第 6 节）：<br>• `--node` 仅审计本节点健康度（避免误伤并发队友的活跃租约）；<br>• `--all` 扫全盘，列出全部 **`Orphan Diff`**、**`To-Delete 残骸`**、**`Broken Binding`**，每条均附带精确纠偏命令。 |
| **`review-pack`** | `reqboard review-pack rb-7a2c` | 导出极简数据包：`[节点 PRD 片段] + [节点关联 Diff]`，可直接喂给独立轻模型做“反膨胀/塞私货”快审。 |
| **`done`** | `reqboard done rb-7a2c --evidence "trace_id:tr-20261120-001"` / `reqboard done rb-ext --unmock-downstream` / `reqboard done rb-todo` | `mine` 节点执行 4 道完结硬门禁；`external` / `collaborator` / `todo` 前置节点无我方代码门禁，可直接标记 `done`（也支持切回 `pending`）。`--unmock-downstream` 会把前置节点的 mocked 出边切回 `hard`，并把下游 `mine` 标 `stale`。失败时逐条列出缺口（如“前置 TODO 未完成：入边 `ed-4e8a` 的 TODO 节点 `rb-todo` 仍为 `pending`”）。 |

**报错即规则注入示例**（Agent 试图越界或乱标完成时的真实终端反馈）：
```text
[REQBOARD BLOCKED] 无法将 rb-9f11 (issue-visibility 提单主链路) 标记为 done：
  1. [入边 MOCK 未拆] ed-4e8a (rb-2d90 AuthService 权限 -> rb-9f11): "因 AuthService 权限接口方案未确认，这条链路先用 mock 绕过"
  2. [发现 Orphan Diff] 以下 2 处改动未挂载到任何功能点（疑似越界/过度设计）：
     - issue_api:pkg/cache/issue_cache.go :: NewIssueCache (+68/-0)
     - issue_service:internal/service/tag_quota.go :: CheckTagQuota (+42/-0)
  -> 纠偏指引：
     * 若属非 PRD 要求的过度设计，请立即回滚上述代码；
     * 若确属本需求遗漏规则，请先运行 `reqboard propose --from rb-9f11 ...` 在范围确认后挂载。
```

---

## 6. 多仓 Go AST/Hunk Diff 对账引擎

为了不依赖脆弱的行号匹配，同时兼顾速度与准确度，对账引擎采用**“Git Diff Hunk 抽取 + Go AST 符号归属”**两步法：

1. **抽取真实改动范围（三点语义）**：遍历 `config.json` 中每个子仓，先执行 `git merge-base <base_ref> HEAD` 求共同祖先 SHA，再执行 `git diff --unified=0 <merge_base>`（含已提交分支改动 + 未暂存与工作区改动 + 未追踪新文件）；`merge-base` 失败时优雅回退原 `<base_ref>`。这样 base 分支领先开发分支时，其新提交不会被误报为反向删除。随后过滤掉配置的生成文件 glob（`**/gen/**` 等），得到每个改动文件的变更行区间集合。若分支后来又合入了更新的默认主干（`origin/master` / `origin/main` / `master` / `main`），仅对已落入 `orphan` 的条目按 `HEAD` 与主干的 merge-base 懒加载复核，排除纯主干提交带来的假 `orphan`，本分支自身的未绑定改动仍完整保留。
2. **映射到符号（Symbol）**：
   * 对 `.go` 文件：用 Go 标准库 `go/parser`（或轻量化 AST 脚本）解析顶层声明（`func` / `method` / `type` / `const` / `var` 块）的起止行号，把 diff 变更行区间精准投影到**具体被改动的符号列表**；
   * 对 `.thrift` / `.yaml` / 非 Go 文件：按文件级或正则块级（`struct` / `service` / `enum`）投影。
3. **与 `bindings.json` 做集合差运算**，实时产出 4 个桶：
   * **`Attributed`（已归因）**：命中合法活跃节点的绑定（`partial_symbol` 校验锚定关键字仍在变更块附近）；
   * **`To-Delete`（待清理残骸）**：命中 `deprecated` 节点的历史绑定且相对 base 仍有 diff；
   * **`Leased`（队友施工中）**：未正式 `bind`，但命中其他活跃 session 的 `leases` 路径，在 `--node` 局部自检中不误报；
   * **`Orphan Diff`（孤儿改动）**：其余全部裸露改动——无论是 `--all` 门禁还是 `status` 快照，第一时间全量暴露。

---

## 7. DAG 驱动的持续推进器（Goal Orchestrator）与并发调度机制

为彻底消除“人肉轮询各 session、反复手动发‘继续’、反复催促并发”的痛点，每个需求工作区仅需挂起 **1 个开启 `/goal` 的长驻协调者 Session（Orchestrator）**，持续跟踪 DAG 状态并自动并发扇出推进，直至整个图进入**无法自动推进的静默态（`QUIESCENT`）**才停机汇报。

### 7.1 职责铁律：Orchestrator 独占控制面（两步聚合循环），Worker 零感知只写业务代码
* **Orchestrator（主 `/goal` session）**：上下文保持极轻，独占全部 `.reqboard/` 读写，每波仅需两次 CLI 调用：
  1. `reqboard dispatch --max-parallel 4 --prepare-dir /tmp/rb`：一步计算波次、锁定租约并导出全部纯业务简报（`rb-<id>.md` 实现简报、`rv-<id>.md` 只读审查包，均不含 `reqboard` 写命令）；
  2. 并发扇出只拿简报路径的 Worker → 回收结构化回报并做跨包构建校验；
  3. `reqboard settle --batch -`：单锁原子完成全波次的死绑定清理、批量绑定、4 道门禁验收（通过直接 `done`，未过自动释租置 `implemented`/`mocked`）或失败记账。
* **Worker（零感知单节点执行者）**：严禁读写 `.reqboard/` 或调用 `reqboard` CLI；每个 Worker 只读 1 份纯业务简报，把 100% token 集中在改码、包内单测或只读审查上，完成后按结构化格式回报文件/符号与验证证据即销毁。

### 7.2 调度优先级

- **P0** 派发残留清理、批注修复和来源变更后的重核。
- **P1** 实现具备来源和开工条件的节点。验收标签节点执行验证并回收实测证据。硬依赖卡开工，`mocked` 边允许按契约先实现，TODO 前置只有带 `block-start` 时卡开工。Mock 上游就绪后再派发拆 Mock。
- **P2** 对通过客观门禁的已实现节点派发只读审查，已审查节点进入完结。
- **终止** `QUIESCENT` 表示当前无活跃或可派发任务。结合阻塞和 `audit_violations` 判断是否可交付。

`dispatch` 默认为预览，`--prepare-dir` 领取并导出本波简报，`--compact` 将延后任务压为计数，并在停机时返回阻塞详情。并发上限包含活跃任务。

### 7.3 并发推进的三道硬保险
1. **包级租约互斥（防多 Worker 互相踩编译/踩文件）**：
   * `dispatch` 结合节点的历史 `bindings` 或预估 `repo:package` 与当前活跃 `leases` 做交集检查——**落在不同仓库/包的节点直接满并发扇出**；落在同一包/同一核心文件的节点自动串行排入下一波。
2. **单节点失败熔断（Circuit Breaker）**：
   * 节点内记录 `attempts` 与 `last_error`。若同一节点连续 2 轮因同类错误失败（如环境缺权限、外部协议不明、反复 `Orphan Diff` 无法收敛），自动移出自动调度队列并归入 `circuit_broken`，禁止 `/goal` 死磕单点耗尽上下文。
3. **人类 CLI 操作热感知（Human Interrupt）**：
   * 每轮 `dispatch` 都会重读最新 `dag.json`：人类通过 CLI 做的**新增节点、`node approve`、Review 打回、把 `mocked` 边切回实线、或临时 `--hold=true` 暂停某节点**，下一波调度会立刻感知并响应。

---

## 8. 外部只读可视化与快照契约

ReqBoard 不绑定任何 IDE、LSP 或外部扩展；可视化旁观由 `reqboard ui` 内置零依赖 Web UI（`go:embed` 内嵌原生 HTML/CSS/JS 到单个 Go 二进制）提供，支持单工作区直启、多工作区配置动态挂载，并可被任意外部宿主通过同源 iframe 嵌入，使用通用 `reqboard.theme` / `reqboard.sshHost` 消息同步主题与 Remote-SSH 主机；写操作统一经进程内 `ui-action` 桥接进入 Go 控制面，外部只读看板仍可消费 `reqboard status --json` 规范快照。

### 8.1 `status --json` 稳定只读快照契约

`reqboard status --json` 是外部看板唯一依赖的规范快照契约，必须持续稳定输出以下字段，且不修改 `.reqboard/` 任何文件：

| 字段 | 内容 |
| :--- | :--- |
| `requirement_name` / `root` | 需求名与工作区根路径 |
| `config` | 仓库路径、base_ref、Diff 过滤等配置 |
| `dag` | 完整节点、边、约束、来源元数据与状态真值 |
| `bindings` / `leases` | 符号绑定与活跃租约 |
| `prd` | 主 PRD 段落块 `blocks`、覆盖率 `coverage`、忽略锚点 `ignored` |
| `check` | 全仓审计摘要（`violations`、`buckets`、`repos` 等） |
| `status_counts` | 各状态节点计数 |
| `constraints` | 当前生效的全局/局部路径剪枝约束 |
| `sources` | 补充来源元数据与段落块 |

`status --compact --json` 提供裁剪版快照，去掉完整 PRD/来源正文、画布坐标、忽略文件与历史事件，供调度 Agent 低 token 快速盘点。

### 8.2 人机并发与只读边界
* 所有对 `dag.json` 和 `bindings.json` 的写入均通过统一文件锁（`flock`）+ 原子 rename 完成。
* 外部看板只读消费 `status --json` 或监听 `.reqboard/events.jsonl` 做旁观展示，不直接写 `.reqboard/`，也不承担写操作分发。
* 人类修改节点/边统一经 CLI 完成并写一条 `actor: "human"` 事件；后台 Agent 下次调用 CLI 自动感知，杜绝“人改了图、AI 按旧口径继续写”。

---

## 9. 模块化实现架构与代码分层

1. **纯 Go CLI 控制面（`cli/`，纯 Go 标准库）**：零外部运行时依赖，单二进制分发且执行毫秒级；内置 `go/parser` 精确符号投影与多语言块级回退解析、拓扑布局、`flock` 原子读写与 20 步 undo 快照、4 道完结硬门禁、`dispatch --prepare-dir` + `settle --batch` 两步聚合调度、内置 `prompt` 模板引擎。不内置独立 LSP 客户端、IDE 扩展、前端资源、自动升级器或外部平台抓取器，保持工具内核精炼聚焦。
2. **核心包边界**：`audit`（全仓对账）、`gate`（完结门禁）、`sched`（确定性调度）、`plan`（DAG 导入/补丁与拓扑布局）、`gitx`（多仓 Git Diff 与作者过滤）、`model`（DAG/绑定/约束模型）、`store`（原子读写/锁/undo）、`prd`（锚点解析与同步）、`astx`（符号投影）、`evidence`（结构化证据校验）、`pathmatch`（路径剪枝与禁改匹配）均为通用核心，不依赖特定 IDE 或第三方外部服务。
3. **外部可视化旁观**：由独立 Web 看板只读消费 `reqboard status --json` 快照完成展示；仓库内不维护任何前端源码、静态资源同步脚本或 IDE 扩展。

## 架构不变量（长期演进红线）

1. **判定单一事实源**：所有调度、门禁、覆盖率与状态计数均由 Go CLI 唯一计算并随 `status` 快照下发，外部看板只做只读渲染，禁止双套业务规则。
2. **写操作**：Go CLI 校验结构与状态。调度者写入节点进度和审查结论，`--actor` 记录操作者类型。
3. **面向人类默认说业务，零 ID 记忆负担**：所有面向人类的 CLI 阻塞输出与外部看板汇报规范，主视觉均为**中文功能标题 + 一句话业务原因/影响**，内部 ID 仅作次要检索索引；任何人工操作入口必先直达节点完整业务上下文，再提供操作指引。
4. **先做减法，再做加法**：面对具体使用反馈，优先在源头抽象通用不变量或精简冗余概念，拒绝针对单个 case 堆砌特化逻辑与重复面板。
