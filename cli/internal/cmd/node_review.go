package cmd

import (
	"fmt"
	"sort"
	"strings"

	"reqboard/internal/model"
)

func nodeReview(a *Args, id string) *Error {
	pass := a.Bool("pass")
	request := a.Bool("request-changes")
	resolveRaw := strings.TrimSpace(a.Str("resolve"))
	moveRaw := strings.TrimSpace(a.Str("move"))
	actions := 0
	if pass {
		actions++
	}
	if request {
		actions++
	}
	if a.Has("resolve") {
		actions++
	}
	if a.Has("move") {
		actions++
	}
	if actions != 1 {
		return fail("必须且只能指定 --pass | --request-changes | --resolve <rv-id,...> | --move <rv-id,...> --to <node_id> 之一")
	}
	if a.Has("resolve") && (resolveRaw == "" || resolveRaw == "true") {
		return fail("--resolve 需要提供逗号分隔的批注 ID，例如 --resolve rv-01,rv-02")
	}
	if a.Has("move") && (moveRaw == "" || moveRaw == "true") {
		return fail("--move 需要提供逗号分隔的批注 ID，例如 --move rv-01 --to rb-target")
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
		if err := checkCompletionScope(n); err != nil {
			return err
		}
		if a.Has("resolve") {
			return resolveReviewNotes(ctx, dag, n, resolveRaw)
		}
		if a.Has("move") {
			return moveReviewNotes(ctx, dag, n, moveRaw, a.Str("to"))
		}
		target := strings.TrimSpace(a.Str("target"))
		prdRef := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(a.Str("prd-ref")), "@"))
		var added, addedText, cascaded []string
		if request {
			var rerr *Error
			added, addedText, cascaded, rerr = applyReviewRequestChanges(ctx, dag, n, a.Strs("note"), prdRef, target, a.Bool("allow-unknown-refs"))
			if rerr != nil {
				return rerr
			}
		} else {
			if perr := applyReviewPass(ctx, n); perr != nil {
				return perr
			}
		}
		if n.Status != model.StatusInProgress && !a.Has("session") {
			n.SessionID = ""
		}
		action := "node.review.pass"
		if request {
			action = "node.review.changes_requested"
		}
		if err := ctx.SaveDAG(dag, action, id, strings.Join(added, ",")); err != nil {
			return err
		}
		releaseNodeLeases(ctx, id, action)
		var sb strings.Builder
		if request {
			sb.WriteString(fmt.Sprintf("[REQBOARD REVIEW] %s 打回 -> changes_requested\n", id))
			refHint := ""
			if prdRef != "" {
				refHint += " prd_ref=" + prdRef
			}
			if target != "" {
				refHint += " target=" + target
			}
			for i, nid := range added {
				sb.WriteString(fmt.Sprintf("  - 批注 %s%s: %s\n", nid, refHint, addedText[i]))
			}
			sb.WriteString("  -> 下一轮 dispatch 会以 P0 派发修复；Agent 需 claim 后按批注修改。\n")
			if len(cascaded) > 0 {
				sb.WriteString("  已级联标记 stale 的下游节点: " + strings.Join(cascaded, ", ") + "\n")
			}
		} else {
			sb.WriteString(fmt.Sprintf("[REQBOARD REVIEW] %s 通过 -> reviewed（open 批注已自动关闭）\n", id))
			sb.WriteString("  下一步: `reqboard done " + id + "` 执行 4 道完结硬门禁。\n")
		}
		ctx.Emit(sb.String(), map[string]interface{}{"ok": true, "node_id": id, "status": n.Status, "added_notes": added, "cascaded_stale": cascaded})
		return nil
	})
}

// applyReviewRequestChanges validates and records review rejection notes in
// memory and cascades stale to downstream implemented/reviewed/done mine nodes.
// Shared by `node review --request-changes` and `settle --batch`.
func applyReviewRequestChanges(ctx *Ctx, dag *model.DAG, n *model.Node, rawNotes []string, prdRef, target string, allowUnknownRefs bool) (added, addedText, cascaded []string, e *Error) {
	prdRef = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(prdRef), "@"))
	target = strings.TrimSpace(target)
	notes := rawNotes
	if len(notes) == 0 {
		notes = []string{"请按 PRD 修正后重新提交 Review"}
	}
	if prdRef != "" {
		if err := validateRefs(ctx, dag, []string{prdRef}, allowUnknownRefs); err != nil {
			return nil, nil, nil, err
		}
	}
	var checks []error
	for _, c := range notes {
		checks = append(checks, model.ValidateReviewComment(c))
	}
	if err := checkNonHumanText(ctx.Actor, checks...); err != nil {
		return nil, nil, nil, err
	}
	used := map[string]bool{}
	for _, r := range n.ReviewNotes {
		used[r.ID] = true
	}
	now := model.Now()
	for _, c := range notes {
		addedText = append(addedText, c)
		noteID := model.NewSequentialID("rv", used)
		used[noteID] = true
		n.ReviewNotes = append(n.ReviewNotes, model.ReviewNote{
			ID: noteID, Author: ctx.Actor, Status: "open", Target: target, PRDRef: prdRef,
			Comment: c, CreatedAt: now,
		})
		added = append(added, noteID)
	}
	n.Status = model.StatusChangesRequested
	n.UpdatedAt = now
	if ctx.Actor == "human" {
		n.HumanVersion++
	}
	// An upstream rework invalidates downstream nodes that already claimed
	// implemented/reviewed/done. Pending/in_progress work is left untouched.
	cascaded = []string{}
	for _, did := range dag.Downstream(n.ID) {
		dn := dag.Node(did)
		if dn == nil || dn.Scope != model.ScopeMine || dn.Status == model.StatusDeprecated {
			continue
		}
		switch dn.Status {
		case model.StatusImplemented, model.StatusReviewed, model.StatusDone:
			dn.SetStale(fmt.Sprintf("上游节点 %s 被打回返工，待核验下游是否受影响", n.ID))
			dn.UpdatedAt = now
			cascaded = append(cascaded, dn.ID)
		}
	}
	sort.Strings(cascaded)
	return added, addedText, cascaded, nil
}

