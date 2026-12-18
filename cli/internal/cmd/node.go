package cmd

import (
	"fmt"
	"strconv"
	"strings"

	"reqboard/internal/model"
	"reqboard/internal/prd"
	"reqboard/internal/sched"
)

func runNode(a *Args, rest []string) *Error {
	pos := a.Pos()
	if len(pos) == 0 {
		return &Error{Code: 2, Msg: "usage: reqboard node list|show|add|update|clear-stale|deprecate|delete|merge|approve|reject|review|fail ..."}
	}
	switch pos[0] {
	case "list", "ls":
		return nodeList(a)
	case "show", "get":
		if len(pos) < 2 {
			return fail("usage: reqboard node show <id> [<id2>...] [--json]")
		}
		return nodeShow(a, normalizeNodeIDs(pos[1:]))
	case "add":
		return nodeAdd(a, pos[1:])
	case "update":
		if len(pos) < 2 {
			return fail("usage: reqboard node update <id> [flags]")
		}
		return nodeUpdate(a, pos[1])
	case "clear-stale":
		return nodeClearStale(a, normalizeNodeIDs(pos[1:]))
	case "deprecate":
		if len(pos) < 2 {
			return fail("usage: reqboard node deprecate <id> [--reason ...]")
		}
		return nodeDeprecate(a, pos[1])
	case "delete", "rm":
		if len(pos) < 2 {
			return fail("usage: reqboard node delete <id> [--force]")
		}
		return nodeDelete(a, pos[1])
	case "merge":
		if len(pos) < 2 {
			return fail("usage: reqboard node merge <from1> [<from2>...] --into <target-id> [--title \"...\"] [--description \"...\"] [--json]")
		}
		return nodeMerge(a, pos[1:])
	case "approve":
		if len(pos) < 2 {
			return fail("usage: reqboard node approve <id>")
		}
		return nodeApprove(a, pos[1])
	case "reject":
		if len(pos) < 2 {
			return fail("usage: reqboard node reject <id> [--reason ...]")
		}
		return nodeReject(a, pos[1])
	case "review":
		if len(pos) < 2 {
			return fail("usage: reqboard node review <id> --pass | --request-changes --note ... | --resolve <rv-id,...> | --move <rv-id,...> --to <node_id>")
		}
		return nodeReview(a, pos[1])
	case "fail":
		if len(pos) < 2 {
			return fail("usage: reqboard node fail <id> --error <msg>")
		}
		return nodeFail(a, pos[1])
	}
	return &Error{Code: 2, Msg: "unknown node subcommand " + pos[0]}
}

