package cmd

import (
	"fmt"
	"io"
	"os"
	"sort"
	"strings"

	"reqboard/internal/model"
	"reqboard/internal/plan"
	"reqboard/internal/prd"
)

func runPRD(a *Args, rest []string) *Error {
	pos := a.Pos()
	if len(pos) == 0 {
		return &Error{Code: 2, Msg: "usage: reqboard prd init|sync|show|search|ignore ...", Text: "用法: reqboard prd init <src.md|-> [--reinit-anchors] | prd sync <new.md|-> | prd show [<anchor>...] [--unmapped] | prd search <keyword> | prd ignore <p:x> [<p:y>...]"}
	}
	switch pos[0] {
	case "init":
		if len(pos) < 2 {
			return fail("usage: reqboard prd init <src.md|->")
		}
		return prdInit(a, pos[1])
	case "sync":
		if len(pos) < 2 {
			return fail("usage: reqboard prd sync <new.md|->")
		}
		return prdSync(a, pos[1])
	case "show":
		return prdShow(a, pos[1:])
	case "search":
		return prdSearch(a, pos[1:])
	case "ignore", "unignore":
		if len(pos) < 2 {
			return fail("usage: reqboard prd ignore <p:x> [<p:y>...] [--undo]")
		}
		undo := pos[0] == "unignore" || a.Bool("undo")
		return prdIgnoreMany(a, pos[1:], undo)
	}
	return &Error{Code: 2, Msg: "unknown prd subcommand " + pos[0], Text: "用法: reqboard prd init|sync|show|search|ignore"}
}

func buildAnchorNodeMap(dag *model.DAG) map[string][]string {
	refNodes := map[string][]string{}
	for _, n := range dag.Nodes {
		for _, r := range n.PRDRefs {
			refNodes[r] = append(refNodes[r], n.ID)
		}
	}
	for k := range refNodes {
		sort.Strings(refNodes[k])
	}
	return refNodes
}

func prdShow(a *Args, anchors []string) *Error {
	showUnmapped := a.Bool("unmapped")
	if !showUnmapped && len(anchors) == 0 {
		return &Error{Code: 2, Msg: "usage: reqboard prd show <anchor...> | --unmapped", Text: "用法: reqboard prd show <anchor...> | reqboard prd show --unmapped [--json]"}
	}
	ctx, e := NewCtx(a)
	if e != nil {
		return e
	}
	dag, derr := ctx.Store.LoadDAG()
	if derr != nil {
		return fail("%v", derr)
	}
	mainDoc := loadPRDDoc(ctx)
	sourceDocs := loadSourceDocs(ctx, dag)

	var targets []string
	if showUnmapped {
		if mainDoc == nil {
			return fail(".reqboard/prd.md 为空或缺失")
		}
		targets = append(targets, unmappedAnchors(dag, mainDoc)...)
	}
	if len(anchors) > 0 {
		targets = append(targets, normalizeAnchorList(anchors)...)
	}
	targets = dedupStrings(targets)

	refNodes := buildAnchorNodeMap(dag)

	type showBlock struct {
		Anchor      string   `json:"anchor"`
		SourceID    string   `json:"source_id"`
		SourceTitle string   `json:"source_title,omitempty"`
		Kind        string   `json:"kind"`
		Section     string   `json:"section,omitempty"`
		Text        string   `json:"text"`
		NodeIDs     []string `json:"node_ids,omitempty"`
	}
	outBlocks := make([]showBlock, 0, len(targets))
	var missing []string
	for _, ref := range targets {
		b, prefix := anchorBlock(ref, mainDoc, sourceDocs)
		if b == nil {
			missing = append(missing, ref)
			continue
		}
		snip := resolvePRDBlockSnippet(ref, dag, mainDoc, sourceDocs)
		_ = prefix
		outBlocks = append(outBlocks, showBlock{
			Anchor:      b.Anchor,
			SourceID:    snip.SourceID,
			SourceTitle: snip.SourceTitle,
			Kind:        b.Kind,
			Section:     b.Section,
			Text:        b.Text,
			NodeIDs:     refNodes[b.Anchor],
		})
	}
	if len(missing) > 0 {
		return fail("PRD anchor(s) not found: %s", strings.Join(missing, ", "))
	}

	var sb strings.Builder
	if showUnmapped && len(outBlocks) == 0 {
		sb.WriteString("[REQBOARD PRD] 无 Unmapped 段落。\n")
	} else {
		sb.WriteString(fmt.Sprintf("[REQBOARD PRD] %d 个段落\n", len(outBlocks)))
	}
	for _, blk := range outBlocks {
		sec := ""
		if blk.Section != "" {
			sec = " § " + blk.Section
		}
		nodesInfo := ""
		if len(blk.NodeIDs) > 0 {
			nodesInfo = " | nodes=" + strings.Join(blk.NodeIDs, ",")
		}
		sb.WriteString(fmt.Sprintf("\n<!-- @%s --> [%s%s%s]\n%s\n", blk.Anchor, blk.SourceTitle, sec, nodesInfo, blk.Text))
	}
	ctx.Emit(sb.String(), map[string]interface{}{"ok": true, "count": len(outBlocks), "blocks": outBlocks})
	return nil
}

