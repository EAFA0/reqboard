package cmd

import (
	"fmt"
	"sort"
	"strings"

	"reqboard/internal/audit"
	"reqboard/internal/model"
	"reqboard/internal/plan"
	"reqboard/internal/prd"
	"reqboard/internal/sched"
)

type prdBlockView struct {
	Anchor   string   `json:"anchor"`
	Kind     string   `json:"kind"`
	Level    int      `json:"level,omitempty"`
	Section  string   `json:"section"`
	Text     string   `json:"text"`
	Coverage string   `json:"coverage"` // covered | ignored | out_of_scope | unmapped | heading
	NodeIDs  []string `json:"node_ids,omitempty"`
}

func runStatus(a *Args, rest []string) *Error {
	ctx, e := NewCtx(a)
	if e != nil {
		return e
	}
	compact := a.Bool("compact")
	text, data, err := buildStatusOpts(ctx, nil, compact)
	if err != nil {
		return err
	}
	if compact {
		data = compactStatusPayload(data)
	}
	ctx.Emit(text, data)
	return nil
}

// compactStatusPayload strips UI-only fields (full PRD/source paragraph bodies,
// canvas coordinates, ignored file lists, verbose event history, and duplicate
// blocker prose) so Agents querying `reqboard status --compact --json` save 75%+ tokens.
func compactStatusPayload(full map[string]interface{}) map[string]interface{} {
	out := map[string]interface{}{
		"ok":               true,
		"requirement_name": full["requirement_name"],
		"status_counts":    full["status_counts"],
		"constraints":      full["constraints"],
		"human_actions":    full["human_actions"],
		"dag_warnings":     full["dag_warnings"],
	}
	if dp, ok := full["dispatch"].(*sched.Plan); ok && dp != nil {
		compactDispatch := map[string]interface{}{
			"status":       dp.Status,
			"max_parallel": dp.MaxParallel,
			"items":        dp.Items,
			"deferred":     dp.Deferred,
			"active":       dp.Active,
		}
		out["dispatch"] = compactDispatch
	}
	if prdMap, ok := full["prd"].(map[string]interface{}); ok {
		out["coverage"] = prdMap["coverage"]
	}
	if dag, ok := full["dag"].(*model.DAG); ok && dag != nil {
		nodes := make([]map[string]interface{}, 0, len(dag.Nodes))
		for _, n := range dag.Nodes {
			item := map[string]interface{}{
				"id":     n.ID,
				"title":  n.Title,
				"scope":  n.Scope,
				"status": n.Status,
			}
			if n.Stale {
				item["stale"] = true
				if n.StaleReason != "" {
					item["stale_reason"] = n.StaleReason
				}
			}
			if n.Hold {
				item["hold"] = true
			}
			if len(n.PRDRefs) > 0 {
				item["prd_refs"] = n.PRDRefs
			}
			if len(n.Tags) > 0 {
				item["tags"] = n.Tags
			}
			if open := len(n.OpenNotes()); open > 0 {
				item["open_notes"] = open
			}
			nodes = append(nodes, item)
		}
		edges := make([]map[string]interface{}, 0, len(dag.Edges))
		for _, e := range dag.Edges {
			edges = append(edges, map[string]interface{}{
				"id": e.ID, "from": e.From, "to": e.To, "kind": e.Kind,
			})
		}
		out["nodes"] = nodes
		out["edges"] = edges
	}
	if chk, ok := full["check"].(map[string]interface{}); ok {
		buckets, _ := chk["buckets"].(map[string]interface{})
		out["check"] = map[string]interface{}{
			"changed_files": chk["changed_files"],
			"violations":    chk["violations"],
			"orphan":        buckets["orphan"],
			"to_delete":     buckets["to_delete"],
			"broken":        buckets["broken_bindings"],
			"forbidden":     buckets["forbidden"],
		}
	}
	return out
}

func buildStatus(ctx *Ctx) (string, map[string]interface{}, *Error) {
	return buildStatusOpts(ctx, nil, false)
}

