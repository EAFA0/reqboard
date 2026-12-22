package cmd

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"reqboard/internal/astx"
	"reqboard/internal/audit"
	"reqboard/internal/gitx"
	"reqboard/internal/model"
	"reqboard/internal/store"
)

// bindOp is one validated unit of work inside a bind command or batch item.
type bindOp struct {
	NodeID     string
	RepoName   string
	File       string
	Symbols    []string
	AllSymbols bool
	Partial    string
	Role       string
	Why        string
	KeepStatus bool
	MarkStale  bool
	Force      bool
	Session    string
}

// repoDiff caches one repo's merge-base and collected diff so a batch never
// re-runs `git diff` for every file it binds.
type repoDiff struct {
	resolvedBase  string
	files         []gitx.FileDiff
	err           error
	authorsLoaded bool
	matcher       *gitx.AuthorMatcher
	fileAuthors   map[string][]gitx.AuthorInfo
	dirtyFiles    map[string]bool
}

func (d *repoDiff) ensureAuthors(cfg *model.Config, repoPath string) {
	if d.authorsLoaded {
		return
	}
	d.authorsLoaded = true
	var myAuthors []string
	if cfg != nil {
		myAuthors = cfg.MyAuthors
	}
	d.matcher = gitx.NewAuthorMatcher(myAuthors, gitx.CurrentAuthor(repoPath))
	d.fileAuthors, d.dirtyFiles, _ = gitx.BranchFileAuthors(repoPath, d.resolvedBase)
}

type diffCache struct{ m map[string]*repoDiff }

func newDiffCache() *diffCache { return &diffCache{m: map[string]*repoDiff{}} }

func (c *diffCache) get(repoName, repoPath, baseRef string) *repoDiff {
	if d, ok := c.m[repoName]; ok {
		return d
	}
	base := gitx.ResolveBase(repoPath, baseRef)
	files, err := gitx.CollectAt(repoPath, base)
	d := &repoDiff{resolvedBase: base, files: files, err: err}
	c.m[repoName] = d
	return d
}

// bindOutcome accumulates the result of applying one or more bind operations.
type bindOutcome struct {
	bound         []*model.Binding
	created       int
	updated       int
	statusChanged bool
	staleChanged  bool
	staleNodeIDs  []string
	staleReasons  map[string]string
	nodeIDs       []string
}

func (o *bindOutcome) markStale(n *model.Node, reason string) {
	if n == nil || !n.SetStale(reason) {
		return
	}
	n.UpdatedAt = model.Now()
	o.staleChanged = true
	o.staleNodeIDs = appendUniqueStr(o.staleNodeIDs, n.ID)
	if o.staleReasons == nil {
		o.staleReasons = map[string]string{}
	}
	o.staleReasons[n.ID] = reason
}

func (o *bindOutcome) staleDetail() string {
	parts := make([]string, 0, len(o.staleNodeIDs))
	for _, id := range o.staleNodeIDs {
		if reason := o.staleReasons[id]; reason != "" {
			parts = append(parts, id+": "+reason)
		} else {
			parts = append(parts, id)
		}
	}
	return strings.Join(parts, "; ")
}

func doneBindStaleReason(repoName, file string, symbols []string) string {
	ref := repoName + ":" + file
	shown := make([]string, 0, 2)
	for _, sym := range symbols {
		if sym == "" {
			shown = append(shown, "(file)")
		} else {
			shown = append(shown, sym)
		}
		if len(shown) == 2 {
			break
		}
	}
	if len(shown) > 0 {
		ref += "::" + strings.Join(shown, ",")
		if len(symbols) > len(shown) {
			ref += " 等"
		}
	}
	return fmt.Sprintf("已完结节点同步新增归属改动（%s），待独立复核", ref)
}

