# ReqBoard 多仓 Demo 沙箱

`./setup.sh` 会从 `fixtures/` 重建两个真实 git 仓库（`issue_api`、`issue_service`，均含 `master` 与 `feature/issue-visibility` 分支），并生成带真实 diff 的 `.reqboard/`。

```bash
./setup.sh
cd demo
reqboard status
reqboard source list
reqboard claim rb-vis          # 主 PRD + 补充依据 + 拍板 ref 的完整注入
reqboard check --all
reqboard todo list
reqboard dispatch --max-parallel 6
reqboard done rb-precheck      # 观察 4 道完结门禁拦截
reqboard done <todo-id>        # 前置 TODO 直接 Done，解锁 rb-vis / rb-query
```

也可以直接查看只读状态快照：`reqboard status --json`。

## 预置场景

| 场景 | 位置 |
| :--- | :--- |
| 自然拓扑多层级 DAG | `.reqboard/dag.json` |
| 一等前置 TODO（1→2 阻塞） | `DDL: issues add priority_level` → `rb-vis` / `rb-query` |
| 补充来源（独立锚点命名空间） | `meeting-review` → `.reqboard/sources/meeting-review.md`，`meeting-review:1-3` 挂到 `rb-vis` |
| 节点级拍板 `ref` | `rb-vis` 的 `rf-01`（decision + 示例链接 + 原话摘录） |
| `out_of_scope` 红线 | `rb-archive`（批量归档/永久删除） |
| `proposed` 待批节点 | `rb-attachment`（附件预览校验） |
| 橙色虚线 `mocked` 边 + 备注 | `rb-auth -> rb-precheck`：“因 AuthService 接口方案未确认，这条链路先 mock” |
| 已实现且精确 AST 绑定 | `rb-vis / rb-create / rb-precheck` |
| 故意 `Orphan Diff` | `issue_api/pkg/cache/issue_cache.go :: NewIssueCache` |
| `deprecated` 节点 `To-Delete` 残骸 | `issue_api/service/visibility.go :: LegacyVisibilityScope` |
| 未覆盖 `Unmapped PRD` | PRD `## 6 邮件抄送` |
| 生成代码忽略 | `issue_api/handler/issue_query_mock.go`（`**/*_mock.go`） |

`done rb-precheck` 会同时命中：上游 `rb-auth`（external）未 done、`mocked` 入边、`stale` 入边。