func buildStatusOpts(ctx *Ctx, cachedRep *audit.Report, compact bool) (string, map[string]interface{}, *Error) {
	cfg, cerr := ctx.Store.LoadConfig()
	if cerr != nil {
		return "", nil, fail("%v", cerr)
	}
	dag, derr := ctx.Store.LoadDAG()
	if derr != nil {
		return "", nil, fail("%v", derr)
	}
	bindings, berr := ctx.Store.LoadBindings()
	if berr != nil {
		return "", nil, fail("%v", berr)
	}
	doc := loadPRDDoc(ctx)
	sourceDocs := loadSourceDocs(ctx, dag)
	ignoredAnchors := ignoredAnchorSet(dag)
	rep := cachedRep
	if rep == nil {
		rep = audit.Run(cfg, ctx.Root, dag, bindings, audit.Options{All: true})
	}
	dispatchPlan := sched.Compute(dag, bindings, rep, sched.Options{
		MaxParallel: dag.Orchestrator.MaxParallel, SessionID: dag.Orchestrator.SessionID,
		HasSource: func(n *model.Node) bool { return hasLiveSourceBasis(n, doc, sourceDocs, ignoredAnchors) },
	})
	events, _ := ctx.Store.Events(20)

	refs := map[string][]string{}
	for _, n := range dag.Nodes {
		if n.Status == model.StatusDeprecated {
			continue
		}
		for _, r := range n.PRDRefs {
			refs[r] = append(refs[r], n.ID)
		}
	}
	ignored := map[string]bool{}
	for _, r := range dag.IgnoredPRDRefs {
		ignored[r] = true
	}
	blocks := []prdBlockView{}
	cov := map[string]interface{}{}
	covSummary := plan.ComputeCoverage(dag, doc)
	if doc != nil && !compact {
		for _, b := range doc.Blocks {
			state, nodeIDs := plan.BlockCoverage(dag, b)
			blocks = append(blocks, prdBlockView{
				Anchor:   b.Anchor,
				Kind:     b.Kind,
				Level:    b.Level,
				Section:  b.Section,
				Text:     b.Text,
				Coverage: state,
				NodeIDs:  nodeIDs,
			})
		}
	}
	total, covered, ignoredN, outN := covSummary.Total, covSummary.Covered, covSummary.Ignored, covSummary.OutOfScope
	unmapped := covSummary.Unmapped
	unmappedN := len(unmapped)
	percent := covSummary.Percent
	cov["total"] = total
	cov["covered"] = covered
	cov["mine_covered"] = covSummary.MineCovered
	cov["external_covered"] = covSummary.ExternalCovered
	cov["ignored"] = ignoredN
	cov["out_of_scope"] = outN
	cov["unmapped"] = unmappedN
	cov["unmapped_anchors"] = unmapped
	cov["percent"] = percent

	// Supplemental sources are rendered as their own tabs in the board snapshot.
	sourceViews := []map[string]interface{}{}
	referencedSourceBlocks := 0
	if !compact {
		orderedSources := append([]model.Source{}, dag.Sources...)
		sort.SliceStable(orderedSources, func(i, j int) bool { return orderedSources[i].ID < orderedSources[j].ID })
		for i := range orderedSources {
			s := &orderedSources[i]
			sdoc := sourceDocs[s.ID]
			sblocks := []map[string]interface{}{}
			if sdoc != nil {
				for _, b := range sdoc.Blocks {
					ids := append([]string{}, refs[b.Anchor]...)
					sort.Strings(ids)
					if len(ids) > 0 && b.Kind != prd.KindHeading {
						referencedSourceBlocks++
					}
					covState := ""
					if ignored[b.Anchor] {
						covState = "ignored"
					}
					sblocks = append(sblocks, map[string]interface{}{
						"anchor": b.Anchor, "kind": b.Kind, "level": b.Level,
						"text": b.Text, "node_ids": ids, "coverage": covState,
					})
				}
			}
			sourceViews = append(sourceViews, map[string]interface{}{
				"id": s.ID, "title": s.Title, "kind": s.Kind, "url": s.URL,
				"file": sourceFile(s), "blocks": sblocks,
			})
		}
	}

	statusCount := map[string]int{}
	stale, holds := 0, 0
	for _, n := range dag.Nodes {
		statusCount[n.Status]++
		if n.Stale {
			stale++
		}
		if n.Hold {
			holds++
		}
	}
	knownStatuses := []string{
		model.StatusDone, model.StatusReviewed, model.StatusImplemented,
		model.StatusMocked, model.StatusInProgress, model.StatusChangesRequested,
		model.StatusPending, model.StatusProposed, model.StatusDeprecated,
	}
	knownTotal := 0
	for _, s := range knownStatuses {
		knownTotal += statusCount[s]
	}
	otherStatus := len(dag.Nodes) - knownTotal
	undoDepth, redoDepth := ctx.Store.UndoDepth(), ctx.Store.RedoDepth()

	orchState := dag.Orchestrator.State
	if dispatchPlan.Status == "QUIESCENT" {
		orchState = "quiescent"
	} else if dispatchPlan.Status == "READY" || len(dispatchPlan.Active) > 0 {
		orchState = "running"
	}

	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("[REQBOARD STATUS] %s  @ %s\n", dag.RequirementName, ctx.Root))
	sb.WriteString(fmt.Sprintf("  Orchestrator: %s (session=%s, max_parallel=%d)\n", orchState, dag.Orchestrator.SessionID, dag.Orchestrator.MaxParallel))
	sb.WriteString(fmt.Sprintf("  Nodes: %d total | done %d | reviewed %d | implemented %d | mocked %d | in_progress %d | changes_requested %d | pending %d | proposed %d | deprecated %d",
		len(dag.Nodes), statusCount[model.StatusDone], statusCount[model.StatusReviewed], statusCount[model.StatusImplemented],
		statusCount[model.StatusMocked], statusCount[model.StatusInProgress], statusCount[model.StatusChangesRequested],
		statusCount[model.StatusPending], statusCount[model.StatusProposed], statusCount[model.StatusDeprecated]))
	if otherStatus != 0 {
		sb.WriteString(fmt.Sprintf(" | other %d", otherStatus))
	}
	sb.WriteString("\n")
	sb.WriteString(fmt.Sprintf("  stale=%d  hold=%d  edges=%d  undo=%d  redo=%d\n", stale, holds, len(dag.Edges), undoDepth, redoDepth))
	sb.WriteString(fmt.Sprintf("  PRD coverage: %.1f%% (%d/%d 段，本方 %d，外部 %d，忽略 %d，红线 %d)，Unmapped %d\n", percent, covered+ignoredN+outN, total, covSummary.MineCovered, covSummary.ExternalCovered, ignoredN, outN, unmappedN))
	sb.WriteString(fmt.Sprintf("  补充来源: %d 个（%d 段被节点引用；不参与主 PRD 覆盖率考核）\n", len(dag.Sources), referencedSourceBlocks))
	sb.WriteString(fmt.Sprintf("  Diff: attributed=%d orphan=%d to_delete=%d leased=%d broken=%d forbidden=%d other_authors=%d (changed_files=%d)\n",
		len(rep.Attributed), len(rep.Orphan), len(rep.ToDelete), len(rep.Leased), len(rep.Broken), len(rep.Forbidden), len(rep.OtherAuthors), rep.ChangedFiles))
	if !compact {
		sb.WriteString(fmt.Sprintf("  Diff filter: exclude_tests=%t only_my_commits=%t include_globs=%d ignore_globs=%d ignored_files=%d\n",
			rep.Filter.ExcludeTests, rep.Filter.OnlyMyCommits, len(rep.Filter.IncludeGlobs), len(rep.Filter.IgnoreGlobs), len(rep.Ignored)))
	}
	if len(rep.OtherAuthors) > 0 && !compact {
		names := collectEntryAuthors(rep.OtherAuthors)
		authorHint := ""
		if len(names) > 0 {
			authorHint = "（" + strings.Join(names, ", ") + "）"
		}
		sb.WriteString(fmt.Sprintf("  已隐藏他人提交 %d 处%s（不计入告警）\n", len(rep.OtherAuthors), authorHint))
	}
	if len(rep.Forbidden) > 0 {
		sb.WriteString("  [FORBIDDEN] ")
		var parts []string
		for i, fh := range rep.Forbidden {
			if i >= 3 {
				parts = append(parts, "…")
				break
			}
			parts = append(parts, fmt.Sprintf("[%s]%s:%s", fh.ConstraintID, fh.Repo, fh.File))
		}
		sb.WriteString(strings.Join(parts, ", ") + "\n")
	}
	if len(rep.Orphan) > 0 {
		sb.WriteString("  [ORPHAN] ")
		var parts []string
		for i, x := range rep.Orphan {
			if i >= 3 {
				parts = append(parts, "…")
				break
			}
			parts = append(parts, fmt.Sprintf("%s:%s::%s", x.Repo, x.File, x.Symbol))
		}
		sb.WriteString(strings.Join(parts, ", ") + "\n")
	}
	if len(rep.ToDelete) > 0 {
		sb.WriteString("  [TO-DELETE] ")
		var parts []string
		for i, x := range rep.ToDelete {
			if i >= 3 {
				parts = append(parts, "…")
				break
			}
			parts = append(parts, fmt.Sprintf("%s:%s::%s", x.Repo, x.File, x.Symbol))
		}
		sb.WriteString(strings.Join(parts, ", ") + "\n")
	}
	if dispatchPlan.Status == "QUIESCENT" {
		sb.WriteString(fmt.Sprintf("  Dispatch: QUIESCENT (waiting_approval=%d, waiting_review=%d, waiting_external=%d, waiting_todo=%d, circuit_broken=%d, out_of_scope=%d)\n",
			len(dispatchPlan.Blocked.WaitingApproval), len(dispatchPlan.Blocked.WaitingReview),
			len(dispatchPlan.Blocked.WaitingExternal), len(dispatchPlan.Blocked.WaitingTodo),
			len(dispatchPlan.Blocked.CircuitBroken), len(dispatchPlan.Blocked.OutOfScope)))
	} else {
		sb.WriteString(fmt.Sprintf("  Dispatch: %s (items=%d, deferred=%d, active=%d, waiting_external=%d, waiting_todo=%d)\n",
			dispatchPlan.Status, len(dispatchPlan.Items), len(dispatchPlan.Deferred),
			len(dispatchPlan.Active), len(dispatchPlan.Blocked.WaitingExternal),
			len(dispatchPlan.Blocked.WaitingTodo)))
	}
	dagWarnings := detectDAGWarnings(dag, bindings, doc, sourceDocs)
	if len(dagWarnings) > 0 {
		sb.WriteString("  [DAG 异味告警]（非阻断，建议核对）:\n")
		for _, w := range dagWarnings {
			sb.WriteString(fmt.Sprintf("    - %s (%s): %s\n", w.NodeID, w.Title, w.Message))
		}
	}
	if len(events) > 0 && !compact {
		sb.WriteString("  最近事件:\n")
		start := len(events) - 5
		if start < 0 {
			start = 0
		}
		for _, ev := range events[start:] {
			sb.WriteString(fmt.Sprintf("    - %s [%s] %s %s\n", ev.TS, ev.Actor, ev.Action, ev.Detail))
		}
	}

	data := map[string]interface{}{
		"ok":               true,
		"root":             ctx.Root,
		"requirement_name": dag.RequirementName,
		"generated_at":     model.Now(),
		"undo_depth":       undoDepth,
		"redo_depth":       redoDepth,
		"status_counts":    statusCount,
		"config":           cfg,
		"dag":              dag,
		"prd": map[string]interface{}{
			"blocks": blocks, "coverage": cov, "ignored": dag.IgnoredPRDRefs,
		},
		"sources":  sourceViews,
		"bindings": bindings.Bindings,
		"leases":   bindings.Leases,
		"check": map[string]interface{}{
			"changed_files": rep.ChangedFiles,
			"violations":    rep.Violations,
			"buckets": map[string]interface{}{
				"attributed":      rep.Attributed,
				"orphan":          rep.Orphan,
				"other_authors":   rep.OtherAuthors,
				"to_delete":       rep.ToDelete,
				"leased":          rep.Leased,
				"broken_bindings": rep.Broken,
				"forbidden":       rep.Forbidden,
			},
			"node_stats":    rep.NodeStats,
			"repos":         rep.Repos,
			"ignored_files": rep.Ignored,
		},
		"filter": rep.Filter,
		"orchestrator": map[string]interface{}{
			"session_id":       dag.Orchestrator.SessionID,
			"state":            orchState,
			"max_parallel":     dag.Orchestrator.MaxParallel,
			"last_dispatch_at": dag.Orchestrator.LastDispatchAt,
		},
		"dispatch":      dispatchPlan,
		"human_actions": sched.ComputeHumanActions(dag),
		"dag_warnings":  dagWarnings,
		"constraints":   dag.EffectiveConstraints(),
		"events":        events,
	}
	return sb.String(), data, nil
}

