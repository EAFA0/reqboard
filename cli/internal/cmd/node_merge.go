package cmd

import (
	"fmt"
	"path/filepath"
	"strings"

	"reqboard/internal/model"
)

type mergeResult struct {
	TargetID         string   `json:"target_id"`
	MergedIDs        []string `json:"merged_ids"`
	PRDRefsAdded     int      `json:"prd_refs_added"`
	RefsAdded        int      `json:"refs_added"`
	NotesMoved       int      `json:"notes_moved"`
	MocksAdded       int      `json:"mocks_added"`
	BindingsMoved    int      `json:"bindings_moved"`
	BindingsDeduped  int      `json:"bindings_deduped"`
	EdgesRedirected    int      `json:"edges_redirected"`
	SelfLoopsDropped   int      `json:"self_loops_dropped"`
	EdgesDeduped       int      `json:"edges_deduped"`
	ConstraintsUpdated int      `json:"constraints_updated,omitempty"`
	MarkedStale        bool     `json:"marked_stale,omitempty"`
}

func nodeMerge(a *Args, rawFrom []string) *Error {
	intoID := strings.TrimSpace(a.Str("into"))
	fromIDs := normalizeNodeIDs(rawFrom)
	if intoID == "" || len(fromIDs) == 0 {
		return fail("usage: reqboard node merge <from1> [<from2>...] --into <target-id> [--title \"...\"] [--description \"...\"] [--json]")
	}
	ctx, e := NewCtx(a)
	if e != nil {
		return e
	}
	var newTitle, newDesc *string
	if a.Has("title") {
		v := a.Str("title")
		newTitle = &v
	}
	if a.Has("description") {
		v := a.Str("description")
		newDesc = &v
	}
	return ctx.WithLock(func() *Error {
		dag, derr := ctx.Store.LoadDAG()
		if derr != nil {
			return fail("%v", derr)
		}
		bindings, berr := ctx.Store.LoadBindings()
		if berr != nil {
			return fail("%v", berr)
		}
		res, merr := applyNodeMerge(ctx, dag, bindings, fromIDs, intoID, newTitle, newDesc)
		if merr != nil {
			return merr
		}
		if _, err := dag.TopoSort(); err != nil {
			return &Error{Code: 1, Msg: "node merge would create a cycle", Text: fmt.Sprintf("[REQBOARD BLOCKED] 合并会产生 DAG 环路：%v\n  -> 请先调整中间节点依赖边后重试；DAG 未被修改。\n", err)}
		}
		detail := fmt.Sprintf("from=%s into=%s bindings=%d", strings.Join(res.MergedIDs, ","), res.TargetID, res.BindingsMoved)
		if err := ctx.SaveBindings(bindings, "node.merge.bindings", res.TargetID, detail); err != nil {
			return err
		}
		if err := ctx.SaveDAG(dag, "node.merge", res.TargetID, detail); err != nil {
			return err
		}
		var sb strings.Builder
		sb.WriteString(fmt.Sprintf("[REQBOARD NODE MERGE] 已将 %d 个节点合并入 %s：\n", len(res.MergedIDs), res.TargetID))
		sb.WriteString("  已并入并删除: " + strings.Join(res.MergedIDs, ", ") + "\n")
		sb.WriteString(fmt.Sprintf("  元数据合并: prd_refs +%d | refs +%d | review_notes +%d | self_mocks +%d\n",
			res.PRDRefsAdded, res.RefsAdded, res.NotesMoved, res.MocksAdded))
		sb.WriteString(fmt.Sprintf("  代码与边: bindings 迁移 %d（去重 %d）| 边重定向 %d（消自环 %d，去重 %d）\n",
			res.BindingsMoved, res.BindingsDeduped, res.EdgesRedirected, res.SelfLoopsDropped, res.EdgesDeduped))
		if res.MarkedStale {
			sb.WriteString("  提示: 迁入了未闭环批注，目标节点已自动标记 stale。\n")
		}
		sb.WriteString("  已原子保存（1 步快照）；一次 `reqboard undo` 即可同时回滚 dag.json 与 bindings.json。\n")
		ctx.Emit(sb.String(), map[string]interface{}{
			"ok": true, "merge": res, "target": dag.Node(res.TargetID),
			"nodes": len(dag.Nodes), "edges": len(dag.Edges),
		})
		return nil
	})
}

