package cmd

import (
	"fmt"
	"strings"

	"reqboard/internal/model"
	"reqboard/internal/prd"
	"reqboard/internal/store"
)

func nodeList(a *Args) *Error {
	ctx, e := NewCtx(a)
	if e != nil {
		return e
	}
	dag, derr := ctx.Store.LoadDAG()
	if derr != nil {
		return fail("%v", derr)
	}
	bindings, berr := ctx.Store.LoadBindings()
	if berr != nil {
		return fail("%v", berr)
	}
	wantScope := strings.TrimSpace(a.Str("scope"))
	wantStatus := strings.TrimSpace(a.Str("status"))
	onlyStale := a.Bool("stale")

	bindCount := map[string]int{}
	for _, b := range bindings.Bindings {
		bindCount[b.NodeID]++
	}
	type item struct {
		ID          string   `json:"id"`
		Scope       string   `json:"scope"`
		Status      string   `json:"status"`
		Stale       bool     `json:"stale"`
		StaleReason string   `json:"stale_reason,omitempty"`
		Hold        bool     `json:"hold"`
		PRDCount    int      `json:"prd_refs_count"`
		BindCount   int      `json:"bindings_count"`
		OpenNotes   int      `json:"open_notes"`
		PendingMks  int      `json:"pending_mocks"`
		Tags        []string `json:"tags,omitempty"`
		Title       string   `json:"title"`
	}
	var rows []item
	var sb strings.Builder
	for _, n := range dag.Nodes {
		if wantScope != "" && n.Scope != wantScope {
			continue
		}
		if wantStatus != "" && n.Status != wantStatus {
			continue
		}
		if onlyStale && !n.Stale {
			continue
		}
		row := item{
			ID:          n.ID,
			Scope:       n.Scope,
			Status:      n.Status,
			Stale:       n.Stale,
			StaleReason: n.StaleReason,
			Hold:        n.Hold,
			PRDCount:    len(n.PRDRefs),
			BindCount:   bindCount[n.ID],
			OpenNotes:   len(n.OpenNotes()),
			PendingMks:  len(n.PendingMocks()),
			Tags:        n.Tags,
			Title:       n.Title,
		}
		rows = append(rows, row)
		flags := ""
		if row.Stale {
			flags += " stale"
			if row.StaleReason != "" {
				flags += fmt.Sprintf("(%s)", row.StaleReason)
			}
		}
		if row.Hold {
			flags += " hold"
		}
		if row.OpenNotes > 0 {
			flags += fmt.Sprintf(" notes=%d", row.OpenNotes)
		}
		if row.PendingMks > 0 {
			flags += fmt.Sprintf(" mocks=%d", row.PendingMks)
		}
		sb.WriteString(fmt.Sprintf("%-28s | %-12s | %-17s | prd=%-3d bind=%-3d%s | %s\n",
			row.ID, row.Scope, row.Status, row.PRDCount, row.BindCount, flags, row.Title))
	}
	header := fmt.Sprintf("[REQBOARD NODES] %d/%d 节点\n", len(rows), len(dag.Nodes))
	ctx.Emit(header+sb.String(), map[string]interface{}{"ok": true, "total": len(dag.Nodes), "count": len(rows), "nodes": rows})
	return nil
}

type nodeEdgeView struct {
	ID        string `json:"id"`
	PeerID    string `json:"peer_id"`
	PeerTitle string `json:"peer_title,omitempty"`
	PeerScope string `json:"peer_scope,omitempty"`
	Kind      string `json:"kind"`
	Note      string `json:"note,omitempty"`
}

type prdBlockSnippet struct {
	Anchor      string `json:"anchor"`
	SourceID    string `json:"source_id"`
	SourceTitle string `json:"source_title,omitempty"`
	Section     string `json:"section,omitempty"`
	Text        string `json:"text,omitempty"`
	Missing     bool   `json:"missing,omitempty"`
}