type dagWarning struct {
	Code     string `json:"code"`
	Severity string `json:"severity,omitempty"`
	NodeID   string `json:"node_id"`
	Title    string `json:"title"`
	Message  string `json:"message"`
}

// detectUnanchoredMineWarnings flags active mine nodes that lack a valid source
// basis (neither a live prd_ref nor a human decision ref), matching `done` and
// `plan import` gate semantics. proposed nodes are exempt.
func detectUnanchoredMineWarnings(dag *model.DAG) []dagWarning {
	if dag == nil {
		return nil
	}
	ignored := ignoredAnchorSet(dag)
	var out []dagWarning
	for _, n := range dag.Nodes {
		if n.Scope != model.ScopeMine || n.Status == model.StatusDeprecated || n.Status == model.StatusProposed {
			continue
		}
		if !model.NodeHasLiveSourceBasis(n, ignored) {
			out = append(out, dagWarning{
				Code:     "unanchored_mine_node",
				Severity: "warning",
				NodeID:   n.ID,
				Title:    n.Title,
				Message: fmt.Sprintf("节点 %s（%s）未关联有效需求来源（prd_refs 或人类 decision 拍板），完结门禁会拦截；请补充 prd_refs 或由人类记录 decision 拍板",
					n.ID, n.Title),
			})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].NodeID < out[j].NodeID })
	return out
}

