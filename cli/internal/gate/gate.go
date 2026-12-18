// Package gate implements the four hard gates for `reqboard done`.
package gate

import (
	"fmt"
	"strings"

	"reqboard/internal/audit"
	"reqboard/internal/evidence"
	"reqboard/internal/model"
)

// Violation is one failed gate item with a concrete correction command.
type Violation struct {
	Gate       int    `json:"gate"`
	Code       string `json:"code"`
	Message    string `json:"message"`
	Correction string `json:"correction,omitempty"`
}

// UpstreamViolations reports Gate 1 violations: every blocking upstream of the
// node must exist, must not be deprecated, and must already be done. It is the
// single source of truth shared by `done`/`settle` (via Evaluate) and by
// `check --all`, which re-evaluates already-done nodes so a reopened upstream
// cannot leave a done downstream silently green.
func UpstreamViolations(dag *model.DAG, nodeID string) []Violation {
	var out []Violation
	for _, e := range dag.InEdges(nodeID) {
		if !model.BlockingEdge(e.Kind) {
			continue
		}
		from := dag.Node(e.From)
		if from == nil {
			out = append(out, Violation{
				Gate: 1, Code: "upstream_missing",
				Message:    fmt.Sprintf("入边 %s 指向不存在的上游节点 %s", e.ID, e.From),
				Correction: "修复 dag.json 中的悬空边或 `reqboard edge remove " + e.ID + "`",
			})
			continue
		}
		if from.Status == model.StatusDeprecated {
			out = append(out, Violation{
				Gate: 1, Code: "upstream_deprecated",
				Message:    fmt.Sprintf("入边 %s (%s -> %s) 指向已废弃的上游节点 %s（%s）", e.ID, from.ID, nodeID, from.ID, from.Title),
				Correction: fmt.Sprintf("移除指向废弃节点的失效依赖边：`reqboard edge remove %s`（若依赖关系仍成立，请改连有效上游节点）", e.ID),
			})
			continue
		}
		if from.Status != model.StatusDone {
			msg := fmt.Sprintf("入边 %s (%s -> %s) 的上游节点 %s 仍为 %s", e.ID, from.ID, nodeID, from.ID, from.Status)
			correction := fmt.Sprintf("先推进上游节点：`reqboard claim %s`，完成后 `reqboard done %s`", from.ID, from.ID)
			switch from.Scope {
			case model.ScopeTodo:
				msg = fmt.Sprintf("前置 TODO 未完成：入边 %s (%s -> %s) 的 TODO 节点 %s (%s) 仍为 %s", e.ID, from.ID, nodeID, from.ID, from.Title, from.Status)
				correction = fmt.Sprintf("先完成前置 TODO：`reqboard done %s`（`reqboard todo list` 可查看全部 TODO 与阻塞关系）", from.ID)
			case model.ScopeExternal, model.ScopeCollaborator:
				correction = fmt.Sprintf("等待外部/协作者就绪后标记 done（`reqboard done %s [--unmock-downstream]`），或经人类确认将入边改为 mocked 并行开发（`reqboard edge update %s --kind mocked --note \"...\"`）；禁止对 %s 节点执行 claim", from.ID, e.ID, from.Scope)
			}
			out = append(out, Violation{
				Gate: 1, Code: "upstream_not_done",
				Message:    msg,
				Correction: correction,
			})
		}
	}
	return out
}

