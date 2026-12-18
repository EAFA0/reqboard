package cmd

import (
	"fmt"
	"strings"

	"reqboard/internal/model"
)

func runEdge(a *Args, rest []string) *Error {
	pos := a.Pos()
	if len(pos) == 0 {
		return &Error{Code: 2, Msg: "usage: reqboard edge add|update|remove ..."}
	}
	switch pos[0] {
	case "add":
		return edgeAdd(a)
	case "update":
		if len(pos) < 2 {
			return fail("usage: reqboard edge update <edge-id> [--kind ...] [--note ...]")
		}
		return edgeUpdate(a, pos[1])
	case "remove", "rm", "delete":
		if len(pos) < 2 {
			return fail("usage: reqboard edge remove <edge-id>")
		}
		return edgeRemove(a, pos[1])
	}
	return &Error{Code: 2, Msg: "unknown edge subcommand " + pos[0]}
}

// mutateEdgeAdd validates and adds an edge in memory (shared by `edge add` and `plan patch`).
func mutateEdgeAdd(ctx *Ctx, dag *model.DAG, id, from, to, kind, note string, checkCycle bool) (*model.Edge, *Error) {
	from, to = strings.TrimSpace(from), strings.TrimSpace(to)
	if from == "" || to == "" {
		return nil, fail("from and to are required")
	}
	kind = strings.TrimSpace(kind)
	if kind == "" {
		kind = model.EdgeHard
	}
	if !model.ValidEdgeKind(kind) {
		return nil, fail("invalid kind %q (hard|mocked|stale|discovered)", kind)
	}
	fromNode, ne := findNodeOrFail(dag, from)
	if ne != nil {
		return nil, ne
	}
	toNode, ne := findNodeOrFail(dag, to)
	if ne != nil {
		return nil, ne
	}
	if from == to {
		return nil, fail("self edge is not allowed (%s)", from)
	}
	if err := checkEdgeWriteAllowed(ctx.Actor, fromNode, toNode, note); err != nil {
		return nil, err
	}
	for _, e := range dag.Edges {
		if e.From == from && e.To == to {
			return nil, fail("edge already exists: %s (%s -> %s, %s); use edge update", e.ID, from, to, e.Kind)
		}
	}
	if checkCycle && reachable(dag, to, from) {
		return nil, &Error{Code: 1, Msg: "edge would create a cycle", Text: fmt.Sprintf("[REQBOARD BLOCKED] 添加 %s -> %s 会形成环（%s 已可达 %s）。\n  -> DAG 必须无环；请调整依赖方向。\n", from, to, to, from)}
	}
	used := dag.EdgeIDSet()
	id = strings.TrimSpace(id)
	if id == "" {
		id = model.NewID("ed", used, from, to, kind, model.Now())
	} else if used[id] {
		return nil, fail("edge id %q already exists", id)
	}
	edge := &model.Edge{ID: id, From: from, To: to, Kind: kind, Note: note, UpdatedBy: ctx.Actor, UpdatedAt: model.Now()}
	dag.AddEdge(edge)
	return edge, nil
}

// mutateEdgeUpdate validates and updates an edge in memory (shared by `edge update` and `plan patch`).
func mutateEdgeUpdate(ctx *Ctx, dag *model.DAG, id string, kindPtr, notePtr *string) (*model.Edge, []string, []string, *Error) {
	id = strings.TrimSpace(id)
	edge := dag.Edge(id)
	if edge == nil {
		return nil, nil, nil, fail("edge not found: %s", id)
	}
	if kindPtr == nil && notePtr == nil {
		return nil, nil, nil, fail("no update flags provided (kind or note)")
	}
	var changed []string
	oldKind := edge.Kind
	if kindPtr != nil {
		k := strings.TrimSpace(*kindPtr)
		if !model.ValidEdgeKind(k) {
			return nil, nil, nil, fail("invalid kind %q (hard|mocked|stale|discovered)", k)
		}
		edge.Kind = k
		changed = append(changed, "kind="+k)
	}
	if notePtr != nil {
		if err := checkNonHumanText(ctx.Actor, model.ValidateEdgeNote(*notePtr)); err != nil {
			return nil, nil, nil, err
		}
		edge.Note = *notePtr
		changed = append(changed, "note")
	}
	edge.UpdatedBy = ctx.Actor
	edge.UpdatedAt = model.Now()
	var staleNodes []string
	if oldKind == model.EdgeMocked && edge.Kind != model.EdgeMocked {
		reason := fmt.Sprintf("入边 %s 刚从 mocked 改为 %s，需拆 Mock 并重核 %s 的对接契约", edge.ID, edge.Kind, edge.From)
		staleNodes = markMockEdgeTransitionStale(dag, edge, reason)
	}
	return edge, changed, staleNodes, nil
}