func detectOrphanPrerequisiteWarnings(dag *model.DAG) []dagWarning {
	if dag == nil {
		return nil
	}
	mineIDs := map[string]bool{}
	for _, n := range dag.Nodes {
		if n.Status != model.StatusDeprecated && n.Scope == model.ScopeMine {
			mineIDs[n.ID] = true
		}
	}
	toMine := map[string]int{}
	for _, e := range dag.Edges {
		if mineIDs[e.To] {
			toMine[e.From]++
		}
	}
	var out []dagWarning
	for _, n := range dag.Nodes {
		if n.Status == model.StatusDeprecated || toMine[n.ID] != 0 {
			continue
		}
		switch n.Scope {
		case model.ScopeExternal, model.ScopeCollaborator:
			out = append(out, dagWarning{
				Code:    "orphan_prerequisite",
				NodeID:  n.ID,
				Title:   n.Title,
				Message: "外部/协作者前置节点没有指向任何我方 mine 节点的出边（→ 0）；若确实阻塞某功能请补连依赖边，若只是他端独立工作且不阻塞我方请改为 out_of_scope 或删除",
			})
		case model.ScopeTodo:
			out = append(out, dagWarning{
				Code:    "orphan_todo",
				NodeID:  n.ID,
				Title:   n.Title,
				Message: "TODO 节点没有指向任何我方 mine 节点的出边（→ 0，含仅连向其他 TODO 的边）；若确实阻塞某功能请直连对应 mine 节点，若不阻塞编码请删除该节点",
			})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].NodeID < out[j].NodeID })
	return out
}