// Evaluate checks the four done gates for a node.
func Evaluate(dag *model.DAG, bindings *model.Bindings, rep *audit.Report, nodeID string) []Violation {
	n := dag.Node(nodeID)
	if n == nil {
		return []Violation{{Gate: 0, Code: "node_missing", Message: "node not found: " + nodeID}}
	}

	// Gate 1: every blocking upstream must be done.
	out := UpstreamViolations(dag, nodeID)

	// Gate 2: zero mock debt.
	for _, e := range dag.InEdges(nodeID) {
		if e.Kind == model.EdgeMocked {
			msg := fmt.Sprintf("入边 %s (%s -> %s) 仍处于 mocked 状态", e.ID, e.From, nodeID)
			if e.Note != "" {
				msg += "：" + e.Note
			}
			out = append(out, Violation{
				Gate: 2, Code: "mocked_edge", Message: msg,
				Correction: fmt.Sprintf("拆 Mock 后 `reqboard edge update %s --kind hard`（会自动把 %s 标 stale 复检）", e.ID, nodeID),
			})
		}
		if e.Kind == model.EdgeStale {
			out = append(out, Violation{
				Gate: 2, Code: "stale_edge",
				Message:    fmt.Sprintf("入边 %s (%s -> %s) 处于 stale 状态，契约待重核", e.ID, e.From, nodeID),
				Correction: fmt.Sprintf("重核契约后 `reqboard edge update %s --kind hard`", e.ID),
			})
		}
	}
	for _, m := range n.PendingMocks() {
		out = append(out, Violation{
			Gate: 2, Code: "self_mock",
			Message:    fmt.Sprintf("节点自身 Mock 债未销账：%s (%s)", m.ID, m.Desc),
			Correction: fmt.Sprintf("`reqboard mock resolve %s --mock %s`", nodeID, m.ID),
		})
	}
	for _, b := range bindings.BindingsForNode(nodeID) {
		if b.Role == model.RoleMock {
			out = append(out, Violation{
				Gate: 2, Code: "mock_binding",
				Message:    fmt.Sprintf("存在未清理的 mock 绑定 %s: %s:%s::%s", b.ID, b.Repo, b.File, b.Symbol),
				Correction: fmt.Sprintf("删除 Mock 代码后 `reqboard unbind %s`，或改绑为 impl：`reqboard bind %s --repo %s --file %s --symbol %s --role impl --why \"...\"`", b.ID, nodeID, b.Repo, b.File, b.Symbol),
			})
		}
	}

	// Gate 3: no unresolved review notes (stale is a scheduling refresh marker
	// that clears automatically once the node passes all objective gates).
	for _, note := range n.OpenNotes() {
		out = append(out, Violation{
			Gate:       3,
			Code:       "open_review_note",
			Message:    fmt.Sprintf("存在未闭环批注 %s：%s", note.ID, note.Comment),
			Correction: fmt.Sprintf("修复后执行 `reqboard node review %s --pass`（或 `settle`）关闭批注并继续完结", nodeID),
		})
	}

	if n.IsVerification() {
		out = append(out, VerificationViolations(dag, rep, bindings, n)...)
	}

	// Gate 4: code cleanliness for this node.
	if rep != nil {
		for _, repo := range rep.Repos {
			if repo.Error != "" {
				out = append(out, Violation{Gate: 4, Code: "repo_error",
					Message: fmt.Sprintf("仓库 %s 无法审计：%s", repo.Name, repo.Error)})
			}
		}
		for _, b := range rep.Broken {
			if b.NodeID != nodeID {
				continue
			}
			msg := fmt.Sprintf("Broken Binding %s: %s:%s::%s（%s）", b.BindingID, b.Repo, b.File, b.Symbol, b.Reason)
			out = append(out, Violation{Gate: 4, Code: "broken_binding", Message: msg, Correction: b.Correction})
		}
		reportOrphan := func(e audit.Entry) {
			out = append(out, Violation{
				Gate: 4, Code: "orphan_diff",
				Message:    fmt.Sprintf("未归因改动：%s:%s::%s (+%d/-%d)", e.Repo, e.File, e.Symbol, e.Added, e.Deleted),
				Correction: e.Correction,
			})
		}
		for _, e := range rep.Orphan {
			if rep.Scope == nodeID || audit.InNodeScope(e, n, bindings) {
				reportOrphan(e)
			}
		}
		for _, e := range rep.Leased {
			if contains(e.LeaseNodes, nodeID) {
				reportOrphan(e)
			}
		}
		for _, e := range rep.ToDelete {
			if !contains(e.NodeIDs, nodeID) {
				continue
			}
			out = append(out, Violation{
				Gate: 4, Code: "to_delete",
				Message:    fmt.Sprintf("存在待清理残骸：%s:%s::%s (+%d/-%d)", e.Repo, e.File, e.Symbol, e.Added, e.Deleted),
				Correction: e.Correction,
			})
		}
		for _, hit := range rep.Forbidden {
			if hit.Scope == model.ConstraintPartial && !contains(hit.NodeIDs, nodeID) {
				continue
			}
			out = append(out, Violation{Gate: 4, Code: "forbidden_path", Correction: hit.Correction,
				Message: fmt.Sprintf("约束 %s 禁改路径（%s）：%s:%s — %s", hit.ConstraintID, hit.Pattern, hit.Repo, hit.File, hit.Rule)})
		}
	}
	return out
}

