# ReqBoard 需求白皮书

> 版本：1.4 · 2026-12-25
> 定位：本文是 ReqBoard 的**稳定产品需求真源（PRD）**，供 ReqBoard 自身（`prd init|sync`）拆解功能节点、绑定 `--prd-ref` 与验收核对。
> 约束：本文只定义目标行为、契约边界、红线与验收标准，不记录易变的开发进度或实现细节（见 [README.md](README.md)、[架构设计](docs/DESIGN.md) 与 [开源规范](AGENTS.md)）。用户最新指令优先于本文。

## 1. 产品定位与协作边界

ReqBoard 是**本地、模型无关、IDE 无关的纯 Go CLI + 内置零依赖 Web UI 需求控制面与客观门禁真源**：用一张串联需求依据与代码实现的 DAG 管住开发范围，防止 Agent 偏离需求或产生无法溯源的散乱改动。DAG 纯面向 Agent 内部执行编排与防偏离门禁，**不作为日常面向人类的汇报界面**；内置 Web UI 仅作按需只读深查或人工排障干预入口。

ReqBoard 以纯 Go 标准库编译为单二进制 CLI，并通过 `go:embed` 内嵌零依赖纯 Web UI（`reqboard ui`）：**不绑定任何 VS Code 扩展、LSP 桥接或自绘代码浏览器**，同时完整保留三栏 PRD ↔ DAG 同屏联动、节点编辑、前置依赖停靠栏、撤销/重做与自动排版能力。人类可按需用 `reqboard ui` 本地打开做只读深查或排障干预，也可由外部统一 Web 看板消费 `reqboard status --json` 只读快照旁观；写操作统一经内置 `ui-action` 桥接或 CLI 进入 Go 控制面，继续遵守同一套客观门禁。

核心理念：**防偏离可溯源、全局/局部路径剪枝、Agent 全自闭环（无人类过程卡控）、极致 Token 效率、代码极简。**

| 角色 / 组件 | 唯一职责 |
| :--- | :--- |
| **ReqBoard CLI + 内置 Web UI（纯 Go）** | 本地 `.reqboard/` 状态读写、需求锚点、DAG 与路径剪枝、多仓符号对账、派发/回收与客观完结门禁；`reqboard ui` 内嵌三栏看板与 `ui-action` 写操作桥接 |
| **外部统一 Web 看板** | 可选只读消费 `reqboard status --json` 规范快照完成可视化旁观，不耦合任何 IDE |
| **Coding Agent / 外部调度器** | 拆分调度与执行，全自主推进开发、测试、审查、排查修复与节点完结 |
| **人类** | 给出需求真源与最终产物验收，仅在 Agent 无法自行解决时拍板业务问题；**不参与日常过程卡点、审代码或手动放行** |

## 2. 核心功能需求

### RB-01 多来源需求锚点、变更传播与禁止自编依据
- 主 PRD（`.reqboard/prd.md`）按标题与语义段落/列表/表格自动注入稳定不可见锚点（`@p:...`），覆盖率与 `Unmapped PRD` 告警以主 PRD 为唯一强制考核口径。
- 会议纪要、评审记录、补充规格可登记为补充来源（`.reqboard/sources/<slug>.md`，锚点 `@<slug>:...`），支持节点级 `refs`（外链与 `decision` 拍板原话）；补充来源未引用段落不产生 `Unmapped` 噪音。
- **禁止 Agent 自己编需求依据**：`sources/` 与 `decision` 拍板引用**只允许放可溯源的外部原文或真实采集到的人类决策结果**（附原始来源、时间与原话）；严禁 Agent 把自身推理、临时分析或实现总结写成 `source`/`decision` 自产自消。技术排查与测试事实归属执行证据，与需求来源严格分开。
- `prd sync` / `source sync` 按标题路径与文本相似度自动保锚对齐：新增段落标 `Unmapped`、修改段落使关联节点及下游级联 `stale`、删除段落提示废弃；支持 `prd ignore` 豁免非需求段落。
- `prd ignore` 仅用于背景/目录/版本记录/名词解释等非需求段落；属于其他团队但与本需求存在契约耦合的段落应挂粗粒度 `external`/`collaborator` 前置节点（保留 `prd sync` 变更传导），与本需求无关的章节归 `out_of_scope`。

