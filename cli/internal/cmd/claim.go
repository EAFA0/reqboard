package cmd

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"reqboard/internal/model"
	"reqboard/internal/prd"
	"reqboard/internal/sched"
)

func runClaim(a *Args, rest []string) *Error {
	pos := a.Pos()
	if len(pos) == 0 {
		return fail("usage: reqboard claim <node-id> [--session <sid>] [--lease <repo:glob>...] [--out <file>]")
	}
	id := pos[0]
	outPath := strings.TrimSpace(a.Str("out"))
	if a.Has("out") && (outPath == "" || outPath == "true") {
		return fail("--out 需要指定输出文件路径，例如 --out /tmp/rb-%s.md", id)
	}
	ctx, e := NewCtx(a)
	if e != nil {
		return e
	}
	session := a.Str("session")
	if session == "" {
		session = model.NewID("s", nil, model.Now())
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
		doc := loadPRDDoc(ctx)
		sources := loadSourceDocs(ctx, dag)
		blocked := func(reason, rule string) *Error {
			return &Error{Code: 1, Msg: reason, Text: fmt.Sprintf("[REQBOARD BLOCKED] 无法 claim %s (%s)：%s\n  -> %s\n", id, n.Title, reason, rule)}
		}
		switch n.Scope {
		case model.ScopeOutOfScope:
			return blocked("scope=out_of_scope 红线节点", "PRD 明确不在本期范围，禁止任何 claim/bind；如确需变更请人类先改 scope。")
		case model.ScopeExternal:
			return blocked("scope=external 外部依赖节点", "禁止 Agent 修改该部分代码；仅作为上游依赖与 mocked 边起点。")
		case model.ScopeCollaborator:
			return blocked("scope=collaborator 协作者负责节点", "禁止 Agent 修改该部分代码；请记录外部进度，不要 claim。")
		case model.ScopeTodo:
			return blocked("scope=todo 前置 TODO 节点", "前置 TODO（DDL / 网关配置 / Feature Flag）不是业务写码节点；请用 `reqboard done <id>` 完结。")
		}
		if n.Status == model.StatusProposed {
			return blocked("节点仍为 proposed", "先确认范围并更新节点状态。")
		}
		if n.Hold {
			return blocked("节点被人工 hold", "人类已暂停该节点自动推进；请等待解除 hold。")
		}
		if n.Status == model.StatusDeprecated {
			return blocked("节点已 deprecated", "需求已砍/方案已推翻；如需清理残骸请走 To-Delete 流程，不要 claim 新实现。")
		}
		if n.Status == model.StatusDone && !n.Stale {
			return blocked("节点已 done", "如需返工，先记录具体问题或重开节点。")
		}

		if vs := sourceViolations(n, doc, sources, ignoredAnchorSet(dag)); len(vs) > 0 {
			return blocked(vs[0].Code, vs[0].Correction)
		}

		bindings, berr := ctx.Store.LoadBindings()
		if berr != nil {
			return fail("%v", berr)
		}
		cc := collectClaimContext(dag, bindings, id)
		patterns := a.Strs("lease")
		if len(patterns) == 0 {
			patterns = cc.patterns
		}
		var conflicts []string
		for _, l := range bindings.Leases {
			if l.NodeID == id {
				continue
			}
			if ln := dag.Node(l.NodeID); ln == nil || !ln.HasActiveWorker() {
				continue
			}
			for _, p := range patterns {
				for _, op := range l.Patterns {
					if sched.PatternsConflict(p, op) {
						conflicts = append(conflicts, fmt.Sprintf("%s 与 %s (%s) 重叠", p, op, l.NodeID))
					}
				}
			}
		}

		// When --out is specified, write a pure-business brief (free of ReqBoard CLI
		// write instructions) before mutating lease/DAG state so I/O failures leave
		// the board untouched.
		var briefAbs string
		if outPath != "" {
			briefText := buildClaimPureBrief(n, cfg, dag, doc, sources, cc.redlines, cc.in, cc.nodeBindings, cc.notes)
			var werr error
			briefAbs, werr = writeBriefFile(outPath, briefText)
			if werr != nil {
				return fail("write --out brief %s: %v", outPath, werr)
			}
		}

		n.Status = model.StatusInProgress
		claimWorker(bindings, n, session, patterns)
		if err := ctx.Store.SaveBindings(bindings); err != nil {
			return fail("save bindings.json: %v", err)
		}
		if err := ctx.SaveDAG(dag, "claim", id, "session="+session); err != nil {
			return err
		}

		globalCs, partialCs := dag.ConstraintsForNode(n)
		if briefAbs != "" {
			var receipt strings.Builder
			receipt.WriteString(fmt.Sprintf("[REQBOARD CLAIM] %s  %s\n", n.ID, n.Title))
			receipt.WriteString(fmt.Sprintf("  session: %s | scope: %s | status: %s | stale: %v\n", session, n.Scope, n.Status, n.Stale))
			if len(conflicts) > 0 {
				receipt.WriteString("  [租约警告] 与活跃租约重叠：" + strings.Join(conflicts, "; ") + "\n")
			}
			receipt.WriteString(fmt.Sprintf("  brief_file: %s（纯业务简报，不含 reqboard 写命令；仅传该路径给子代理，回收后由协调者串行落库）\n", briefAbs))
			ctx.Emit(receipt.String(), map[string]interface{}{
				"ok":                true,
				"node_id":           n.ID,
				"title":             n.Title,
				"scope":             n.Scope,
				"status":            n.Status,
				"stale":             n.Stale,
				"session_id":        session,
				"brief_file":        briefAbs,
				"prd_refs_count":    len(n.PRDRefs),
				"constraints_count": len(globalCs) + len(partialCs),
				"bindings_count":    len(cc.nodeBindings),
				"open_review_notes": len(cc.notes),
				"lease_patterns":    patterns,
				"lease_conflicts":   conflicts,
			})
			return nil
		}

		outText := buildClaimInlinePayload(n, session, cfg, dag, doc, sources, conflicts, cc.redlines, cc.in, cc.nodeBindings, cc.notes)
		ignoredSet := ignoredAnchorSet(dag)
		prdBlocks := []map[string]interface{}{}
		sourceBlocks := []map[string]interface{}{}
		for _, ref := range n.PRDRefs {
			if ignoredSet[ref] {
				continue
			}
			b, prefix := anchorBlock(ref, doc, sources)
			if b == nil {
				continue
			}
			view := map[string]interface{}{"anchor": b.Anchor, "text": b.Text, "section": b.Section}
			if prefix == prd.DefaultPrefix {
				prdBlocks = append(prdBlocks, view)
				continue
			}
			view["source_id"] = prefix
			view["source_title"] = prefix
			if src := dag.Source(prefix); src != nil {
				view["source_title"] = src.Title
				view["source_kind"] = src.Kind
			}
			sourceBlocks = append(sourceBlocks, view)
		}
		data := map[string]interface{}{
			"ok": true, "node": n, "session_id": session,
			"constraints":         append(append([]model.Constraint{}, globalCs...), partialCs...),
			"global_constraints":  globalCs,
			"partial_constraints": partialCs,
			"prd_blocks":          prdBlocks, "source_blocks": sourceBlocks, "refs": n.Refs,
			"lease_patterns": patterns, "bindings": cc.nodeBindings,
			"in_edges": cc.in, "open_review_notes": cc.notes,
			"lease_conflicts": conflicts,
		}
		ctx.Emit(outText, data)
		return nil
	})
}