func prdSearch(a *Args, terms []string) *Error {
	query := strings.TrimSpace(strings.Join(terms, " "))
	if query == "" {
		return &Error{Code: 2, Msg: "usage: reqboard prd search <keyword> [--json]", Text: "用法: reqboard prd search <keyword> [--json]"}
	}
	ctx, e := NewCtx(a)
	if e != nil {
		return e
	}
	dag, derr := ctx.Store.LoadDAG()
	if derr != nil {
		return fail("%v", derr)
	}
	mainDoc := loadPRDDoc(ctx)
	sourceDocs := loadSourceDocs(ctx, dag)
	refNodes := buildAnchorNodeMap(dag)
	ignoredSet := ignoredAnchorSet(dag)
	includeIgnored := a.Bool("include-ignored")
	qLower := strings.ToLower(query)

	type matchBlock struct {
		Anchor      string   `json:"anchor"`
		SourceID    string   `json:"source_id"`
		SourceTitle string   `json:"source_title,omitempty"`
		Kind        string   `json:"kind"`
		Section     string   `json:"section,omitempty"`
		Text        string   `json:"text"`
		NodeIDs     []string `json:"node_ids,omitempty"`
		Ignored     bool     `json:"ignored,omitempty"`
	}
	var matches []matchBlock
	skippedIgnored := 0
	scanDoc := func(sourceID, sourceTitle string, doc *prd.Document) {
		if doc == nil {
			return
		}
		for _, b := range doc.Blocks {
			if strings.TrimSpace(b.Text) == "" {
				continue
			}
			if !strings.Contains(strings.ToLower(b.Text), qLower) && !strings.Contains(strings.ToLower(b.Section), qLower) {
				continue
			}
			if ignoredSet[b.Anchor] && !includeIgnored {
				skippedIgnored++
				continue
			}
			matches = append(matches, matchBlock{
				Anchor:      b.Anchor,
				SourceID:    sourceID,
				SourceTitle: sourceTitle,
				Kind:        b.Kind,
				Section:     b.Section,
				Text:        b.Text,
				NodeIDs:     refNodes[b.Anchor],
				Ignored:     ignoredSet[b.Anchor],
			})
		}
	}
	scanDoc(prd.DefaultPrefix, "主 PRD", mainDoc)
	for _, s := range dag.Sources {
		scanDoc(s.ID, s.Title, sourceDocs[s.ID])
	}

	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("[REQBOARD PRD SEARCH] %q -> 命中 %d 段", query, len(matches)))
	if skippedIgnored > 0 {
		sb.WriteString(fmt.Sprintf("（已跳过 %d 段已忽略/作废段落；加 --include-ignored 可查看）", skippedIgnored))
	}
	sb.WriteString("\n")
	limit := len(matches)
	if limit > 40 {
		limit = 40
	}
	for _, m := range matches[:limit] {
		sec := ""
		if m.Section != "" {
			sec = " § " + m.Section
		}
		nodesInfo := ""
		if len(m.NodeIDs) > 0 {
			nodesInfo = " | nodes=" + strings.Join(m.NodeIDs, ",")
		}
		ignTag := ""
		if m.Ignored {
			ignTag = " [IGNORED]"
		}
		sb.WriteString(fmt.Sprintf("\n<!-- @%s --> [%s%s%s]%s\n%s\n", m.Anchor, m.SourceTitle, sec, nodesInfo, ignTag, m.Text))
	}
	if len(matches) > limit {
		sb.WriteString(fmt.Sprintf("\n… 共命中 %d 段，仅展示前 %d 段（完整列表见 --json）。\n", len(matches), limit))
	}
	ctx.Emit(sb.String(), map[string]interface{}{
		"ok": true, "query": query, "count": len(matches), "skipped_ignored": skippedIgnored, "matches": matches,
	})
	return nil
}

