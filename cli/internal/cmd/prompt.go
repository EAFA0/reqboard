package cmd

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"reqboard/internal/model"
)

// PromptAction is one built-in reusable prompt template exposed by the CLI and
// consumed by agents and external orchestration tools.
type PromptAction struct {
	ID       string `json:"id"`
	Label    string `json:"label"`
	Desc     string `json:"desc"`
	Scope    string `json:"scope"` // workspace | node
	Mode     string `json:"mode"`  // write | check
	template string
}

var builtinPromptActions = []PromptAction{
	{
		ID:       "plan_dag",
		Label:    "规划 / 校准 DAG",
		Desc:     "调研代码与需求文档，拆分功能节点、识别多路径约束建议并校验覆盖率",
		Scope:    "workspace",
		Mode:     "write",
		template: "用 ReqBoard 按可独立验收的功能拆 DAG，逐节点锚定主 PRD 或补充来源。description 只写关联 PRD/来源的纯业务功能总结，不写技术方案、接口/字段清单或过程记事。按代码契约标依赖，用 constraint 记录技术剪枝。核查覆盖和归因，列出未决范围。",
	},
	{
		ID:       "push_goal",
		Label:    "推进完整任务",
		Desc:     "调度者独占控制面，两步聚合循环并发推进直至全部完成或停机汇报",
		Scope:    "workspace",
		Mode:     "write",
		template: "调度 ReqBoard：循环 `reqboard dispatch --prepare-dir <临时目录> --compact --json`，只传简报路径给实现或审查子代理；复验后以 `reqboard settle --batch -` 回收绑定、证据与结论。修复用 review.pass+auto_done，失败记 fail。无活跃任务且 QUIESCENT 时核验全仓并汇报。",
	},
	{
		ID:       "review_simplify",
		Label:    "代码审查与精简",
		Desc:     "并发只读审查多仓改动与 stale 节点分流，核查需求、约束、Orphan 与 Mock 债",
		Scope:    "workspace",
		Mode:     "check",
		template: "用 `reqboard status --compact --json` 选节点，发 `reqboard review-pack <id> --out <file>` 给只读审查者。核对来源、约束及改动必要性；缺陷写 review 批注，复核一致就清 stale。",
	},
	{
		ID:       "verify_delivery",
		Label:    "收尾审计与提测核验",
		Desc:     "清理死绑定与漏绑、核对验收标准与全仓门禁，输出提测清单",
		Scope:    "workspace",
		Mode:     "check",
		template: "运行 `reqboard check --all --json`，处理死绑定、漏绑和禁改路径。复验需求覆盖、关键场景与 Mock 清理，交付结果、证据及剩余问题。",
	},
	{
		ID:       "node_work",
		Label:    "推进选中节点",
		Desc:     "领取该节点并完成实现、包内单测、符号绑定与门禁完结",
		Scope:    "node",
		Mode:     "write",
		template: "领取 `reqboard claim {nodeId}`。按需求和剪枝约束实现、验证、绑定生产符号，通过门禁后 `reqboard done {nodeId}`，附证据。当前进展/阻塞写 summary，实测留痕写 evidence，不要把技术方案或进展写进 description。",
	},
	{
		ID:       "node_fix",
		Label:    "按批注修复节点",
		Desc:     "读取该节点未解决的 Review 批注与绑定符号并逐条修复",
		Scope:    "node",
		Mode:     "write",
		template: "领取 `reqboard claim {nodeId}`，按批注修复、验证并更新绑定。复核通过后 `reqboard node review {nodeId} --pass` 并 `reqboard done {nodeId}`。",
	},
}

func findPromptAction(id string) (PromptAction, bool) {
	for _, p := range builtinPromptActions {
		if p.ID == id {
			return p, true
		}
	}
	return PromptAction{}, false
}