// applyNodeMerge losslessly absorbs fromIDs into intoID inside dag and bindings
// in memory. Callers are responsible for final TopoSort validation and saving.
func applyNodeMerge(ctx *Ctx, dag *model.DAG, bindings *model.Bindings, rawFrom []string, intoID string, newTitle, newDesc *string) (*mergeResult, *Error) {
	intoID = strings.TrimSpace(intoID)
	target, te := findNodeOrFail(dag, intoID)
	if te != nil {
		return nil, te
	}
	if target.Status == model.StatusDeprecated {
		return nil, fail("目标节点 %s 已 deprecated，不能作为合并目标", target.ID)
	}

	fromIDs := normalizeNodeIDs(rawFrom)
	if len(fromIDs) == 0 {
		return nil, fail("merge 至少需要指定 1 个源节点")
	}
	fromNodes := make([]*model.Node, 0, len(fromIDs))
	fromSet := map[string]bool{}
	for _, fid := range fromIDs {
		if fid == target.ID {
			return nil, fail("不能将节点 %s 合并到自身", fid)
		}
		fn, fe := findNodeOrFail(dag, fid)
		if fe != nil {
			return nil, fe
		}
		if fn.Scope != target.Scope {
			return nil, &Error{
				Code: 1,
				Msg:  fmt.Sprintf("cannot merge scope=%s (%s) into scope=%s (%s)", fn.Scope, fn.ID, target.Scope, target.ID),
				Text: fmt.Sprintf("[REQBOARD BLOCKED] 禁止跨 scope 合并：%s (scope=%s) -> %s (scope=%s)\n  -> 仅允许同 scope 节点合并（禁止把红线 out_of_scope / external / todo 混并进 mine）。\n",
					fn.ID, fn.Scope, target.ID, target.Scope),
			}
		}
		if target.Status == model.StatusDone && fn.Status != model.StatusDone && fn.Status != model.StatusDeprecated {
			// Merging unfinished work into a done node reopens it via stale marker so gates re-verify cleanly.
			target.Status = model.StatusImplemented
			target.SetStale(fmt.Sprintf("并入未完结节点 %s，待复核后重新完结", fn.ID))
		}
		fromSet[fn.ID] = true
		fromNodes = append(fromNodes, fn)
	}

	if newTitle != nil {
		t := strings.TrimSpace(*newTitle)
		if t == "" {
			return nil, fail("合并后的 title 不能为空")
		}
		if err := checkNonHumanText(ctx.Actor, model.ValidateTitle(t)); err != nil {
			return nil, err
		}
		target.Title = t
	}
	if newDesc != nil {
		if err := checkNonHumanText(ctx.Actor, model.ValidateDescription(*newDesc)); err != nil {
			return nil, err
		}
		target.Description = *newDesc
	}

	res := &mergeResult{TargetID: target.ID, MergedIDs: fromIDs}

	// 1. Merge metadata losslessly (prd_refs, refs incl. human decisions, review_notes, self_mocks, tags, evidence, stale/hold).
	prdSet := map[string]bool{}
	for _, r := range target.PRDRefs {
		prdSet[r] = true
	}
	refIDSet := map[string]bool{}
	refContentSet := map[string]bool{}
	refContentKey := func(r model.ExternalRef) string {
		return r.Kind + "\x1f" + strings.TrimSpace(r.Title) + "\x1f" + strings.TrimSpace(r.URL) + "\x1f" + strings.TrimSpace(r.Quote)
	}
	for _, r := range target.Refs {
		refIDSet[r.ID] = true
		refContentSet[refContentKey(r)] = true
	}
	noteIDSet := map[string]bool{}
	for _, rn := range target.ReviewNotes {
		noteIDSet[rn.ID] = true
	}
	mockIDSet := map[string]bool{}
	mockByDesc := map[string]int{}
	for i, m := range target.SelfMocks {
		mockIDSet[m.ID] = true
		if d := strings.TrimSpace(m.Desc); d != "" {
			mockByDesc[d] = i
		}
	}
	tagSet := map[string]bool{}
	for _, tg := range target.Tags {
		tagSet[tg] = true
	}

	movedOpenNote := false
	for _, fn := range fromNodes {
		for _, pr := range fn.PRDRefs {
			if pr != "" && !prdSet[pr] {
				prdSet[pr] = true
				target.PRDRefs = append(target.PRDRefs, pr)
				res.PRDRefsAdded++
			}
		}
		for _, r := range fn.Refs {
			ck := refContentKey(r)
			if refContentSet[ck] {
				continue
			}
			refContentSet[ck] = true
			if r.ID == "" || refIDSet[r.ID] {
				r.ID = model.NewID("ref", refIDSet, target.ID, r.Title, model.Now())
			}
			refIDSet[r.ID] = true
			target.Refs = append(target.Refs, r)
			res.RefsAdded++
		}
		for _, rn := range fn.ReviewNotes {
			if rn.ID == "" || noteIDSet[rn.ID] {
				rn.ID = model.NewID("rv", noteIDSet, target.ID, rn.Comment, model.Now())
			}
			noteIDSet[rn.ID] = true
			if rn.Status == "open" {
				movedOpenNote = true
			}
			target.ReviewNotes = append(target.ReviewNotes, rn)
			res.NotesMoved++
		}
		for _, m := range fn.SelfMocks {
			desc := strings.TrimSpace(m.Desc)
			if desc != "" {
				if existingIdx, exists := mockByDesc[desc]; exists {
					// Preserve unresolved mock debt conservatively: a resolved mock
					// on target must never silently swallow an open mock from source.
					if target.SelfMocks[existingIdx].Resolved && !m.Resolved {
						target.SelfMocks[existingIdx].Resolved = false
						target.SelfMocks[existingIdx].ResolvedAt = ""
					}
					continue
				}
			}
			if m.ID == "" || mockIDSet[m.ID] {
				m.ID = model.NewID("mk", mockIDSet, target.ID, m.Desc, model.Now())
			}
			mockIDSet[m.ID] = true
			target.SelfMocks = append(target.SelfMocks, m)
			if desc != "" {
				mockByDesc[desc] = len(target.SelfMocks) - 1
			}
			res.MocksAdded++
		}
		for _, tg := range fn.Tags {
			if tg != "" && !tagSet[tg] {
				tagSet[tg] = true
				target.Tags = append(target.Tags, tg)
			}
		}
		for _, tid := range fn.Evidence.TraceIDs {
			target.Evidence.TraceIDs = appendUniqueStr(target.Evidence.TraceIDs, tid)
		}
		for _, tc := range fn.Evidence.TestCases {
			target.Evidence.TestCases = appendUniqueStr(target.Evidence.TestCases, tc)
		}
		for _, ex := range fn.Evidence.Extra {
			target.Evidence.Extra = appendUniqueStr(target.Evidence.Extra, ex)
		}
		if fn.Stale && !target.Stale {
			target.Stale = true
			if target.StaleReason == "" {
				target.StaleReason = fn.StaleReason
			}
		}
		if fn.Hold {
			target.Hold = true
		}
	}
	if movedOpenNote && (target.Status == model.StatusDone || target.Status == model.StatusReviewed || target.Status == model.StatusImplemented) {
		target.Stale = true
		if target.StaleReason == "" {
			target.StaleReason = "合并节点时迁入未闭环 Review 批注"
		}
		res.MarkedStale = true
	}

	// 2. Rewrite bindings directly onto target (preserving role/why/partial/bound_at, deduping exact duplicates).
	if bindings != nil {
		bKey := func(b model.Binding) string {
			return b.Repo + "\x1f" + filepath.ToSlash(b.File) + "\x1f" + b.Symbol + "\x1f" + b.Granularity + "\x1f" + b.AnchorHint
		}
		targetBKeys := map[string]bool{}
		for _, b := range bindings.Bindings {
			if b.NodeID == target.ID {
				targetBKeys[bKey(b)] = true
			}
		}
		kept := make([]model.Binding, 0, len(bindings.Bindings))
		for _, b := range bindings.Bindings {
			if !fromSet[b.NodeID] {
				kept = append(kept, b)
				continue
			}
			k := bKey(b)
			if targetBKeys[k] {
				res.BindingsDeduped++
				continue
			}
			targetBKeys[k] = true
			b.NodeID = target.ID
			kept = append(kept, b)
			res.BindingsMoved++
		}
		bindings.Bindings = kept
		for _, fid := range fromIDs {
			bindings.RemoveLeases(fid)
		}
	}

	// 2b. Redirect partial constraints referencing merged source node IDs onto target.
	if len(dag.Constraints) > 0 {
		for i := range dag.Constraints {
			c := &dag.Constraints[i]
			if len(c.Nodes) == 0 {
				continue
			}
			changed := false
			seen := map[string]bool{}
			nextNodes := make([]string, 0, len(c.Nodes))
			for _, nid := range c.Nodes {
				mapped := nid
				if fromSet[nid] {
					mapped = target.ID
					changed = true
				}
				if !seen[mapped] {
					seen[mapped] = true
					nextNodes = append(nextNodes, mapped)
				}
			}
			if changed {
				c.Nodes = nextNodes
				c.UpdatedAt = model.Now()
				res.ConstraintsUpdated++
			}
		}
	}

	// 3. Redirect external edges to target, dropping self-loops and deduplicating
	// parallel edges conservatively: unresolved mock/stale debt must never be
	// silently downgraded to `hard` during a merge.
	edgeRank := func(kind string) int {
		switch kind {
		case model.EdgeMocked:
			return 4
		case model.EdgeStale:
			return 3
		case model.EdgeHard:
			return 2
		default:
			return 1
		}
	}
	byPair := map[string]*model.Edge{}
	var newEdges []*model.Edge
	for _, ed := range dag.Edges {
		origFrom, origTo := ed.From, ed.To
		if fromSet[ed.From] {
			ed.From = target.ID
		}
		if fromSet[ed.To] {
			ed.To = target.ID
		}
		if ed.From == ed.To {
			res.SelfLoopsDropped++
			continue
		}
		if ed.From != origFrom || ed.To != origTo {
			res.EdgesRedirected++
		}
		pairKey := ed.From + "\x1f" + ed.To
		if existing, ok := byPair[pairKey]; ok {
			if edgeRank(ed.Kind) > edgeRank(existing.Kind) {
				existing.Kind = ed.Kind
			}
			if existing.Note == "" && ed.Note != "" {
				existing.Note = ed.Note
			}
			res.EdgesDeduped++
			continue
		}
		byPair[pairKey] = ed
		newEdges = append(newEdges, ed)
	}
	dag.Edges = newEdges

	// 4. Delete absorbed nodes cleanly.
	remaining := make([]*model.Node, 0, len(dag.Nodes)-len(fromSet))
	for _, n := range dag.Nodes {
		if !fromSet[n.ID] {
			remaining = append(remaining, n)
		}
	}
	dag.Nodes = remaining
	target.UpdatedAt = model.Now()
	if ctx.Actor == "human" {
		target.HumanVersion++
	}
	return res, nil
}