func ignoredAnchorSet(dag *model.DAG) map[string]bool {
	set := map[string]bool{}
	if dag == nil {
		return set
	}
	for _, r := range dag.IgnoredPRDRefs {
		if r != "" {
			set[r] = true
		}
	}
	return set
}

func readMarkdownFileOrStdin(path string) ([]byte, error) {
	if path == "-" {
		return io.ReadAll(os.Stdin)
	}
	return os.ReadFile(path)
}

func prdInit(a *Args, srcPath string) *Error {
	ctx, e := NewCtx(a)
	if e != nil {
		return e
	}
	src, err := readMarkdownFileOrStdin(srcPath)
	if err != nil {
		return fail("read %s: %v", srcPath, err)
	}
	doc, perr := prd.Parse(src)
	if perr != nil {
		return fail("parse PRD: %v", perr)
	}
	return ctx.WithLock(func() *Error {
		old, readErr := ctx.Store.ReadFile("prd.md")
		hasExisting := readErr == nil && strings.TrimSpace(string(old)) != ""
		// Only the explicit --reinit-anchors flag may destroy existing anchors.
		// Do not accept a generic --force alias here: silently rebuilding
		// anchors would break every dag.json prd_refs reference.
		reinit := a.Bool("reinit-anchors")
		if hasExisting && !reinit {
			return &Error{Code: 1, Msg: "prd.md already has content", Text: "[REQBOARD BLOCKED] .reqboard/prd.md 已有内容；重新初始化会重建锚点并打断 dag.json 全图 prd_refs 引用。\n  -> 增量更新请使用 `reqboard prd sync <new.md|->`（默认自动对齐旧锚点）。\n  -> 确需销毁并重建全部锚点请显式传 `--reinit-anchors`。\n"}
		}
		if err := ctx.Store.SavePRD(doc.Render()); err != nil {
			return fail("write prd.md: %v", err)
		}
		_ = ctx.Store.AppendEvent(ctx.event("prd.init", "", fmt.Sprintf("anchored %d blocks", len(doc.Blocks))))
		var sb strings.Builder
		sb.WriteString(fmt.Sprintf("[REQBOARD PRD INIT] %s -> .reqboard/prd.md\n", srcPath))
		sb.WriteString(fmt.Sprintf("  块数: %d（标题 %d）\n", len(doc.Blocks), len(doc.Heading)))
		sb.WriteString("  锚点示例:\n")
		for i, b := range doc.Blocks {
			if i >= 5 {
				break
			}
			sb.WriteString(fmt.Sprintf("    <!-- @%s --> %s\n", b.Anchor, prd.Summary(b)))
		}
		sb.WriteString("  下一步: `reqboard plan import <plan.json>` 或 `reqboard node add ...`\n")
		data := map[string]interface{}{
			"ok":       true,
			"path":     ctx.Store.PRDPath(),
			"blocks":   len(doc.Blocks),
			"headings": len(doc.Heading),
			"anchors":  doc.Anchors(),
		}
		ctx.Emit(sb.String(), data)
		return nil
	})
}

