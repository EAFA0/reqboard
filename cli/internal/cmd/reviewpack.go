package cmd

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"reqboard/internal/astx"
	"reqboard/internal/gitx"
	"reqboard/internal/model"
	"reqboard/internal/prd"
	"reqboard/internal/store"
)

func runReviewPack(a *Args, rest []string) *Error {
	pos := a.Pos()
	if len(pos) == 0 {
		return fail("usage: reqboard review-pack <node-id> [--out <file>]")
	}
	id := pos[0]
	outPath := strings.TrimSpace(a.Str("out"))
	if a.Has("out") && (outPath == "" || outPath == "true") {
		return fail("--out 需要指定输出文件路径，例如 --out /tmp/rv-%s.md", id)
	}
	ctx, e := NewCtx(a)
	if e != nil {
		return e
	}
	dag, derr := ctx.Store.LoadDAG()
	if derr != nil {
		return fail("%v", derr)
	}
	n, ne := findNodeOrFail(dag, id)
	if ne != nil {
		return ne
	}
	cfg, cerr := ctx.Store.LoadConfig()
	if cerr != nil {
		return fail("%v", cerr)
	}
	bindings, berr := ctx.Store.LoadBindings()
	if berr != nil {
		return fail("%v", berr)
	}
	doc := loadPRDDoc(ctx)
	sources := loadSourceDocs(ctx, dag)
	outText, data, count := buildReviewPack(ctx, cfg, dag, bindings, doc, sources, n, outPath != "")
	if outPath != "" {
		briefAbs, werr := writeBriefFile(outPath, outText)
		if werr != nil {
			return fail("write --out review brief %s: %v", outPath, werr)
		}
		var receipt strings.Builder
		receipt.WriteString(fmt.Sprintf("[REQBOARD REVIEW PACK] %s  %s\n", n.ID, n.Title))
		receipt.WriteString(fmt.Sprintf("  bindings=%d | prd_refs=%d | open_notes=%d\n", count, len(n.PRDRefs), len(n.OpenNotes())))
		receipt.WriteString(fmt.Sprintf("  brief_file: %s（纯只读业务审查包，不含 reqboard 命令；仅传该路径给审查子代理，回收后由协调者写回批注）\n", briefAbs))
		ctx.Emit(receipt.String(), map[string]interface{}{
			"ok":             true,
			"node_id":        n.ID,
			"title":          n.Title,
			"status":         n.Status,
			"stale":          n.Stale,
			"brief_file":     briefAbs,
			"bindings_count": count,
			"prd_refs_count": len(n.PRDRefs),
			"open_notes":     len(n.OpenNotes()),
		})
		return nil
	}
	ctx.Emit(outText, data)
	return nil
}

type reviewDiffSection struct {
	BindingID  string      `json:"binding_id"`
	Repo       string      `json:"repo"`
	File       string      `json:"file"`
	Symbol     string      `json:"symbol"`
	Role       string      `json:"role"`
	ChangeKind string      `json:"change_kind,omitempty"`
	Why        string      `json:"why"`
	Start      int         `json:"start,omitempty"`
	End        int         `json:"end,omitempty"`
	Hunks      []gitx.Hunk `json:"hunks"`
	Error      string      `json:"error,omitempty"`
}

func writeReviewPackBrief(ctx *Ctx, cfg *model.Config, dag *model.DAG, bindings *model.Bindings, doc *prd.Document, sources map[string]*prd.Document, n *model.Node, outPath string) (string, *Error) {
	text, _, _ := buildReviewPack(ctx, cfg, dag, bindings, doc, sources, n, true)
	briefAbs, werr := writeBriefFile(outPath, text)
	if werr != nil {
		return "", fail("write --prepare-dir review brief %s: %v", outPath, werr)
	}
	return briefAbs, nil
}