// VerificationViolations validates structured conclusions on a verification
// node: the conclusion must be an explicit PASS, carry no unresolved residual
// item, and be tied to verifiable code. Code ownership is taken from the node's
// own non-mock bindings plus the bindings of its direct hard upstream
// dependencies (so upstream implementation drift invalidates old PASS).
func VerificationViolations(dag *model.DAG, rep *audit.Report, bindings *model.Bindings, n *model.Node) []Violation {
	if n == nil || !n.IsVerification() {
		return nil
	}
	items := allEvidenceItems(n.Evidence)
	if len(items) == 0 {
		return []Violation{{Gate: 3, Code: "missing_verification_evidence", Message: "验收节点需要实测证据"}}
	}
	root := ""
	if rep != nil {
		root = rep.Root
	}
	var out []Violation
	for _, item := range items {
		c, isConclusion, err := evidence.Parse(item, root)
		if err != nil {
			out = append(out, Violation{Gate: 3, Code: "verification_evidence_unreadable", Message: err.Error()})
			continue
		}
		if !isConclusion || c == nil {
			continue
		}
		if !c.Passed {
			out = append(out, Violation{Gate: 3, Code: "verification_not_passed",
				Message: fmt.Sprintf("结构化验收结论未明确通过（verdict=%q）；只有明确的 PASS 才能作为整节点验收通过", c.Verdict)})
		}
		if len(c.Residuals) > 0 {
			out = append(out, Violation{Gate: 3, Code: "verification_residual",
				Message: fmt.Sprintf("验收结论仍有 %d 项未清残余：%s", len(c.Residuals), previewResiduals(c.Residuals))})
		}
		// Code association is only meaningful for a conclusion that otherwise
		// claims a clean pass; failing conclusions are already blocked.
		if c.Passed && len(c.Residuals) == 0 {
			if v := codeAssociationViolation(dag, rep, bindings, n, c); v != nil {
				out = append(out, *v)
			}
		}
	}
	return out
}

// allEvidenceItems flattens every evidence bucket. Trace IDs and test cases are
// ordinary text and parse as non-conclusions; only conclusion-bearing JSON is
// validated.
func allEvidenceItems(ev model.Evidence) []string {
	out := make([]string, 0, len(ev.TraceIDs)+len(ev.TestCases)+len(ev.Extra))
	out = append(out, ev.TraceIDs...)
	out = append(out, ev.TestCases...)
	out = append(out, ev.Extra...)
	return out
}

func previewResiduals(items []string) string {
	const max = 3
	shown := items
	if len(shown) > max {
		shown = shown[:max]
	}
	s := strings.Join(shown, "; ")
	if len(items) > max {
		s += " …"
	}
	if len(s) > 300 {
		s = s[:300] + "…"
	}
	return s
}