func buildClaimInlinePayload(
	n *model.Node,
	session string,
	cfg *model.Config,
	dag *model.DAG,
	doc *prd.Document,
	sources map[string]*prd.Document,
	conflicts []string,
	redlines []*model.Node,
	in []*model.Edge,
	nodeBindings []model.Binding,
	notes []model.ReviewNote,
) string {
	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("[REQBOARD CLAIM] %s  %s\n", n.ID, n.Title))
	sb.WriteString(fmt.Sprintf("  session: %s\n  scope: %s | status: %s | stale: %v\n", session, n.Scope, n.Status, n.Stale))
	if n.Stale && n.StaleReason != "" {
		sb.WriteString("  stale_reason: " + n.StaleReason + "\n")
	}
	if cfg != nil && len(cfg.Repos) > 0 {
		var repoParts []string
		for _, r := range cfg.Repos {
			repoParts = append(repoParts, fmt.Sprintf("%s=%s", r.Name, r.Path))
		}
		sb.WriteString("  repos: " + strings.Join(repoParts, ", ") + "\n")
	}
	if len(conflicts) > 0 {
		sb.WriteString("  [租约警告] 与活跃租约重叠：" + strings.Join(conflicts, "; ") + "\n")
	}
	if n.Description != "" {
		sb.WriteString("  描述: " + n.Description + "\n")
	}
	writeClaimInlineBodySections(&sb, n, dag, doc, sources, redlines, in, nodeBindings, notes)
	sb.WriteString("\n—— 实施规则 ——\n按需求和剪枝约束实现，执行定向验证；增量功能若需改写共享主干控制流或既有兄弟模块行为（非纯注册/接线/透传）且未明确授权，先停手回报确认，不自行推断下沉。\n")
	fmt.Fprintf(&sb, "绑定生产改动：reqboard bind %s --repo <r> --file <f> --symbol <s> --role impl|mock|helper --why <理由>\n", n.ID)
	fmt.Fprintf(&sb, "完结：reqboard done %s --evidence <证据>；仍有阻塞时更新 implemented 或 mocked 并释放租约。\n", n.ID)
	return sb.String()
}