type nodeNeighborView struct {
	ID          string   `json:"id"`
	Title       string   `json:"title"`
	Scope       string   `json:"scope"`
	Status      string   `json:"status"`
	Relation    string   `json:"relation"` // upstream | downstream
	EdgeKind    string   `json:"edge_kind"`
	EdgeNote    string   `json:"edge_note,omitempty"`
	Description string   `json:"description,omitempty"`
	Bindings    []string `json:"bindings,omitempty"`
}

type nodeShowView struct {
	Node        *model.Node        `json:"node"`
	Constraints []model.Constraint `json:"constraints,omitempty"`
	InEdges     []nodeEdgeView     `json:"in_edges"`
	OutEdges  []nodeEdgeView     `json:"out_edges"`
	Bindings  []model.Binding    `json:"bindings"`
	PRDBlocks []prdBlockSnippet  `json:"prd_blocks"`
	Neighbors []nodeNeighborView `json:"neighbors,omitempty"`
	History   []store.Event      `json:"history,omitempty"`
}

func resolvePRDBlockSnippet(ref string, dag *model.DAG, mainDoc *prd.Document, sourceDocs map[string]*prd.Document) prdBlockSnippet {
	b, prefix := anchorBlock(ref, mainDoc, sourceDocs)
	srcTitle := "主 PRD"
	if prefix != "" && prefix != prd.DefaultPrefix {
		if src := dag.Source(prefix); src != nil {
			srcTitle = src.Title
		} else {
			srcTitle = prefix
		}
	} else if prefix == "" {
		prefix = prd.DefaultPrefix
	}
	if b == nil {
		return prdBlockSnippet{Anchor: ref, SourceID: prefix, SourceTitle: srcTitle, Missing: true}
	}
	return prdBlockSnippet{
		Anchor:      b.Anchor,
		SourceID:    prefix,
		SourceTitle: srcTitle,
		Section:     b.Section,
		Text:        b.Text,
	}
}

// normalizeNodeIDs flattens repeated and comma-separated node ids, trims
// blanks and removes duplicates while preserving the caller's order.
func normalizeNodeIDs(raw []string) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, item := range raw {
		for _, part := range strings.Split(item, ",") {
			id := strings.TrimSpace(part)
			if id == "" || seen[id] {
				continue
			}
			seen[id] = true
			out = append(out, id)
		}
	}
	return out
}