func runBind(a *Args, rest []string) *Error {
	if strings.TrimSpace(a.Str("batch")) != "" {
		return runBindBatch(a)
	}
	pos := a.Pos()
	if len(pos) == 0 {
		return fail("usage: reqboard bind <node-id> --repo <r> --file <f> --symbol <s> --why <reason>")
	}
	id := pos[0]
	why := strings.TrimSpace(a.Str("why"))
	if why == "" {
		return &Error{Code: 1, Msg: "--why is required", Text: "[REQBOARD BLOCKED] --why 必填：每处代码改动都必须说明它对应哪条 PRD 规则。\n  -> 示例: reqboard bind " + id + " --repo issue_api --file internal/service/x.go --symbol CreateIssue --role impl --why \"PRD 3.2 提单校验\"\n"}
	}
	repoName := a.Str("repo")
	files := flattenValues(a.Strs("file"))
	symList := flattenValues(a.Strs("symbol"))
	allSymbols := a.Bool("all-symbols")
	keepStatus := a.Bool("keep-status")
	markStale := a.Bool("mark-stale")
	if repoName == "" || len(files) == 0 {
		return fail("--repo and --file are required")
	}
	if len(files) > 1 && (!allSymbols || len(symList) > 0) {
		return multiFileBindError()
	}

	ctx, e := NewCtx(a)
	if e != nil {
		return e
	}
	cfg, cerr := ctx.Store.LoadConfig()
	if cerr != nil {
		return fail("%v", cerr)
	}
	ops := make([]bindOp, 0, len(files))
	for _, f := range files {
		ops = append(ops, bindOp{
			NodeID: id, RepoName: repoName, File: f, Symbols: symList,
			AllSymbols: allSymbols, Partial: a.Str("partial"), Role: a.Str("role"),
			Why: why, KeepStatus: keepStatus, MarkStale: markStale, Force: a.Bool("force"), Session: a.Str("session"),
		})
	}

	return ctx.WithLock(func() *Error {
		dag, derr := ctx.Store.LoadDAG()
		if derr != nil {
			return fail("%v", derr)
		}
		bindings, berr := ctx.Store.LoadBindings()
		if berr != nil {
			return fail("%v", berr)
		}
		out, oe := applyBindOps(cfg, ctx.Root, dag, bindings, ops, newDiffCache())
		if oe != nil {
			return oe
		}

		detail := fmt.Sprintf("%s::%s", repoName, strings.Join(files, ","))
		if err := ctx.SaveBindings(bindings, "bind", id, detail); err != nil {
			return err
		}
		if out.statusChanged || out.staleChanged {
			action, detail := "node.status", "in_progress (first bind)"
			if out.staleChanged {
				if out.statusChanged {
					detail += "; stale: " + out.staleDetail()
				} else {
					action, detail = "node.stale", out.staleDetail()
				}
			}
			if err := ctx.SaveDAG(dag, action, id, detail); err != nil {
				return err
			}
		}

		n := dag.Node(id)
		title := ""
		if n != nil {
			title = n.Title
		}
		var sb strings.Builder
		sb.WriteString(fmt.Sprintf("[REQBOARD BIND] %s %s\n", id, title))
		if allSymbols {
			sb.WriteString(fmt.Sprintf("  文件级批量挂载：新增 %d 条，更新 %d 条\n", out.created, out.updated))
		} else if len(out.bound) > 1 {
			sb.WriteString(fmt.Sprintf("  批量挂载：新增 %d 条，更新 %d 条\n", out.created, out.updated))
		} else {
			verb := "新增"
			if out.created == 0 {
				verb = "更新"
			}
			sb.WriteString(fmt.Sprintf("  %s绑定 %s\n", verb, out.bound[0].ID))
		}
		for _, b := range out.bound {
			sym := b.Symbol
			if sym == "" {
				sym = "(file)"
			}
			sb.WriteString(fmt.Sprintf("    - %s  %s:%s::%s  role=%s\n", b.ID, b.Repo, b.File, sym, b.Role))
		}
		sb.WriteString("  why: " + why + "\n")
		if partial := a.Str("partial"); partial != "" {
			sb.WriteString("  partial anchor: " + partial + "（多节点共享公共符号时用于区分改动块）\n")
		}
		if keepStatus && !out.statusChanged {
			status := ""
			if n != nil {
				status = n.Status
			}
			sb.WriteString("  --keep-status: 节点状态保持 " + status + "\n")
		}
		if out.staleChanged {
			sb.WriteString("  --mark-stale: 已完结节点保持 " + n.Status + "，自动标 stale 交后续独立复核（refresh_stale）\n")
		}
		if out.staleChanged {
			sb.WriteString("  下一步: 改码后 `reqboard check --node " + id + "`；已标 stale 等待独立复核（refresh_stale），勿重开或自签 done。\n")
		} else {
			sb.WriteString("  下一步: 改码后 `reqboard check --node " + id + "`；无 Orphan/Broken 再 `reqboard done " + id + "`。\n")
		}
		data := map[string]interface{}{"ok": true, "bindings": out.bound, "created": out.created, "updated": out.updated}
		if out.staleChanged {
			data["stale"] = true
			data["stale_reason"] = out.staleReasons[id]
		}
		if len(out.bound) == 1 {
			data["binding"] = out.bound[0]
			data["updated"] = out.created == 0
		}
		ctx.Emit(sb.String(), data)
		return nil
	})
}

func multiFileBindError() *Error {
	return &Error{Code: 1, Msg: "multi-file bind requires --all-symbols", Text: "[REQBOARD BLOCKED] 多文件绑定仅支持配合 `--all-symbols`，按符号精细绑定不同文件请使用 `reqboard bind --batch -`\n"}
}