func buildClaimPureBrief(
	n *model.Node,
	cfg *model.Config,
	dag *model.DAG,
	doc *prd.Document,
	sources map[string]*prd.Document,
	redlines []*model.Node,
	in []*model.Edge,
	nodeBindings []model.Binding,
	notes []model.ReviewNote,
) string {
	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("# 任务简报：%s (%s)\n", n.Title, n.ID))
	if cfg != nil && len(cfg.Repos) > 0 {
		var repoParts []string
		for _, r := range cfg.Repos {
			repoParts = append(repoParts, fmt.Sprintf("%s=%s", r.Name, r.Path))
		}
		sb.WriteString("  仓库: " + strings.Join(repoParts, ", ") + "\n")
	}
	if n.Stale {
		fmt.Fprintf(&sb, "重核现有实现：%s\n", n.StaleReason)
	}
	if n.Description != "" {
		sb.WriteString("  任务描述与验收口径: " + n.Description + "\n")
	}
	writeClaimBriefBodySections(&sb, n, dag, doc, sources, redlines, in, nodeBindings, notes)
	sb.WriteString("\n## 任务与回报\n")
	if n.IsVerification() && len(notes) == 0 {
		sb.WriteString("按验收口径验证，回报场景、实测结果和缺陷位置。\n")
	} else {
		sb.WriteString("按依据和剪枝约束实现并验证；增量功能若需改写共享主干控制流或既有兄弟模块行为（非纯注册/接线/透传）且未明确授权，先停手回报确认，不自行推断下沉。回报改动导读、生产文件/符号与归因理由（impl/mock/helper）、证据及遗留问题。\n")
	}
	sb.WriteString("控制面由调度者维护。\n")
	return sb.String()
}

func writeClaimInlineBodySections(
	sb *strings.Builder,
	n *model.Node,
	dag *model.DAG,
	doc *prd.Document,
	sources map[string]*prd.Document,
	redlines []*model.Node,
	in []*model.Edge,
	nodeBindings []model.Binding,
	notes []model.ReviewNote,
) {
	writeClaimConstraints(sb, n, dag)
	writeClaimDecisions(sb, n)
	writeClaimPRDSection(sb, n, dag, doc, sources,
		"\n—— 锚定 PRD 原文（只改这些功能点覆盖的行为） ——\n",
		"  [WARN] .reqboard/prd.md 为空或缺失，请先 `reqboard prd init <src.md>`。\n")
	writeClaimRefsSection(sb, n)
	writeClaimRedlines(sb, redlines, doc, sources)
	writeClaimUpstreamSection(sb, n, dag, in, describeClaimInlineFrom,
		"    [BLOCK] 该入边会阻塞 done，拆 Mock/重核后切回 hard。\n")
	writeClaimBindingsSection(sb, nodeBindings,
		"\n—— 本节点已有绑定（bindings） ——\n", formatClaimInlineBinding)
	writeClaimMocks(sb, n)
	writeClaimNotes(sb, n, dag, doc, sources, notes)
}

