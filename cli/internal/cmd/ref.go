package cmd

import (
	"fmt"
	"strings"

	"reqboard/internal/model"
)

func runRef(a *Args, rest []string) *Error {
	pos := a.Pos()
	if len(pos) == 0 {
		return &Error{Code: 2, Msg: "usage: reqboard ref add|remove ...", Text: refUsage()}
	}
	switch pos[0] {
	case "add":
		if len(pos) < 2 {
			return fail("usage: reqboard ref add <node_id> --title \"...\" [--kind url|meeting|decision|chat] [--url \"https://...\"] [--quote \"...\"]")
		}
		return refAdd(a, pos[1])
	case "remove", "rm":
		if len(pos) < 3 {
			return fail("usage: reqboard ref remove <node_id> <ref_id>")
		}
		return refRemove(a, pos[1], pos[2])
	}
	return &Error{Code: 2, Msg: "unknown ref subcommand " + pos[0], Text: refUsage()}
}

func refUsage() string {
	return `用法:
  reqboard ref add <node_id> --title "..." [--kind url|meeting|decision|chat] [--url "https://..."] [--quote "..."]
    # --kind decision（拍板结论）必须提供非空 --quote 原话，在 claim / review-pack 中置顶注入，优先级最高。
  reqboard ref remove <node_id> <ref_id>
`
}

// mutateRefAdd validates and appends an ExternalRef to nodeID in memory (shared by `ref add` and `plan patch`).
func mutateRefAdd(ctx *Ctx, dag *model.DAG, nodeID, kind, title, url, quote string) (model.ExternalRef, *Error) {
	n, ne := findNodeOrFail(dag, strings.TrimSpace(nodeID))
	if ne != nil {
		return model.ExternalRef{}, ne
	}
	title = strings.TrimSpace(title)
	if title == "" {
		return model.ExternalRef{}, fail("title is required")
	}
	kind = strings.TrimSpace(kind)
	if kind == "" {
		kind = model.RefURL
	}
	if !model.ValidRefKind(kind) {
		return model.ExternalRef{}, fail("invalid kind %q (url|meeting|decision|chat)", kind)
	}
	url = strings.TrimSpace(url)
	if url != "" && !isHTTPURL(url) {
		return model.ExternalRef{}, fail("invalid url %q (only http(s) links are accepted)", url)
	}
	quote = strings.TrimSpace(quote)
	if kind == model.RefDecision && quote == "" {
		return model.ExternalRef{}, fail("--kind decision 必须提供非空 --quote 原话（禁止无原话空口自造拍板结论）")
	}
	used := map[string]bool{}
	for _, r := range n.Refs {
		used[r.ID] = true
	}
	ref := model.ExternalRef{
		ID: model.NewSequentialID("rf", used), Kind: kind, Title: title,
		URL: url, Quote: quote, AddedAt: model.Now(),
	}
	n.Refs = append(n.Refs, ref)
	n.UpdatedAt = model.Now()
	return ref, nil
}

// mutateRefRemove validates and removes refID from nodeID in memory (shared by `ref remove` and `plan patch`).
func mutateRefRemove(ctx *Ctx, dag *model.DAG, nodeID, refID string) (model.ExternalRef, *Error) {
	n, ne := findNodeOrFail(dag, strings.TrimSpace(nodeID))
	if ne != nil {
		return model.ExternalRef{}, ne
	}
	refID = strings.TrimSpace(refID)
	idx := -1
	for i := range n.Refs {
		if n.Refs[i].ID == refID {
			idx = i
			break
		}
	}
	if idx < 0 {
		return model.ExternalRef{}, fail("ref %q not found on node %s", refID, n.ID)
	}
	removed := n.Refs[idx]
	n.Refs = append(append([]model.ExternalRef{}, n.Refs[:idx]...), n.Refs[idx+1:]...)
	n.UpdatedAt = model.Now()
	return removed, nil
}

func refAdd(a *Args, nodeID string) *Error {
	ctx, e := NewCtx(a)
	if e != nil {
		return e
	}
	return ctx.WithLock(func() *Error {
		dag, derr := ctx.Store.LoadDAG()
		if derr != nil {
			return fail("%v", derr)
		}
		ref, err := mutateRefAdd(ctx, dag, nodeID, a.Str("kind"), a.Str("title"), a.Str("url"), a.Str("quote"))
		if err != nil {
			return err
		}
		if err := ctx.SaveDAG(dag, "ref.add", nodeID, fmt.Sprintf("%s [%s] %s", ref.ID, ref.Kind, ref.Title)); err != nil {
			return err
		}
		var sb strings.Builder
		sb.WriteString(fmt.Sprintf("[REQBOARD REF ADD] %s -> %s  %s\n", nodeID, ref.ID, ref.Title))
		sb.WriteString(fmt.Sprintf("  kind=%s\n", ref.Kind))
		if ref.URL != "" {
			sb.WriteString("  url: " + ref.URL + "\n")
		}
		if ref.Quote != "" {
			sb.WriteString("  quote: " + ref.Quote + "\n")
		}
		sb.WriteString("  `reqboard claim " + nodeID + "` 会自动注入该依据。\n")
		ctx.Emit(sb.String(), map[string]interface{}{"ok": true, "node_id": nodeID, "ref": ref})
		return nil
	})
}

func refRemove(a *Args, nodeID, refID string) *Error {
	ctx, e := NewCtx(a)
	if e != nil {
		return e
	}
	return ctx.WithLock(func() *Error {
		dag, derr := ctx.Store.LoadDAG()
		if derr != nil {
			return fail("%v", derr)
		}
		removed, err := mutateRefRemove(ctx, dag, nodeID, refID)
		if err != nil {
			return err
		}
		if err := ctx.SaveDAG(dag, "ref.remove", nodeID, fmt.Sprintf("%s %s", refID, removed.Title)); err != nil {
			return err
		}
		ctx.Emit(fmt.Sprintf("[REQBOARD REF REMOVE] %s - %s  %s\n", nodeID, refID, removed.Title),
			map[string]interface{}{"ok": true, "node_id": nodeID, "removed": removed})
		return nil
	})
}