func nodeAdd(a *Args, rest []string) *Error {
	ctx, e := NewCtx(a)
	if e != nil {
		return e
	}
	title := strings.TrimSpace(a.Str("title"))
	if title == "" {
		return fail("--title is required")
	}
	if err := checkNonHumanText(ctx.Actor, model.ValidateTitle(title), model.ValidateDescription(a.Str("description"))); err != nil {
		return err
	}
	scope := a.Str("scope")
	if scope == "" {
		scope = model.ScopeMine
	}
	if !model.ValidScope(scope) {
		return fail("invalid --scope %q (mine|collaborator|external|todo|out_of_scope)", scope)
	}
	status := a.Str("status")
	if status == "" {
		status = model.StatusPending
	}
	if !model.ValidStatus(status) {
		return fail("invalid --status %q", status)
	}
	if status == model.StatusDone {
		return fail("不能直接用 node add 创建 done 节点；请走 `reqboard done <id>` 硬门禁")
	}
	return ctx.WithLock(func() *Error {
		dag, derr := ctx.Store.LoadDAG()
		if derr != nil {
			return fail("%v", derr)
		}
		refs := normalizeAnchorList(a.Strs("prd-ref"))
		if err := validateRefs(ctx, dag, refs, a.Bool("allow-unknown-refs")); err != nil {
			return err
		}
		id := a.Str("id")
		used := dag.NodeIDSet()
		if id == "" {
			id = model.NewID("rb", used, title, model.Now())
		} else if used[id] {
			return fail("node id %q already exists", id)
		}
		pos := model.Position{X: 100, Y: 100}
		if a.Has("x") || a.Has("y") {
			pos.X = floatArg(a, "x", 100)
			pos.Y = floatArg(a, "y", 100)
		} else if len(dag.Nodes) > 0 {
			maxX := 0.0
			for _, n := range dag.Nodes {
				if n.Position.X > maxX {
					maxX = n.Position.X
				}
			}
			pos = model.Position{X: maxX + 300, Y: 100}
		}
		n := &model.Node{
			ID: id, Title: title, Description: a.Str("description"),
			Scope: scope, Status: status,
			PRDRefs:     dedupStrings(refs),
			Tags:        dedupStrings(a.Strs("tag")),
			SelfMocks:   []model.SelfMock{},
			ReviewNotes: []model.ReviewNote{},
			SessionID:   a.Str("session"),
			Position:    pos,
			UpdatedAt:   model.Now(),
		}
		if ctx.Actor == "human" {
			n.HumanVersion = 1
		}
		dag.AddNode(n)
		if err := ctx.SaveDAG(dag, "node.add", id, title); err != nil {
			return err
		}
		var sb strings.Builder
		sb.WriteString(fmt.Sprintf("[REQBOARD NODE ADD] %s  %s\n", id, title))
		sb.WriteString(fmt.Sprintf("  scope=%s status=%s prd_refs=%s\n", scope, status, strings.Join(n.PRDRefs, ",")))
		sb.WriteString("  下一步: `reqboard claim " + id + "` 获取 PRD 原文与门禁规则后再改代码。\n")
		ctx.Emit(sb.String(), map[string]interface{}{"ok": true, "node": n})
		return nil
	})
}

