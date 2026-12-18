package cmd

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"

	"reqboard/internal/model"
)

func runConstraint(a *Args, rest []string) *Error {
	pos := a.Pos()
	sub := "list"
	if len(pos) > 0 {
		sub = pos[0]
	}
	switch sub {
	case "list", "ls":
		return constraintList(a)
	case "add":
		return constraintAdd(a, pos[1:])
	case "update", "edit":
		if len(pos) < 2 {
			return fail("usage: reqboard constraint update <cs-id> [--rule \"...\"] [--avoid \"...\"] [--scope global|partial] [--node <id,...>] [--tag <t,...>] [--forbid <glob,...>]")
		}
		return constraintUpdate(a, pos[1])
	case "remove", "rm":
		if len(pos) < 2 {
			return fail("usage: reqboard constraint remove <cs-id>")
		}
		return constraintRemove(a, pos[1])
	case "set":
		return constraintSet(a, pos[1:])
	}
	return &Error{
		Code: 2,
		Msg:  "unknown constraint subcommand " + sub,
		Text: "用法: reqboard constraint list [--scope global|partial] [--node <id>] | add --rule \"...\" (--avoid \"...\" | --forbid <glob,...>) [--node <id,...>] [--tag <t,...>] | update <id> ... | remove <id> | set --json-file <file|->",
	}
}

func formatConstraintLine(c model.Constraint) string {
	var parts []string
	scopeTag := "全局"
	if c.Scope == model.ConstraintPartial {
		var targets []string
		if len(c.Nodes) > 0 {
			targets = append(targets, "节点:"+strings.Join(c.Nodes, ","))
		}
		if len(c.Tags) > 0 {
			targets = append(targets, "标签:"+strings.Join(c.Tags, ","))
		}
		scopeTag = "局部(" + strings.Join(targets, " | ") + ")"
	}
	parts = append(parts, fmt.Sprintf("[%s | %s] ✔ %s", c.ID, scopeTag, c.Rule))
	if c.Avoid != "" {
		parts = append(parts, "✘ 剪枝: "+c.Avoid)
	}
	if len(c.ForbidGlobs) > 0 {
		parts = append(parts, "⛔ 禁改: "+strings.Join(c.ForbidGlobs, ", "))
	}
	return strings.Join(parts, "  ")
}

func writeConstraintsSection(sb *strings.Builder, header string, items []model.Constraint) {
	if len(items) == 0 {
		return
	}
	sb.WriteString("\n" + header + "\n")
	for i, c := range items {
		sb.WriteString(fmt.Sprintf("  %d. [%s] ✔ %s\n", i+1, c.ID, c.Rule))
		if c.Avoid != "" {
			sb.WriteString("     ✘ 已剪枝路径（禁止探索/采用）: " + c.Avoid + "\n")
		}
		if len(c.ForbidGlobs) > 0 {
			sb.WriteString("     ⛔ 禁改路径（硬门禁拦截）: " + strings.Join(c.ForbidGlobs, ", ") + "\n")
		}
	}
}

func constraintList(a *Args) *Error {
	ctx, e := NewCtx(a)
	if e != nil {
		return e
	}
	dag, derr := ctx.Store.LoadDAG()
	if derr != nil {
		return fail("%v", derr)
	}
	scopeFilter := strings.TrimSpace(a.Str("scope"))
	nodeFilter := strings.TrimSpace(a.Str("node"))
	var targetNode *model.Node
	if nodeFilter != "" {
		targetNode = dag.Node(nodeFilter)
		if targetNode == nil {
			return fail("node not found: %s", nodeFilter)
		}
	}

	all := dag.EffectiveConstraints()
	filtered := make([]model.Constraint, 0, len(all))
	for _, c := range all {
		if scopeFilter != "" && c.Scope != scopeFilter {
			continue
		}
		if targetNode != nil && !c.AppliesTo(targetNode) {
			continue
		}
		filtered = append(filtered, c)
	}

	var sb strings.Builder
	globalN, partialN := 0, 0
	for _, c := range filtered {
		if c.Scope == model.ConstraintPartial {
			partialN++
		} else {
			globalN++
		}
	}
	sb.WriteString(fmt.Sprintf("[REQBOARD CONSTRAINTS] 共 %d/%d 条（全局 %d/%d · 局部 %d；仅用于多路径剪枝/禁改路径，业务拍板请用 ref add --kind decision）\n",
		len(filtered), model.MaxConstraints, globalN, model.MaxGlobalConstraints, partialN))
	if len(filtered) == 0 {
		sb.WriteString("  （暂无；执行 `reqboard constraint add --rule \"...\" --avoid \"...\" [--node <id>] [--forbid <glob>]` 维护）\n")
	}
	for _, c := range filtered {
		sb.WriteString("  - " + formatConstraintLine(c) + "\n")
	}
	ctx.Emit(sb.String(), map[string]interface{}{
		"ok": true, "count": len(filtered), "global_count": globalN, "max_global": model.MaxGlobalConstraints, "max": model.MaxConstraints, "constraints": filtered,
	})
	return nil
}