// applyReviewPass resolves open notes and transitions n to reviewed in memory.
// Shared by `node review --pass` and `settle`.
func applyReviewPass(ctx *Ctx, n *model.Node) *Error {
	now := model.Now()
	for i := range n.ReviewNotes {
		if n.ReviewNotes[i].Status == "open" {
			n.ReviewNotes[i].Status = "resolved"
			n.ReviewNotes[i].ResolvedAt = now
		}
	}
	n.Status = model.StatusReviewed
	n.UpdatedAt = now
	if ctx.Actor == "human" {
		n.HumanVersion++
	}
	return nil
}

// parseReviewIDs splits a comma-separated review-note id list, trims blanks and
// removes duplicates while preserving the caller's order.
func parseReviewIDs(raw string) []string {
	var out []string
	seen := map[string]bool{}
	for _, part := range strings.Split(raw, ",") {
		rv := strings.TrimSpace(part)
		if rv == "" || seen[rv] {
			continue
		}
		seen[rv] = true
		out = append(out, rv)
	}
	return out
}

// resolveReviewNoteIDs applies the resolve mutation in memory only. Callers
// persist the DAG once the whole operation (including a plan patch batch) is
// valid. It closes only the explicitly requested notes so unrelated open notes
// on the same node stay untouched, regardless of who authored them.
func resolveReviewNoteIDs(ctx *Ctx, n *model.Node, ids []string) (resolved, already []string, e *Error) {
	byID := map[string]*model.ReviewNote{}
	for i := range n.ReviewNotes {
		byID[n.ReviewNotes[i].ID] = &n.ReviewNotes[i]
	}
	var missing []string
	for _, rv := range ids {
		if byID[rv] == nil {
			missing = append(missing, rv)
		}
	}
	if len(missing) > 0 {
		return nil, nil, fail("节点 %s 上不存在批注: %s", n.ID, strings.Join(missing, ", "))
	}
	now := model.Now()
	for _, rv := range ids {
		r := byID[rv]
		if r.Status == "resolved" {
			already = append(already, rv)
			continue
		}
		r.Status = "resolved"
		r.ResolvedAt = now
		resolved = append(resolved, rv)
	}
	if len(resolved) > 0 {
		n.UpdatedAt = now
		if ctx.Actor == "human" {
			n.HumanVersion++
		}
	}
	return resolved, already, nil
}

// resolveReviewNotes is the CLI wrapper around resolveReviewNoteIDs: it parses
// the id list, persists the mutation and emits the human-readable report.
func resolveReviewNotes(ctx *Ctx, dag *model.DAG, n *model.Node, raw string) *Error {
	ids := parseReviewIDs(raw)
	if len(ids) == 0 {
		return fail("--resolve 需要提供至少一个批注 ID")
	}
	resolved, already, e := resolveReviewNoteIDs(ctx, n, ids)
	if e != nil {
		return e
	}
	if len(resolved) > 0 {
		if err := ctx.SaveDAG(dag, "node.review.resolve", n.ID, strings.Join(resolved, ",")); err != nil {
			return err
		}
	}
	remaining := len(n.OpenNotes())
	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("[REQBOARD REVIEW] %s 已关闭批注 %d 条", n.ID, len(resolved)))
	if len(resolved) > 0 {
		sb.WriteString(": " + strings.Join(resolved, ", "))
	}
	sb.WriteString("\n")
	if len(already) > 0 {
		sb.WriteString("  已 resolved 幂等跳过: " + strings.Join(already, ", ") + "\n")
	}
	sb.WriteString(fmt.Sprintf("  剩余 open 批注: %d\n", remaining))
	ctx.Emit(sb.String(), map[string]interface{}{
		"ok": true, "node_id": n.ID, "resolved": resolved,
		"already_resolved": already, "open_notes_remaining": remaining,
	})
	return nil
}

type reviewNoteMove struct {
	From string `json:"from"`
	To   string `json:"to"`
}