func nodeUpdate(a *Args, id string) *Error {
	ctx, e := NewCtx(a)
	if e != nil {
		return e
	}
	return ctx.WithLock(func() *Error {
		dag, derr := ctx.Store.LoadDAG()
		if derr != nil {
			return fail("%v", derr)
		}
		n, ne := findNodeOrFail(dag, id)
		if ne != nil {
			return ne
		}
		var changed []string
		var textChecks []error
		if a.Has("title") {
			t := strings.TrimSpace(a.Str("title"))
			if t == "" {
				return fail("--title cannot be empty")
			}
			textChecks = append(textChecks, model.ValidateTitle(t))
			n.Title = t
			changed = append(changed, "title")
		}
		if a.Has("description") {
			desc := a.Str("description")
			if e := checkDescriptionLifecycle(ctx.Actor, n, desc, a.Bool("redefine")); e != nil {
				return e
			}
			textChecks = append(textChecks, model.ValidateDescription(desc))
			n.Description = desc
			changed = append(changed, "description")
		}
		if a.Has("summary") {
			summary := strings.TrimSpace(a.Str("summary"))
			textChecks = append(textChecks, model.ValidateSummary(summary))
			n.Summary = summary
			changed = append(changed, "summary")
		}
		if err := checkNonHumanText(ctx.Actor, textChecks...); err != nil {
			return err
		}
		scopeSet := a.Has("scope")
		newScope := n.Scope
		if scopeSet {
			newScope = a.Str("scope")
			if !model.ValidScope(newScope) {
				return fail("invalid --scope %q", newScope)
			}
		}
		statusSet := a.Has("status")
		newStatus := n.Status
		if statusSet {
			newStatus = a.Str("status")
			if !model.ValidStatus(newStatus) {
				return fail("invalid --status %q", newStatus)
			}
			if newStatus == model.StatusDeprecated {
				return fail("请使用 `reqboard node deprecate <id>`，以便保留历史 bindings 做残骸检测")
			}
		}
		effectiveHold := n.Hold
		if a.Has("hold") {
			effectiveHold = parseBool(a.Str("hold"), true)
		}
		var bindings *model.Bindings
		if n.Scope == model.ScopeMine && model.IsPrerequisiteScope(newScope) {
			var berr error
			bindings, berr = ctx.Store.LoadBindings()
			if berr != nil {
				return fail("%v", berr)
			}
		}
		if err := validateNodeUpdateGuards(n, bindings, newScope, scopeSet, newStatus, statusSet, effectiveHold, ""); err != nil {
			return err
		}
		if scopeSet {
			n.Scope = newScope
			changed = append(changed, "scope")
		}
		if statusSet {
			if newStatus == model.StatusDone {
				n.Status = model.StatusDone
				n.ClearStale()
				changed = append(changed, "status=done")
			} else {
				n.Status = newStatus
				changed = append(changed, "status")
			}
		}
		if a.Has("hold") {
			n.Hold = parseBool(a.Str("hold"), true)
			changed = append(changed, fmt.Sprintf("hold=%v", n.Hold))
		}
		if a.Has("stale") {
			want := parseBool(a.Str("stale"), true)
			if want {
				n.SetStale(a.Str("reason"))
			} else {
				n.ClearStale()
			}
			changed = append(changed, fmt.Sprintf("stale=%v", want))
		}
		if a.Has("tag") && (a.Has("add-tag") || a.Has("rm-tag")) {
			return fail("--tag 与 --add-tag/--rm-tag 不能混用")
		}
		if a.Has("tag") {
			n.Tags = dedupStrings(a.Strs("tag"))
			changed = append(changed, "tags")
		} else if a.Has("add-tag") || a.Has("rm-tag") {
			n.Tags = applyIncrementalList(n.Tags, a.Strs("add-tag"), a.Strs("rm-tag"))
			changed = append(changed, "tags")
		}
		if a.Has("prd-ref") && (a.Has("add-prd-ref") || a.Has("rm-prd-ref")) {
			return fail("--prd-ref 与 --add-prd-ref/--rm-prd-ref 不能混用")
		}
		if a.Has("prd-ref") {
			refs := normalizeAnchorList(a.Strs("prd-ref"))
			if err := validateRefs(ctx, dag, refs, a.Bool("allow-unknown-refs")); err != nil {
				return err
			}
			n.PRDRefs = refs
			changed = append(changed, "prd_refs")
		} else if a.Has("add-prd-ref") || a.Has("rm-prd-ref") {
			adds := normalizeAnchorList(a.Strs("add-prd-ref"))
			if len(adds) > 0 {
				if err := validateRefs(ctx, dag, adds, a.Bool("allow-unknown-refs")); err != nil {
					return err
				}
			}
			rms := normalizeAnchorList(a.Strs("rm-prd-ref"))
			n.PRDRefs = applyIncrementalList(n.PRDRefs, adds, rms)
			changed = append(changed, "prd_refs")
		}
		if a.Has("x") || a.Has("y") {
			n.Position.X = floatArg(a, "x", n.Position.X)
			n.Position.Y = floatArg(a, "y", n.Position.Y)
			changed = append(changed, "position")
		}
		if a.Has("session") {
			n.SessionID = a.Str("session")
			changed = append(changed, "session")
		}
		if a.Bool("reset-attempts") {
			n.Attempts = 0
			n.LastError = ""
			changed = append(changed, "attempts=0")
		}
		external := isExternalScope(n.Scope)
		prereq := model.IsPrerequisiteScope(n.Scope)
		unmock := a.Bool("unmock-downstream")
		if unmock && !prereq {
			return fail("--unmock-downstream 仅适用于 external/collaborator/todo 节点")
		}
		mocked := mockedOutEdges(dag, id)
		var switched, stale []string
		if unmock {
			if n.Status != model.StatusDone {
				return fail("--unmock-downstream 需要先把前置依赖标记 done")
			}
			switched, stale = applyUnmockDownstream(dag, n, ctx.Actor)
			changed = append(changed, fmt.Sprintf("unmock_downstream=%d", len(switched)))
		}
		if len(changed) == 0 {
			return fail("no update flags provided")
		}
		var unlocked []string
		if prereq && n.Status == model.StatusDone {
			for _, ed := range dag.OutEdges(id) {
				if !model.BlockingEdge(ed.Kind) {
					continue
				}
				target := dag.Node(ed.To)
				if target == nil || target.Status == model.StatusDone || target.Status == model.StatusDeprecated {
					continue
				}
				if allUpstreamDone(dag, ed.To) {
					unlocked = append(unlocked, ed.To)
				}
			}
		}
		if n.Status != model.StatusInProgress && !a.Has("session") {
			n.SessionID = ""
		}
		n.UpdatedAt = model.Now()
		if ctx.Actor == "human" {
			n.HumanVersion++
		}
		if err := ctx.SaveDAG(dag, "node.update", id, strings.Join(changed, ", ")); err != nil {
			return err
		}
		if n.Status != model.StatusInProgress {
			releaseNodeLeases(ctx, id, "node.update")
		}
		if len(switched) > 0 {
			_ = ctx.Store.AppendEvent(ctx.event("external.unmock_downstream", id,
				fmt.Sprintf("edges=%s stale=%s", strings.Join(switched, ","), strings.Join(stale, ","))))
		}
		var sb strings.Builder
		sb.WriteString(fmt.Sprintf("[REQBOARD NODE UPDATE] %s %s\n  已更新: %s\n", id, n.Title, strings.Join(changed, ", ")))
		if prereq && n.Status == model.StatusDone && (a.Has("status") || unmock) {
			if unmock {
				writeUnmockResult(&sb, switched, stale)
			} else {
				writeMockedEdgeHint(&sb, id, mocked)
			}
		}
		if len(unlocked) > 0 {
			sb.WriteString("  解锁下游: " + strings.Join(unlocked, ", ") + "\n")
		}
		ctx.Emit(sb.String(), map[string]interface{}{
			"ok": true, "node": n, "changed": changed, "external": external,
			"todo": n.Scope == model.ScopeTodo, "prerequisite": prereq, "unlocked": unlocked,
			"mocked_edges": mocked, "unmocked_edges": switched, "stale_nodes": stale,
		})
		return nil
	})
}