func splitCSVFlags(vals []string) []string {
	var out []string
	for _, v := range vals {
		for _, part := range strings.Split(v, ",") {
			if t := strings.TrimSpace(part); t != "" {
				out = append(out, t)
			}
		}
	}
	return out
}

func constraintAdd(a *Args, pos []string) *Error {
	ctx, e := NewCtx(a)
	if e != nil {
		return e
	}
	rule := strings.TrimSpace(a.Str("rule"))
	if rule == "" {
		rule = strings.TrimSpace(strings.Join(pos, " "))
	}
	if rule == "" {
		return fail("usage: reqboard constraint add --rule \"<选定路径>\" (--avoid \"<被剪枝路径>\" | --forbid <glob,...>) [--scope global|partial] [--node <id,...>] [--tag <t,...>]")
	}
	c := model.Constraint{
		Scope:       strings.TrimSpace(a.Str("scope")),
		Nodes:       splitCSVFlags(a.Strs("node")),
		Tags:        splitCSVFlags(a.Strs("tag")),
		Rule:        rule,
		Avoid:       strings.TrimSpace(a.Str("avoid")),
		ForbidGlobs: splitCSVFlags(a.Strs("forbid")),
	}
	return ctx.WithLock(func() *Error {
		dag, derr := ctx.Store.LoadDAG()
		if derr != nil {
			return fail("%v", derr)
		}
		for _, nid := range c.Nodes {
			if dag.Node(nid) == nil {
				return fail("node not found: %s", nid)
			}
		}
		existing := dag.EffectiveConstraints()
		combined := append(append([]model.Constraint{}, existing...), c)
		next, verr := model.NormalizeConstraints(combined)
		if verr != nil {
			return fail("%v", verr)
		}
		dag.Constraints = next
		added := next[len(next)-1]
		if err := ctx.SaveDAG(dag, "constraint.add", "", formatConstraintLine(added)); err != nil {
			return err
		}
		ctx.Emit(fmt.Sprintf("[REQBOARD CONSTRAINTS] 已新增约束：%s（共 %d/%d 条）\n", formatConstraintLine(added), len(next), model.MaxConstraints),
			map[string]interface{}{"ok": true, "constraint": added, "count": len(next), "constraints": next})
		return nil
	})
}