func writeClaimBriefBodySections(
	sb *strings.Builder,
	n *model.Node,
	dag *model.DAG,
	doc *prd.Document,
	sources map[string]*prd.Document,
	redlines []*model.Node,
	in []*model.Edge,
	nodeBindings []model.Binding,
	notes []model.ReviewNote,
) {
	writeClaimConstraints(sb, n, dag)
	writeClaimDecisions(sb, n)
	writeClaimPRDSection(sb, n, dag, doc, sources,
		"\n—— 需求原文（只实现这些条目覆盖的行为） ——\n",
		"  [WARN] 需求原文未提供，请以任务描述为准或在疑问处回报协调者。\n")
	writeClaimRefsSection(sb, n)
	writeClaimRedlines(sb, redlines, doc, sources)
	writeClaimUpstreamSection(sb, n, dag, in, describeClaimBriefFrom,
		"    [注意] 该上游尚未最终就绪，可按接口契约/Mock 并行开发，并在回报中注明遗留 Mock 点。\n")
	writeClaimBindingsSection(sb, nodeBindings,
		"\n—— 当前已关联的代码范围 ——\n", formatClaimBriefBinding)
	writeClaimMocks(sb, n)
	writeClaimNotes(sb, n, dag, doc, sources, notes)
}

func writeClaimConstraints(sb *strings.Builder, n *model.Node, dag *model.DAG) {
	if dag != nil {
		globalCs, partialCs := dag.ConstraintsForNode(n)
		writeConstraintsSection(sb, "—— 全局约束 ——", globalCs)
		writeConstraintsSection(sb, "—— 局部约束 ——", partialCs)
	}
}

func writeClaimDecisions(sb *strings.Builder, n *model.Node) {
	var decisions []model.ExternalRef
	for _, r := range n.Refs {
		if r.Kind == model.RefDecision {
			decisions = append(decisions, r)
		}
	}
	if len(decisions) == 0 {
		return
	}
	sb.WriteString("\n—— 人类拍板结论（最高优先级，与旧 PRD 冲突时按此覆写） ——\n")
	for _, r := range decisions {
		sb.WriteString(fmt.Sprintf("  - [decision] %s\n", r.Title))
		if r.URL != "" {
			sb.WriteString("      url: " + r.URL + "\n")
		}
		if r.Quote != "" {
			sb.WriteString("      原话: " + r.Quote + "\n")
		}
	}
}

func writeClaimPRDSection(sb *strings.Builder, n *model.Node, dag *model.DAG, doc *prd.Document, sources map[string]*prd.Document, heading, missingWarning string) {
	sb.WriteString(heading)
	if doc == nil && len(sources) == 0 {
		sb.WriteString(missingWarning)
		return
	}
	ignoredSet := ignoredAnchorSet(dag)
	notedSupplementalRule := false
	for _, ref := range n.PRDRefs {
		if ignoredSet[ref] {
			continue
		}
		b, prefix := anchorBlock(ref, doc, sources)
		if b == nil {
			sb.WriteString(fmt.Sprintf("  [MISSING] %s（锚点不存在，可能已被同步删除或补充来源已移除）\n", ref))
			continue
		}
		if prefix != prd.DefaultPrefix {
			src := dag.Source(prefix)
			title := prefix
			if src != nil {
				title = src.Title
			}
			if !notedSupplementalRule {
				sb.WriteString("  [补充依据 — 与主 PRD 冲突时仅按人类拍板 decision 覆写，否则禁自行裁决，先列冲突向人类确认]\n")
				notedSupplementalRule = true
			}
			sb.WriteString(fmt.Sprintf("  [补充来源: %s (%s)]\n", title, sourceKind(src)))
		}
		sb.WriteString(fmt.Sprintf("  <!-- @%s -->\n", b.Anchor))
		for _, line := range strings.Split(b.Text, "\n") {
			sb.WriteString("  " + line + "\n")
		}
	}
}

func writeClaimRefsSection(sb *strings.Builder, n *model.Node) {
	var otherRefs []model.ExternalRef
	for _, r := range n.Refs {
		if r.Kind != model.RefDecision {
			otherRefs = append(otherRefs, r)
		}
	}
	if len(otherRefs) == 0 {
		return
	}
	sb.WriteString("\n—— 外部参考依据（refs） ——\n")
	for _, r := range otherRefs {
		sb.WriteString(fmt.Sprintf("  - [%s] %s\n", r.Kind, r.Title))
		if r.URL != "" {
			sb.WriteString("      url: " + r.URL + "\n")
		}
		if r.Quote != "" {
			sb.WriteString("      原话: " + r.Quote + "\n")
		}
	}
}