// descriptionLockedStatuses lists post-planning states where a non-human
// rewrite of the stable business contract must be explicit (--redefine).
var descriptionLockedStatuses = map[string]bool{
	model.StatusImplemented:      true,
	model.StatusMocked:           true,
	model.StatusReviewed:         true,
	model.StatusChangesRequested: true,
	model.StatusDone:             true,
}

// checkDescriptionLifecycle blocks silent description rewrites once a node has
// left planning. Description is the stable business contract; progress and
// evidence belong in summary/evidence.
func checkDescriptionLifecycle(actor string, n *model.Node, desc string, redefine bool) *Error {
	if actor == "human" || redefine || n.Description == "" {
		return nil
	}
	if strings.TrimSpace(desc) == strings.TrimSpace(n.Description) {
		return nil
	}
	if !descriptionLockedStatuses[n.Status] {
		return nil
	}
	return &Error{
		Code: 1,
		Msg:  "description is locked after planning",
		Text: fmt.Sprintf("[REQBOARD BLOCKED] 节点 %s 已进入 %s 阶段，description 仅用于稳定功能定义，默认禁止静默改写。\n  -> 更新当前进展/阻塞请用 `reqboard node update %s --summary \"...\"`；\n  -> 实测证据请写 evidence；\n  -> 确需调整需求范围或重洗文案，请显式加 `--redefine`。\n", n.ID, n.Status, n.ID),
	}
}

