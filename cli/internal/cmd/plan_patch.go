package cmd

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"

	"reqboard/internal/model"
)

// planPatchSpec is the `reqboard plan patch` input schema. Every section is
// optional; a single invocation is applied atomically and persisted once.
type planPatchSpec struct {
	NodeAdd          []patchNodeAdd          `json:"node_add"`
	NodeMerge        []patchNodeMerge        `json:"node_merge"`
	NodeUpdate       []patchNodeUpdate       `json:"node_update"`
	EdgeAdd          []patchEdgeAdd          `json:"edge_add"`
	EdgeUpdate       []patchEdgeUpdate       `json:"edge_update"`
	EdgeRemove       []string                `json:"edge_remove"`
	RefAdd           []patchRefAdd           `json:"ref_add"`
	RefRemove        []patchRefRemove        `json:"ref_remove"`
	ReviewResolve    []patchReviewResolve    `json:"review_resolve"`
	ReviewMove       []patchReviewMove       `json:"review_move"`
	PRDIgnore        []string                `json:"prd_ignore"`
	PRDUnignore      []string                `json:"prd_unignore"`
	ConstraintAdd    []patchConstraintAdd    `json:"constraint_add"`
	ConstraintUpdate []patchConstraintUpdate `json:"constraint_update"`
	ConstraintRemove []string                `json:"constraint_remove"`
}

type patchConstraintAdd struct {
	Scope       string   `json:"scope"`
	Nodes       []string `json:"nodes"`
	Tags        []string `json:"tags"`
	Rule        string   `json:"rule"`
	Avoid       string   `json:"avoid"`
	ForbidGlobs []string `json:"forbid_globs"`
}

type patchConstraintUpdate struct {
	ID          string    `json:"id"`
	Scope       *string   `json:"scope"`
	Nodes       *[]string `json:"nodes"`
	Tags        *[]string `json:"tags"`
	Rule        *string   `json:"rule"`
	Avoid       *string   `json:"avoid"`
	ForbidGlobs *[]string `json:"forbid_globs"`
}

type patchNodeMerge struct {
	From        []string `json:"from"`
	Into        string   `json:"into"`
	Title       *string  `json:"title"`
	Description *string  `json:"description"`
}

type patchNodeAdd struct {
	ID          string   `json:"id"`
	Title       string   `json:"title"`
	Description string   `json:"description"`
	Scope       string   `json:"scope"`
	Status      string   `json:"status"`
	PRDRefs     []string `json:"prd_refs"`
	Tags        []string `json:"tags"`
	Blocks      []string `json:"blocks"`
}

// patchNodeUpdate uses pointers so "field absent" is distinguishable from an
// explicit empty string / false.
type patchNodeUpdate struct {
	ID            string    `json:"id"`
	Title         *string   `json:"title"`
	Description   *string   `json:"description"`
	Scope         *string   `json:"scope"`
	Status        *string   `json:"status"`
	Stale         *bool     `json:"stale"`
	StaleReason   *string   `json:"stale_reason"`
	Hold          *bool     `json:"hold"`
	PRDRefs       *[]string `json:"prd_refs"`
	AddPRDRefs    []string  `json:"add_prd_refs"`
	RemovePRDRefs []string  `json:"remove_prd_refs"`
	Tags          *[]string `json:"tags"`
	AddTags       []string  `json:"add_tags"`
	RemoveTags    []string  `json:"remove_tags"`
}

type patchEdgeAdd struct {
	ID   string `json:"id"`
	From string `json:"from"`
	To   string `json:"to"`
	Kind string `json:"kind"`
	Note string `json:"note"`
}

type patchEdgeUpdate struct {
	ID   string  `json:"id"`
	Kind *string `json:"kind"`
	Note *string `json:"note"`
}

type patchRefAdd struct {
	NodeID string `json:"node_id"`
	Kind   string `json:"kind"`
	Title  string `json:"title"`
	URL    string `json:"url"`
	Quote  string `json:"quote"`
}