func buildReviewPack(ctx *Ctx, cfg *model.Config, dag *model.DAG, bindings *model.Bindings, doc *prd.Document, sources map[string]*prd.Document, n *model.Node, pureBrief bool) (string, map[string]interface{}, int) {
	id := n.ID

	type fileMeta struct {
		curExists  bool
		curSyms    []astx.Symbol
		baseExists bool
		baseSyms   []astx.Symbol
		hunks      []gitx.Hunk
		hunkErr    error
	}
	baseCache := map[string]string{}
	fileCache := map[string]*fileMeta{}
	getFileMeta := func(repoName, repoPath, baseRef, relFile, abs string) *fileMeta {
		k := repoName + "\x1f" + relFile
		if fm, ok := fileCache[k]; ok {
			return fm
		}
		resolved, ok := baseCache[repoName]
		if !ok {
			resolved = gitx.ResolveBase(repoPath, baseRef)
			baseCache[repoName] = resolved
		}
		fm := &fileMeta{}
		if src, err := os.ReadFile(abs); err == nil {
			fm.curExists = true
			fm.curSyms, _ = astx.Symbols(relFile, src)
		}
		if bsrc, berr := gitx.ShowFile(repoPath, resolved, relFile); berr == nil {
			fm.baseExists = true
			fm.baseSyms, _ = astx.Symbols(relFile, bsrc)
		}
		if fd, _, derr := gitx.CollectFile(repoPath, resolved, relFile, 3); derr != nil {
			fm.hunkErr = derr
		} else if fd != nil && fd.Status != "clean" {
			fm.hunks = fd.Hunks
		}
		fileCache[k] = fm
		return fm
	}

	var sections []reviewDiffSection
	for _, b := range bindings.BindingsForNode(id) {
		sec := reviewDiffSection{BindingID: b.ID, Repo: b.Repo, File: b.File, Symbol: b.Symbol, Role: b.Role, Why: b.Why, Hunks: []gitx.Hunk{}}
		var repo *model.Repo
		for i := range cfg.Repos {
			if cfg.Repos[i].Name == b.Repo {
				repo = &cfg.Repos[i]
				break
			}
		}
		if repo == nil {
			sec.Error = "repo not configured"
			sections = append(sections, sec)
			continue
		}
		repoPath := store.RepoPath(ctx.Root, *repo)
		base := repo.BaseRef
		if base == "" {
			base = "HEAD"
		}
		relFile := filepath.ToSlash(b.File)
		abs := b.File
		if !filepath.IsAbs(abs) {
			abs = filepath.Join(repoPath, filepath.FromSlash(relFile))
		}
		fm := getFileMeta(b.Repo, repoPath, base, relFile, abs)
		var curSym, baseSym *astx.Symbol
		if fm.curExists && b.Symbol != "" {
			curSym, _ = astx.FindSymbol(fm.curSyms, b.Symbol)
			if curSym != nil {
				sec.Start, sec.End = curSym.Start, curSym.End
			}
		}
		if fm.baseExists && b.Symbol != "" {
			baseSym, _ = astx.FindSymbol(fm.baseSyms, b.Symbol)
			if sec.Start == 0 && baseSym != nil {
				sec.Start, sec.End = baseSym.Start, baseSym.End
			}
		}
		switch {
		case !fm.baseExists:
			sec.ChangeKind = "added"
		case !fm.curExists:
			sec.ChangeKind = "deleted"
		case b.Symbol != "" && baseSym != nil && curSym == nil:
			sec.ChangeKind = "deleted"
		case b.Symbol != "" && baseSym == nil && curSym != nil:
			sec.ChangeKind = "added"
		default:
			sec.ChangeKind = "modified"
		}
		if fm.hunkErr != nil {
			sec.Error = fm.hunkErr.Error()
			sections = append(sections, sec)
			continue
		}
		for _, h := range fm.hunks {
			if (curSym != nil || baseSym != nil) && !hunkTouchesSymbol(h, curSym, baseSym) {
				continue
			}
			sec.Hunks = append(sec.Hunks, h)
		}
		sections = append(sections, sec)
	}
	sort.SliceStable(sections, func(i, j int) bool {
		if sections[i].Repo != sections[j].Repo {
			return sections[i].Repo < sections[j].Repo
		}
		if sections[i].File != sections[j].File {
			return sections[i].File < sections[j].File
		}
		return sections[i].Symbol < sections[j].Symbol
	})

	var modifiedSections, addedSections []reviewDiffSection
	for _, sec := range sections {
		if sec.ChangeKind == "added" {
			addedSections = append(addedSections, sec)
		} else {
			modifiedSections = append(modifiedSections, sec)
		}
	}

	// Deduplicate identical hunks that span adjacent bound symbols in the same
	// file so the reviewer never pays double tokens for the same diff block.
	printedHunks := map[string]string{}
	writeSection := func(sb *strings.Builder, sec reviewDiffSection) {
		ckTag := sec.ChangeKind
		if ckTag == "" {
			ckTag = "modified"
		}
		sb.WriteString(fmt.Sprintf("\n## %s:%s :: %s  [%s | %s]\n", sec.Repo, sec.File, sec.Symbol, sec.Role, ckTag))
		sb.WriteString("   why: " + sec.Why + "\n")
		if sec.Error != "" {
			sb.WriteString("   [ERROR] " + sec.Error + "\n")
			return
		}
		if len(sec.Hunks) == 0 {
			sb.WriteString("   （该符号相对 base 无 diff）\n")
			return
		}
		for _, h := range sec.Hunks {
			hk := fmt.Sprintf("%s\x1f%s\x1f%d:%d:%d:%d", sec.Repo, sec.File, h.OldStart, h.OldCount, h.NewStart, h.NewCount)
			if prevSym, dup := printedHunks[hk]; dup {
				fmt.Fprintf(sb, "   同 %s\n", prevSym)
				continue
			}
			printedHunks[hk] = sec.Symbol
			sb.WriteString("   " + h.Header + "\n")
			for _, line := range h.Lines {
				sb.WriteString("   " + line + "\n")
			}
		}
	}

	var sb strings.Builder
	if pureBrief {
		sb.WriteString(fmt.Sprintf("# 代码审查数据包：%s (%s)\n", n.Title, n.ID))
		sb.WriteString(fmt.Sprintf("  状态: %s | 需重核: %v | 未闭环批注: %d\n", n.Status, n.Stale, len(n.OpenNotes())))
	} else {
		sb.WriteString(fmt.Sprintf("[REQBOARD REVIEW PACK] %s  %s\n", n.ID, n.Title))
		sb.WriteString(fmt.Sprintf("  scope=%s status=%s stale=%v review_notes_open=%d\n", n.Scope, n.Status, n.Stale, len(n.OpenNotes())))
	}
	if n.Description != "" {
		sb.WriteString("  描述:\n")
		for _, line := range strings.Split(n.Description, "\n") {
			sb.WriteString("    " + line + "\n")
		}
	}
	globalCs, partialCs := dag.ConstraintsForNode(n)
	writeConstraintsSection(&sb, "—— 全局约束（审查红线） ——", globalCs)
	writeConstraintsSection(&sb, "—— 局部约束 ——", partialCs)
	var rvDecisions, rvOtherRefs []model.ExternalRef
	for _, r := range n.Refs {
		if r.Kind == model.RefDecision {
			rvDecisions = append(rvDecisions, r)
		} else {
			rvOtherRefs = append(rvOtherRefs, r)
		}
	}
	if len(rvDecisions) > 0 {
		sb.WriteString("\n—— 人类拍板结论（最高优先级，与旧 PRD 冲突时按此覆写） ——\n")
		for _, r := range rvDecisions {
			sb.WriteString(fmt.Sprintf("  - [decision] %s", r.Title))
			if r.Quote != "" {
				sb.WriteString("：“" + r.Quote + "”")
			}
			sb.WriteString("\n")
		}
	}
	inEdges := dag.InEdges(id)
	if len(inEdges) > 0 {
		sb.WriteString("\n—— 上游入边 ——\n")
		for _, ed := range inEdges {
			fromTitle := ed.From
			if peer := dag.Node(ed.From); peer != nil {
				fromTitle = peer.ID + " (" + peer.Title + ", " + peer.Status + ")"
			}
			line := fmt.Sprintf("  - [%s] %s", ed.Kind, fromTitle)
			if ed.Note != "" {
				line += " · " + ed.Note
			}
			sb.WriteString(line + "\n")
		}
	}
	sb.WriteString("\n—— 锚定 PRD 与补充依据片段 ——\n")
	ignoredSet := ignoredAnchorSet(dag)
	prdBlocks := make([]prdBlockSnippet, 0, len(n.PRDRefs))
	for _, ref := range n.PRDRefs {
		if ignoredSet[ref] {
			continue
		}
		blk := resolvePRDBlockSnippet(ref, dag, doc, sources)
		prdBlocks = append(prdBlocks, blk)
		if blk.Missing {
			sb.WriteString("  [MISSING] " + ref + "\n")
			continue
		}
		if blk.SourceID != prd.DefaultPrefix {
			sb.WriteString(fmt.Sprintf("  [补充依据] %s\n", blk.SourceTitle))
		}
		sb.WriteString(fmt.Sprintf("  <!-- @%s -->\n", blk.Anchor))
		for _, line := range strings.Split(blk.Text, "\n") {
			sb.WriteString("  " + line + "\n")
		}
	}
	if len(rvOtherRefs) > 0 {
		sb.WriteString("\n—— 外部参考依据 ——\n")
		for _, r := range rvOtherRefs {
			sb.WriteString(fmt.Sprintf("  - [%s] %s", r.Kind, r.Title))
			if r.Quote != "" {
				sb.WriteString("：“" + r.Quote + "”")
			}
			sb.WriteString("\n")
		}
	}
	if mocks := n.PendingMocks(); len(mocks) > 0 {
		sb.WriteString("\n—— 本节点 Mock 债 ——\n")
		for _, m := range mocks {
			fmt.Fprintf(&sb, "  - %s %s\n", m.ID, m.Desc)
		}
	}
	if len(n.OpenNotes()) > 0 {
		sb.WriteString("\n—— 待处理批注 ——\n")
		for _, r := range n.OpenNotes() {
			sb.WriteString(fmt.Sprintf("  - %s: %s\n", r.ID, r.Comment))
		}
	}
	if len(sections) == 0 {
		sb.WriteString("\n—— 挂载符号与真实 Diff ——\n")
		if pureBrief {
			sb.WriteString("  （当前无已关联代码改动）\n")
		} else {
			sb.WriteString("  （无绑定；先 `reqboard bind ...` 再生成 review-pack）\n")
		}
	} else {
		if len(modifiedSections) > 0 {
			sb.WriteString(fmt.Sprintf("\n—— 存量符号修改 / 删除（相对 base，共 %d 个 — 区分纯注册/接线/透传与改写共享控制流/既有兄弟行为） ——\n", len(modifiedSections)))
			for _, sec := range modifiedSections {
				writeSection(&sb, sec)
			}
		}
		if len(addedSections) > 0 {
			sb.WriteString(fmt.Sprintf("\n—— 新增符号（相对 base，共 %d 个） ——\n", len(addedSections)))
			for _, sec := range addedSections {
				writeSection(&sb, sec)
			}
		}
	}
	if pureBrief {
		sb.WriteString("\n## 只读审查\n按来源和剪枝约束核对变更，优先审存量修改/删除。区分纯注册/接线/透传与改写共享控制流或既有兄弟模块行为：后者即便 PRD 有产品级表述，无明确方案或人类决策背书即判越界（不得以“必要接入点”放行）；同时查逻辑缺陷、Mock 和冗余。本分支代码和测试不能作为需求依据；按来源锚点或文件/符号回报问题与期望，或给出通过结论。控制面由调度者维护。\n")
	} else {
		sb.WriteString("\n—— 快审提示 ——\n")
		sb.WriteString("  对照全局/局部剪枝约束与置顶「存量符号修改 / 删除」核查：区分纯注册/接线/透传与改写共享控制流/既有兄弟行为（后者无明确方案或人类决策背书即判越界，不得以“必要接入点”放行）、有无无据加戏（本分支代码/注释/单测不得自我背书）、逻辑漏洞或遗留 Mock。\n")
	}

	if pureBrief {
		return sb.String(), nil, len(sections)
	}
	data := map[string]interface{}{
		"ok": true, "node": n,
		"constraints":         append(append([]model.Constraint{}, globalCs...), partialCs...),
		"global_constraints":  globalCs,
		"partial_constraints": partialCs,
		"prd_blocks":          prdBlocks, "in_edges": inEdges,
		"refs": n.Refs, "bindings": bindings.BindingsForNode(id), "diffs": sections,
		"open_review_notes": n.OpenNotes(), "self_mocks": n.SelfMocks,
	}
	return sb.String(), data, len(sections)
}