// applyBindOps validates every op against the in-memory dag/bindings and mutates
// them. Callers persist the result only after the whole slice succeeds, which is
// what makes `bind --batch` atomic.
func applyBindOps(cfg *model.Config, root string, dag *model.DAG, bindings *model.Bindings, ops []bindOp, cache *diffCache) (*bindOutcome, *Error) {
	out := &bindOutcome{}
	seenNode := map[string]bool{}
	for _, op := range ops {
		why := strings.TrimSpace(op.Why)
		if why == "" {
			return nil, &Error{Code: 1, Msg: "--why is required", Text: "[REQBOARD BLOCKED] --why 必填：每处代码改动都必须说明它对应哪条 PRD 规则。\n  -> 示例: reqboard bind " + op.NodeID + " --repo issue_api --file internal/service/x.go --symbol CreateIssue --role impl --why \"PRD 3.2 提单校验\"\n"}
		}
		if op.RepoName == "" || op.File == "" {
			return nil, fail("--repo and --file are required")
		}
		if op.AllSymbols && len(op.Symbols) > 0 {
			return nil, fail("--symbol 与 --all-symbols 只能二选一")
		}
		if !op.AllSymbols && len(op.Symbols) == 0 {
			return nil, fail("--symbol is required (or use --all-symbols)")
		}
		role := op.Role
		if role == "" {
			role = model.RoleImpl
		}
		if !model.ValidRole(role) {
			return nil, fail("invalid --role %q (impl|mock|test|helper)", role)
		}
		if op.Partial != "" && (op.AllSymbols || len(op.Symbols) > 1) {
			return nil, fail("--partial 仅适用于单符号绑定，不能与 --all-symbols 或多符号同用")
		}

		repo := findRepoConfig(cfg, op.RepoName)
		if repo == nil {
			var names []string
			for _, r := range cfg.Repos {
				names = append(names, r.Name)
			}
			return nil, fail("repo %q not configured (known: %s)", op.RepoName, strings.Join(names, ", "))
		}
		repoPath := store.RepoPath(root, *repo)
		abs, storedFile := resolveRepoFile(repoPath, op.File)
		rd := cache.get(op.RepoName, repoPath, repo.BaseRef)
		if rd.err != nil {
			return nil, fail("%v", rd.err)
		}

		st, serr := os.Stat(abs)
		fileExists := serr == nil && !st.IsDir()
		var baseSrc []byte
		baseExists := false
		if bsrc, berr := gitx.ShowFile(repoPath, rd.resolvedBase, storedFile); berr == nil {
			baseSrc = bsrc
			baseExists = true
		}
		if !fileExists && !baseExists {
			return nil, fail("file not found: %s", abs)
		}

		n, ne := findNodeOrFail(dag, op.NodeID)
		if ne != nil {
			return nil, ne
		}
		if n.Scope != model.ScopeMine {
			rule := "只有 scope=mine 的节点允许 bind。"
			switch n.Scope {
			case model.ScopeOutOfScope:
				rule = "out_of_scope 是 PRD 红线，禁止 Agent 挂载/修改该部分代码。"
			case model.ScopeExternal:
				rule = "external 是外部联调方依赖，禁止 Agent 修改其代码。"
			case model.ScopeCollaborator:
				rule = "collaborator 由协作者负责，禁止 Agent 修改其代码。"
			case model.ScopeTodo:
				rule = "todo 是前置依赖（DDL / 网关配置 / Feature Flag），不是业务写码节点，禁止 bind。"
			}
			return nil, &Error{Code: 1, Msg: "node scope is " + n.Scope, Text: fmt.Sprintf("[REQBOARD BLOCKED] 无法 bind %s：scope=%s\n  -> %s\n", op.NodeID, n.Scope, rule)}
		}
		if n.Status == model.StatusProposed {
			return nil, &Error{Code: 1, Msg: "node is proposed", Text: "[REQBOARD BLOCKED] 节点仍为 proposed，待 owner 审批，请勿提前改代码或挂载。\n"}
		}
		if n.Status == model.StatusDeprecated {
			return nil, &Error{Code: 1, Msg: "node is deprecated", Text: "[REQBOARD BLOCKED] 节点已 deprecated，禁止新增绑定；请清理残骸（To-Delete）而不是继续实现。\n"}
		}
		if n.Status == model.StatusDone {
			if !op.KeepStatus || !op.MarkStale {
				return nil, &Error{Code: 1, Msg: "node is done", Text: "[REQBOARD BLOCKED] 节点已 done；如需返工请人类先 Review 打回。若仅为同步本需求内新增归属，请显式使用 `reqboard bind --keep-status --mark-stale`（批量顶层设 keep_status: true, mark_stale: true）。\n"}
			}
			if n.Hold {
				return nil, &Error{Code: 1, Msg: "node is done and hold", Text: fmt.Sprintf("[REQBOARD BLOCKED] 节点 %s 已 done 且被人工 hold，即使带 --keep-status --mark-stale 也禁止同步绑定；请先由人类解除 hold。\n", op.NodeID)}
			}
		}
		if op.MarkStale && !op.KeepStatus {
			return nil, &Error{Code: 1, Msg: "--mark-stale requires --keep-status", Text: "[REQBOARD BLOCKED] --mark-stale 必须与 --keep-status 同用：仅用于受控同步已 done（非 hold）节点的本需求内归属，保持 done 不变并标 stale 交独立复核。\n"}
		}

		fileLevel := false
		var targets []string
		if op.AllSymbols {
			if cfg.ShouldOnlyMyCommits() {
				rd.ensureAuthors(cfg, repoPath)
			}
			found, level, err := changedSymbols(cfg, rd, repoPath, storedFile, abs, op.Force)
			if err != nil {
				return nil, fail("%v", err)
			}
			targets, fileLevel = found, level
			if len(targets) == 0 && !fileLevel {
				return nil, fail("文件 %s 相对 base 没有可绑定的符号改动", storedFile)
			}
		} else {
			targets = op.Symbols
			if strings.EqualFold(filepath.Ext(storedFile), ".go") {
				var curSyms, oldSyms []astx.Symbol
				if fileExists {
					src, err := os.ReadFile(abs)
					if err != nil {
						return nil, fail("read %s: %v", abs, err)
					}
					syms, perr := astx.ParseGo(storedFile, src)
					if perr != nil {
						return nil, fail("parse Go file %s: %v", storedFile, perr)
					}
					curSyms = syms
				}
				if baseExists {
					if bsyms, perr := astx.ParseGo(storedFile, baseSrc); perr == nil {
						oldSyms = bsyms
					}
				}
				var missingSyms []string
				var names []string
				for _, symbol := range op.Symbols {
					var sym *astx.Symbol
					if len(curSyms) > 0 {
						sym, names = astx.FindSymbol(curSyms, symbol)
					}
					if sym == nil && len(oldSyms) > 0 {
						var oldNames []string
						sym, oldNames = astx.FindSymbol(oldSyms, symbol)
						if len(names) == 0 {
							names = oldNames
						}
					}
					if sym == nil {
						missingSyms = append(missingSyms, symbol)
					}
				}
				if len(missingSyms) > 0 {
					sort.Strings(names)
					if len(names) > 40 {
						names = append(names[:40], "…")
					}
					return nil, &Error{Code: 1, Msg: "symbol not found: " + strings.Join(missingSyms, ", "), Text: fmt.Sprintf("[REQBOARD BLOCKED] 符号 %q 不存在于 %s:%s\n  -> 该文件真实顶层符号: %s\n  -> 请用真实符号重试；若文件改错，先 `reqboard check --node %s` 确认。\n", strings.Join(missingSyms, ", "), op.RepoName, storedFile, strings.Join(names, ", "), op.NodeID)}
				}
			}
		}

		granularity := model.GranularitySymbol
		hint := ""
		if op.Partial != "" {
			granularity = model.GranularityPartialSymbol
			hint = op.Partial
		}
		session := op.Session
		if session == "" {
			session = n.SessionID
		}
		if fileLevel {
			targets = []string{""}
			granularity = model.GranularityFile
			hint = ""
		}
		for _, sym := range targets {
			binding, isNew := upsertBinding(bindings, op.NodeID, op.RepoName, storedFile, sym, granularity, hint, role, why, session)
			out.bound = append(out.bound, binding)
			if isNew {
				out.created++
			} else {
				out.updated++
			}
			if !seenNode[op.NodeID] {
				seenNode[op.NodeID] = true
				out.nodeIDs = append(out.nodeIDs, op.NodeID)
			}
		}
		if n.Status == model.StatusDone {
			out.markStale(n, doneBindStaleReason(op.RepoName, storedFile, targets))
		}
		if n.Status == model.StatusPending && !op.KeepStatus {
			n.Status = model.StatusInProgress
			n.UpdatedAt = model.Now()
			out.statusChanged = true
		}
	}
	return out, nil
}