// mutateEdgeRemove removes an edge in memory and marks downstream stale if it was mocked.
func mutateEdgeRemove(dag *model.DAG, id string) (*model.Edge, []string, *Error) {
	id = strings.TrimSpace(id)
	edge := dag.Edge(id)
	if edge == nil {
		return nil, nil, fail("edge not found: %s", id)
	}
	var staleNodes []string
	if edge.Kind == model.EdgeMocked {
		reason := fmt.Sprintf("入边 %s（mocked，来自 %s）已被移除，请确认下游是否仍残留 Mock 代码", edge.ID, edge.From)
		staleNodes = markMockEdgeTransitionStale(dag, edge, reason)
	}
	dag.RemoveEdge(id)
	return edge, staleNodes, nil
}

func edgeAdd(a *Args) *Error {
	ctx, e := NewCtx(a)
	if e != nil {
		return e
	}
	return ctx.WithLock(func() *Error {
		dag, derr := ctx.Store.LoadDAG()
		if derr != nil {
			return fail("%v", derr)
		}
		edge, err := mutateEdgeAdd(ctx, dag, a.Str("id"), a.Str("from"), a.Str("to"), a.Str("kind"), a.Str("note"), true)
		if err != nil {
			return err
		}
		if err := ctx.SaveDAG(dag, "edge.add", edge.To, fmt.Sprintf("%s -> %s (%s)", edge.From, edge.To, edge.Kind)); err != nil {
			return err
		}
		var sb strings.Builder
		sb.WriteString(fmt.Sprintf("[REQBOARD EDGE ADD] %s  %s -> %s  kind=%s\n", edge.ID, edge.From, edge.To, edge.Kind))
		switch edge.Kind {
		case model.EdgeMocked:
			sb.WriteString("  [MOCK] 该链路已标记 mocked：下游 done 将被锁死，claim 会自动注入此备注。\n")
			if edge.Note != "" {
				sb.WriteString("  备注: " + edge.Note + "\n")
			}
		case model.EdgeStale:
			sb.WriteString("  [STALE] 该契约待重核，会阻塞下游 done。\n")
		case model.EdgeDiscovered:
			sb.WriteString("  [DISCOVERED] 非阻断溯源边。\n")
		}
		ctx.Emit(sb.String(), map[string]interface{}{"ok": true, "edge": edge})
		return nil
	})
}

func edgeUpdate(a *Args, id string) *Error {
	ctx, e := NewCtx(a)
	if e != nil {
		return e
	}
	return ctx.WithLock(func() *Error {
		dag, derr := ctx.Store.LoadDAG()
		if derr != nil {
			return fail("%v", derr)
		}
		var kindPtr, notePtr *string
		if a.Has("kind") {
			v := a.Str("kind")
			kindPtr = &v
		}
		if a.Has("note") {
			v := a.Str("note")
			notePtr = &v
		}
		edge, changed, staleNodes, err := mutateEdgeUpdate(ctx, dag, id, kindPtr, notePtr)
		if err != nil {
			return err
		}
		if err := ctx.SaveDAG(dag, "edge.update", edge.To, strings.Join(changed, ", ")); err != nil {
			return err
		}
		var sb strings.Builder
		sb.WriteString(fmt.Sprintf("[REQBOARD EDGE UPDATE] %s  %s -> %s  kind=%s\n", id, edge.From, edge.To, edge.Kind))
		if len(staleNodes) > 0 {
			sb.WriteString("  [AUTO STALE] 已把下游节点标 stale: " + strings.Join(staleNodes, ", ") + "\n")
			sb.WriteString("  -> 拆完 Mock 后运行 `reqboard check --node " + edge.To + "` 与 `reqboard done " + edge.To + "`。\n")
		}
		if edge.Note != "" {
			sb.WriteString("  备注: " + edge.Note + "\n")
		}
		ctx.Emit(sb.String(), map[string]interface{}{"ok": true, "edge": edge, "stale_nodes": staleNodes})
		return nil
	})
}

func edgeRemove(a *Args, id string) *Error {
	ctx, e := NewCtx(a)
	if e != nil {
		return e
	}
	return ctx.WithLock(func() *Error {
		dag, derr := ctx.Store.LoadDAG()
		if derr != nil {
			return fail("%v", derr)
		}
		edge, staleNodes, err := mutateEdgeRemove(dag, id)
		if err != nil {
			return err
		}
		if err := ctx.SaveDAG(dag, "edge.remove", edge.To, fmt.Sprintf("%s -> %s", edge.From, edge.To)); err != nil {
			return err
		}
		msg := fmt.Sprintf("[REQBOARD EDGE REMOVE] %s  %s -> %s 已删除\n", id, edge.From, edge.To)
		if len(staleNodes) > 0 {
			msg += "  [AUTO STALE] 原 mocked 入边已移除，已把下游节点标 stale: " + strings.Join(staleNodes, ", ") + "\n"
		}
		ctx.Emit(msg, map[string]interface{}{"ok": true, "edge_id": id, "stale_nodes": staleNodes})
		return nil
	})
}

func reachable(dag *model.DAG, start, goal string) bool {
	seen := map[string]bool{start: true}
	queue := []string{start}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		if cur == goal {
			return true
		}
		for _, e := range dag.Edges {
			if e.From == cur && !seen[e.To] {
				seen[e.To] = true
				queue = append(queue, e.To)
			}
		}
	}
	return false
}