func nodeDeprecate(a *Args, id string) *Error {
	ctx, e := NewCtx(a)
	if e != nil {
		return e
	}
	return ctx.WithLock(func() *Error {
		dag, derr := ctx.Store.LoadDAG()
		if derr != nil {
			return fail("%v", derr)
		}
		n, ne := findNodeOrFail(dag, id)
		if ne != nil {
			return ne
		}
		n.Status = model.StatusDeprecated
		n.UpdatedAt = model.Now()
		reason := a.Str("reason")
		bindings, _ := ctx.Store.LoadBindings()
		if bindings != nil {
			bindings.RemoveLeases(id)
			if err := ctx.SaveBindings(bindings, "node.deprecate", id, reason); err != nil {
				return err
			}
		}
		if err := ctx.SaveDAG(dag, "node.deprecate", id, reason); err != nil {
			return err
		}
		kept := 0
		if bindings != nil {
			kept = len(bindings.BindingsForNode(id))
		}
		var sb strings.Builder
		sb.WriteString(fmt.Sprintf("[REQBOARD NODE DEPRECATE] %s %s\n", id, n.Title))
		sb.WriteString(fmt.Sprintf("  已设为 deprecated；保留历史 bindings %d 条用于 To-Delete 残骸检测（不静默清空）。\n", kept))
		sb.WriteString("  -> 清理残留代码后 `reqboard check --all` 会自动消红；代码已删净可 `reqboard unbind <binding-id>`。\n")
		if reason != "" {
			sb.WriteString("  原因: " + reason + "\n")
		}
		ctx.Emit(sb.String(), map[string]interface{}{"ok": true, "node_id": id, "status": n.Status, "kept_bindings": kept})
		return nil
	})
}