// reviewMoveOutcome is the in-memory result of a review-note migration.
type reviewMoveOutcome struct {
	Target      *model.Node
	Moves       []reviewNoteMove
	StaleTarget bool
	StaleReason string
}

// moveReviewNoteIDs migrates notes in memory only. Callers persist the DAG once
// the whole operation (including a plan patch batch) is valid. Authorship and
// status are preserved; open notes moved into an already-finished node mark the
// target stale instead of silently reopening or downgrading it.
func moveReviewNoteIDs(ctx *Ctx, dag *model.DAG, n *model.Node, ids []string, toID string) (*reviewMoveOutcome, *Error) {
	toID = strings.TrimSpace(toID)
	if toID == "" {
		return nil, fail("--move 需要同时指定 --to <node_id>")
	}
	if toID == n.ID {
		return nil, fail("--to 目标节点不能与源节点相同")
	}
	target, te := findNodeOrFail(dag, toID)
	if te != nil {
		return nil, te
	}
	if target.Status == model.StatusDeprecated {
		return nil, fail("目标节点 %s 已 deprecated，不能迁入 Review 批注", toID)
	}
	wanted := map[string]bool{}
	for _, rv := range ids {
		wanted[rv] = true
	}
	var missing []string
	for _, rv := range ids {
		found := false
		for _, r := range n.ReviewNotes {
			if r.ID == rv {
				found = true
				break
			}
		}
		if !found {
			missing = append(missing, rv)
		}
	}
	if len(missing) > 0 {
		return nil, fail("节点 %s 上不存在批注: %s", n.ID, strings.Join(missing, ", "))
	}
	used := map[string]bool{}
	for _, r := range target.ReviewNotes {
		used[r.ID] = true
	}
	kept := make([]model.ReviewNote, 0, len(n.ReviewNotes))
	var moves []reviewNoteMove
	var moved []model.ReviewNote
	for _, r := range n.ReviewNotes {
		if !wanted[r.ID] {
			kept = append(kept, r)
			continue
		}
		newID := r.ID
		if used[newID] {
			newID = model.NewSequentialID("rv", used)
		}
		used[newID] = true
		cp := r
		cp.ID = newID
		target.ReviewNotes = append(target.ReviewNotes, cp)
		moves = append(moves, reviewNoteMove{From: r.ID, To: newID})
		moved = append(moved, cp)
	}
	n.ReviewNotes = kept
	now := model.Now()
	n.UpdatedAt = now
	target.UpdatedAt = now
	if ctx.Actor == "human" {
		n.HumanVersion++
		target.HumanVersion++
	}
	var openMoved []string
	for _, r := range moved {
		if r.Status == "open" {
			openMoved = append(openMoved, r.ID)
		}
	}
	staleMarked := false
	staleReason := ""
	switch target.Status {
	case model.StatusDone, model.StatusReviewed, model.StatusImplemented:
		if len(openMoved) > 0 {
			staleReason = fmt.Sprintf("迁入未解决批注 %s", strings.Join(openMoved, ","))
			target.SetStale(staleReason)
			staleMarked = true
		}
	}
	return &reviewMoveOutcome{Target: target, Moves: moves, StaleTarget: staleMarked, StaleReason: staleReason}, nil
}

// moveReviewNotes is the CLI wrapper around moveReviewNoteIDs.
func moveReviewNotes(ctx *Ctx, dag *model.DAG, n *model.Node, raw, toID string) *Error {
	ids := parseReviewIDs(raw)
	if len(ids) == 0 {
		return fail("--move 需要提供至少一个批注 ID")
	}
	out, e := moveReviewNoteIDs(ctx, dag, n, ids, toID)
	if e != nil {
		return e
	}
	target := out.Target
	var mapping []string
	for _, m := range out.Moves {
		mapping = append(mapping, fmt.Sprintf("%s -> %s:%s", m.From, target.ID, m.To))
	}
	if err := ctx.SaveDAG(dag, "node.review.move", n.ID, strings.Join(mapping, ", ")); err != nil {
		return err
	}
	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("[REQBOARD REVIEW] %s 已迁移批注 %d 条 -> %s\n", n.ID, len(out.Moves), target.ID))
	for _, m := range out.Moves {
		sb.WriteString(fmt.Sprintf("  - %s -> %s:%s\n", m.From, target.ID, m.To))
	}
	sb.WriteString(fmt.Sprintf("  源节点剩余 open 批注: %d；目标节点 open 批注: %d\n", len(n.OpenNotes()), len(target.OpenNotes())))
	if out.StaleTarget {
		sb.WriteString(fmt.Sprintf("  [STALE] 目标节点 %s 已标记 stale: %s\n", target.ID, out.StaleReason))
	}
	ctx.Emit(sb.String(), map[string]interface{}{
		"ok": true, "node_id": n.ID, "target_node_id": target.ID,
		"moved": out.Moves, "stale_target": out.StaleTarget, "stale_reason": out.StaleReason,
		"source_open_notes": len(n.OpenNotes()), "target_open_notes": len(target.OpenNotes()),
	})
	return nil
}