type patchRefRemove struct {
	NodeID string `json:"node_id"`
	ID     string `json:"id"`
}

type patchReviewResolve struct {
	NodeID string   `json:"node_id"`
	IDs    []string `json:"ids"`
}

type patchReviewMove struct {
	From string   `json:"from"`
	To   string   `json:"to"`
	IDs  []string `json:"ids"`
}

// planPatchResult is the per-type operation tally reported to the caller.
type planPatchResult struct {
	NodeAdd          int      `json:"node_add"`
	NodeMerge        int      `json:"node_merge"`
	NodesAbsorbed    int      `json:"nodes_absorbed,omitempty"`
	BindingsMoved    int      `json:"bindings_moved,omitempty"`
	NodeUpdate       int      `json:"node_update"`
	BlockEdges       int      `json:"block_edges"`
	EdgeAdd          int      `json:"edge_add"`
	EdgeUpdate       int      `json:"edge_update"`
	EdgeRemove       int      `json:"edge_remove"`
	RefAdd           int      `json:"ref_add"`
	RefRemove        int      `json:"ref_remove"`
	ReviewResolve    int      `json:"review_resolve"`
	ReviewMove       int      `json:"review_move"`
	PRDIgnore        int      `json:"prd_ignore"`
	PRDUnignore      int      `json:"prd_unignore"`
	ConstraintAdd    int      `json:"constraint_add,omitempty"`
	ConstraintUpdate int      `json:"constraint_update,omitempty"`
	ConstraintRemove int      `json:"constraint_remove,omitempty"`
	AddedNodes       []string `json:"added_nodes,omitempty"`
	UpdatedNodes     []string `json:"updated_nodes,omitempty"`
	bindingsDirty    bool
}

func (r *planPatchResult) total() int {
	return r.NodeAdd + r.NodeMerge + r.NodeUpdate + r.EdgeAdd + r.EdgeUpdate + r.EdgeRemove +
		r.RefAdd + r.RefRemove + r.ReviewResolve + r.ReviewMove + r.PRDIgnore + r.PRDUnignore +
		r.ConstraintAdd + r.ConstraintUpdate + r.ConstraintRemove
}

func runPlanPatch(a *Args, path string) *Error {
	var raw []byte
	var err error
	if path == "-" {
		raw, err = io.ReadAll(os.Stdin)
	} else {
		raw, err = os.ReadFile(path)
	}
	if err != nil {
		return fail("read plan patch input: %v", err)
	}
	var spec planPatchSpec
	if err := json.Unmarshal(raw, &spec); err != nil {
		return fail("parse plan patch JSON: %v", err)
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
		var bindings *model.Bindings
		needBindings := len(spec.NodeMerge) > 0 || len(spec.NodeUpdate) > 0
		if needBindings {
			var berr error
			bindings, berr = ctx.Store.LoadBindings()
			if berr != nil {
				return fail("%v", berr)
			}
		}
		res, perr := applyPlanPatch(ctx, dag, bindings, &spec, a.Bool("allow-unknown-refs"))
		if perr != nil {
			return &Error{Code: 1, Msg: perr.Msg, Text: "[REQBOARD BLOCKED] plan patch 校验失败: " + perr.Msg + "\n" + perr.Text + "\n  -> 修复 JSON 后重试；DAG 未被修改。\n"}
		}
		if res.total() == 0 && res.BlockEdges == 0 {
			return fail("plan patch 未提供任何操作")
		}
		detail := fmt.Sprintf("node+%d/merge=%d(-%d)/~%d edge+%d/~%d/-%d ref+%d/-%d review:resolve=%d/move=%d prd:ignore=%d/unignore=%d",
			res.NodeAdd, res.NodeMerge, res.NodesAbsorbed, res.NodeUpdate, res.EdgeAdd, res.EdgeUpdate, res.EdgeRemove,
			res.RefAdd, res.RefRemove, res.ReviewResolve, res.ReviewMove, res.PRDIgnore, res.PRDUnignore)
		if bindings != nil && res.bindingsDirty {
			if err := ctx.SaveBindings(bindings, "plan.patch.bindings", "", detail); err != nil {
				return err
			}
		}
		if err := ctx.SaveDAG(dag, "plan.patch", "", detail); err != nil {
			return err
		}
		var sb strings.Builder
		sb.WriteString("[REQBOARD PLAN PATCH]\n")
		sb.WriteString(fmt.Sprintf("  节点: +%d 合并 %d 组（吸收 %d 节点、迁移 %d 绑定）更新 %d（含 blocks 边 %d），边: +%d 更新 %d 删除 %d\n",
			res.NodeAdd, res.NodeMerge, res.NodesAbsorbed, res.BindingsMoved, res.NodeUpdate, res.BlockEdges, res.EdgeAdd, res.EdgeUpdate, res.EdgeRemove))
		sb.WriteString(fmt.Sprintf("  引用: +%d 删除 %d；批注: 关闭 %d 迁移 %d；PRD: 忽略 %d 恢复 %d\n",
			res.RefAdd, res.RefRemove, res.ReviewResolve, res.ReviewMove, res.PRDIgnore, res.PRDUnignore))
		sb.WriteString(fmt.Sprintf("  当前总计: %d 节点 / %d 边\n", len(dag.Nodes), len(dag.Edges)))
		sb.WriteString("  已原子保存（1 步快照）；一次 `reqboard undo` 即可整批回滚。\n")
		ctx.Emit(sb.String(), map[string]interface{}{
			"ok": true, "counts": res, "total": res.total(),
			"nodes": len(dag.Nodes), "edges": len(dag.Edges),
		})
		return nil
	})
}