func findRepoConfig(cfg *model.Config, name string) *model.Repo {
	if cfg == nil {
		return nil
	}
	for i := range cfg.Repos {
		if cfg.Repos[i].Name == name {
			return &cfg.Repos[i]
		}
	}
	return nil
}

func resolveRepoFile(repoPath, file string) (abs, storedFile string) {
	abs = file
	if !filepath.IsAbs(abs) {
		abs = filepath.Join(repoPath, filepath.FromSlash(file))
	}
	storedFile = filepath.ToSlash(file)
	if filepath.IsAbs(file) {
		if rel, err := filepath.Rel(repoPath, file); err == nil && !strings.HasPrefix(rel, "..") {
			storedFile = filepath.ToSlash(rel)
		}
	}
	storedFile = filepath.ToSlash(filepath.Clean(filepath.FromSlash(storedFile)))
	return abs, storedFile
}

func flattenValues(vals []string) []string {
	var out []string
	for _, raw := range vals {
		for _, part := range strings.Split(raw, ",") {
			part = strings.TrimSpace(part)
			if part != "" {
				out = append(out, part)
			}
		}
	}
	return dedupStrings(out)
}

// batchBindItem mirrors one element of the `bind` array in a batch JSON spec.
type batchBindItem struct {
	NodeID     string   `json:"node_id"`
	Repo       string   `json:"repo"`
	File       string   `json:"file"`
	Files      []string `json:"files"`
	Symbol     string   `json:"symbol"`
	Symbols    []string `json:"symbols"`
	AllSymbols bool     `json:"all_symbols"`
	Partial    string   `json:"partial"`
	Role       string   `json:"role"`
	Why        string   `json:"why"`
	KeepStatus bool     `json:"keep_status"`
	MarkStale  bool     `json:"mark_stale"`
	Force      bool     `json:"force"`
}