func writeClaimRedlines(sb *strings.Builder, redlines []*model.Node, doc *prd.Document, sources map[string]*prd.Document) {
	if len(redlines) > 0 {
		sb.WriteString("\n—— 本期不做 ——\n")
	}
	for _, x := range redlines {
		line := fmt.Sprintf("  - %s %s", x.ID, x.Title)
		summary := ""
		if x.Description != "" {
			firstLine := strings.TrimSpace(strings.Split(x.Description, "\n")[0])
			runes := []rune(firstLine)
			if len(runes) > 80 {
				firstLine = string(runes[:80]) + "…"
			}
			summary = firstLine
		}
		if summary == "" {
			for _, ref := range x.PRDRefs {
				if b, _ := anchorBlock(ref, doc, sources); b != nil {
					summary = prd.Summary(b)
					break
				}
			}
		}
		if summary != "" {
			line += "：" + summary
		}
		sb.WriteString(line + "\n")
	}
}

func writeClaimUpstreamSection(sb *strings.Builder, n *model.Node, dag *model.DAG, in []*model.Edge, describeFrom func(*model.Node, string) string, mockedNote string) {
	if len(in) > 0 {
		sb.WriteString("\n—— 上游依赖契约 ——\n")
	}
	for _, ed := range in {
		from := dag.Node(ed.From)
		fromDesc := ed.From + " (missing)"
		if from != nil {
			fromDesc = describeFrom(from, ed.From)
		}
		line := fmt.Sprintf("  [%s] %s -> %s", ed.Kind, fromDesc, n.ID)
		if ed.Note != "" {
			line += "  备注: " + ed.Note
		}
		sb.WriteString(line + "\n")
		if ed.Kind == model.EdgeMocked || ed.Kind == model.EdgeStale {
			sb.WriteString(mockedNote)
		}
	}
}

func describeClaimInlineFrom(from *model.Node, edgeFrom string) string {
	return fmt.Sprintf("%s (%s)", edgeFrom, from.Status)
}

func describeClaimBriefFrom(from *model.Node, _ string) string {
	return fmt.Sprintf("%s %s (%s)", from.ID, from.Title, from.Status)
}

func writeClaimBindingsSection(sb *strings.Builder, nodeBindings []model.Binding, heading string, formatLine func(model.Binding, string) string) {
	if len(nodeBindings) == 0 {
		return
	}
	sb.WriteString(heading)
	for _, b := range nodeBindings {
		sym := b.Symbol
		if sym == "" {
			sym = "(file)"
		}
		line := formatLine(b, sym)
		if b.Why != "" {
			line += "  why: " + b.Why
		}
		sb.WriteString(line + "\n")
	}
}

func formatClaimInlineBinding(b model.Binding, sym string) string {
	return fmt.Sprintf("  - %s %s:%s::%s [role=%s]", b.ID, b.Repo, b.File, sym, b.Role)
}

func formatClaimBriefBinding(b model.Binding, sym string) string {
	return fmt.Sprintf("  - %s:%s::%s [role=%s]", b.Repo, b.File, sym, b.Role)
}

func writeClaimMocks(sb *strings.Builder, n *model.Node) {
	if mocks := n.PendingMocks(); len(mocks) > 0 {
		sb.WriteString("\n—— 已知 Mock 债 ——\n")
		for _, m := range mocks {
			fmt.Fprintf(sb, "  - %s %s\n", m.ID, m.Desc)
		}
	}
}