// applyPlanPatch mutates dag (and bindings when node_merge is used) in memory
// only. Any validation failure aborts the whole batch, so the caller can
// persist exactly once (or not at all).
func applyPlanPatch(ctx *Ctx, dag *model.DAG, bindings *model.Bindings, spec *planPatchSpec, allowUnknownRefs bool) (*planPatchResult, *Error) {
	res := &planPatchResult{}

	// 1. node_add
	for i, na := range spec.NodeAdd {
		title := strings.TrimSpace(na.Title)
		if title == "" {
			return nil, fail("node_add[%d]: title 不能为空", i)
		}
		if err := checkNonHumanText(ctx.Actor, model.ValidateTitle(title), model.ValidateDescription(na.Description)); err != nil {
			return nil, err
		}
		scope := strings.TrimSpace(na.Scope)
		if scope == "" {
			scope = model.ScopeMine
		}
		if !model.ValidScope(scope) {
			return nil, fail("node_add[%d]: invalid scope %q", i, scope)
		}
		status := strings.TrimSpace(na.Status)
		if status == "" {
			status = model.StatusPending
		}
		if !model.ValidStatus(status) {
			return nil, fail("node_add[%d]: invalid status %q", i, status)
		}
		if status == model.StatusDone {
			return nil, fail("node_add[%d]: 不能直接创建 done 节点；请走 `reqboard done <id>` 硬门禁", i)
		}
		if status == model.StatusDeprecated {
			return nil, fail("node_add[%d]: 请使用 `reqboard node deprecate` 保留历史 bindings", i)
		}
		refs := normalizeAnchorList(na.PRDRefs)
		if err := validateRefs(ctx, dag, refs, allowUnknownRefs); err != nil {
			return nil, err
		}
		used := dag.NodeIDSet()
		id := strings.TrimSpace(na.ID)
		if id == "" {
			id = model.NewID("rb", used, title, model.Now())
		} else if used[id] {
			return nil, fail("node_add[%d]: node id %q already exists", i, id)
		}
		pos := model.Position{X: 100, Y: 100}
		if len(dag.Nodes) > 0 {
			maxX := 0.0
			for _, n := range dag.Nodes {
				if n.Position.X > maxX {
					maxX = n.Position.X
				}
			}
			pos = model.Position{X: maxX + 300, Y: 100}
		}
		n := &model.Node{
			ID: id, Title: title, Description: na.Description,
			Scope: scope, Status: status,
			PRDRefs:     refs,
			Tags:        dedupStrings(na.Tags),
			SelfMocks:   []model.SelfMock{},
			ReviewNotes: []model.ReviewNote{},
			Position:    pos,
			UpdatedAt:   model.Now(),
		}
		if ctx.Actor == "human" {
			n.HumanVersion = 1
		}
		dag.AddNode(n)
		res.NodeAdd++
		res.AddedNodes = append(res.AddedNodes, id)

		edgeIDs := dag.EdgeIDSet()
		for _, rawBlock := range na.Blocks {
			target := resolveNodeRef(dag, strings.TrimSpace(rawBlock))
			if target == nil {
				return nil, fail("node_add[%d]: blocks 引用未知节点 %q", i, rawBlock)
			}
			if target.ID == id {
				return nil, fail("node_add[%d]: 节点 %s 不能 blocks 自己", i, id)
			}
			if scope == model.ScopeTodo && target.Scope != model.ScopeMine {
				return nil, fail("node_add[%d]: TODO %s 只能 blocks mine 节点；%s 是 %s", i, id, target.ID, target.Scope)
			}
			if dagHasEdge(dag, id, target.ID) {
				continue
			}
			edgeID := model.NewID("ed", edgeIDs, id, target.ID, model.EdgeHard)
			edgeIDs[edgeID] = true
			dag.AddEdge(&model.Edge{ID: edgeID, From: id, To: target.ID, Kind: model.EdgeHard, UpdatedBy: ctx.Actor, UpdatedAt: model.Now()})
			res.BlockEdges++
		}
	}

	// 1b. node_merge (runs after node_add so newly added targets can absorb fragments)
	for i, nm := range spec.NodeMerge {
		if strings.TrimSpace(nm.Into) == "" || len(nm.From) == 0 {
			return nil, fail("node_merge[%d]: from 与 into 不能为空", i)
		}
		mr, me := applyNodeMerge(ctx, dag, bindings, nm.From, nm.Into, nm.Title, nm.Description)
		if me != nil {
			return nil, fail("node_merge[%d]: %s", i, me.Msg)
		}
		res.NodeMerge++
		res.NodesAbsorbed += len(mr.MergedIDs)
		res.BindingsMoved += mr.BindingsMoved
		res.bindingsDirty = true
	}

	// 2. node_update
	for i, nu := range spec.NodeUpdate {
		if strings.TrimSpace(nu.ID) == "" {
			return nil, fail("node_update[%d]: id 不能为空", i)
		}
		n, ne := findNodeOrFail(dag, nu.ID)
		if ne != nil {
			return nil, ne
		}
		changed := false
		if nu.Title != nil {
			t := strings.TrimSpace(*nu.Title)
			if t == "" {
				return nil, fail("node_update[%d] (%s): title 不能为空", i, n.ID)
			}
			if err := checkNonHumanText(ctx.Actor, model.ValidateTitle(t)); err != nil {
				return nil, err
			}
			n.Title = t
			changed = true
		}
		if nu.Description != nil {
			if err := checkNonHumanText(ctx.Actor, model.ValidateDescription(*nu.Description)); err != nil {
				return nil, err
			}
			n.Description = *nu.Description
			changed = true
		}
		scopeSet := nu.Scope != nil
		newScope := n.Scope
		if scopeSet {
			s := strings.TrimSpace(*nu.Scope)
			if !model.ValidScope(s) {
				return nil, fail("node_update[%d] (%s): invalid scope %q", i, n.ID, s)
			}
			newScope = s
		}
		statusSet := nu.Status != nil
		newStatus := n.Status
		if statusSet {
			s := strings.TrimSpace(*nu.Status)
			if !model.ValidStatus(s) {
				return nil, fail("node_update[%d] (%s): invalid status %q", i, n.ID, s)
			}
			if s == model.StatusDeprecated {
				return nil, fail("node_update[%d] (%s): 请使用 `reqboard node deprecate %s` 保留历史 bindings", i, n.ID, n.ID)
			}
			newStatus = s
		}
		effectiveHold := n.Hold
		if nu.Hold != nil {
			effectiveHold = *nu.Hold
		}
		if guardErr := validateNodeUpdateGuards(n, bindings, newScope, scopeSet, newStatus, statusSet, effectiveHold, fmt.Sprintf("node_update[%d] (%s)", i, n.ID)); guardErr != nil {
			return nil, guardErr
		}
		if scopeSet {
			n.Scope = newScope
			changed = true
		}
		if statusSet {
			n.Status = newStatus
			if newStatus == model.StatusDone {
				n.ClearStale()
			}
			changed = true
		}
		if nu.Hold != nil {
			n.Hold = *nu.Hold
			changed = true
		}
		if nu.Stale != nil {
			if *nu.Stale {
				reason := ""
				if nu.StaleReason != nil {
					reason = *nu.StaleReason
				}
				n.SetStale(reason)
			} else {
				n.ClearStale()
			}
			changed = true
		} else if nu.StaleReason != nil && n.Stale {
			n.StaleReason = *nu.StaleReason
			changed = true
		}
		if nu.PRDRefs != nil && (len(nu.AddPRDRefs) > 0 || len(nu.RemovePRDRefs) > 0) {
			return nil, fail("node_update[%d] (%s): prd_refs 与 add_prd_refs/remove_prd_refs 不能混用", i, n.ID)
		}
		if nu.PRDRefs != nil {
			refs := normalizeAnchorList(*nu.PRDRefs)
			if err := validateRefs(ctx, dag, refs, allowUnknownRefs); err != nil {
				return nil, err
			}
			n.PRDRefs = refs
			changed = true
		} else if len(nu.AddPRDRefs) > 0 || len(nu.RemovePRDRefs) > 0 {
			adds := normalizeAnchorList(nu.AddPRDRefs)
			if len(adds) > 0 {
				if err := validateRefs(ctx, dag, adds, allowUnknownRefs); err != nil {
					return nil, err
				}
			}
			rms := normalizeAnchorList(nu.RemovePRDRefs)
			n.PRDRefs = applyIncrementalList(n.PRDRefs, adds, rms)
			changed = true
		}
		if nu.Tags != nil && (len(nu.AddTags) > 0 || len(nu.RemoveTags) > 0) {
			return nil, fail("node_update[%d] (%s): tags 与 add_tags/remove_tags 不能混用", i, n.ID)
		}
		if nu.Tags != nil {
			n.Tags = dedupStrings(*nu.Tags)
			changed = true
		} else if len(nu.AddTags) > 0 || len(nu.RemoveTags) > 0 {
			n.Tags = applyIncrementalList(n.Tags, nu.AddTags, nu.RemoveTags)
			changed = true
		}
		if !changed {
			return nil, fail("node_update[%d] (%s): 未提供任何可更新字段", i, n.ID)
		}
		if n.Status != model.StatusInProgress {
			n.SessionID = ""
			if bindings != nil && bindings.LeaseFor(n.ID) != nil {
				bindings.RemoveLeases(n.ID)
				res.bindingsDirty = true
			}
		}
		n.UpdatedAt = model.Now()
		if ctx.Actor == "human" {
			n.HumanVersion++
		}
		res.NodeUpdate++
		res.UpdatedNodes = append(res.UpdatedNodes, n.ID)
	}

	// 3. edge_remove
	for i, rawID := range spec.EdgeRemove {
		if _, _, err := mutateEdgeRemove(dag, rawID); err != nil {
			return nil, fail("edge_remove[%d]: %v", i, err.Msg)
		}
		res.EdgeRemove++
	}

	// 4. edge_update
	for i, eu := range spec.EdgeUpdate {
		if _, _, _, err := mutateEdgeUpdate(ctx, dag, eu.ID, eu.Kind, eu.Note); err != nil {
			if err.Text != "" {
				return nil, err
			}
			return nil, fail("edge_update[%d] (%s): %v", i, eu.ID, err.Msg)
		}
		res.EdgeUpdate++
	}

	// 5. edge_add
	for i, ea := range spec.EdgeAdd {
		if _, err := mutateEdgeAdd(ctx, dag, ea.ID, ea.From, ea.To, ea.Kind, ea.Note, false); err != nil {
			if err.Text != "" {
				return nil, err
			}
			return nil, fail("edge_add[%d]: %v", i, err.Msg)
		}
		res.EdgeAdd++
	}

	// 6. ref_remove
	for i, rr := range spec.RefRemove {
		if _, err := mutateRefRemove(ctx, dag, rr.NodeID, rr.ID); err != nil {
			if err.Text != "" {
				return nil, err
			}
			return nil, fail("ref_remove[%d]: %v", i, err.Msg)
		}
		res.RefRemove++
	}

	// 7. ref_add
	for i, ra := range spec.RefAdd {
		if _, err := mutateRefAdd(ctx, dag, ra.NodeID, ra.Kind, ra.Title, ra.URL, ra.Quote); err != nil {
			if err.Text != "" {
				return nil, err
			}
			return nil, fail("ref_add[%d] (%s): %v", i, ra.NodeID, err.Msg)
		}
		res.RefAdd++
	}

	// 8. review_resolve
	for i, rv := range spec.ReviewResolve {
		n, ne := findNodeOrFail(dag, strings.TrimSpace(rv.NodeID))
		if ne != nil {
			return nil, ne
		}
		ids := flattenValues(rv.IDs)
		if len(ids) == 0 {
			return nil, fail("review_resolve[%d] (%s): ids 不能为空", i, n.ID)
		}
		resolved, _, re := resolveReviewNoteIDs(ctx, n, ids)
		if re != nil {
			return nil, re
		}
		res.ReviewResolve += len(resolved)
	}

	// 9. review_move
	for i, rm := range spec.ReviewMove {
		from := strings.TrimSpace(rm.From)
		to := strings.TrimSpace(rm.To)
		if from == "" || to == "" {
			return nil, fail("review_move[%d]: from 与 to 不能为空", i)
		}
		n, ne := findNodeOrFail(dag, from)
		if ne != nil {
			return nil, ne
		}
		ids := flattenValues(rm.IDs)
		if len(ids) == 0 {
			return nil, fail("review_move[%d] (%s): ids 不能为空", i, n.ID)
		}
		out, me := moveReviewNoteIDs(ctx, dag, n, ids, to)
		if me != nil {
			return nil, me
		}
		res.ReviewMove += len(out.Moves)
	}

	// 10. prd_ignore / prd_unignore
	ignored, ie := applyPlanPatchPRD(ctx, dag, spec.PRDIgnore, false)
	if ie != nil {
		return nil, ie
	}
	res.PRDIgnore = ignored
	unignored, ue := applyPlanPatchPRD(ctx, dag, spec.PRDUnignore, true)
	if ue != nil {
		return nil, ue
	}
	res.PRDUnignore = unignored

	// 10b. constraint_add / constraint_update / constraint_remove
	if len(spec.ConstraintAdd) > 0 || len(spec.ConstraintUpdate) > 0 || len(spec.ConstraintRemove) > 0 {
		existing := dag.EffectiveConstraints()
		for _, rid := range spec.ConstraintRemove {
			rid = strings.TrimSpace(rid)
			idx := -1
			for i := range existing {
				if existing[i].ID == rid {
					idx = i
					break
				}
			}
			if idx < 0 {
				return nil, fail("constraint_remove: constraint not found: %s", rid)
			}
			existing = append(existing[:idx], existing[idx+1:]...)
			res.ConstraintRemove++
		}
		for i, cu := range spec.ConstraintUpdate {
			id := strings.TrimSpace(cu.ID)
			idx := -1
			for j := range existing {
				if existing[j].ID == id {
					idx = j
					break
				}
			}
			if idx < 0 {
				return nil, fail("constraint_update[%d]: constraint not found: %s", i, id)
			}
			c := existing[idx]
			if cu.Scope != nil {
				c.Scope = strings.TrimSpace(*cu.Scope)
			}
			if cu.Nodes != nil {
				c.Nodes = *cu.Nodes
			}
			if cu.Tags != nil {
				c.Tags = *cu.Tags
			}
			if cu.Rule != nil {
				c.Rule = strings.TrimSpace(*cu.Rule)
			}
			if cu.Avoid != nil {
				c.Avoid = strings.TrimSpace(*cu.Avoid)
			}
			if cu.ForbidGlobs != nil {
				c.ForbidGlobs = *cu.ForbidGlobs
			}
			c.UpdatedAt = model.Now()
			existing[idx] = c
			res.ConstraintUpdate++
		}
		for _, ca := range spec.ConstraintAdd {
			existing = append(existing, model.Constraint{
				Scope:       strings.TrimSpace(ca.Scope),
				Nodes:       ca.Nodes,
				Tags:        ca.Tags,
				Rule:        strings.TrimSpace(ca.Rule),
				Avoid:       strings.TrimSpace(ca.Avoid),
				ForbidGlobs: ca.ForbidGlobs,
			})
			res.ConstraintAdd++
		}
		next, verr := model.NormalizeConstraints(existing)
		if verr != nil {
			return nil, fail("plan patch constraints: %v", verr)
		}
		for _, c := range next {
			for _, nid := range c.Nodes {
				if dag.Node(nid) == nil {
					return nil, fail("constraint %s references unknown node: %s", c.ID, nid)
				}
			}
		}
		dag.Constraints = next
	}

	// 11. Final whole-graph validation (dangling endpoints + cycles).
	if _, err := dag.TopoSort(); err != nil {
		return nil, &Error{Code: 1, Msg: "plan patch would create an invalid DAG", Text: fmt.Sprintf("DAG 校验失败: %v", err)}
	}
	return res, nil
}