func prdSync(a *Args, newPath string) *Error {
	ctx, e := NewCtx(a)
	if e != nil {
		return e
	}
	src, err := readMarkdownFileOrStdin(newPath)
	if err != nil {
		return fail("read %s: %v", newPath, err)
	}
	newDoc, perr := prd.Parse(src)
	if perr != nil {
		return fail("parse PRD: %v", perr)
	}
	return ctx.WithLock(func() *Error {
		oldRaw, err := ctx.Store.ReadFile("prd.md")
		if err != nil {
			return fail("read .reqboard/prd.md: %v", err)
		}
		oldDoc, perr := prd.Parse(oldRaw)
		if perr != nil {
			return fail("parse existing prd.md: %v", perr)
		}
		res := prd.Sync(oldDoc, newDoc)
		dag, derr := ctx.Store.LoadDAG()
		if derr != nil {
			return fail("%v", derr)
		}

		reasonByAnchor := map[string]string{}
		for _, p := range res.Modified {
			reasonByAnchor[p.Old.Anchor] = fmt.Sprintf("PRD 段落 %s 已修改: %s", p.Old.Anchor, prd.Summary(p.New))
		}
		for _, b := range res.Deleted {
			reasonByAnchor[b.Anchor] = fmt.Sprintf("PRD 段落 %s 已删除，请确认是否 deprecated", b.Anchor)
		}
		affected := cascadeStale(dag, reasonByAnchor)

		if err := ctx.Store.SavePRD(newDoc.Render()); err != nil {
			return fail("write prd.md: %v", err)
		}
		dag.Touch()
		if err := ctx.Store.SaveDAG(dag); err != nil {
			return fail("save dag.json: %v", err)
		}
		_ = ctx.Store.AppendEvent(ctx.event("prd.sync", "", fmt.Sprintf("modified=%d added=%d deleted=%d stale=%d", len(res.Modified), len(res.Added), len(res.Deleted), len(affected))))

		unmapped := unmappedAnchors(dag, newDoc)
		var sb strings.Builder
		sb.WriteString(fmt.Sprintf("[REQBOARD PRD SYNC] %s\n", newPath))
		sb.WriteString(fmt.Sprintf("  未变 %d 段，修改 %d 段，新增 %d 段，删除 %d 段\n", res.Unchanged, len(res.Modified), len(res.Added), len(res.Deleted)))
		if len(res.Modified) > 0 {
			sb.WriteString("\n  修改段落（关联节点及下游已级联 stale）:\n")
			for _, p := range res.Modified {
				sb.WriteString(fmt.Sprintf("    - %s  %s\n", p.New.Anchor, prd.Summary(p.New)))
			}
		}
		if len(res.Added) > 0 {
			sb.WriteString("\n  新增段落（Unmapped PRD，需建节点或忽略）:\n")
			for _, b := range res.Added {
				if b.Kind == prd.KindHeading {
					continue
				}
				sb.WriteString(fmt.Sprintf("    - %s  %s\n", b.Anchor, prd.Summary(b)))
			}
		}
		if len(res.Deleted) > 0 {
			sb.WriteString("\n  删除段落（请确认是否 deprecated 并清理残骸）:\n")
			for _, b := range res.Deleted {
				sb.WriteString(fmt.Sprintf("    - %s  %s\n", b.Anchor, prd.Summary(b)))
			}
		}
		if len(affected) > 0 {
			sb.WriteString("\n  已标 stale 节点:\n")
			ids := sortedKeys(affected)
			for _, id := range ids {
				sb.WriteString(fmt.Sprintf("    - %s: %s\n", id, affected[id]))
			}
		}
		if len(unmapped) > 0 {
			sb.WriteString("\n  Unmapped PRD 清单: " + strings.Join(unmapped, ", ") + "\n")
		}
		sb.WriteString("\n  下一步: 对修改段对应节点重新核对实现；新增段用 `reqboard node add --prd-ref <p:x>` 或 `reqboard prd ignore <p:x>`。\n")

		modified := []map[string]interface{}{}
		for _, p := range res.Modified {
			modified = append(modified, map[string]interface{}{
				"anchor": p.New.Anchor, "old_text": p.Old.Text, "new_text": p.New.Text,
			})
		}
		added := []map[string]interface{}{}
		for _, b := range res.Added {
			added = append(added, map[string]interface{}{"anchor": b.Anchor, "text": b.Text, "kind": b.Kind})
		}
		deleted := []map[string]interface{}{}
		for _, b := range res.Deleted {
			deleted = append(deleted, map[string]interface{}{"anchor": b.Anchor, "text": b.Text, "kind": b.Kind})
		}
		coverage := plan.ComputeCoverage(dag, newDoc)
		data := map[string]interface{}{
			"ok":          true,
			"unchanged":   res.Unchanged,
			"modified":    modified,
			"added":       added,
			"deleted":     deleted,
			"stale_nodes": affected,
			"unmapped":    unmapped,
			"coverage":    coverage,
		}
		ctx.Emit(sb.String(), data)
		return nil
	})
}