// nodeDelete removes a mis-created node for real. A node with bindings is
// refused unless --force is passed, so accidental deletion of code ownership
// stays recoverable via `node deprecate` (To-Delete debris tracking).
func nodeDelete(a *Args, id string) *Error {
	force := a.Bool("force")
	ctx, e := NewCtx(a)
	if e != nil {
		return e
	}
	return ctx.WithLock(func() *Error {
		dag, derr := ctx.Store.LoadDAG()
		if derr != nil {
			return fail("%v", derr)
		}
		n, ne := findNodeOrFail(dag, id)
		if ne != nil {
			return ne
		}
		bindings, berr := ctx.Store.LoadBindings()
		if berr != nil {
			return fail("%v", berr)
		}
		owned := bindings.BindingsForNode(id)
		if len(owned) > 0 && !force {
			var refs []string
			for _, b := range owned {
				refs = append(refs, fmt.Sprintf("%s(%s:%s::%s)", b.ID, b.Repo, b.File, b.Symbol))
			}
			return &Error{
				Code: 1, Msg: "node still has bindings",
				Text: fmt.Sprintf("[REQBOARD BLOCKED] 节点 %s 仍有 %d 条 bindings：%s\n  -> 若只是需求砍掉/方案推翻，请用 `reqboard node deprecate %s --reason \"...\"` 保留 To-Delete 残骸追踪；\n  -> 若确认是误建节点，加 `--force` 连同 bindings 与关联边一并删除。\n",
					id, len(owned), strings.Join(refs, ", "), id),
			}
		}
		removedBindings := 0
		if len(owned) > 0 || bindings.LeaseFor(id) != nil {
			var kept []model.Binding
			for _, b := range bindings.Bindings {
				if b.NodeID == id {
					removedBindings++
					continue
				}
				kept = append(kept, b)
			}
			bindings.Bindings = kept
			bindings.RemoveLeases(id)
			if err := ctx.SaveBindings(bindings, "node.delete.bindings", id, fmt.Sprintf("removed %d bindings", removedBindings)); err != nil {
				return err
			}
		}
		removedEdges := 0
		var keptEdges []*model.Edge
		for _, ed := range dag.Edges {
			if ed.From == id || ed.To == id {
				removedEdges++
				continue
			}
			keptEdges = append(keptEdges, ed)
		}
		dag.Edges = keptEdges
		var keptNodes []*model.Node
		for _, x := range dag.Nodes {
			if x.ID == id {
				continue
			}
			keptNodes = append(keptNodes, x)
		}
		dag.Nodes = keptNodes
		constraintsUpdated, constraintsRemoved := 0, 0
		if len(dag.Constraints) > 0 {
			keptConstraints := make([]model.Constraint, 0, len(dag.Constraints))
			for _, c := range dag.Constraints {
				if c.Scope != model.ConstraintPartial || len(c.Nodes) == 0 {
					keptConstraints = append(keptConstraints, c)
					continue
				}
				filtered := make([]string, 0, len(c.Nodes))
				removedHere := false
				for _, nid := range c.Nodes {
					if nid == id {
						removedHere = true
						continue
					}
					filtered = append(filtered, nid)
				}
				if !removedHere {
					keptConstraints = append(keptConstraints, c)
					continue
				}
				if len(filtered) == 0 && len(c.Tags) == 0 {
					constraintsRemoved++
					continue
				}
				c.Nodes = filtered
				c.UpdatedAt = model.Now()
				constraintsUpdated++
				keptConstraints = append(keptConstraints, c)
			}
			dag.Constraints = keptConstraints
		}
		detail := fmt.Sprintf("removed node, %d edges, %d bindings", removedEdges, removedBindings)
		if constraintsUpdated > 0 || constraintsRemoved > 0 {
			detail += fmt.Sprintf(", updated %d / removed %d partial constraints", constraintsUpdated, constraintsRemoved)
		}
		if err := ctx.SaveDAG(dag, "node.delete", id, detail); err != nil {
			return err
		}
		constraintNote := ""
		if constraintsUpdated > 0 || constraintsRemoved > 0 {
			constraintNote = fmt.Sprintf("，同步清理 %d 条局部约束引用（移除 %d 条空局部约束）", constraintsUpdated+constraintsRemoved, constraintsRemoved)
		}
		ctx.Emit(fmt.Sprintf("[REQBOARD NODE DELETE] %s %s\n  已删除节点、%d 条关联边、%d 条 bindings%s；可用 `reqboard undo` 一键还原。\n",
			id, n.Title, removedEdges, removedBindings, constraintNote),
			map[string]interface{}{
				"ok": true, "node_id": id, "title": n.Title,
				"removed_edges": removedEdges, "removed_bindings": removedBindings,
				"constraints_updated": constraintsUpdated, "constraints_removed": constraintsRemoved,
				"forced": force,
			})
		return nil
	})
}

func nodeClearStale(a *Args, ids []string) *Error {
	allClean := a.Bool("all-clean")
	if len(ids) == 0 && !allClean {
		return &Error{Code: 2, Msg: "usage: reqboard node clear-stale <id1> [<id2>...]  OR  reqboard node clear-stale --all-clean"}
	}
	ctx, e := NewCtx(a)
	if e != nil {
		return e
	}
	return ctx.WithLock(func() *Error {
		dag, derr := ctx.Store.LoadDAG()
		if derr != nil {
			return fail("%v", derr)
		}
		var targets []*model.Node
		if len(ids) > 0 {
			seen := map[string]bool{}
			for _, id := range ids {
				if seen[id] {
					continue
				}
				seen[id] = true
				n, ne := findNodeOrFail(dag, id)
				if ne != nil {
					return ne
				}
				targets = append(targets, n)
			}
		} else {
			for _, n := range dag.Nodes {
				if !n.Stale || n.Status == model.StatusDeprecated || n.Status == model.StatusChangesRequested || len(n.OpenNotes()) > 0 {
					continue
				}
				targets = append(targets, n)
			}
		}
		cleared := make([]string, 0, len(targets))
		skipped := make([]string, 0)
		for _, n := range targets {
			if !n.Stale {
				skipped = append(skipped, n.ID)
				continue
			}
			n.ClearStale()
			n.HumanVersion++
			n.UpdatedAt = model.Now()
			cleared = append(cleared, n.ID)
		}
		if len(cleared) > 0 {
			if err := ctx.SaveDAG(dag, "node.clear_stale", strings.Join(cleared, ","), fmt.Sprintf("cleared stale on %d node(s)", len(cleared))); err != nil {
				return err
			}
		}
		msg := fmt.Sprintf("[REQBOARD CLEAR STALE] 已放行 %d 个需重核节点：%s（可用 `reqboard undo` 一步还原）\n",
			len(cleared), strings.Join(cleared, ", "))
		if len(cleared) == 0 {
			msg = "[REQBOARD CLEAR STALE] 无可清除的需重核（stale）节点。\n"
		}
		ctx.Emit(msg, map[string]interface{}{
			"ok":      true,
			"cleared": cleared,
			"skipped": skipped,
			"count":   len(cleared),
		})
		return nil
	})
}

