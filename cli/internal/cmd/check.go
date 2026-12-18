package cmd

import (
	"fmt"
	"sort"
	"strings"

	"reqboard/internal/audit"
	"reqboard/internal/gate"
	"reqboard/internal/model"
)

func runCheck(a *Args, rest []string) *Error {
	ctx, e := NewCtx(a)
	if e != nil {
		return e
	}
	cfg, cerr := ctx.Store.LoadConfig()
	if cerr != nil {
		return fail("%v", cerr)
	}
	dag, derr := ctx.Store.LoadDAG()
	if derr != nil {
		return fail("%v", derr)
	}
	bindings, berr := ctx.Store.LoadBindings()
	if berr != nil {
		return fail("%v", berr)
	}
	opts := audit.Options{IncludeAllAuthors: a.Bool("all-authors")}
	if a.Has("node") {
		opts.NodeID = a.Str("node")
		if dag.Node(opts.NodeID) == nil {
			return fail("node not found: %s", opts.NodeID)
		}
	} else {
		opts.All = true
	}
	rep := audit.Run(cfg, ctx.Root, dag, bindings, opts)

	// Verification nodes that already carry evidence (or are already done) must
	// have a passing structured conclusion with no residual and unchanged code.
	// Pending verification nodes without evidence are left to the normal flow.
	verifViolations := map[string][]gate.Violation{}
	for _, n := range dag.Nodes {
		if n == nil || !n.IsVerification() {
			continue
		}
		if opts.NodeID != "" && n.ID != opts.NodeID {
			continue
		}
		if n.Status != model.StatusDone && !hasVerificationEvidence(n) {
			continue
		}
		if vs := gate.VerificationViolations(dag, rep, bindings, n); len(vs) > 0 {
			verifViolations[n.ID] = vs
		}
	}

	verifCount := 0
	for _, vs := range verifViolations {
		verifCount += len(vs)
	}

	// Upstream consistency: a node already marked done must not sit on a
	// reopened/undone blocking upstream. Only the workspace-wide `--all` sweep
	// enforces this global invariant; scoped `--node` stays a local self-check.
	upstreamViolations := map[string][]gate.Violation{}
	if opts.All {
		for _, n := range dag.Nodes {
			if n == nil || n.Status != model.StatusDone {
				continue
			}
			if vs := gate.UpstreamViolations(dag, n.ID); len(vs) > 0 {
				upstreamViolations[n.ID] = vs
			}
		}
	}
	upstreamCount := 0
	for _, vs := range upstreamViolations {
		upstreamCount += len(vs)
	}

	var sb strings.Builder
	scope := "all"
	if opts.NodeID != "" {
		scope = opts.NodeID
	}
	sb.WriteString(fmt.Sprintf("[REQBOARD CHECK] scope=%s  changed_files=%d  violations=%d\n", scope, rep.ChangedFiles, rep.Violations+verifCount+upstreamCount))
	sb.WriteString(fmt.Sprintf("  Attributed(已归因)=%d  Orphan Diff(孤儿)=%d  To-Delete(残骸)=%d  Leased(队友租约)=%d  Broken Binding=%d  Forbidden(禁改)=%d  OtherAuthors(他人提交)=%d\n",
		len(rep.Attributed), len(rep.Orphan), len(rep.ToDelete), len(rep.Leased), len(rep.Broken), len(rep.Forbidden), len(rep.OtherAuthors)))
	if len(rep.OtherAuthors) > 0 {
		names := collectEntryAuthors(rep.OtherAuthors)
		authorHint := ""
		if len(names) > 0 {
			authorHint = "（" + strings.Join(names, ", ") + "）"
		}
		sb.WriteString(fmt.Sprintf("  已按提交人隐藏他人未归属改动 %d 处%s（不计入告警；查看全量请加 --all-authors 或 `reqboard filter set --only-mine=false`）\n",
			len(rep.OtherAuthors), authorHint))
	}
	if len(rep.Ignored) > 0 {
		if len(rep.Ignored) <= 5 {
			sb.WriteString(fmt.Sprintf("  已过滤文件 %d 个（单测/生成代码/未命中 include）: %s\n", len(rep.Ignored), strings.Join(rep.Ignored, ", ")))
		} else {
			sb.WriteString(fmt.Sprintf("  已过滤文件 %d 个（单测/生成代码/未命中 include）: %s … 等共 %d 个（完整列表见 --json）\n",
				len(rep.Ignored), strings.Join(rep.Ignored[:5], ", "), len(rep.Ignored)))
		}
	}
	sb.WriteString(fmt.Sprintf("  Diff filter: exclude_tests=%t only_my_commits=%t include_globs=%d ignore_globs=%d\n",
		rep.Filter.ExcludeTests, rep.Filter.OnlyMyCommits, len(rep.Filter.IncludeGlobs), len(rep.Filter.IgnoreGlobs)))
	for _, r := range rep.Repos {
		if r.Error != "" {
			sb.WriteString(fmt.Sprintf("  [REPO ERROR] %s (%s): %s\n", r.Name, r.Path, r.Error))
		}
		if r.AuthorFallback {
			sb.WriteString(fmt.Sprintf("  [WARN] 仓库 %s 未配置 git user.email，已自动回退展示全部作者改动（可配置 git user.email 或 `reqboard filter set --authors ...`）\n", r.Name))
		}
	}
	if len(rep.Orphan) > 0 {
		sb.WriteString("\n  [Orphan Diff] 未挂载到任何功能点的改动（疑似越界/过度设计）:\n")
		for _, x := range rep.Orphan {
			authorTag := ""
			if len(x.Authors) > 0 {
				authorTag = " [" + strings.Join(x.Authors, ", ") + "]"
			}
			sb.WriteString(fmt.Sprintf("    - %s:%s :: %s (+%d/-%d)%s\n", x.Repo, x.File, x.Symbol, x.Added, x.Deleted, authorTag))
			if x.Correction != "" {
				sb.WriteString("      -> " + x.Correction + "\n")
			}
		}
	}
	if len(rep.ToDelete) > 0 {
		sb.WriteString("\n  [To-Delete 残骸] deprecated 节点的历史绑定仍有改动:\n")
		for _, x := range rep.ToDelete {
			sb.WriteString(fmt.Sprintf("    - %s:%s :: %s (+%d/-%d) <- %s\n", x.Repo, x.File, x.Symbol, x.Added, x.Deleted, strings.Join(x.NodeIDs, ",")))
			if x.Correction != "" {
				sb.WriteString("      -> " + x.Correction + "\n")
			}
		}
	}
	if len(rep.Broken) > 0 {
		sb.WriteString("\n  [Broken Binding] 绑定的符号/文件已不存在:\n")
		for _, b := range rep.Broken {
			sb.WriteString(fmt.Sprintf("    - %s %s: %s:%s::%s  (%s)\n", b.BindingID, b.NodeID, b.Repo, b.File, b.Symbol, b.Reason))
			if len(b.Available) > 0 {
				sb.WriteString("      真实符号: " + strings.Join(b.Available, ", ") + "\n")
			}
			if b.Correction != "" {
				sb.WriteString("      -> " + b.Correction + "\n")
			}
		}
	}
	if len(rep.Forbidden) > 0 {
		sb.WriteString("\n  [Forbidden 禁改路径] 改动命中约束 forbid_globs:\n")
		for _, fh := range rep.Forbidden {
			sb.WriteString(fmt.Sprintf("    - [%s %s] %s:%s :: %s — %s\n", fh.ConstraintID, fh.Pattern, fh.Repo, fh.File, fh.Symbol, fh.Rule))
			if fh.Correction != "" {
				sb.WriteString("      -> " + fh.Correction + "\n")
			}
		}
	}
	if len(rep.Leased) > 0 {
		sb.WriteString("\n  [Leased] 队友租约中的改动（--node 自检不误报）:\n")
		for _, x := range rep.Leased {
			sb.WriteString(fmt.Sprintf("    - %s:%s :: %s (+%d/-%d) <- lease %s\n", x.Repo, x.File, x.Symbol, x.Added, x.Deleted, strings.Join(x.LeaseSessions, ",")))
		}
	}
	verifIDs := make([]string, 0, len(verifViolations))
	for id := range verifViolations {
		verifIDs = append(verifIDs, id)
	}
	sort.Strings(verifIDs)
	if len(verifIDs) > 0 {
		sb.WriteString("\n  [Verification 验收结论] 结构化结论未通过或代码已变更:\n")
		for _, id := range verifIDs {
			for _, v := range verifViolations[id] {
				sb.WriteString(fmt.Sprintf("    - %s [%s] %s\n", id, v.Code, v.Message))
				if v.Correction != "" {
					sb.WriteString("      -> " + v.Correction + "\n")
				}
			}
		}
	}
	upstreamIDs := make([]string, 0, len(upstreamViolations))
	for id := range upstreamViolations {
		upstreamIDs = append(upstreamIDs, id)
	}
	sort.Strings(upstreamIDs)
	if len(upstreamIDs) > 0 {
		sb.WriteString("\n  [Upstream 上游依赖] 已 done 节点的阻塞上游已不在 done:\n")
		for _, id := range upstreamIDs {
			for _, v := range upstreamViolations[id] {
				sb.WriteString(fmt.Sprintf("    - %s [%s] %s\n", id, v.Code, v.Message))
				if v.Correction != "" {
					sb.WriteString("      -> " + v.Correction + "\n")
				}
			}
		}
	}
	var dagWarnings []dagWarning
	if opts.All {
		dagWarnings = detectDAGWarnings(dag, bindings, loadPRDDoc(ctx), loadSourceDocs(ctx, dag))
	}
	if len(dagWarnings) > 0 {
		sb.WriteString("\n  [DAG 异味告警]（非阻断，建议核对）:\n")
		for _, w := range dagWarnings {
			sb.WriteString(fmt.Sprintf("    - %s (%s): %s\n", w.NodeID, w.Title, w.Message))
		}
	}
	totalViolations := rep.Violations + verifCount + upstreamCount
	if totalViolations == 0 {
		sb.WriteString("\n  [OK] 无 Orphan Diff / To-Delete / Broken Binding / Forbidden / 验收结论问题，可继续完结流程。\n")
	} else {
		sb.WriteString(fmt.Sprintf("\n  [REQBOARD BLOCKED] 发现 %d 处违规，禁止标记 done。\n", totalViolations))
		sb.WriteString("  -> 按上面每条纠偏命令处理后重跑 `reqboard check --all`。\n")
	}

	data := map[string]interface{}{
		"ok":            totalViolations == 0,
		"scope":         scope,
		"changed_files": rep.ChangedFiles,
		"violations":    totalViolations,
		"buckets": map[string]interface{}{
			"attributed":      rep.Attributed,
			"orphan":          rep.Orphan,
			"other_authors":   rep.OtherAuthors,
			"to_delete":       rep.ToDelete,
			"leased":          rep.Leased,
			"broken_bindings": rep.Broken,
			"forbidden":       rep.Forbidden,
		},
		"verification":             verifViolations,
		"verification_violations":  verifCount,
		"verification_nodes":       len(verifViolations),
		"upstream_violations":      upstreamViolations,
		"upstream_violation_count": upstreamCount,
		"upstream_nodes":           len(upstreamViolations),
		"node_stats":               rep.NodeStats,
		"repos":                    rep.Repos,
		"ignored_files":            rep.Ignored,
		"filter":                   rep.Filter,
		"dag_warnings":             dagWarnings,
	}
	ctx.Emit(sb.String(), data)
	if totalViolations > 0 {
		return &Error{Code: 1, Silent: true}
	}
	return nil
}

func hasVerificationEvidence(n *model.Node) bool {
	if n == nil {
		return false
	}
	ev := n.Evidence
	return len(ev.TraceIDs)+len(ev.TestCases)+len(ev.Extra) > 0
}

func collectEntryAuthors(entries []audit.Entry) []string {
	seen := map[string]bool{}
	var out []string
	for _, e := range entries {
		for _, a := range e.Authors {
			if a == "" || seen[a] {
				continue
			}
			seen[a] = true
			out = append(out, a)
		}
	}
	sort.Strings(out)
	return out
}
