package cmd

import (
	"fmt"
	"strings"

	"reqboard/internal/audit"
	"reqboard/internal/evidence"
	"reqboard/internal/gate"
	"reqboard/internal/model"
	"reqboard/internal/prd"
)

func runDone(a *Args, rest []string) *Error {
	pos := a.Pos()
	if len(pos) == 0 {
		return fail("usage: reqboard done <node-id> [--evidence <e>...] [--force]")
	}
	id := pos[0]
	force := a.Bool("force-human") || a.Bool("force")
	ctx, e := NewCtx(a)
	if e != nil {
		return e
	}
	return ctx.WithLock(func() *Error {
		cfg, cerr := ctx.Store.LoadConfig()
		if cerr != nil {
			return fail("%v", cerr)
		}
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
		if !force {
			if herr := nodeHoldError(n, "标记 done"); herr != nil {
				return herr
			}
		}
		prereq := model.IsPrerequisiteScope(n.Scope)
		external := isExternalScope(n.Scope)
		unmock := a.Bool("unmock-downstream")
		if unmock && !prereq {
			return fail("--unmock-downstream 仅适用于 external/collaborator/todo 节点")
		}
		if n.Status == model.StatusDone {
			if prereq {
				if !unmock {
					return fail("node %s is already done", id)
				}
				// Late unmock: the dependency was already marked done but the
				// mocked downstream contracts still need to be flipped to hard.
				mocked := mockedOutEdges(dag, id)
				switched, stale := applyUnmockDownstream(dag, n, ctx.Actor)
				n.UpdatedAt = model.Now()
				if err := ctx.SaveDAG(dag, "done.unmock", id, "already done"); err != nil {
					return err
				}
				if len(switched) > 0 {
					_ = ctx.Store.AppendEvent(ctx.event("external.unmock_downstream", id,
						fmt.Sprintf("edges=%s stale=%s", strings.Join(switched, ","), strings.Join(stale, ","))))
				}
				var sb strings.Builder
				sb.WriteString(fmt.Sprintf("[REQBOARD DONE] %s  %s  ✔ (already done)\n", id, n.Title))
				writeUnmockResult(&sb, switched, stale)
				ctx.Emit(sb.String(), map[string]interface{}{
					"ok": true, "node_id": id, "status": n.Status, "external": true,
					"already_done": true, "mocked_edges": mocked,
					"unmocked_edges": switched, "stale_nodes": stale,
				})
				return nil
			}
		}
		evidence := a.Strs("evidence")
		replaceEvidence := a.Bool("replace-evidence")
		alreadyDone := n.Status == model.StatusDone
		if alreadyDone && len(evidence) == 0 && !replaceEvidence {
			return fail("node %s is already done (pass --evidence/--replace-evidence to re-verify)", id)
		}
		// Explicit replacement is validated before any mutation: dropping a stale
		// conclusion is only allowed when the replacement itself carries a new
		// structured conclusion, so an old FAIL cannot be erased by an empty or
		// raw-only payload.
		var removedConclusions []string
		if replaceEvidence {
			removedConclusions = collectConclusions(&n.Evidence, ctx.Root)
			if len(removedConclusions) > 0 && !hasStructuredConclusion(evidence, ctx.Root) {
				return fail("--replace-evidence would delete %d existing structured conclusion(s) but the replacement has no new structured conclusion; supply a new verdict", len(removedConclusions))
			}
			dropConclusions(&n.Evidence, ctx.Root)
		}
		applyEvidence(&n.Evidence, evidence)
		if !prereq {
			bindings, berr := ctx.Store.LoadBindings()
			if berr != nil {
				return fail("%v", berr)
			}
			if !force {
				rep := audit.Run(cfg, ctx.Root, dag, bindings, audit.Options{NodeID: id})
				vs := gate.Evaluate(dag, bindings, rep, id)
				vs = append(vs, sourceViolations(n, loadPRDDoc(ctx), loadSourceDocs(ctx, dag), ignoredAnchorSet(dag))...)
				if len(vs) > 0 {
					if alreadyDone {
						// A failed re-verification must never leave a stale done
						// state: reopen the node so the failure is visible.
						n.Status = model.StatusImplemented
						n.SessionID = ""
						n.UpdatedAt = model.Now()
						detail := fmt.Sprintf("reverify failed: %d violations", len(vs))
						if replaceEvidence {
							detail += ", replaced=" + evidenceAudit(removedConclusions)
						}
						if err := ctx.SaveDAG(dag, "done.reverify", id, detail); err != nil {
							return err
						}
						logEvidenceReplacement(ctx, id, removedConclusions)
					}
					return &Error{
						Code: 1,
						Msg:  "done gates failed",
						Text: gate.Format(id, n.Title, vs),
						Data: map[string]interface{}{"node_id": id, "violations": vs, "check": rep},
					}
				}
			}
		}
		mocked := mockedOutEdges(dag, id)
		n.Status = model.StatusDone
		n.ClearStale()
		n.SessionID = ""
		n.UpdatedAt = model.Now()
		var switched, stale []string
		if prereq && unmock {
			switched, stale = applyUnmockDownstream(dag, n, ctx.Actor)
		}
		if err := ctx.SaveDAG(dag, doneAction(alreadyDone), id, doneDetail(alreadyDone, evidence, removedConclusions)); err != nil {
			return err
		}
		logEvidenceReplacement(ctx, id, removedConclusions)
		releaseNodeLeases(ctx, id, "done")
		if len(switched) > 0 {
			_ = ctx.Store.AppendEvent(ctx.event("external.unmock_downstream", id,
				fmt.Sprintf("edges=%s stale=%s", strings.Join(switched, ","), strings.Join(stale, ","))))
		}
		var unlocked []string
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
		var sb strings.Builder
		sb.WriteString(fmt.Sprintf("[REQBOARD DONE] %s  %s  ✔\n", id, n.Title))
		if alreadyDone {
			sb.WriteString("  [REVERIFY] 已 done 节点重新举证并通过，保持 done。\n")
		}
		if prereq {
			if n.Scope == model.ScopeTodo {
				sb.WriteString("  scope=todo：前置 TODO 节点无我方代码门禁，直接标记 done。\n")
			} else {
				sb.WriteString(fmt.Sprintf("  scope=%s：外部/协作者节点无我方代码门禁，直接标记 done。\n", n.Scope))
			}
			if unmock {
				writeUnmockResult(&sb, switched, stale)
			} else {
				writeMockedEdgeHint(&sb, id, mocked)
			}
		} else if force {
			sb.WriteString("  [FORCE] 已使用 --force 跳过 4 道客观门禁。\n")
		} else {
			sb.WriteString("  4 道客观门禁: 前置完结 / 零 Mock 债 / 来源依据与批注闭环 / 代码干净 全部 PASS\n")
		}
		if len(evidence) > 0 {
			sb.WriteString("  evidence: " + strings.Join(evidence, ", ") + "\n")
		}
		if len(unlocked) > 0 {
			sb.WriteString("  解锁下游: " + strings.Join(unlocked, ", ") + "\n")
		}
		sb.WriteString("  下一步: `reqboard dispatch` 继续推进；全部完成后会返回 QUIESCENT。\n")
		ctx.Emit(sb.String(), map[string]interface{}{
			"ok": true, "node_id": id, "status": n.Status, "external": external,
			"todo": n.Scope == model.ScopeTodo, "prerequisite": prereq,
			"forced": force, "evidence": n.Evidence, "unlocked": unlocked,
			"mocked_edges": mocked, "unmocked_edges": switched, "stale_nodes": stale,
			"reverified": alreadyDone, "replaced_conclusions": len(removedConclusions),
			"replaced_evidence": removedConclusions,
		})
		return nil
	})
}

