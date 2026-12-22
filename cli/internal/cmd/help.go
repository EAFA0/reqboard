package cmd

import "strings"

func subcommandHelp(cmd string, pos []string) string {
	sub := ""
	if len(pos) > 0 {
		sub = pos[0]
	}
	switch cmd {
	case "node":
		switch sub {
		case "list", "ls":
			return `用法: reqboard node list [--scope <mine|external|collaborator|todo|out_of_scope>] [--status <status>] [--stale] [--json]
按紧凑列表输出当前 DAG 节点（含 ID、scope、status、stale 及 reason、PRD 锚点数、绑定数、标题）。
`
		case "show", "get":
			return `用法: reqboard node show <id> [<id2>...] [--neighbors] [--history] [--json]
只读查看单个或多个节点的完整详情（description、stale_reason、上下游边、PRD/补充来源原文、refs、review_notes 与 bindings），不抢锁不改状态；
加 --neighbors 同时输出直接上下游邻居的描述与代码绑定；加 --history 输出最近 10 条变更历史。
`
		case "add":
			return `用法: reqboard node add --title "<标题>" [--id <slug>] [--description "<说明>"]
                        [--scope mine|external|collaborator|todo|out_of_scope]
                        [--prd-ref <anchor>...] [--tag <t>...] [--x N --y N]
                        [--allow-unknown-refs] [--actor human|agent] [--json]
`
		case "update":
			return `用法: reqboard node update <id> [--title "<标题>"] [--description "<说明>" [--redefine]] [--summary "<当前进展/阻塞摘要>"]
                           [--scope mine|external|collaborator|todo|out_of_scope]
                           [--status pending|in_progress|mocked|implemented|changes_requested|reviewed]
                           [--hold=true|false] [--stale=true|false [--reason "..."]]
                           [--tag <t>... | --add-tag <t>... --rm-tag <t>...]
                           [--prd-ref <anchor>... | --add-prd-ref <anchor>... --rm-prd-ref <anchor>...]
                           [--x N --y N] [--reset-attempts] [--json]
说明:
  - --description 只写 1~2 句关联 PRD/来源的纯业务功能总结（<= 220 字），勿写技术方案、接口/字段清单、测试手段或进展流水账；进入 implemented/mocked/reviewed/changes_requested/done 后，非 human 默认禁止改写，确需调整需求范围或重洗文案须显式加 --redefine；
  - --summary 写当前进展/阻塞摘要（<= 300 字，展示在 reqboard summary 与 status）；实测证据请写 evidence，勿把 commit/LogID/测试日志塞进 description；
  - --add-prd-ref / --rm-prd-ref（及 --add-tag / --rm-tag）支持增量增删，避免覆写已有锚点/标签；
  - 不能直接改 status=done（请走 reqboard done <id> 通过客观完结门禁）；
  - stale 为纯重核调度标记，完成核对并执行 done / settle 时自动清除，不阻塞完结。
`
		case "review":
			return `用法: reqboard node review <id> --pass [--json]
      reqboard node review <id> --request-changes --note "<批注>" [--note ...] [--prd-ref <anchor>] [--target "<符号>"] [--allow-unknown-refs] [--json]
      reqboard node review <id> --resolve <rv-id,...> [--json]
      reqboard node review <id> --move <rv-id,...> --to <node_id> [--json]
说明:
  - 四个动作互斥，必须且只能选一个：--pass | --request-changes | --resolve | --move；
  - --resolve 逐条关闭指定批注，不影响同节点其他未解决批注；缺失 ID 报错，已 resolved 幂等提示；
  - --move 将批注无损迁移到拆出的目标节点（保留 Author/Status/Target/PRDRef/Comment/时间）；迁入 open 批注到 done/reviewed/implemented 目标会自动标记 stale；
  - 单条 --note 上限 240 字（请直指具体缺陷与期望改法；多点问题可传多个 --note）；
  - 修复完成后直接 --resolve / --pass 关闭批注并走 reqboard done <id> 过门禁，无需人类手工点审。
`
		case "merge":
			return `用法: reqboard node merge <from1> [<from2>...] --into <target-id> [--title "<标题>"] [--description "<说明>"] [--json]
说明:
  - 原子将多个同 scope 节点无损并入 target 并删除源节点（支持逗号分隔 ID）；
  - 自动并集 prd_refs、refs（无损保留 decision 拍板）、review_notes、self_mocks、tags；
  - bindings 直接改写 node_id 搬家并去重（零 AST 重算、不丢 why/role/partial），外边自动重定向并消除自环与重复边；
  - 禁止跨 scope 合并（如 out_of_scope/external 混入 mine）；未完结节点并入已 done 目标会自动重开并标 stale；
  - 一次 reqboard undo 即可同时回滚 dag.json 与 bindings.json。
`
		case "delete", "rm":
			return `用法: reqboard node delete <id> [--force] [--json]
说明: 节点仍有 bindings 时默认拦截，需 --force 或改用 reqboard node deprecate <id>。
`
		case "deprecate":
			return `用法: reqboard node deprecate <id> [--reason "<原因>"] [--json]
`
		default:
			return `用法: reqboard node <list|show|add|update|deprecate|delete|approve|reject|review|fail> ...
示例:
  reqboard node list [--scope mine] [--status implemented] [--json]
  reqboard node show <id> [<id2>...] [--json]
  reqboard node add --title "..." --scope mine --prd-ref p:1-1
  reqboard node update <id> --add-prd-ref p:2-3 --description "..."
  reqboard node review <id> --pass
  reqboard node delete <id> [--force]
提示: 可执行 reqboard node <子命令> --help 查看详细参数。
`
		}
	case "edge":
		return `用法: reqboard edge add --from <id> --to <id> [--kind hard|mocked|discovered|stale] [--note "..."] [--json]
      reqboard edge update <edge-id> [--kind hard|mocked|discovered|stale] [--note "..."] [--json]
      reqboard edge remove <edge-id> [--json]
`
	case "claim":
		return `用法: reqboard claim <node-id> [--session <sid>] [--lease <repo:glob>...] [--out <file>] [--json]
领取节点并写入活跃租约与 in_progress 状态，输出规则注入载荷。
参数:
  --out <file>  将不含 reqboard 写命令的纯业务任务简报原子写入指定文件，stdout 仅输出紧凑回执（含 brief_file）；
                推荐协调者派发不感知 ReqBoard 的子代理时使用，避免子代理触碰控制面并防止协调者上下文膨胀。
`
	case "bind":
		return `用法: reqboard bind <node-id> --repo <r> --file <f> [--file <f2>...] --symbol <s1[,s2]> [--symbol <s3>...] [--role impl|mock|test|helper] --why "<理由>" [--partial "<提示>"] [--session <sid>] [--keep-status] [--mark-stale] [--json]
      reqboard bind <node-id> --repo <r> --file <f> [--file <f2>...] --all-symbols [--role impl|mock|test|helper] --why "<理由>" [--keep-status] [--mark-stale] [--json]
      reqboard bind --batch <spec.json|-> [--json]
说明: 仅 scope=mine 允许 bind；生产代码绑 impl，手写 mock 绑 mock，辅助/胶水函数绑 helper（仍归属当前业务节点，UI 默认折叠降噪）；不要绑单测。
  - 单文件多符号可重复传 --symbol 或逗号分隔，一次落盘只占 1 步 undo；
  - 多文件仅支持配合 --all-symbols（同仓只跑 1 次 git diff）；按符号精细绑定不同文件请用 reqboard bind --batch -；
  - --mark-stale 必须与 --keep-status 同用：仅用于受控同步已 done（非 hold）mine 节点的本需求内新增归属或失效绑定，保持 done 不变、不写 done 事件，并自动标 stale 交后续独立复核（refresh_stale）；缺任一参数或节点 hold 仍拒绝；
  - bind --batch - 从 stdin 读 JSON，单次 flock 原子执行 unbind_broken → unbind → bind，任意一项校验失败整批不落盘，全部成功只占 1 步 undo。
    协议: {"unbind_broken":true,"unbind_broken_node":"","unbind":["bd-1"],"keep_status":false,"mark_stale":false,"bind":[{"node_id":"rb-a","repo":"issue_api","file":"handler/a.go","files":["handler/a.go","handler/b.go"],"symbol":"","symbols":["SearchIssues"],"all_symbols":true,"partial":"","role":"impl","why":"PRD 3.1","keep_status":false,"mark_stale":false}]}
`
	case "unbind":
		return `用法: reqboard unbind <binding-id> [<binding-id> ...] [--json]
      reqboard unbind --broken [--node <node-id>] [--json]
说明:
  - 多 ID 批量解绑支持逗号分隔；任一 ID 不存在则原子报错，不部分删除；
  - --broken 只清理 audit 判定的失效绑定（BrokenBindings），不会误删 To-Delete 残骸或正常绑定；
  - --node 仅与 --broken 同用，限定只清理该节点的失效绑定；
  - 无失效绑定时幂等输出「[REQBOARD UNBIND] 无失效绑定」并退出 0；一次落盘只占 1 步 undo。
`
	case "done":
		return `用法: reqboard done <node-id> [--evidence "<证据>"...] [--replace-evidence] [--unmock-downstream] [--force] [--json]
说明: 自动执行 G1(上游齐备) / G2(零 Mock 债) / G3(有来源依据且无未解决批注) / G4(本节点代码干净且未触禁改目录) 4 道客观门禁，通过时自动清除 stale。
  验收节点（tag scope/e2e/milestone）还需带结构化结论：verdict 必须为 PASS（null/空/PASS_SCOPED 等一律不算）、remaining_gaps 为空，且用 commit 或 code_fingerprint 证明取证后代码未变更；验收节点自身绑定与其直接硬依赖实现的绑定共同纳入代码指纹/版本校验，或用报告中的 repo+commit 证明。
  已 done 的节点可再次传 --evidence 重新举证：通过则保持 done，失败则自动退回 implemented 并返回门禁错误，绝不掩盖失败。
  --replace-evidence 显式替换旧的结构化结论（保留 trace_id/logid/test/note 等其他追溯证据），用于旧结论已过期或失败、需要在新代码上重新验收的场景。
  协议示例: {"verdict":"PASS","commit":"<sha>"} / {"verdict":"PASS","code_fingerprint":"<reqboard fingerprint 计算的指纹>"} / {"verdict":"PASS","repo":"api","commit":"<sha>"}
  计算指纹: reqboard fingerprint <node-id>（自身绑定 + 直接硬依赖实现的当前工作区内容哈希）。
`
	case "fingerprint":
		return `用法: reqboard fingerprint <node-id> [--json]
计算节点绑定代码（自身绑定 + 直接硬依赖实现的绑定）当前工作区内容的确定性 SHA-256 指纹，
可直接写入验收结论: {"verdict":"PASS","code_fingerprint":"<fingerprint>"}。
无任何绑定时报错并提示先 bind 实现文件或直接硬依赖。
`
	case "diff":
		return `用法: reqboard diff --repo <repo> --file <path> [--symbol <sym>] [--line <n>] [--context <n>] [--json]
按三点 merge-base 语义读取单文件 git diff hunks 与目标符号定位行，供内置 Diff 弹窗与外部工具复用。
`
	case "todo":
		return `用法: reqboard todo add "<标题>" [--kind ddl|gateway|flag|other] [--blocks <n1,n2,...>] [--note "..."] [--tag block-start] [--json]
      reqboard todo list [--json]
`
	case "mock":
		return `用法: reqboard mock add <node-id> --desc "<说明>" [--edge <edge-id>] [--json]
      reqboard mock resolve <node-id> --mock <mock-id> [--json]
`
	case "plan":
		return `用法: reqboard plan import <plan.json> [--replace] [--no-layout] [--allow-unknown-refs] [--json]
      reqboard plan patch <file.json|-> [--allow-unknown-refs] [--json]
说明:
  - patch 在单次 flock 内原子执行 node_add → node_merge → node_update → edge_remove → edge_update → edge_add → ref_remove → ref_add → review_resolve → review_move → prd_ignore/unignore → constraint_add/update/remove，末尾做整图无环校验；
  - 任一操作失败整批拒绝且不落盘；全部通过只占 1 步 undo 快照；传 - 从 stdin 读取 JSON。
  - 协议示例: {"node_add":[{"id":"rb-x","title":"...","scope":"mine","prd_refs":["p:1-1"]}],"node_update":[{"id":"rb-a","add_prd_refs":["p:1-2"]}],"edge_add":[{"from":"rb-a","to":"rb-x","kind":"hard"}],"prd_ignore":["p:0-1"]}
`
	case "check":
		return `用法: reqboard check [--node <id> | --all] [--all-authors] [--json]
说明: 默认仅将本人提交与未提交改动计入 Orphan 告警（他人未绑定提交归入非阻塞 other_authors 桶）；传 --all-authors 可单次核查全部作者改动。
`
	case "filter":
		return `用法: reqboard filter show [--json]
      reqboard filter set [--include <comma-globs>] [--exclude <comma-globs>] [--exclude-tests=true|false] [--only-mine=true|false] [--authors <comma-list>] [--reset] [--json]
说明:
  - --only-mine 默认 true：自动读取各仓库 git config user.email（按 Author 匹配，rebase 不受影响），他人未绑定提交分流到非阻塞 other_authors，不触发 Orphan 告警；
  - --authors 可选配置多个本人邮箱或名称（逗号分隔；传空字符串恢复自动读取 git user.email）；
  - 未提交改动、未跟踪文件及已显式 bind 到节点的符号永远保留显示。
`
	case "dispatch":
		return `用法: reqboard dispatch [--max-parallel N] [--session <sid>] [--prepare-dir <dir>] [--compact] [--json]
说明: 默认只读预览；--prepare-dir 领取实现、验证与审查任务并输出简报；--compact 只返回延后项数量。
`
	case "dispatch-preview":
		return `用法: reqboard dispatch-preview [--max-parallel N] [--session <sid>] [--compact] [--json]
说明: 返回与 dispatch 相同的调度计划，不更新 DAG、绑定与事件日志，不接受 --prepare-dir。
`
	case "settle":
		return `用法: reqboard settle --batch <spec.json|-> [--allow-unknown-refs] [--json]
说明: 调度者回收波次的一步式原子落库命令：单锁顺序执行 unbind_broken → unbind → bind → complete（复用单次全仓审计跑 4 门禁，通过则 done、未过释租置 implemented/mocked）→ review（支持 auto_done:true 审过直达 done；request_changes 自动级联下游 stale）→ fail，一次 undo 整批回滚。
  complete/review 项可设 "replace_evidence":true，先移除旧的结构化结论再写入新证据（保留 trace/test/note），用于旧结论过期或失败后的真实重验。
  - 协议示例: {"unbind_broken":true,"unbind":["bd-1"],"bind":[{"node_id":"rb-a","repo":"api","file":"svc/a.go","symbols":["Foo"],"role":"impl","why":"PRD 2.1"}],"complete":[{"node_id":"rb-a","summary":"改了什么/影响面","evidence":["test:TestFoo"],"replace_evidence":true,"fallback_status":"implemented"}],"review":[{"node_id":"rb-b","pass":true,"auto_done":true,"evidence":["test:TestFoo"],"replace_evidence":true},{"node_id":"rb-c","request_changes":true,"prd_ref":"p:2-1","notes":["..."]}],"fail":[{"node_id":"rb-d","error":"..."}]}
`
	case "summary":
		return `用法: reqboard summary [--json]
按业务节点聚合进度、代码增量、改动导读（summary）、核心绑定理由、未闭环批注与 Mock 债，供人类快速通读与提测复核。
`
	case "prompt":
		return `用法: reqboard prompt list [--scope workspace|node] [--json]
      reqboard prompt render <action-id> [--node <node-id>] [--json]
说明: CLI 内置 Prompt 单一源；支持在 .reqboard/prompts/<action-id>.md 放自定义模板覆写。
`
	case "ui":
		return `用法: reqboard ui [--addr 127.0.0.1:4318] [--board <id>=<root>...] [--boards-config <json>] [--ssh-host <host>]
说明: 启动内置零依赖 Web UI（go:embed 内嵌进单二进制）。
  - 不传 --board/--boards-config 时，以当前工作区 .reqboard/ 启动单工作区看板；
  - --board 可重复，--boards-config 支持 {"boards":[{"id","root"}]} 或 {"requirements":[{"goal_id","root"}]}（按 mtime 热重载）；
  - --ssh-host 可选（或环境变量 REQBOARD_SSH_HOST）：远程开发机 SSH host 别名，前端点击文件时构造 IDE Remote-SSH URI；留空为本地模式；
  - 默认仅绑定 127.0.0.1:4318。
`
	case "constraint":
		return `用法: reqboard constraint list [--scope global|partial] [--node <id>] [--json]
      reqboard constraint add --rule "<选定路径>" (--avoid "<剪枝路径>" | --forbid <glob,...>) [--scope global|partial] [--node <id,...>] [--tag <t,...>]
      reqboard constraint update <cs-id> [--rule ...] [--avoid ...] [--node ...] [--tag ...] [--forbid ...]
      reqboard constraint remove <cs-id>
      reqboard constraint set --json-file <file|->
说明: 仅用于多路径技术剪枝/禁改目录（全局≤8 条，总≤24 条，须至少填 --avoid 或 --forbid 之一）；按作用域自动注入 claim 与 review-pack，forbid_globs 由 check 与 done 硬门禁即时拦截。
  - 一类信息唯一挂载点：业务口径/范围拍板请用 reqboard ref add <id> --kind decision（在 claim/review-pack 置顶注入）；节点当前进展/临时暂停请写 summary 或 hold，稳定功能定义才写 description，勿重复抄入 constraint。
`
	case "prd":
		return `用法: reqboard prd init <src.md|-> [--reinit-anchors] [--json]
      reqboard prd sync <new.md|-> [--json]
      reqboard prd show [<anchor>...] [--unmapped] [--json]
      reqboard prd search <keyword> [--include-ignored] [--json]
      reqboard prd ignore <anchor> [<anchor2>...] [--undo] [--json]
说明: 支持从文件或 stdin（-）导入/增量同步 Markdown；prd ignore 同时支持主 PRD 与补充来源段落，忽略后不计入 Unmapped 且自动在 search/claim/review-pack 中过滤。
`
	case "review-pack":
		return `用法: reqboard review-pack <node-id> [--out <file>] [--json]
只读打包指定节点的描述、上游依赖、主 PRD 与补充来源原文、外部拍板摘录、Mock 债、未闭环批注，以及每个绑定符号相对 base 的真实 git diff hunks，供 Review 使用。
参数:
  --out <file>  将不含 reqboard 命令的纯只读业务审查包原子写入指定文件，stdout 仅输出紧凑回执（含 brief_file）；
                推荐审查协调者派发不感知 ReqBoard 的只读子代理时使用。
`
	case "source":
		return sourceUsage()
	case "version":
		return `用法: reqboard version [--json]
输出当前 CLI 版本。
`
	}
	return strings.TrimSpace(usage()) + "\n"
}