func writeClaimNotes(sb *strings.Builder, n *model.Node, dag *model.DAG, doc *prd.Document, sources map[string]*prd.Document, notes []model.ReviewNote) {
	if len(notes) == 0 {
		return
	}
	shown := ignoredAnchorSet(dag)
	for _, ref := range n.PRDRefs {
		shown[ref] = true
	}
	sb.WriteString("\n—— 未关闭 Review 批注（必须逐条修复） ——\n")
	for _, r := range notes {
		var meta []string
		if r.PRDRef != "" {
			meta = append(meta, "prd_ref="+r.PRDRef)
		}
		if r.Target != "" {
			meta = append(meta, "target="+r.Target)
		}
		metaText := ""
		if len(meta) > 0 {
			metaText = " [" + strings.Join(meta, " | ") + "]"
		}
		sb.WriteString(fmt.Sprintf("  - %s%s: %s\n", r.ID, metaText, r.Comment))
		if r.PRDRef != "" && !shown[r.PRDRef] {
			shown[r.PRDRef] = true
			if b, _ := anchorBlock(r.PRDRef, doc, sources); b != nil {
				sb.WriteString(fmt.Sprintf("      需求原文 (@%s): %s\n", b.Anchor, strings.ReplaceAll(strings.TrimSpace(b.Text), "\n", " ")))
			}
		}
	}
}

func writeBriefFile(outPath, content string) (string, error) {
	abs, err := filepath.Abs(outPath)
	if err != nil {
		abs = outPath
	}
	dir := filepath.Dir(abs)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	tmp, err := os.CreateTemp(dir, ".reqboard-brief-*")
	if err != nil {
		return "", err
	}
	tmpName := tmp.Name()
	if _, err := tmp.WriteString(content); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return "", err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return "", err
	}
	if err := os.Rename(tmpName, abs); err != nil {
		_ = os.Remove(tmpName)
		return "", err
	}
	return abs, nil
}

func loadPRDDoc(ctx *Ctx) *prd.Document {
	raw, err := ctx.Store.ReadFile("prd.md")
	if err != nil || strings.TrimSpace(string(raw)) == "" {
		return nil
	}
	doc, err := prd.Parse(raw)
	if err != nil {
		return nil
	}
	return doc
}

type claimContext struct {
	patterns     []string
	nodeBindings []model.Binding
	notes        []model.ReviewNote
	redlines     []*model.Node
	in           []*model.Edge
}

func collectClaimContext(dag *model.DAG, bindings *model.Bindings, id string) claimContext {
	n := dag.Node(id)
	var patterns []string
	if old := bindings.LeaseFor(id); old != nil {
		patterns = append(patterns, old.Patterns...)
	}
	nodeBindings := bindings.BindingsForNode(id)
	if len(patterns) == 0 {
		for _, b := range nodeBindings {
			patterns = append(patterns, b.Repo+":"+b.File)
		}
	}
	var notes []model.ReviewNote
	if n != nil {
		notes = n.OpenNotes()
	}
	var redlines []*model.Node
	for _, x := range dag.Nodes {
		if x.Scope == model.ScopeOutOfScope {
			redlines = append(redlines, x)
		}
	}
	sort.SliceStable(redlines, func(i, j int) bool { return redlines[i].ID < redlines[j].ID })
	return claimContext{
		patterns:     patterns,
		nodeBindings: nodeBindings,
		notes:        notes,
		redlines:     redlines,
		in:           dag.InEdges(id),
	}
}

// prepareClaimBriefLocked claims node n into outPath inside an already-held
// workspace lock (used by `dispatch --prepare-dir` to prepare an entire wave in
// one round-trip). Caller persists dag & bindings once after the batch.
func prepareClaimBriefLocked(
	cfg *model.Config,
	dag *model.DAG,
	bindings *model.Bindings,
	doc *prd.Document,
	sources map[string]*prd.Document,
	n *model.Node,
	session string,
	outPath string,
) (string, *Error) {
	cc := collectClaimContext(dag, bindings, n.ID)
	briefText := buildClaimPureBrief(n, cfg, dag, doc, sources, cc.redlines, cc.in, cc.nodeBindings, cc.notes)
	briefAbs, werr := writeBriefFile(outPath, briefText)
	if werr != nil {
		return "", fail("write --prepare-dir brief %s: %v", outPath, werr)
	}
	n.Status = model.StatusInProgress
	claimWorker(bindings, n, session, cc.patterns)
	return briefAbs, nil
}

func claimWorker(bindings *model.Bindings, n *model.Node, session string, patterns []string) {
	bindings.RemoveLeases(n.ID)
	bindings.Leases = append(bindings.Leases, model.Lease{
		NodeID: n.ID, SessionID: session, Patterns: dedupStrings(patterns), ClaimedAt: model.Now(),
	})
	n.SessionID = session
	n.UpdatedAt = model.Now()
}