// codeAssociationViolation proves that the passing conclusion refers to the
// code the node actually owns (its own non-mock bindings plus direct hard
// upstream dependencies' non-mock bindings); if neither is bound, an explicit
// repo+commit in the report can still prove the checked-out code is exactly the
// captured version.
// Verification is lazy and fails closed on read errors.
func codeAssociationViolation(dag *model.DAG, rep *audit.Report, bindings *model.Bindings, n *model.Node, c *evidence.Conclusion) *Violation {
	if rep == nil {
		return nil
	}
	if c.Fingerprint == "" && len(c.CodeRefs) == 0 {
		return &Violation{
			Gate: 3, Code: "verification_code_unbound",
			Message:    "结构化验收结论未声明可核验的代码版本（commit 或 code_fingerprint），无法证明取证后代码未变更",
			Correction: "在报告中写入取证时的 commit 或 reqboard 计算的 code_fingerprint 后重新验收",
		}
	}
	if c.Fingerprint != "" {
		fp, bound, err := audit.NodeFingerprint(rep, bindings, dag, n.ID)
		if err != nil {
			return &Violation{
				Gate: 3, Code: "verification_code_unbound",
				Message:    fmt.Sprintf("无法读取验收节点绑定的代码，不能证明代码未变更：%v", err),
				Correction: "确认绑定文件存在且可读后重新验收",
			}
		}
		if bound == 0 {
			if v := repoCommitViolation(rep, c); v != nil {
				return v
			}
			return nil
		}
		if !strings.EqualFold(c.Fingerprint, fp) {
			return &Violation{
				Gate: 3, Code: "verification_code_changed",
				Message:    "验收结论声明的 code_fingerprint 与当前绑定代码不一致，代码在取证后已变更，需重新验证",
				Correction: "在最新代码上重跑验收并更新结论后重新 done",
			}
		}
	}
	if len(c.CodeRefs) > 0 {
		bound, mismatch, err := audit.BoundFileMatchesRefs(rep, bindings, dag, n.ID, c.CodeRefs)
		if err != nil {
			return &Violation{
				Gate: 3, Code: "verification_code_unbound",
				Message:    fmt.Sprintf("无法读取验收节点绑定的代码，不能证明代码未变更：%v", err),
				Correction: "确认绑定文件存在且可读后重新验收",
			}
		}
		if bound == 0 {
			if v := repoCommitViolation(rep, c); v != nil {
				return v
			}
			return nil
		}
		if mismatch != "" {
			return &Violation{
				Gate: 3, Code: "verification_code_changed",
				Message:    fmt.Sprintf("绑定文件 %s 的当前内容与结论声明的 commit %s 不一致（或该 commit 中不存在该文件），代码可能已在取证后变更", mismatch, strings.Join(c.CodeRefs, ",")),
				Correction: "在最新代码上重跑验收并更新结论后重新 done",
			}
		}
	}
	return nil
}

// repoCommitViolation falls back to an explicitly named repo+commit when the
// node has no code ownership at all. It proves the repo is still checked out at
// the captured commit with no tracked changes. A nil result means the proof
// passed; otherwise the returned violation is blocking.
func repoCommitViolation(rep *audit.Report, c *evidence.Conclusion) *Violation {
	if c.Repo == "" || len(c.CodeRefs) == 0 {
		return &Violation{
			Gate: 3, Code: "verification_code_unbound",
			Message:    "验收结论声明了代码版本，但节点及其直接硬依赖都没有绑定代码，且报告未给出可核验的 repo+commit",
			Correction: "为验收节点或其直接硬依赖绑定实现文件，或在报告中同时写入 repo 与 commit 后重新验收",
		}
	}
	ok, detail, err := audit.RepoCommitMatches(rep, c.Repo, c.CodeRefs)
	if err != nil {
		return &Violation{
			Gate: 3, Code: "verification_code_unbound",
			Message:    fmt.Sprintf("无法核验报告声明的 repo=%s commit：%v", c.Repo, err),
			Correction: "确认 repo 名称与 commit 有效后重新验收",
		}
	}
	if !ok {
		return &Violation{
			Gate: 3, Code: "verification_code_changed",
			Message:    fmt.Sprintf("报告声明的 repo=%s commit=%s 与当前实际代码不一致：%s", c.Repo, strings.Join(c.CodeRefs, ","), detail),
			Correction: "在最新代码上重跑验收并更新结论后重新 done",
		}
	}
	return nil
}

// AllPassed reports whether there are no violations.
func AllPassed(vs []Violation) bool { return len(vs) == 0 }

// Format renders violations in the [REQBOARD BLOCKED] terminal style.
func Format(nodeID, title string, vs []Violation) string {
	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("[REQBOARD BLOCKED] 无法将 %s (%s) 标记为 done：\n", nodeID, title))
	for i, v := range vs {
		sb.WriteString(fmt.Sprintf("  %d. [G%d %s] %s\n", i+1, v.Gate, v.Code, v.Message))
		if v.Correction != "" {
			sb.WriteString("     -> " + v.Correction + "\n")
		}
	}
	return sb.String()
}

func contains(in []string, s string) bool {
	for _, x := range in {
		if x == s {
			return true
		}
	}
	return false
}