### RB-02 功能级 DAG、硬前置与红线隔离
- 按独立业务功能与可独立验收意图组织 DAG，支持单仓、多仓与纯规划模式；**整需求交付验收直接用 DAG 里的验收节点表达，不另起第二套清单**。
- 一等区分节点作用域：`mine`（本方开发）、`external` / `collaborator` / `todo`（一等前置节点，不混入主业务开发网格）与 `out_of_scope`（明确不做的红线）。
- 任意未完结硬前置（`--hard-->`）默认阻塞下游开工，避免对着未落地契约盲写返工；确需并行须显式改为 `mocked` 边，并在完结门禁要求拆掉 Mock 后放行。
- 维护图谱 `revision` 与原子改图（`plan import|patch`、节点合并、状态流转），确保人机并发操作可检测、不静默覆盖。
- 节点 `description` 是所关联 PRD/补充来源功能点的**纯业务功能总结**（1~2 句，只写业务能力、规则与边界）；**严禁写入技术方案细节（路由注册、接口/字段清单、RPC/SDK 实现、测试手段）或过程流水账**；技术路径约束写 `constraints`，进展/阻塞写 `summary`，实测留痕写 `evidence`；执行态非 human 改写 `description` 须显式 `--redefine`。

### RB-03 全局与局部路径剪枝
- 提供一等 `constraints`（全局 `global` 保持精炼上限，局部 `partial` 按节点/标签生效），在多路径可达时明确选定路径（`rule`）、禁选路径（`avoid`）与禁改路径（`forbid_globs`）。
- 派发与审查简报只注入当前节点命中的约束，不在无关节点浪费上下文；命中禁改路径在 `check` 与 `done` 直接硬拦截。

### RB-04 多仓双向符号归因与全仓审计
- 基于纯 Go 标准库解析单仓/多仓 Git Diff 与符号/Hunk 变更，支持将改动绑定到功能节点并按 Git 作者过滤无关改动。
- 实现双向孤儿与红线拦截：需求侧拦 `Unmapped PRD`；代码侧拦 `Forbidden`（碰禁改路径）、`Orphan Diff`（改动未归属合法节点）、`To-Delete`（已废弃节点残留代码）与 `Broken Binding`（绑定失效）。
- 出现 `Orphan Diff` 或 `Broken Binding` 时，调度自动产出工作区级 P0 `sync_bindings` 维护候选（合并为最多 1 条并选真实 `mine` 节点承载），指引仅核对最新代码与 commit、维护 `.reqboard/` 绑定归属直至 `reqboard check --all` 归零；对已 `done`（非 `hold`）`mine` 节点须用 `--keep-status --mark-stale` 受控同步归属（保持 `done`、不写 `done` 事件并自动标 `stale` 交后续独立复核），严禁 `git checkout` 回退或删除人类业务代码。

### RB-05 省 Token 的 CLI 调度闭环、预制 Prompt 与只读查询
- 规则随 CLI 输出按需实时注入，所有调度与查询接口支持紧凑 JSON（`--compact --json`）；尽量少命令拿齐信息、一次批量结算，**把 Token 预算省给开发、测试与 Review**。
- 提供两步聚合闭环：
  - `dispatch` 支持只读预览与 `--prepare-dir` 批量领取波次并导出精简纯业务简报（只含该节点相关的 PRD 切片、补充依据、拍板 `refs`、命中约束与相关符号）；
  - `settle --batch -` 原子完成批量绑定、审查结论（`pass`/`request_changes`）、完结与租约释放。
- 保留单节点直推命令（`claim` / `review-pack` / `bind` / `done` / `node review`）；通过节点租约与路径锁（`lease_keys`，覆盖单文件、子路径与整仓根包）防止多并发子代理写冲突。
- **面向外部调度器的稳定只读查询**：提供稳定的只读命令，直接输出“哪些节点可推进、卡在哪个前置、依赖状态摘要以及 `lease_keys` 冲突判定”，外部调度器不必去翻 `.reqboard/` 内部文件。
- **CLI 预制极简 Prompt**：高频动作 Prompt 统一由 CLI 维护（`reqboard prompt list|render`），支持工作区 `.reqboard/prompts/<action>.md` 覆写，供 CLI、Coding Agent 与外部调度器直接调用；**所有内置 Prompt 与注入内容保持极简必要**。