func detectDAGWarnings(dag *model.DAG, bindings *model.Bindings, mainDoc *prd.Document, sourceDocs map[string]*prd.Document) []dagWarning {
	var out []dagWarning
	out = append(out, detectOrphanPrerequisiteWarnings(dag)...)
	out = append(out, detectMisplacedReviewNoteWarnings(dag, bindings)...)
	out = append(out, detectOpenReviewOnDoneWarnings(dag)...)
	out = append(out, detectUnanchoredMineWarnings(dag)...)
	return out
}

// extractReviewTargetSymbol reduces a review-note target to the symbol name.
// It accepts `Symbol`, `Type.Method` and `repo:file::Symbol`, taking the last
// non-empty colon-separated segment.
func extractReviewTargetSymbol(target string) string {
	s := strings.TrimSpace(target)
	if s == "" {
		return ""
	}
	parts := strings.Split(s, ":")
	for i := len(parts) - 1; i >= 0; i-- {
		if p := strings.TrimSpace(parts[i]); p != "" {
			return p
		}
	}
	return ""
}

func bindingsContainSymbol(list []model.Binding, symbol string) bool {
	if symbol == "" {
		return false
	}
	for _, b := range list {
		if b.Symbol == symbol || strings.HasSuffix(b.Symbol, "."+symbol) {
			return true
		}
	}
	return false
}