func constraintUpdate(a *Args, id string) *Error {
	ctx, e := NewCtx(a)
	if e != nil {
		return e
	}
	return ctx.WithLock(func() *Error {
		dag, derr := ctx.Store.LoadDAG()
		if derr != nil {
			return fail("%v", derr)
		}
		existing := dag.EffectiveConstraints()
		idx := -1
		for i := range existing {
			if existing[i].ID == id {
				idx = i
				break
			}
		}
		if idx < 0 {
			return fail("constraint not found: %s", id)
		}
		c := existing[idx]
		if a.Has("rule") {
			c.Rule = strings.TrimSpace(a.Str("rule"))
		}
		if a.Has("avoid") {
			c.Avoid = strings.TrimSpace(a.Str("avoid"))
		}
		if a.Has("scope") {
			c.Scope = strings.TrimSpace(a.Str("scope"))
		}
		if a.Has("node") {
			c.Nodes = splitCSVFlags(a.Strs("node"))
		}
		if a.Has("tag") {
			c.Tags = splitCSVFlags(a.Strs("tag"))
		}
		if a.Has("forbid") {
			c.ForbidGlobs = splitCSVFlags(a.Strs("forbid"))
		}
		for _, nid := range c.Nodes {
			if dag.Node(nid) == nil {
				return fail("node not found: %s", nid)
			}
		}
		c.UpdatedAt = model.Now()
		existing[idx] = c
		next, verr := model.NormalizeConstraints(existing)
		if verr != nil {
			return fail("%v", verr)
		}
		dag.Constraints = next
		if err := ctx.SaveDAG(dag, "constraint.update", "", formatConstraintLine(next[idx])); err != nil {
			return err
		}
		ctx.Emit(fmt.Sprintf("[REQBOARD CONSTRAINTS] 已更新约束：%s\n", formatConstraintLine(next[idx])),
			map[string]interface{}{"ok": true, "constraint": next[idx], "count": len(next), "constraints": next})
		return nil
	})
}

func constraintRemove(a *Args, id string) *Error {
	ctx, e := NewCtx(a)
	if e != nil {
		return e
	}
	return ctx.WithLock(func() *Error {
		dag, derr := ctx.Store.LoadDAG()
		if derr != nil {
			return fail("%v", derr)
		}
		existing := dag.EffectiveConstraints()
		idx := -1
		for i := range existing {
			if existing[i].ID == id {
				idx = i
				break
			}
		}
		if idx < 0 {
			return fail("constraint not found: %s", id)
		}
		removed := existing[idx]
		next := append(existing[:idx], existing[idx+1:]...)
		dag.Constraints = next
		if err := ctx.SaveDAG(dag, "constraint.remove", "", formatConstraintLine(removed)); err != nil {
			return err
		}
		ctx.Emit(fmt.Sprintf("[REQBOARD CONSTRAINTS] 已移除：%s（剩余 %d 条）\n", formatConstraintLine(removed), len(next)),
			map[string]interface{}{"ok": true, "removed": removed, "count": len(next), "constraints": next})
		return nil
	})
}

func constraintSet(a *Args, pos []string) *Error {
	ctx, e := NewCtx(a)
	if e != nil {
		return e
	}
	var items []model.Constraint
	if !a.Bool("clear") {
		src := strings.TrimSpace(a.Str("json-file"))
		if src == "" && len(pos) > 0 {
			src = pos[0]
		}
		var raw []byte
		var rerr error
		if src == "-" {
			raw, rerr = io.ReadAll(os.Stdin)
		} else if src != "" {
			raw, rerr = os.ReadFile(src)
		} else if inline := strings.TrimSpace(a.Str("json-data")); inline != "" {
			raw = []byte(inline)
		} else {
			return fail("usage: reqboard constraint set --json-file <file|->  (or --clear)")
		}
		if rerr != nil {
			return fail("read constraints JSON: %v", rerr)
		}
		if err := json.Unmarshal(raw, &items); err != nil {
			return fail("parse constraints JSON: %v", err)
		}
	}
	next, verr := model.NormalizeConstraints(items)
	if verr != nil {
		return fail("%v", verr)
	}
	return ctx.WithLock(func() *Error {
		dag, derr := ctx.Store.LoadDAG()
		if derr != nil {
			return fail("%v", derr)
		}
		for _, c := range next {
			for _, nid := range c.Nodes {
				if dag.Node(nid) == nil {
					return fail("constraint %s references unknown node: %s", c.ID, nid)
				}
			}
		}
		dag.Constraints = next
		if err := ctx.SaveDAG(dag, "constraint.set", "", fmt.Sprintf("count=%d", len(next))); err != nil {
			return err
		}
		ctx.Emit(fmt.Sprintf("[REQBOARD CONSTRAINTS] 已保存 %d 条约束\n", len(next)),
			map[string]interface{}{"ok": true, "count": len(next), "constraints": next})
		return nil
	})
}