func checkCompletionScope(n *model.Node) *Error {
	if n.Status == model.StatusDeprecated || n.Status == model.StatusProposed || n.Scope == model.ScopeOutOfScope {
		return fail("cannot complete node %s (scope=%s, status=%s)", n.ID, n.Scope, n.Status)
	}
	return nil
}

// releaseNodeLeases drops active leases for a node once it leaves in_progress
// (done / implemented / mocked / reviewed / pending / fail) so finished or
// failed workers never block subsequent dispatch waves or mask Orphan Diffs.
func releaseNodeLeases(ctx *Ctx, id, trigger string) {
	bindings, err := ctx.Store.LoadBindings()
	if err != nil || bindings == nil {
		return
	}
	before := len(bindings.Leases)
	bindings.RemoveLeases(id)
	if len(bindings.Leases) == before {
		return
	}
	_ = ctx.Store.SaveBindings(bindings)
	_ = ctx.Store.AppendEvent(ctx.event("lease.release", id, trigger))
}

func allUpstreamDone(dag *model.DAG, id string) bool {
	for _, ed := range dag.InEdges(id) {
		if !model.BlockingEdge(ed.Kind) {
			continue
		}
		from := dag.Node(ed.From)
		if from == nil || from.Status != model.StatusDone {
			return false
		}
	}
	return true
}

func applyEvidence(ev *model.Evidence, items []string) {
	for _, e := range items {
		e = strings.TrimSpace(e)
		if e == "" {
			continue
		}
		switch {
		case strings.HasPrefix(e, "trace_id:"):
			ev.TraceIDs = appendUniqueStr(ev.TraceIDs, strings.TrimPrefix(e, "trace_id:"))
		case strings.HasPrefix(e, "logid:"):
			// `logid:` is accepted as a generic alias for trace IDs.
			ev.TraceIDs = appendUniqueStr(ev.TraceIDs, strings.TrimPrefix(e, "logid:"))
		case strings.HasPrefix(e, "test:"):
			ev.TestCases = appendUniqueStr(ev.TestCases, strings.TrimPrefix(e, "test:"))
		case strings.HasPrefix(e, "tc:"):
			ev.TestCases = appendUniqueStr(ev.TestCases, strings.TrimPrefix(e, "tc:"))
		default:
			ev.Extra = appendUniqueStr(ev.Extra, e)
		}
	}
}