type batchBindSpec struct {
	UnbindBroken     bool            `json:"unbind_broken"`
	UnbindBrokenNode string          `json:"unbind_broken_node"`
	Unbind           []string        `json:"unbind"`
	KeepStatus       bool            `json:"keep_status"`
	MarkStale        bool            `json:"mark_stale"`
	Bind             []batchBindItem `json:"bind"`
}

func readBatchSpec(src string) (*batchBindSpec, *Error) {
	var data []byte
	var err error
	if src == "-" {
		data, err = io.ReadAll(os.Stdin)
	} else {
		data, err = os.ReadFile(src)
	}
	if err != nil {
		return nil, fail("read batch spec: %v", err)
	}
	var spec batchBindSpec
	if err := json.Unmarshal(data, &spec); err != nil {
		return nil, fail("parse batch JSON: %v", err)
	}
	return &spec, nil
}

// buildBindOps validates and expands batch bind JSON items into flat bindOps.
// Shared by `bind --batch` and `settle --batch` so both follow one schema.
func buildBindOps(items []batchBindItem, defaultKeep, defaultMark, defaultForce bool, session, errPrefix string) ([]bindOp, *Error) {
	ops := make([]bindOp, 0, len(items))
	for i, item := range items {
		nodeID := strings.TrimSpace(item.NodeID)
		if nodeID == "" {
			return nil, fail("%s[%d]: node_id is required", errPrefix, i)
		}
		files := dedupStrings(item.Files)
		if len(files) == 0 {
			if strings.TrimSpace(item.File) == "" {
				return nil, fail("%s[%d]: file is required", errPrefix, i)
			}
			files = []string{item.File}
		}
		syms := flattenValues(append([]string{item.Symbol}, item.Symbols...))
		if len(files) > 1 && (!item.AllSymbols || len(syms) > 0) {
			return nil, multiFileBindError()
		}
		role := strings.TrimSpace(item.Role)
		if role == "" {
			role = model.RoleImpl
		}
		keep := item.KeepStatus || defaultKeep
		mark := item.MarkStale || defaultMark
		for _, f := range files {
			ops = append(ops, bindOp{
				NodeID:     nodeID,
				RepoName:   strings.TrimSpace(item.Repo),
				File:       f,
				Symbols:    syms,
				AllSymbols: item.AllSymbols,
				Partial:    strings.TrimSpace(item.Partial),
				Role:       role,
				Why:        strings.TrimSpace(item.Why),
				KeepStatus: keep,
				MarkStale:  mark,
				Force:      item.Force || defaultForce,
				Session:    session,
			})
		}
	}
	return ops, nil
}