func nodeApprove(a *Args, id string) *Error {
	return transitionNode(a, id, model.StatusProposed, model.StatusPending, "node.approve", "批准")
}

func nodeReject(a *Args, id string) *Error {
	return transitionNode(a, id, model.StatusProposed, model.StatusDeprecated, "node.reject", "驳回")
}

func transitionNode(a *Args, id, from, to, action, verb string) *Error {
	ctx, e := NewCtx(a)
	if e != nil {
		return e
	}
	return ctx.WithLock(func() *Error {
		dag, derr := ctx.Store.LoadDAG()
		if derr != nil {
			return fail("%v", derr)
		}
		n, ne := findNodeOrFail(dag, id)
		if ne != nil {
			return ne
		}
		if n.Status != from {
			return fail("node %s is %s, only %s nodes can be %sd", id, n.Status, from, verb)
		}
		n.Status = to
		if n.Status != model.StatusInProgress && !a.Has("session") {
			n.SessionID = ""
		}
		n.UpdatedAt = model.Now()
		if ctx.Actor == "human" {
			n.HumanVersion++
		}
		detail := a.Str("reason")
		if err := ctx.SaveDAG(dag, action, id, detail); err != nil {
			return err
		}
		msg := fmt.Sprintf("[REQBOARD NODE %s] %s %s -> %s\n", strings.ToUpper(action[len("node."):]), id, n.Title, to)
		if to == model.StatusPending {
			msg += "  下一步: `reqboard claim " + id + "` 开始实施。\n"
		} else {
			msg += "  节点已保留在 DAG 中（deprecated），历史 bindings 不会被清理。\n"
		}
		ctx.Emit(msg, map[string]interface{}{"ok": true, "node_id": id, "status": to})
		return nil
	})
}

func nodeFail(a *Args, id string) *Error {
	msg := strings.TrimSpace(a.Str("error"))
	if msg == "" {
		return fail("--error is required")
	}
	ctx, e := NewCtx(a)
	if e != nil {
		return e
	}
	return ctx.WithLock(func() *Error {
		dag, derr := ctx.Store.LoadDAG()
		if derr != nil {
			return fail("%v", derr)
		}
		n, ne := findNodeOrFail(dag, id)
		if ne != nil {
			return ne
		}
		n.Attempts++
		n.LastError = msg
		if n.Status == model.StatusInProgress || n.Status == model.StatusMocked {
			n.Status = model.StatusPending
		}
		n.UpdatedAt = model.Now()
		if err := ctx.SaveDAG(dag, "node.fail", id, msg); err != nil {
			return err
		}
		releaseNodeLeases(ctx, id, "node.fail")
		var sb strings.Builder
		sb.WriteString(fmt.Sprintf("[REQBOARD NODE FAIL] %s attempts=%d\n", nodeDisplayLabel(n, id), n.Attempts))
		if n.Attempts >= sched.CircuitBreakerAttempts {
			sb.WriteString(fmt.Sprintf("  [CIRCUIT BREAKER] 已连续失败 >=%d 次，移出自动调度队列（解除熔断：`reqboard node update %s --reset-attempts`）。\n", sched.CircuitBreakerAttempts, id))
		}
		ctx.Emit(sb.String(), map[string]interface{}{"ok": true, "node_id": id, "attempts": n.Attempts, "circuit_broken": n.Attempts >= sched.CircuitBreakerAttempts})
		return nil
	})
}