### RB-06 Agent 全自主闭环与客观完结门禁
- **无人类过程卡控**：DAG 纯面向 Agent 内部执行编排与防偏离门禁，不作为日常面向人类的汇报界面；摒弃伪人类身份审批与日常人工放行步骤，Agent 完成实现、独立审查与重核后，自主清 `stale`、过审并完结节点，人类只验收最终产物，按需用内置 Web UI 只读深查或人工排障干预。
- `done` 与 `check --all` 只查客观可程序化核验的硬门禁：上游依赖已完结、Mock 债已清零、未决批注已收敛、代码符号归因与禁改路径合规，以及验收/测试类节点的实测证据达标。
- **客观证据校验**：验收/测试类节点不能只看“填了证据文件”就放行；若挂载结构化结论，须校验结果为通过、无未清残余项，且对应代码在取证后未再变更（代码变了须重验）。
- 万一人类主动把某节点点了暂停（`hold`）或留了条未决问题，CLI 在状态里标出来让 Agent 先停住，等处理完再继续；无人干预时默认全自主推进。

### RB-07 本地纯文本真源与并发安全
- 全部状态以纯文本落在工作区 `.reqboard/`（`prd.md`、`sources/`、`dag.json`、`bindings.json`、`events.jsonl`、`config.json`），按职责拆文件以降低人机写冲突。
- 所有写操作经文件锁（`flock`）与原子替换保证一致性，并追加结构化事件流支持外部只读观察；零外部数据库；`reqboard ui` 为按需本地启动的内嵌静态资源服务，无常驻后台守护。

### RB-08 纯 Go CLI + 内置零依赖 Web UI 与解耦边界
- ReqBoard 提供 `reqboard ui` 内置零依赖纯 Web UI（`go:embed` 内嵌进单个 Go 二进制），不绑定任何 IDE 扩展、LSP 桥接或自绘代码浏览器；内置前端仅使用原生 HTML/CSS/JS 完成三栏 PRD ↔ DAG 同屏联动、节点编辑、前置依赖停靠栏、撤销/重做与自动排版。
- `reqboard ui` 支持单工作区开箱即用（`reqboard ui --addr 127.0.0.1:4318`）与多工作区动态挂载（`--board <id>=<root>` 可重复，`--boards-config <json>` 按 mtime 热重载），所有前端请求使用相对路径，兼容独立根路径与子路径挂载；强制仅监听本机 loopback 并校验 Host 头防 DNS Rebinding，内置轻量只读 Git Diff 预览弹窗（仅返回白名单仓库的 git diff hunks，不接 LSP、不做代码编辑），深度阅读与编辑经 IDE 链接交给本机/Remote-SSH IDE；`POST` 校验同源 `Origin` 并按工作区加锁，本地 PRD 图片经 `./prd-assets/` 安全重写并拒绝路径穿越，前端严格 CSP 无内联脚本。
- 看板写操作经进程内 `ui-action` 桥接直接复用最新 CLI 门禁守卫（`mine` 节点禁止绕过 `done` 门禁直落 `done`、尊重 `hold`、`decision` 依据强制非空原话 `quote`），不引入绕过口；`ui-action` 同时保留为 CLI 子命令。
- `reqboard status --json` 是外部统一 Web 看板消费的**规范只读快照契约**，持续稳定输出 `requirement_name`、`root`、`config`、`dag`、`bindings`、`leases`、`prd`（含 `coverage`、`blocks`、`ignored`）、`check`、`status_counts`、`constraints`、`sources`、`human_actions` 等字段，不依赖任何 IDE 运行时。
- 外部看板仅做只读渲染与旁观；人类可在内置 Web UI 中直接编辑，或通过 CLI 命令调整，保持单一控制面与单一事实源。

## 3. 非功能与工程约束