func runBindBatch(a *Args) *Error {
	spec, se := readBatchSpec(a.Str("batch"))
	if se != nil {
		return se
	}
	ctx, e := NewCtx(a)
	if e != nil {
		return e
	}
	cfg, cerr := ctx.Store.LoadConfig()
	if cerr != nil {
		return fail("%v", cerr)
	}

	// Build ops up front so structural errors never touch the workspace.
	ops, oe := buildBindOps(spec.Bind, spec.KeepStatus, spec.MarkStale, a.Bool("force"), a.Str("session"), "bind")
	if oe != nil {
		return oe
	}

	return ctx.WithLock(func() *Error {
		dag, derr := ctx.Store.LoadDAG()
		if derr != nil {
			return fail("%v", derr)
		}
		bindings, berr := ctx.Store.LoadBindings()
		if berr != nil {
			return fail("%v", berr)
		}

		explicit := flattenValues(spec.Unbind)
		removed, broken, ue := removeBindings(cfg, ctx.Root, dag, bindings, explicit, spec.UnbindBroken, spec.UnbindBrokenNode)
		if ue != nil {
			return ue
		}

		// Everything below reuses the same single-repo diff cache.
		out, oe := applyBindOps(cfg, ctx.Root, dag, bindings, ops, newDiffCache())
		if oe != nil {
			return oe
		}
		if spec.KeepStatus && spec.MarkStale {
			for _, b := range removed {
				n := dag.Node(b.NodeID)
				if n == nil || n.Scope != model.ScopeMine || n.Status != model.StatusDone || n.Hold {
					continue
				}
				reason := "已完结节点移除失效绑定，待独立复核"
				if prev := out.staleReasons[n.ID]; prev != "" {
					reason = prev + "；" + reason
				}
				out.markStale(n, reason)
			}
		}

		changed := len(removed) > 0 || out.created > 0 || out.updated > 0
		if changed {
			var parts []string
			for _, b := range removed {
				parts = append(parts, b.ID)
			}
			detail := fmt.Sprintf("unbound=%d bound=+%d/~%d", len(removed), out.created, out.updated)
			if len(parts) > 0 {
				detail += " ids=" + strings.Join(parts, ",")
			}
			if err := ctx.SaveBindings(bindings, "bind-batch", "", detail); err != nil {
				return err
			}
		}
		if out.statusChanged || out.staleChanged {
			action, detail := "node.status", "in_progress (batch bind)"
			if out.staleChanged {
				if out.statusChanged {
					detail += "; stale: " + out.staleDetail()
				} else {
					action, detail = "node.stale", out.staleDetail()
				}
			}
			dagNodeIDs := append([]string{}, out.nodeIDs...)
			for _, id := range out.staleNodeIDs {
				dagNodeIDs = appendUniqueStr(dagNodeIDs, id)
			}
			if err := ctx.SaveDAG(dag, action, strings.Join(dagNodeIDs, ","), detail); err != nil {
				return err
			}
		}

		nodeSet := map[string]bool{}
		var nodeIDs []string
		addNode := func(id string) {
			if id != "" && !nodeSet[id] {
				nodeSet[id] = true
				nodeIDs = append(nodeIDs, id)
			}
		}
		for _, b := range removed {
			addNode(b.NodeID)
		}
		for _, id := range out.nodeIDs {
			addNode(id)
		}

		var sb strings.Builder
		sb.WriteString("[REQBOARD BIND BATCH]\n")
		if spec.UnbindBroken {
			sb.WriteString(fmt.Sprintf("  失效绑定清理：%d 条\n", len(broken)))
		}
		sb.WriteString(fmt.Sprintf("  解绑：%d 条（失效 %d）\n", len(removed), len(broken)))
		sb.WriteString(fmt.Sprintf("  绑定：新增 %d 条，更新 %d 条\n", out.created, out.updated))
		if len(nodeIDs) > 0 {
			sb.WriteString("  涉及节点: " + strings.Join(nodeIDs, ", ") + "\n")
		}
		for _, b := range removed {
			sym := b.Symbol
			if sym == "" {
				sym = "(file)"
			}
			sb.WriteString(fmt.Sprintf("    - 移除 %s  %s:%s::%s\n", b.ID, b.Repo, b.File, sym))
		}
		for _, b := range out.bound {
			sym := b.Symbol
			if sym == "" {
				sym = "(file)"
			}
			sb.WriteString(fmt.Sprintf("    - 绑定 %s  %s:%s::%s  role=%s\n", b.ID, b.Repo, b.File, sym, b.Role))
		}
		if out.staleChanged {
			sb.WriteString("  已标 stale: " + out.staleDetail() + "\n")
		}
		data := map[string]interface{}{
			"ok": true, "unbound_broken": len(broken), "unbound": len(explicit), "unbound_total": len(removed),
			"created": out.created, "updated": out.updated, "node_ids": nodeIDs,
			"broken_bindings": broken, "bindings": out.bound,
		}
		if out.staleChanged {
			data["stale_node_ids"] = out.staleNodeIDs
		}
		ctx.Emit(sb.String(), data)
		return nil
	})
}