// renderPromptTemplate loads any workspace override from .reqboard/prompts/<id>.md
// (falling back to the built-in template) and substitutes {nodeId}, {nodeTitle}, {root}.
func renderPromptTemplate(root string, dag *model.DAG, actionID, nodeID string) (PromptAction, string, bool, *Error) {
	meta, ok := findPromptAction(actionID)
	if !ok {
		return PromptAction{}, "", false, fail("unknown prompt action %q (run `reqboard prompt list`)", actionID)
	}
	if meta.Scope == "node" && strings.TrimSpace(nodeID) == "" {
		return PromptAction{}, "", false, fail("prompt action %q requires --node <node-id>", actionID)
	}
	nodeTitle := ""
	if nodeID != "" && dag != nil {
		n, err := findNodeOrFail(dag, nodeID)
		if err != nil {
			return PromptAction{}, "", false, err
		}
		nodeID, nodeTitle = n.ID, n.Title
	}
	tpl := meta.template
	overridden := false
	if root != "" {
		overridePath := filepath.Join(root, ".reqboard", "prompts", actionID+".md")
		if raw, err := os.ReadFile(overridePath); err == nil {
			if s := strings.TrimSpace(string(raw)); s != "" {
				tpl = s
				overridden = true
			}
		}
	}
	singleLine := strings.Join(strings.Fields(tpl), " ")
	rendered := strings.NewReplacer(
		"{nodeId}", nodeID,
		"{nodeTitle}", nodeTitle,
		"{root}", root,
	).Replace(singleLine)
	return meta, rendered, overridden, nil
}

func runPrompt(a *Args, rest []string) *Error {
	pos := a.Pos()
	sub := "list"
	if len(pos) > 0 {
		sub = pos[0]
	}
	switch sub {
	case "list", "ls":
		scope := strings.TrimSpace(a.Str("scope"))
		items := []PromptAction{}
		for _, p := range builtinPromptActions {
			if scope != "" && p.Scope != scope {
				continue
			}
			items = append(items, p)
		}
		var sb strings.Builder
		sb.WriteString(fmt.Sprintf("[REQBOARD PROMPTS] %d 个内置高频 Prompt 模板（可在 .reqboard/prompts/<id>.md 覆写）\n", len(items)))
		for _, p := range items {
			sb.WriteString(fmt.Sprintf("  - %-16s [%s | %s] %s — %s\n", p.ID, p.Scope, p.Mode, p.Label, p.Desc))
		}
		sb.WriteString("  使用: `reqboard prompt render <id> [--node <node-id>]`\n")
		emitWithoutWorkspace(a, sb.String(), map[string]interface{}{"ok": true, "count": len(items), "prompts": items})
		return nil

	case "render", "show", "get":
		if len(pos) < 2 {
			return fail("usage: reqboard prompt render <action-id> [--node <node-id>] [--json]")
		}
		actionID := pos[1]
		nodeID := strings.TrimSpace(a.Str("node"))
		if nodeID == "" && len(pos) >= 3 {
			nodeID = pos[2]
		}
		var root string
		var dag *model.DAG
		if ctx, ce := NewCtx(a); ce == nil {
			root = ctx.Root
			if nodeID != "" {
				var err error
				dag, err = ctx.Store.LoadDAG()
				if err != nil {
					return fail("%v", err)
				}
			}
		} else if a.Has("root") {
			return ce
		}
		meta, rendered, overridden, rerr := renderPromptTemplate(root, dag, actionID, nodeID)
		if rerr != nil {
			return rerr
		}
		emitWithoutWorkspace(a, rendered+"\n", map[string]interface{}{
			"ok":         true,
			"id":         meta.ID,
			"label":      meta.Label,
			"scope":      meta.Scope,
			"mode":       meta.Mode,
			"node_id":    nodeID,
			"overridden": overridden,
			"prompt":     rendered,
		})
		return nil
	}
	return &Error{
		Code: 2,
		Msg:  "unknown prompt subcommand " + sub,
		Text: "用法: reqboard prompt list [--scope workspace|node] [--json] | prompt render <action-id> [--node <node-id>] [--json]",
	}
}

func emitWithoutWorkspace(a *Args, text string, data interface{}) {
	c := &Ctx{JSON: a.Bool("json"), Out: a.out}
	c.Emit(text, data)
}