func nodeShow(a *Args, ids []string) *Error {
	if len(ids) == 0 {
		return fail("node show 需要至少一个节点 ID")
	}
	ctx, e := NewCtx(a)
	if e != nil {
		return e
	}
	dag, derr := ctx.Store.LoadDAG()
	if derr != nil {
		return fail("%v", derr)
	}
	bindings, berr := ctx.Store.LoadBindings()
	if berr != nil {
		return fail("%v", berr)
	}
	mainDoc := loadPRDDoc(ctx)
	sourceDocs := loadSourceDocs(ctx, dag)
	showNeighbors := a.Bool("neighbors")
	showHistory := a.Bool("history")

	views := make([]nodeShowView, 0, len(ids))
	var sb strings.Builder
	for idx, rawID := range ids {
		n, ne := findNodeOrFail(dag, rawID)
		if ne != nil {
			return ne
		}
		inEdges := []nodeEdgeView{}
		outEdges := []nodeEdgeView{}
		for _, ed := range dag.Edges {
			if ed.To == n.ID {
				peer := dag.Node(ed.From)
				ev := nodeEdgeView{ID: ed.ID, PeerID: ed.From, Kind: ed.Kind, Note: ed.Note}
				if peer != nil {
					ev.PeerTitle = peer.Title
					ev.PeerScope = peer.Scope
				}
				inEdges = append(inEdges, ev)
			}
			if ed.From == n.ID {
				peer := dag.Node(ed.To)
				ev := nodeEdgeView{ID: ed.ID, PeerID: ed.To, Kind: ed.Kind, Note: ed.Note}
				if peer != nil {
					ev.PeerTitle = peer.Title
					ev.PeerScope = peer.Scope
				}
				outEdges = append(outEdges, ev)
			}
		}
		nodeBindings := bindings.BindingsForNode(n.ID)
		if nodeBindings == nil {
			nodeBindings = []model.Binding{}
		}
		blocks := make([]prdBlockSnippet, 0, len(n.PRDRefs))
		for _, ref := range n.PRDRefs {
			blocks = append(blocks, resolvePRDBlockSnippet(ref, dag, mainDoc, sourceDocs))
		}
		var neighbors []nodeNeighborView
		if showNeighbors {
			appendNeighbor := func(relation string, ed nodeEdgeView) {
				peer := dag.Node(ed.PeerID)
				if peer == nil {
					return
				}
				var bindSummary []string
				for _, b := range bindings.BindingsForNode(peer.ID) {
					sym := b.Symbol
					if sym == "" {
						sym = "(file)"
					}
					bindSummary = append(bindSummary, fmt.Sprintf("%s:%s::%s", b.Repo, b.File, sym))
				}
				neighbors = append(neighbors, nodeNeighborView{
					ID:          peer.ID,
					Title:       peer.Title,
					Scope:       peer.Scope,
					Status:      peer.Status,
					Relation:    relation,
					EdgeKind:    ed.Kind,
					EdgeNote:    ed.Note,
					Description: peer.Description,
					Bindings:    bindSummary,
				})
			}
			for _, ed := range inEdges {
				appendNeighbor("upstream", ed)
			}
			for _, ed := range outEdges {
				appendNeighbor("downstream", ed)
			}
		}
		var history []store.Event
		if showHistory {
			history, _ = ctx.Store.EventsForNode(n.ID, 10)
		}
		globalCs, partialCs := dag.ConstraintsForNode(n)
		applicableCs := append(append([]model.Constraint{}, globalCs...), partialCs...)
		views = append(views, nodeShowView{
			Node:        n,
			Constraints: applicableCs,
			InEdges:     inEdges,
			OutEdges:    outEdges,
			Bindings:    nodeBindings,
			PRDBlocks:   blocks,
			Neighbors:   neighbors,
			History:     history,
		})

		if idx > 0 {
			sb.WriteString("\n" + strings.Repeat("-", 72) + "\n")
		}
		sb.WriteString(fmt.Sprintf("[REQBOARD NODE] %s  %s\n", n.ID, n.Title))
		sb.WriteString(fmt.Sprintf("  scope=%s status=%s stale=%v hold=%v", n.Scope, n.Status, n.Stale, n.Hold))
		if len(n.Tags) > 0 {
			sb.WriteString(" tags=" + strings.Join(n.Tags, ","))
		}
		if n.SessionID != "" {
			sb.WriteString(" session=" + n.SessionID)
		}
		sb.WriteString("\n")
		if n.Stale && n.StaleReason != "" {
			sb.WriteString("  stale_reason: " + n.StaleReason + "\n")
		}
		if n.Description != "" {
			sb.WriteString("  description:\n")
			for _, line := range strings.Split(n.Description, "\n") {
				sb.WriteString("    " + line + "\n")
			}
		}
		if len(applicableCs) > 0 {
			sb.WriteString("  constraints:\n")
			for _, c := range applicableCs {
				sb.WriteString("    - " + formatConstraintLine(c) + "\n")
			}
		}
		if len(inEdges) > 0 {
			sb.WriteString("  in_edges:\n")
			for _, ed := range inEdges {
				sb.WriteString(fmt.Sprintf("    <- %s [%s] %s (%s)", ed.PeerID, ed.Kind, ed.PeerTitle, ed.ID))
				if ed.Note != "" {
					sb.WriteString(" · " + ed.Note)
				}
				sb.WriteString("\n")
			}
		}
		if len(outEdges) > 0 {
			sb.WriteString("  out_edges:\n")
			for _, ed := range outEdges {
				sb.WriteString(fmt.Sprintf("    -> %s [%s] %s (%s)", ed.PeerID, ed.Kind, ed.PeerTitle, ed.ID))
				if ed.Note != "" {
					sb.WriteString(" · " + ed.Note)
				}
				sb.WriteString("\n")
			}
		}
		sb.WriteString(fmt.Sprintf("  prd_refs (%d):\n", len(blocks)))
		for _, blk := range blocks {
			if blk.Missing {
				sb.WriteString(fmt.Sprintf("    - @%s [MISSING]\n", blk.Anchor))
				continue
			}
			sec := blk.Section
			if sec != "" {
				sec = " § " + sec
			}
			sb.WriteString(fmt.Sprintf("    - @%s [%s%s]: %s\n", blk.Anchor, blk.SourceTitle, sec, strings.ReplaceAll(strings.TrimSpace(blk.Text), "\n", " / ")))
		}
		if len(n.Refs) > 0 {
			sb.WriteString(fmt.Sprintf("  refs (%d):\n", len(n.Refs)))
			for _, r := range n.Refs {
				sb.WriteString(fmt.Sprintf("    - %s [%s] %s\n", r.ID, r.Kind, r.Title))
			}
		}
		if len(n.SelfMocks) > 0 {
			sb.WriteString(fmt.Sprintf("  self_mocks (%d):\n", len(n.SelfMocks)))
			for _, m := range n.SelfMocks {
				sb.WriteString(fmt.Sprintf("    - %s resolved=%v: %s\n", m.ID, m.Resolved, m.Desc))
			}
		}
		if len(n.ReviewNotes) > 0 {
			sb.WriteString(fmt.Sprintf("  review_notes (%d):\n", len(n.ReviewNotes)))
			for _, rn := range n.ReviewNotes {
				sb.WriteString(fmt.Sprintf("    - %s [%s/%s] %s\n", rn.ID, rn.Author, rn.Status, rn.Comment))
			}
		}
		sb.WriteString(fmt.Sprintf("  bindings (%d):\n", len(nodeBindings)))
		for _, b := range nodeBindings {
			sym := b.Symbol
			if sym == "" {
				sym = "(file)"
			}
			sb.WriteString(fmt.Sprintf("    - %s %s:%s::%s role=%s\n", b.ID, b.Repo, b.File, sym, b.Role))
		}
		if showNeighbors {
			sb.WriteString(fmt.Sprintf("  neighbors (%d):\n", len(neighbors)))
			for _, nb := range neighbors {
				dir := "<-"
				if nb.Relation == "downstream" {
					dir = "->"
				}
				sb.WriteString(fmt.Sprintf("    %s %s [%s/%s, edge=%s] %s\n", dir, nb.ID, nb.Scope, nb.Status, nb.EdgeKind, nb.Title))
				if nb.EdgeNote != "" {
					sb.WriteString("       edge_note: " + nb.EdgeNote + "\n")
				}
				if nb.Description != "" {
					lines := strings.Split(strings.TrimSpace(nb.Description), "\n")
					if len(lines) > 2 {
						lines = append(lines[:2], "…")
					}
					sb.WriteString("       desc: " + strings.Join(lines, " / ") + "\n")
				}
				if len(nb.Bindings) > 0 {
					shown := nb.Bindings
					extra := ""
					if len(shown) > 8 {
						extra = fmt.Sprintf(" (+%d)", len(shown)-8)
						shown = shown[:8]
					}
					sb.WriteString("       bindings: " + strings.Join(shown, ", ") + extra + "\n")
				}
			}
		}
		if showHistory {
			sb.WriteString(fmt.Sprintf("  history (%d):\n", len(history)))
			for _, ev := range history {
				sb.WriteString(fmt.Sprintf("    - %s [%s] %s %s\n", ev.TS, ev.Actor, ev.Action, ev.Detail))
			}
		}
	}

	if len(views) == 1 {
		v := views[0]
		payload := map[string]interface{}{
			"ok":         true,
			"node":       v.Node,
			"in_edges":   v.InEdges,
			"out_edges":  v.OutEdges,
			"bindings":   v.Bindings,
			"prd_blocks": v.PRDBlocks,
		}
		if showNeighbors {
			payload["neighbors"] = v.Neighbors
		}
		if showHistory {
			payload["history"] = v.History
		}
		ctx.Emit(sb.String(), payload)
	} else {
		ctx.Emit(sb.String(), map[string]interface{}{"ok": true, "count": len(views), "nodes": views})
	}
	return nil
}