func appendUniqueStr(in []string, s string) []string {
	s = strings.TrimSpace(s)
	if s == "" {
		return in
	}
	for _, x := range in {
		if x == s {
			return in
		}
	}
	return append(in, s)
}

// collectConclusions returns every stored item that is a structured conclusion
// (or an unreadable explicit .json conclusion attempt), across all buckets.
func collectConclusions(ev *model.Evidence, root string) []string {
	var out []string
	collect := func(items []string) {
		for _, item := range items {
			_, isConclusion, err := evidence.Parse(item, root)
			if isConclusion || err != nil {
				out = append(out, item)
			}
		}
	}
	collect(ev.TraceIDs)
	collect(ev.TestCases)
	collect(ev.Extra)
	return out
}

// hasStructuredConclusion reports whether items contain at least one readable
// structured conclusion. A malformed or unreadable attempt does not count.
func hasStructuredConclusion(items []string, root string) bool {
	for _, item := range items {
		c, ok, err := evidence.Parse(item, root)
		if ok && err == nil && c != nil {
			return true
		}
	}
	return false
}

// dropConclusions removes previously stored structured conclusions from every
// evidence bucket while preserving ordinary trace IDs, test cases and free-form
// notes. Callers must validate the replacement first (see
// hasStructuredConclusion) so a failed conclusion cannot be erased silently.
func dropConclusions(ev *model.Evidence, root string) {
	keep := func(items []string) []string {
		if len(items) == 0 {
			return items
		}
		out := items[:0]
		for _, item := range items {
			_, isConclusion, err := evidence.Parse(item, root)
			if isConclusion || err != nil {
				continue
			}
			out = append(out, item)
		}
		return out
	}
	ev.TraceIDs = keep(ev.TraceIDs)
	ev.TestCases = keep(ev.TestCases)
	ev.Extra = keep(ev.Extra)
}

// evidenceAudit renders removed evidence for the event log so a replacement can
// be reconstructed later. It is bounded to keep event lines small.
func evidenceAudit(items []string) string {
	if len(items) == 0 {
		return "none"
	}
	s := strings.Join(items, " | ")
	const max = 600
	if len(s) > max {
		s = s[:max] + "…"
	}
	return fmt.Sprintf("%d[%s]", len(items), s)
}

// logEvidenceReplacement appends a dedicated audit event for an explicit
// replacement so the dropped evidence is recoverable from events.jsonl.
func logEvidenceReplacement(ctx *Ctx, id string, removed []string) {
	if len(removed) == 0 {
		return
	}
	_ = ctx.Store.AppendEvent(ctx.event("evidence.replace", id, evidenceAudit(removed)))
}

func doneAction(alreadyDone bool) string {
	if alreadyDone {
		return "done.reverify"
	}
	return "done"
}

func doneDetail(alreadyDone bool, evidenceItems []string, removedConclusions []string) string {
	if alreadyDone {
		return fmt.Sprintf("reverify pass evidence=%d replaced=%s", len(evidenceItems), evidenceAudit(removedConclusions))
	}
	detail := strings.Join(evidenceItems, "; ")
	if len(removedConclusions) > 0 {
		// Record the explicit replacement in the event log for auditability.
		return fmt.Sprintf("replaced=%s %s", evidenceAudit(removedConclusions), detail)
	}
	return detail
}

func sourceViolations(n *model.Node, doc *prd.Document, sources map[string]*prd.Document, ignored map[string]bool) []gate.Violation {
	if n.Scope != model.ScopeMine || hasLiveSourceBasis(n, doc, sources, ignored) {
		return nil
	}
	return []gate.Violation{{
		Gate: 3, Code: "missing_source_basis",
		Message:    fmt.Sprintf("节点 %s 缺少有效来源锚点或 decision", n.ID),
		Correction: fmt.Sprintf("补齐并绑定需求依据：`reqboard node update %s --add-prd-ref <anchor>`", n.ID),
	}}
}

// hasLiveSourceBasis requires a decision carrying a verbatim quote or an anchor
// that resolves to current source text.
func hasLiveSourceBasis(n *model.Node, doc *prd.Document, sources map[string]*prd.Document, ignored map[string]bool) bool {
	if n == nil {
		return false
	}
	for _, r := range n.Refs {
		if r.Kind == model.RefDecision && strings.TrimSpace(r.Quote) != "" {
			return true
		}
	}
	for _, ref := range n.PRDRefs {
		if ignored[ref] {
			continue
		}
		if blk, _ := anchorBlock(ref, doc, sources); blk != nil {
			return true
		}
	}
	return false
}