// changedSymbols projects the file's diff hunks onto its Go AST symbols. For
// non-Go files (or changes outside any symbol) it returns fileLevel=true so the
// caller records one file-granularity binding instead. When config.only_my_commits
// is active, symbols proven 100% authored by other contributors are excluded so
// --all-symbols never accidentally adopts a colleague's symbols in a mixed file.
func changedSymbols(cfg *model.Config, rd *repoDiff, repoPath, storedFile, abs string, force bool) ([]string, bool, error) {
	baseRef := rd.resolvedBase
	files := rd.files
	wantAbs := filepath.Clean(abs)
	var fd *gitx.FileDiff
	for i := range files {
		p := filepath.Clean(filepath.Join(repoPath, filepath.FromSlash(files[i].Path)))
		if p == wantAbs || filepath.ToSlash(files[i].Path) == storedFile {
			fd = &files[i]
			break
		}
	}
	if fd == nil {
		return nil, false, fmt.Errorf("文件 %s 相对 %s 无改动，无法 --all-symbols", storedFile, baseRef)
	}

	onlyMine := cfg.ShouldOnlyMyCommits() && rd.matcher != nil && !rd.matcher.Empty()
	mixedAuthor := false
	if onlyMine {
		p := filepath.ToSlash(fd.Path)
		fAuthors := append([]gitx.AuthorInfo{}, rd.fileAuthors[p]...)
		if fd.OldPath != "" {
			if oldP := filepath.ToSlash(fd.OldPath); oldP != p {
				fAuthors = append(fAuthors, rd.fileAuthors[oldP]...)
			}
		}
		isDirty := fd.Untracked || rd.dirtyFiles[p]
		hasMine := isDirty
		hasOther := false
		for _, a := range fAuthors {
			if rd.matcher.Matches(a) {
				hasMine = true
			} else {
				hasOther = true
			}
		}
		if hasOther && !hasMine {
			return nil, false, fmt.Errorf("文件 %s 的改动全部来自其他提交人（%s），已跳过 --all-symbols；如确需认领请改用显式 --symbol", storedFile, strings.Join(gitx.AuthorLabels(fAuthors), ", "))
		}
		if hasOther && hasMine {
			mixedAuthor = true
		}
	}

	if fd.Binary || !strings.EqualFold(filepath.Ext(storedFile), ".go") {
		return nil, true, nil
	}
	var oldSrc, newSrc []byte
	var oldSyms, newSyms []astx.Symbol
	var err error
	if fd.Status == "deleted" {
		oldPath := storedFile
		if fd.OldPath != "" {
			oldPath = filepath.ToSlash(fd.OldPath)
		}
		bsrc, berr := gitx.ShowFile(repoPath, baseRef, oldPath)
		if berr != nil {
			return nil, false, berr
		}
		oldSrc = bsrc
		oldSyms, err = astx.ParseGo(oldPath, oldSrc)
		if err != nil {
			return nil, false, fmt.Errorf("parse deleted Go file %s: %w", oldPath, err)
		}
	} else {
		newSrc, err = os.ReadFile(abs)
		if err != nil {
			return nil, false, err
		}
		newSyms, err = astx.ParseGo(storedFile, newSrc)
		if err != nil {
			return nil, false, fmt.Errorf("parse Go file %s: %w", storedFile, err)
		}
		if !fd.Untracked && fd.Status != "added" {
			oldPath := storedFile
			if fd.OldPath != "" {
				oldPath = filepath.ToSlash(fd.OldPath)
			}
			if bsrc, berr := gitx.ShowFile(repoPath, baseRef, oldPath); berr == nil {
				oldSrc = bsrc
				if osyms, perr := astx.ParseGo(oldPath, oldSrc); perr == nil {
					oldSyms = osyms
				}
			}
		}
	}
	hunks := fd.Hunks
	if fd.Untracked {
		lines := strings.Split(strings.TrimSuffix(string(newSrc), "\n"), "\n")
		if len(newSrc) == 0 {
			lines = nil
		}
		h := gitx.Hunk{NewStart: 1, NewCount: len(lines), Lines: make([]string, 0, len(lines))}
		for _, line := range lines {
			h.Lines = append(h.Lines, "+"+line)
		}
		hunks = []gitx.Hunk{h}
	}
	hits := astx.ProjectDiff(oldSrc, newSrc, oldSyms, newSyms, hunks)

	var blame map[int]gitx.BlameLine
	var addedLines []int
	if mixedAuthor && fd.Status != "deleted" {
		if b, berr := gitx.BlameLines(repoPath, filepath.ToSlash(fd.Path)); berr == nil {
			blame = b
			addedLines = gitx.AddedLineNumbers(hunks)
		}
	}

	seen := map[string]bool{}
	var out []string
	skippedOther := 0
	for _, h := range hits {
		if h.Symbol.Name == "" || h.Symbol.Name == "(file)" || seen[h.Symbol.Name] {
			continue
		}
		if blame != nil {
			touchedByMe := false
			sawOther := false
			matchedAdded := 0
			symStart := h.Symbol.RangeStart()
			for _, ln := range addedLines {
				if symStart > 0 && h.Symbol.End >= symStart && (ln < symStart || ln > h.Symbol.End) {
					continue
				}
				matchedAdded++
				bl, ok := blame[ln]
				if !ok {
					continue
				}
				if bl.Uncommitted || rd.matcher.Matches(bl.Author) {
					touchedByMe = true
				} else {
					sawOther = true
				}
			}
			if h.Deleted > 0 && matchedAdded == 0 {
				touchedByMe = true
			}
			if sawOther && !touchedByMe {
				skippedOther++
				continue
			}
		}
		seen[h.Symbol.Name] = true
		out = append(out, h.Symbol.Name)
	}
	sort.Strings(out)
	if len(out) == 0 {
		if skippedOther > 0 {
			return nil, false, fmt.Errorf("文件 %s 中命中的 %d 个符号改动全部来自其他提交人，无本人改动可 --all-symbols；如确需认领请改用显式 --symbol", storedFile, skippedOther)
		}
		// Changes outside any top-level symbol (imports/package comments) still
		// need ownership: fall back to a file-granularity binding.
		return nil, true, nil
	}
	// Anti-drift safeguard: on an existing modified file touching multiple symbols,
	// refuse blind --all-symbols adoption unless --force is passed, listing exact
	// changed symbols so the caller attributes each deliberately.
	if !force && !fd.Untracked && fd.Status == "modified" && len(out) > 1 {
		return nil, false, fmt.Errorf("存量修改文件 %s 改动了 %d 个符号（%s），默认禁止 --all-symbols 一键全绑以防夹带越界改动；请用 --symbol 精确绑定，或确认全属本节点后加 --force",
			storedFile, len(out), strings.Join(out, ", "))
	}
	return out, false, nil
}