// detectMisplacedReviewNoteWarnings flags open review notes whose target symbol
// is no longer bound to this node but is clearly bound to another active mine
// node. This is the common symptom after splitting one node into several.
func detectMisplacedReviewNoteWarnings(dag *model.DAG, bindings *model.Bindings) []dagWarning {
	if dag == nil || bindings == nil {
		return nil
	}
	nodeBindings := map[string][]model.Binding{}
	for _, n := range dag.Nodes {
		if n.Scope != model.ScopeMine || n.Status == model.StatusDeprecated {
			continue
		}
		nodeBindings[n.ID] = bindings.BindingsForNode(n.ID)
	}
	var out []dagWarning
	for _, n := range dag.Nodes {
		current, ok := nodeBindings[n.ID]
		if !ok {
			continue
		}
		for _, r := range n.ReviewNotes {
			if r.Status != "open" {
				continue
			}
			symbol := extractReviewTargetSymbol(r.Target)
			if symbol == "" || bindingsContainSymbol(current, symbol) {
				continue
			}
			var owners []string
			for otherID, list := range nodeBindings {
				if otherID == n.ID {
					continue
				}
				if bindingsContainSymbol(list, symbol) {
					owners = append(owners, otherID)
				}
			}
			if len(owners) == 0 {
				continue
			}
			sort.Strings(owners)
			out = append(out, dagWarning{
				Code:     "misplaced_review_note",
				Severity: "warning",
				NodeID:   n.ID,
				Title:    n.Title,
				Message: fmt.Sprintf("节点 %s 的未解决批注 %s 目标 %q 已不在本节点，而在 %s 中；建议执行 reqboard node review %s --move %s --to %s 或关闭",
					n.ID, r.ID, r.Target, strings.Join(owners, ", "), n.ID, r.ID, owners[0]),
			})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].NodeID != out[j].NodeID {
			return out[i].NodeID < out[j].NodeID
		}
		return out[i].Message < out[j].Message
	})
	return out
}

// detectOpenReviewOnDoneWarnings flags done/reviewed nodes that still carry
// open review notes. implemented is intentionally excluded: it is the normal
// hand-off state while waiting for a human review pass.
func detectOpenReviewOnDoneWarnings(dag *model.DAG) []dagWarning {
	if dag == nil {
		return nil
	}
	var out []dagWarning
	for _, n := range dag.Nodes {
		if n.Scope != model.ScopeMine || n.Status == model.StatusDeprecated {
			continue
		}
		if n.Status != model.StatusDone && n.Status != model.StatusReviewed {
			continue
		}
		notes := n.OpenNotes()
		if len(notes) == 0 {
			continue
		}
		ids := make([]string, 0, len(notes))
		for _, r := range notes {
			ids = append(ids, r.ID)
		}
		out = append(out, dagWarning{
			Code:     "open_review_on_done",
			Severity: "warning",
			NodeID:   n.ID,
			Title:    n.Title,
			Message: fmt.Sprintf("节点 %s（%s）已 %s 但仍有 %d 条未解决 Review 批注（%s）；请关闭已修复批注，或回退返工处理",
				n.ID, n.Title, n.Status, len(notes), strings.Join(ids, ", ")),
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].NodeID < out[j].NodeID })
	return out
}