func prdIgnoreMany(a *Args, anchors []string, undo bool) *Error {
	anchors = normalizeAnchorList(anchors)
	if len(anchors) == 0 {
		return fail("usage: reqboard prd ignore <anchor> [<anchor2>...] [--undo]")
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
		mainDoc := loadPRDDoc(ctx)
		sourceDocs := loadSourceDocs(ctx, dag)
		set := ignoredAnchorSet(dag)

		var missing []string
		for _, anchor := range anchors {
			if undo && set[anchor] {
				continue // always allow unignoring an already-recorded anchor
			}
			if blk, _ := anchorBlock(anchor, mainDoc, sourceDocs); blk == nil {
				missing = append(missing, anchor)
			}
		}
		if len(missing) > 0 {
			return fail("PRD/source anchor(s) not found: %s (use the p:x or <source_id>:x ids shown in the left panel)", strings.Join(missing, ", "))
		}
		for _, anchor := range anchors {
			if undo {
				delete(set, anchor)
			} else {
				set[anchor] = true
			}
		}
		dag.IgnoredPRDRefs = sortedKeys(set)
		action := "prd.ignore"
		if undo {
			action = "prd.unignore"
		}
		if err := ctx.SaveDAG(dag, action, "", strings.Join(anchors, ",")); err != nil {
			return err
		}
		msg := fmt.Sprintf("[REQBOARD] 已忽略/作废 %d 个段落：%s（不再计入 Unmapped，检索/claim/review-pack 自动过滤）。\n", len(anchors), strings.Join(anchors, ", "))
		if undo {
			msg = fmt.Sprintf("[REQBOARD] 已恢复 %d 个段落：%s。\n", len(anchors), strings.Join(anchors, ", "))
		}
		ctx.Emit(msg, map[string]interface{}{"ok": true, "anchors": anchors, "ignored": dag.IgnoredPRDRefs})
		return nil
	})
}

// cascadeStale marks nodes referencing the given anchors and all downstream
// nodes stale. Returns nodeID -> reason.
func cascadeStale(dag *model.DAG, reasonByAnchor map[string]string) map[string]string {
	affected := map[string]string{}
	var seeds []string
	for _, n := range dag.Nodes {
		if n.Status == model.StatusDeprecated {
			continue
		}
		for _, ref := range n.PRDRefs {
			if reason, ok := reasonByAnchor[ref]; ok {
				affected[n.ID] = reason
				seeds = append(seeds, n.ID)
				break
			}
		}
	}
	sort.Strings(seeds)
	for _, seed := range seeds {
		for _, id := range dag.Downstream(seed) {
			if _, ok := affected[id]; ok {
				continue
			}
			if dn := dag.Node(id); dn == nil || dn.Status == model.StatusDeprecated {
				continue
			}
			affected[id] = fmt.Sprintf("上游节点 %s 因 PRD 变更需重核", seed)
		}
	}
	for id, reason := range affected {
		if n := dag.Node(id); n != nil {
			n.SetStale(reason)
			n.UpdatedAt = model.Now()
		}
	}
	return affected
}

func unmappedAnchors(dag *model.DAG, doc *prd.Document) []string {
	return plan.ComputeCoverage(dag, doc).Unmapped
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