func resolveNodeRef(dag *model.DAG, ref string) *model.Node {
	if ref == "" {
		return nil
	}
	if n := dag.Node(ref); n != nil {
		return n
	}
	for _, n := range dag.Nodes {
		if n.Title == ref {
			return n
		}
	}
	return nil
}

func dagHasEdge(dag *model.DAG, from, to string) bool {
	for _, e := range dag.Edges {
		if e.From == from && e.To == to {
			return true
		}
	}
	return false
}

// applyPlanPatchPRD normalizes leading `@`, validates anchors against prd.md
// and registered supplemental sources, and toggles the ignore set.
func applyPlanPatchPRD(ctx *Ctx, dag *model.DAG, anchors []string, undo bool) (int, *Error) {
	anchors = normalizeAnchorList(anchors)
	if len(anchors) == 0 {
		return 0, nil
	}
	mainDoc := loadPRDDoc(ctx)
	sourceDocs := loadSourceDocs(ctx, dag)
	set := ignoredAnchorSet(dag)
	var missing []string
	for _, anchor := range anchors {
		if undo && set[anchor] {
			continue
		}
		if blk, _ := anchorBlock(anchor, mainDoc, sourceDocs); blk == nil {
			missing = append(missing, anchor)
		}
	}
	if len(missing) > 0 {
		return 0, fail("PRD/source anchor(s) not found: %s (use the p:x or <source_id>:x ids shown in the left panel)", strings.Join(missing, ", "))
	}
	for _, anchor := range anchors {
		if undo {
			delete(set, anchor)
		} else {
			set[anchor] = true
		}
	}
	dag.IgnoredPRDRefs = sortedKeys(set)
	return len(anchors), nil
}