// hunkTouchesSymbol matches a hunk's actual changed lines against the symbol's
// range: added ('+') lines against curSym and deleted ('-') lines against
// baseSym (including Go doc comments). Matching only changed lines prevents
// trailing `-U3` context lines from bleeding an adjacent function's diff into
// an unchanged neighbor, and prevents shifted line numbers from cross-matching.
func hunkTouchesSymbol(h gitx.Hunk, curSym, baseSym *astx.Symbol) bool {
	if len(h.Lines) == 0 {
		inter := func(a, b, c, d int) bool { return a <= d && c <= b }
		if curSym != nil && h.NewCount > 0 && inter(h.NewStart, h.NewStart+h.NewCount-1, curSym.RangeStart(), curSym.End) {
			return true
		}
		if baseSym != nil && h.OldCount > 0 && inter(h.OldStart, h.OldStart+h.OldCount-1, baseSym.RangeStart(), baseSym.End) {
			return true
		}
		return false
	}
	oldN := h.OldStart
	newN := h.NewStart
	for _, raw := range h.Lines {
		if raw == `\ No newline at end of file` {
			continue
		}
		switch {
		case strings.HasPrefix(raw, "+"):
			if curSym != nil && newN >= curSym.RangeStart() && newN <= curSym.End {
				return true
			}
			newN++
		case strings.HasPrefix(raw, "-"):
			if baseSym != nil && oldN >= baseSym.RangeStart() && oldN <= baseSym.End {
				return true
			}
			oldN++
		default:
			oldN++
			newN++
		}
	}
	return false
}