- **RB-NF-01 代码极简与零依赖分发**：只保留满足核心目标的必要功能与实现，不引入多套并存机制，废弃能力直接删干净；CLI 仅依赖 Go 标准库编译为单二进制，内置 Web UI 通过 `go:embed` 随二进制分发、无需 Node/打包/CDN，不维护 IDE 扩展或 LSP 桥接。
- **RB-NF-02 极致 Token 效率与模型无关**：拆分调度与执行、压缩工具往返与返回体积，把模型预算留给开发、测试与 Review；所有内置 Prompt 与 CLI 注入内容保持极简必要；任何 Coding Agent 均可通过薄 Skill 接入。
- **RB-NF-03 生态中立与可移植性**：代码、测试、Demo 与文档保持通用可复现，不耦合特定平台或本地环境路径；可选外部工具集成保持解耦与可配置。

## 4. 明确不做（ReqBoard `out_of_scope` 红线）

- **RB-NG-01**：不内置 LLM 调用、常驻自主推进循环或外部定时器调度器（由外部 Agent 或调度系统驱动）。
- **RB-NG-02**：不引入外部数据库、中心化后端服务或多机实时协同同步底座。
- **RB-NG-03**：不绑定任何 IDE 或 LSP，不自建语言服务器、IDE 扩展、LSP 桥接或自绘代码浏览器（内置 Web UI 仅做 PRD ↔ DAG、节点编辑与轻量只读 Git Diff 预览，不接 LSP、不做代码编辑，文件定位与编辑交给本机/Remote-SSH IDE 链接）。
- **RB-NG-04**：不充当跨 IM/工单/群聊来源的全局事项聚合看板或消息通知机器人。
- **RB-NG-05**：不按代码文件/分层机械拆碎业务节点；不引入人类过程卡控或伪身份审批；不允许 Agent 把自身分析写成需求 `source`/`decision` 自产自消。

## 5. 验收标准

| 编号 | 验收场景 | 必须证明的可观测结果 | 验证层级 |
| :--- | :--- | :--- | :--- |
| **RB-AC-01** | 需求保锚同步与防自编依据 | `prd init`/`sync` 与 `source add`/`sync` 保留未改锚点，准确报新增 `Unmapped`、修改级联 `stale` 与删除提示；拒绝把 Agent 推理写成 `source`/`decision`，仅接受外部原文与可溯源人类决策 | Go 单元 / 集成测试 |
| **RB-AC-02** | DAG 依赖与路径剪枝门禁 | 未完结硬前置阻塞 `dispatch`；`mocked` 允许并行并在 `done` 卡拆 Mock；`forbid_globs` 在 `check`/`done` 硬拦截且约束按节点精准注入 | Go 单元 / 集成测试 |
| **RB-AC-03** | 多仓双向符号对账 | 单仓与多仓改动正确解析并按作者归因；`Unmapped`、`Forbidden`、`Orphan Diff`、`To-Delete`、`Broken Binding` 均能准确拦截与清除 | Go 单元 / 集成测试 |
| **RB-AC-04** | 省 Token 调度、只读查询与路径锁 | `dispatch --prepare-dir` 导出精简局部简报；`settle --batch -` 原子落盘并放锁；只读查询稳定输出候选摘要、前置状态与 `lease_keys`（含整仓根包）冲突判定 | Go 集成测试（含 `-race`） |
| **RB-AC-05** | 全自主客观门禁与预制 Prompt | 无人工放行卡控，结构化证据须通过、无残余项且代码未变方可 `done`；显式 `hold` 准确外显；`prompt list`/`render` 支持内置极简模板与工作区覆写 | Go 集成测试 |
| **RB-AC-06** | 纯 Go CLI + 内置零依赖 Web UI 与只读快照契约 | 仓库不包含 VS Code 扩展、LSP 桥接或自绘代码浏览器；`reqboard ui` 单/多工作区、热加载、快照/版本/写操作 API、路径穿越拦截、严格 CSP 无内联脚本与门禁一致性（拒绝 `mine` 直落 `done`、`decision` 强制 `quote`）均通过测试；`reqboard status --json` 稳定输出 `requirement_name`、`root`、`config`、`dag`、`bindings`、`leases`、`prd`（含 `coverage`、`blocks`、`ignored`）、`check`、`status_counts`、`constraints`、`sources`、`human_actions`，且只读不改写 `.reqboard/` | Go 集成测试 |
| **RB-AC-07** | 全量测试门禁 | `(cd cli && go test -race ./...)` 全绿，仓库无构建产物污染 | 仓库 CI / 本地全量门禁 |