func upsertBinding(bindings *model.Bindings, nodeID, repoName, storedFile, symbol, granularity, hint, role, why, session string) (*model.Binding, bool) {
	for i := range bindings.Bindings {
		b := &bindings.Bindings[i]
		if b.NodeID == nodeID && b.Repo == repoName && filepath.ToSlash(b.File) == storedFile && b.Symbol == symbol {
			b.Granularity = granularity
			b.AnchorHint = hint
			b.Role = role
			b.Why = why
			b.SessionID = session
			b.BoundAt = model.Now()
			return b, false
		}
	}
	used := map[string]bool{}
	for _, b := range bindings.Bindings {
		used[b.ID] = true
	}
	nb := model.Binding{
		ID:     model.NewID("bd", used, nodeID, repoName, storedFile, symbol, model.Now()),
		NodeID: nodeID, Repo: repoName, File: storedFile,
		Granularity: granularity, Symbol: symbol, AnchorHint: hint,
		Role: role, Why: why, SessionID: session, BoundAt: model.Now(),
	}
	bindings.Bindings = append(bindings.Bindings, nb)
	return &bindings.Bindings[len(bindings.Bindings)-1], true
}

func runUnbind(a *Args, rest []string) *Error {
	broken := a.Bool("broken")
	ids := flattenValues(a.Pos())
	if !broken && len(ids) == 0 {
		return &Error{Code: 1, Msg: "usage: reqboard unbind <binding-id>... | reqboard unbind --broken [--node <node-id>]", Text: "用法:\n  reqboard unbind <binding-id> [<binding-id> ...]   # 支持逗号分隔\n  reqboard unbind --broken [--node <node-id>]        # 一键清理失效绑定\n"}
	}
	nodeFilter := a.Str("node")
	if nodeFilter != "" && !broken {
		return fail("--node 仅可与 --broken 同用")
	}
	ctx, e := NewCtx(a)
	if e != nil {
		return e
	}
	cfg, cerr := ctx.Store.LoadConfig()
	if cerr != nil {
		return fail("%v", cerr)
	}
	return ctx.WithLock(func() *Error {
		dag, derr := ctx.Store.LoadDAG()
		if derr != nil {
			return fail("%v", derr)
		}
		bindings, berr := ctx.Store.LoadBindings()
		if berr != nil {
			return fail("%v", berr)
		}

		removed, brokenList, ue := removeBindings(cfg, ctx.Root, dag, bindings, ids, broken, nodeFilter)
		if ue != nil {
			return ue
		}
		if len(removed) == 0 {
			ctx.Emit("[REQBOARD UNBIND] 无失效绑定\n", map[string]interface{}{"ok": true, "removed": 0, "broken": 0})
			return nil
		}

		var parts []string
		for _, b := range removed {
			parts = append(parts, fmt.Sprintf("%s:%s::%s", b.Repo, b.File, b.Symbol))
		}
		if err := ctx.SaveBindings(bindings, "unbind", "", strings.Join(parts, ", ")); err != nil {
			return err
		}

		var sb strings.Builder
		sb.WriteString(fmt.Sprintf("[REQBOARD UNBIND] 已移除 %d 条绑定\n", len(removed)))
		for _, b := range removed {
			sym := b.Symbol
			if sym == "" {
				sym = "(file)"
			}
			sb.WriteString(fmt.Sprintf("  - %s  %s:%s::%s  node=%s\n", b.ID, b.Repo, b.File, sym, b.NodeID))
		}
		removedIDs := make([]string, 0, len(removed))
		for _, b := range removed {
			removedIDs = append(removedIDs, b.ID)
		}
		data := map[string]interface{}{
			"ok": true, "removed": len(removed), "broken": len(brokenList),
			"binding_ids": removedIDs, "bindings": removed,
		}
		ctx.Emit(sb.String(), data)
		return nil
	})
}

// removeBindings validates explicit binding ids (failing atomically if any is
// missing), optionally audits and collects broken bindings, and removes the
// union from bindings in place.
func removeBindings(cfg *model.Config, root string, dag *model.DAG, bindings *model.Bindings, explicitIDs []string, includeBroken bool, nodeFilter string) ([]model.Binding, []audit.BrokenBinding, *Error) {
	var missing []string
	for _, id := range explicitIDs {
		if bindings.FindBinding(id) == nil {
			missing = append(missing, id)
		}
	}
	if len(missing) > 0 {
		return nil, nil, fail("binding not found: %s", strings.Join(missing, ", "))
	}

	removeSet := map[string]bool{}
	var brokenList []audit.BrokenBinding
	if includeBroken {
		opts := audit.Options{}
		if nodeFilter != "" {
			if dag.Node(nodeFilter) == nil {
				return nil, nil, fail("node not found: %s", nodeFilter)
			}
			opts.NodeID = nodeFilter
		} else {
			opts.All = true
		}
		rep := audit.Run(cfg, root, dag, bindings, opts)
		brokenList = rep.Broken
		for _, bb := range rep.Broken {
			removeSet[bb.BindingID] = true
		}
	}
	for _, id := range explicitIDs {
		removeSet[id] = true
	}
	if len(removeSet) == 0 {
		return nil, brokenList, nil
	}

	var removed []model.Binding
	kept := make([]model.Binding, 0, len(bindings.Bindings))
	for _, b := range bindings.Bindings {
		if removeSet[b.ID] {
			removed = append(removed, b)
			continue
		}
		kept = append(kept, b)
	}
	bindings.Bindings = kept
	return removed, brokenList, nil
}