func validateRefs(ctx *Ctx, dag *model.DAG, refs []string, allowUnknown bool) *Error {
	var cleaned []string
	for _, r := range refs {
		if strings.TrimSpace(r) != "" {
			cleaned = append(cleaned, r)
		}
	}
	if len(cleaned) == 0 || allowUnknown {
		return nil
	}
	anchors := map[string]bool{}
	mainDoc := loadPRDDoc(ctx)
	hasMain := false
	if mainDoc != nil {
		hasMain = true
		for a := range mainDoc.AnchorSet() {
			anchors[a] = true
		}
	}
	sources := loadSourceDocs(ctx, dag)
	for _, doc := range sources {
		for a := range doc.AnchorSet() {
			anchors[a] = true
		}
	}
	if !hasMain && len(sources) == 0 {
		return nil
	}
	for _, r := range cleaned {
		if anchors[r] {
			continue
		}
		prefix := prd.PrefixOf(r)
		hint := "左栏查看真实锚点，或先运行 `reqboard prd init/sync`"
		if prefix != "" && prefix != prd.DefaultPrefix {
			if dag.Source(prefix) == nil {
				hint = fmt.Sprintf("补充来源 %q 未登记；先运行 `reqboard source add ... --id %s` 或检查拼写", prefix, prefix)
			} else {
				hint = fmt.Sprintf("补充来源 %q 中不存在该锚点；先运行 `reqboard source sync %s <new.md>` 或左栏查看", prefix, prefix)
			}
		}
		return &Error{Code: 1, Msg: "unknown anchor " + r, Text: fmt.Sprintf("[REQBOARD BLOCKED] 锚点 %q 不存在。\n  -> %s；确需跳过校验加 --allow-unknown-refs。\n", r, hint)}
	}
	return nil
}

func normalizeAnchorList(in []string) []string {
	out := make([]string, 0, len(in))
	for _, r := range in {
		r = strings.TrimPrefix(strings.TrimSpace(r), "@")
		if r != "" {
			out = append(out, r)
		}
	}
	return dedupStrings(out)
}

func applyIncrementalList(cur, adds, rms []string) []string {
	rmSet := map[string]bool{}
	for _, x := range rms {
		x = strings.TrimSpace(x)
		if x != "" {
			rmSet[x] = true
		}
	}
	out := make([]string, 0, len(cur)+len(adds))
	for _, x := range cur {
		if !rmSet[x] {
			out = append(out, x)
		}
	}
	out = append(out, adds...)
	return dedupStrings(out)
}

func dedupStrings(in []string) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, s := range in {
		s = strings.TrimSpace(s)
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	return out
}

func parseBool(s string, def bool) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "true", "1", "yes", "on":
		return true
	case "false", "0", "no", "off":
		return false
	case "":
		return def
	}
	return def
}

func floatArg(a *Args, name string, def float64) float64 {
	s := a.Str(name)
	if s == "" {
		return def
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return def
	}
	return v
}

func checkNonHumanText(_ string, checks ...error) *Error {
	for _, err := range checks {
		if err != nil {
			return &Error{
				Code: 1,
				Msg:  err.Error(),
				Text: fmt.Sprintf("[REQBOARD BLOCKED] %s\n  -> 请保持标题与简介精炼（详细需求请放 PRD / 补充来源）。\n", err.Error()),
			}
		}
	}
	return nil
}
