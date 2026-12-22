// Package sched implements the deterministic Goal Orchestrator dispatcher.
package sched

import (
	"fmt"
	"path"
	"sort"
	"strings"

	"reqboard/internal/audit"
	"reqboard/internal/gate"
	"reqboard/internal/model"
)

// CircuitBreakerAttempts is the consecutive failure threshold at which a node
// is removed from automatic dispatch and escalated for human intervention.
const CircuitBreakerAttempts = 2

// HumanActionTag classifies one concrete exception needing human attention.
type HumanActionTag struct {
	Kind  string `json:"kind"`  // proposed | circuit | hold
	Label string `json:"label"` // 待确认提案 | 熔断待查 | 已暂停
}

// HumanAction is the canonical backend-computed summary of one node currently
// stopped on an exception (circuit breaker / hold / proposed). Routine stale
// refreshes and review fixes self-heal automatically without nagging humans.
type HumanAction struct {
	NodeID   string           `json:"node_id"`
	Title    string           `json:"title"`
	Scope    string           `json:"scope"`
	Status   string           `json:"status"`
	Priority int              `json:"priority"`
	Tags     []HumanActionTag `json:"tags"`
	Reason   string           `json:"reason"`
}

// ComputeHumanActions returns active nodes stopped on real exceptions (circuit
// breaker, manual hold, or proposed), sorted by priority then title.
func ComputeHumanActions(dag *model.DAG) []HumanAction {
	out := []HumanAction{}
	if dag == nil {
		return out
	}
	for _, n := range dag.Nodes {
		if n == nil || n.Status == model.StatusDeprecated {
			continue
		}
		var tags []HumanActionTag
		var reasons []string
		prio := 9
		setPrio := func(p int) {
			if p < prio {
				prio = p
			}
		}
		if n.Status == model.StatusProposed {
			setPrio(1)
			tags = append(tags, HumanActionTag{Kind: "proposed", Label: "待确认提案"})
			desc := strings.TrimSpace(n.Description)
			if desc == "" {
				desc = "提议新增节点"
			}
			reasons = append(reasons, desc)
		}
		if n.Scope == model.ScopeMine && n.Attempts >= CircuitBreakerAttempts && n.Status != model.StatusDone {
			setPrio(2)
			tags = append(tags, HumanActionTag{Kind: "circuit", Label: "熔断待查"})
			errMsg := strings.TrimSpace(n.LastError)
			if errMsg == "" {
				errMsg = fmt.Sprintf("连续失败 %d 次已触发熔断", n.Attempts)
			} else {
				errMsg = fmt.Sprintf("连续失败 %d 次已触发熔断：%s", n.Attempts, errMsg)
			}
			reasons = append(reasons, errMsg)
		}
		if n.Hold && n.Status != model.StatusDone {
			setPrio(3)
			tags = append(tags, HumanActionTag{Kind: "hold", Label: "已暂停"})
			reasons = append(reasons, "已暂停自动推进（hold）")
		}
		if len(tags) > 0 {
			out = append(out, HumanAction{
				NodeID:   n.ID,
				Title:    n.Title,
				Scope:    n.Scope,
				Status:   n.Status,
				Priority: prio,
				Tags:     tags,
				Reason:   strings.Join(reasons, " · "),
			})
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Priority != out[j].Priority {
			return out[i].Priority < out[j].Priority
		}
		if out[i].Title != out[j].Title {
			return out[i].Title < out[j].Title
		}
		return out[i].NodeID < out[j].NodeID
	})
	return out
}

// Item is one dispatchable work unit.
type Item struct {
	Priority    int      `json:"priority"`
	Kind        string   `json:"kind"`
	NodeID      string   `json:"node_id"`
	Title       string   `json:"title"`
	Reason      string   `json:"reason"`
	Command     string   `json:"command,omitempty"`
	BriefFile   string   `json:"brief_file,omitempty"`
	Instruction string   `json:"instruction,omitempty"`
	LeaseKeys   []string `json:"lease_keys,omitempty"`
	Deferred    bool     `json:"deferred,omitempty"`
	DeferReason string   `json:"defer_reason,omitempty"`
}

// Blocker is one classified blocked node.
type Blocker struct {
	NodeID string `json:"node_id"`
	Title  string `json:"title"`
	Reason string `json:"reason"`
}

// Blocked is the QUIESCENT bill of materials.
type Blocked struct {
	WaitingApproval []Blocker `json:"waiting_approval"`
	WaitingReview   []Blocker `json:"waiting_review"`
	WaitingUpstream []Blocker `json:"waiting_upstream,omitempty"`
	WaitingExternal []Blocker `json:"waiting_external"`
	WaitingTodo     []Blocker `json:"waiting_todo"`
	CircuitBroken   []Blocker `json:"circuit_broken"`
	OutOfScope      []Blocker `json:"out_of_scope"`
}

// ActiveWorker is an in-flight node.
type ActiveWorker struct {
	NodeID    string `json:"node_id"`
	Title     string `json:"title"`
	Status    string `json:"status"`
	SessionID string `json:"session_id,omitempty"`
}

// Plan is the dispatch result.
type Plan struct {
	Status      string         `json:"status"` // READY | RUNNING | QUIESCENT
	Items       []Item         `json:"items"`
	Deferred    []Item         `json:"deferred"`
	Active      []ActiveWorker `json:"active"`
	Blocked     Blocked        `json:"blocked"`
	MaxParallel int            `json:"max_parallel"`
	SessionID   string         `json:"session_id,omitempty"`
}

// Options controls dispatch.
type Options struct {
	MaxParallel int
	SessionID   string
	HasSource   func(*model.Node) bool
}

// Compute builds the deterministic dispatch plan. It never writes state.
func Compute(dag *model.DAG, bindings *model.Bindings, rep *audit.Report, opts Options) *Plan {
	if rep == nil {
		rep = &audit.Report{ToDelete: []audit.Entry{}}
	}
	maxParallel := opts.MaxParallel
	if maxParallel <= 0 {
		maxParallel = dag.Orchestrator.MaxParallel
	}
	if maxParallel <= 0 {
		maxParallel = 4
	}
	p := &Plan{
		Items:       []Item{},
		Deferred:    []Item{},
		Active:      []ActiveWorker{},
		MaxParallel: maxParallel,
		SessionID:   opts.SessionID,
		Blocked: Blocked{
			WaitingApproval: []Blocker{},
			WaitingReview:   []Blocker{},
			WaitingUpstream: []Blocker{},
			WaitingExternal: []Blocker{},
			WaitingTodo:     []Blocker{},
			CircuitBroken:   []Blocker{},
			OutOfScope:      []Blocker{},
		},
	}

	var candidates []Item
	seen := map[string]bool{}
	authorized := func(n *model.Node) bool {
		return n != nil && n.Scope == model.ScopeMine && !n.Hold && n.Attempts < CircuitBreakerAttempts &&
			n.Status != model.StatusDeprecated && n.Status != model.StatusProposed &&
			!n.HasActiveWorker() && (opts.HasSource == nil || opts.HasSource(n))
	}
	eligible := func(n *model.Node) bool {
		return authorized(n) && (n.Status != model.StatusDone || n.Stale)
	}
	for _, n := range dag.Nodes {
		if n.HasActiveWorker() {
			p.Active = append(p.Active, ActiveWorker{NodeID: n.ID, Title: n.Title, Status: n.Status, SessionID: n.SessionID})
		}
	}
	sort.SliceStable(p.Active, func(i, j int) bool { return p.Active[i].NodeID < p.Active[j].NodeID })

	addCandidate := func(it Item) {
		if seen[it.NodeID] {
			return
		}
		seen[it.NodeID] = true
		candidates = append(candidates, it)
	}

	// P0: debris cleanup, binding sync, review fixes, stale refreshes.
	debris := map[string][]string{}
	for _, e := range rep.ToDelete {
		for _, id := range e.NodeIDs {
			debris[id] = appendUnique(debris[id], fmt.Sprintf("%s:%s::%s", e.Repo, e.File, e.Symbol))
		}
	}
	var deprecatedIDs []string
	for id := range debris {
		deprecatedIDs = append(deprecatedIDs, id)
	}
	sort.Strings(deprecatedIDs)
	for _, id := range deprecatedIDs {
		n := dag.Node(id)
		if n == nil {
			continue
		}
		addCandidate(Item{
			Priority: 0, Kind: "cleanup_debris", NodeID: id, Title: n.Title,
			Reason:      "deprecated 节点仍有残留改动：" + strings.Join(debris[id], ", "),
			Command:     "reqboard check --all",
			Instruction: fmt.Sprintf("删除上述残留代码后运行 `reqboard unbind <binding-id>`，直到 `reqboard check --all` 不再报 To-Delete（节点 %s 已 deprecated，不可 claim）", id),
		})
	}
	if len(rep.Broken) > 0 || len(rep.Orphan) > 0 {
		if host := syncBindingsHost(dag, bindings, rep, authorized); host != nil {
			item := Item{
				Priority: 0, Kind: "sync_bindings", NodeID: host.ID,
				Title:       host.Title + " · 同步绑定归属",
				Reason:      syncBindingsReason(rep),
				Command:     "reqboard check --all",
				Instruction: syncBindingsInstruction,
			}
			if len(p.Active) > 0 {
				seen[host.ID] = true
				item.Deferred = true
				item.DeferReason = "工作区存在活跃 worker，避免并发写冲突，排入下一波"
				p.Deferred = append(p.Deferred, item)
			} else {
				addCandidate(item)
			}
		}
	}
	for _, n := range dag.Nodes {
		if !eligible(n) {
			continue
		}
		switch {
		case n.Status == model.StatusChangesRequested:
			addCandidate(Item{
				Priority: 0, Kind: "fix_review", NodeID: n.ID, Title: n.Title,
				Reason:  fmt.Sprintf("存在 %d 条待修批注", len(n.OpenNotes())),
				Command: fmt.Sprintf("reqboard claim %s --out /tmp/rb-%s.md", n.ID, n.ID),
			})
		case n.Stale:
			if n.Status == model.StatusPending {
				if reason, _ := startBlocker(dag, n.ID); reason != "" {
					continue
				}
			}
			reason := n.StaleReason
			if reason == "" {
				reason = "PRD 或上游方案变更"
			}
			addCandidate(Item{
				Priority: 0, Kind: "refresh_stale", NodeID: n.ID, Title: n.Title,
				Reason:  "stale：" + reason,
				Command: fmt.Sprintf("reqboard claim %s --out /tmp/rb-%s.md", n.ID, n.ID),
			})
		}
	}

	// P1: parallel implementation, left-first (low indegree, high fan-out).
	var p1 []*model.Node
	for _, n := range dag.Nodes {
		if !eligible(n) || n.Stale {
			continue
		}
		if n.Status != model.StatusPending && n.Status != model.StatusMocked {
			continue
		}
		// Hard dependencies gate the start of work so downstream workers never
		// code blind against an unfinished upstream contract. Switching an edge
		// to `mocked` is the single explicit escape hatch to parallelize on a
		// stub (done gates still enforce unmocking before completion).
		// TODO dependencies only gate startup when tagged `block-start`.
		if n.Status == model.StatusPending {
			if reason, _ := startBlocker(dag, n.ID); reason != "" {
				continue
			}
		} else if mockUpstream(dag, n.ID) != "" {
			continue
		}
		p1 = append(p1, n)
	}
	sort.SliceStable(p1, func(i, j int) bool {
		di, dj := dag.Indegree(p1[i].ID), dag.Indegree(p1[j].ID)
		if di != dj {
			return di < dj
		}
		oi, oj := dag.Outdegree(p1[i].ID), dag.Outdegree(p1[j].ID)
		if oi != oj {
			return oi > oj
		}
		if p1[i].Position.X != p1[j].Position.X {
			return p1[i].Position.X < p1[j].Position.X
		}
		return p1[i].Title < p1[j].Title
	})
	for _, n := range p1 {
		kind, reason := "implement", fmt.Sprintf("mine/pending 且未 hold（入度 %d，扇出 %d）", dag.Indegree(n.ID), dag.Outdegree(n.ID))
		if n.Status == model.StatusPending && n.IsVerification() {
			kind, reason = "verify", "执行节点验收并记录证据"
		}
		if n.Status == model.StatusMocked {
			kind = "resolve_mocks"
			reason = fmt.Sprintf("存在 %d 条未销 self_mocks，需拆 Mock 后完结", len(n.PendingMocks()))
		}
		addCandidate(Item{
			Priority: 1, Kind: kind, NodeID: n.ID, Title: n.Title,
			Reason:  reason,
			Command: fmt.Sprintf("reqboard claim %s --out /tmp/rb-%s.md", n.ID, n.ID),
		})
	}

	evaluateGates := func(n *model.Node) []gate.Violation {
		nodeReport := *rep
		if len(p.Active) == 0 {
			nodeReport.Scope = n.ID
		}
		return gate.Evaluate(dag, bindings, &nodeReport, n.ID)
	}

	// P2: fast review and auto-done.
	for _, n := range dag.Nodes {
		if !eligible(n) || n.Stale {
			continue
		}
		if n.Status != model.StatusImplemented && n.Status != model.StatusReviewed {
			continue
		}
		if !gate.AllPassed(evaluateGates(n)) {
			continue
		}
		if n.Status == model.StatusImplemented {
			addCandidate(Item{
				Priority: 2, Kind: "fast_review", NodeID: n.ID, Title: n.Title,
				Reason:  "implemented 且无 open review_notes，可跑反膨胀快审",
				Command: fmt.Sprintf("reqboard review-pack %s --out /tmp/rv-%s.md", n.ID, n.ID),
			})
			continue
		}
		addCandidate(Item{
			Priority: 2, Kind: "auto_done", NodeID: n.ID, Title: n.Title,
			Reason:  "审查完成，客观门禁通过",
			Command: "reqboard done " + n.ID,
		})
	}

	// Lease-aware selection.
	var activeKeys []ownedKey
	for _, l := range bindings.Leases {
		if ln := dag.Node(l.NodeID); ln == nil || !ln.HasActiveWorker() {
			continue
		}
		for _, ptn := range l.Patterns {
			repo, dir := patternKey(ptn)
			activeKeys = append(activeKeys, ownedKey{repo + "|" + dir, l.NodeID})
		}
	}
	selected := map[string]bool{}
	var selectedKeys []ownedKey
	for _, it := range candidates {
		n := dag.Node(it.NodeID)
		keys := packageKeys(n, bindings)
		it.LeaseKeys = keys
		conflict := ""
		for _, k := range keys {
			if owner := conflictingOwner(k, it.NodeID, activeKeys); owner != "" {
				conflict = fmt.Sprintf("与活跃租约冲突：%s 由 %s 持有", k, owner)
				break
			}
			if owner := conflictingOwner(k, it.NodeID, selectedKeys); owner != "" {
				conflict = fmt.Sprintf("与本次已选节点 %s 落在同一包 %s，串行到下一波", owner, k)
				break
			}
		}
		if conflict != "" {
			it.Deferred = true
			it.DeferReason = conflict
			p.Deferred = append(p.Deferred, it)
			continue
		}
		if len(p.Active)+len(p.Items) >= maxParallel {
			it.Deferred = true
			it.DeferReason = fmt.Sprintf("超出 --max-parallel=%d，排入下一波", maxParallel)
			p.Deferred = append(p.Deferred, it)
			continue
		}
		selected[it.NodeID] = true
		for _, k := range keys {
			selectedKeys = append(selectedKeys, ownedKey{k, it.NodeID})
		}
		p.Items = append(p.Items, it)
	}

	// Blocked bill of materials.
	blockedBy := map[string]string{}
	addBlock := func(cat string, n *model.Node, reason string) {
		if _, ok := blockedBy[n.ID]; ok {
			return
		}
		blockedBy[n.ID] = cat
		b := Blocker{NodeID: n.ID, Title: n.Title, Reason: reason}
		switch cat {
		case "approval":
			p.Blocked.WaitingApproval = append(p.Blocked.WaitingApproval, b)
		case "upstream":
			p.Blocked.WaitingUpstream = append(p.Blocked.WaitingUpstream, b)
		case "external":
			p.Blocked.WaitingExternal = append(p.Blocked.WaitingExternal, b)
		case "todo":
			p.Blocked.WaitingTodo = append(p.Blocked.WaitingTodo, b)
		case "circuit":
			p.Blocked.CircuitBroken = append(p.Blocked.CircuitBroken, b)
		case "out_of_scope":
			p.Blocked.OutOfScope = append(p.Blocked.OutOfScope, b)
		default:
			p.Blocked.WaitingReview = append(p.Blocked.WaitingReview, b)
		}
	}
	for _, n := range dag.Nodes {
		if (n.Status == model.StatusDone && !n.Stale) || n.Status == model.StatusDeprecated {
			continue
		}
		if n.Status == model.StatusProposed {
			addBlock("approval", n, "范围提案待确认")
			continue
		}
		if n.Attempts >= CircuitBreakerAttempts {
			addBlock("circuit", n, fmt.Sprintf("attempts=%d 已熔断：%s", n.Attempts, n.LastError))
			continue
		}
		if n.Scope == model.ScopeOutOfScope {
			addBlock("out_of_scope", n, "红线：PRD 明确本期不做，禁止派发/脑补")
			continue
		}
		if n.Hold {
			addBlock("review", n, "人工 hold 暂停自动推进")
			continue
		}
		if n.Scope == model.ScopeExternal || n.Scope == model.ScopeCollaborator {
			addBlock("external", n, fmt.Sprintf("scope=%s，需外部/协作者推进", n.Scope))
			continue
		}
		if n.Scope == model.ScopeTodo {
			addBlock("todo", n, "前置 TODO（DDL / 网关配置 / Feature Flag）未完成；完成后 `reqboard done "+n.ID+"` 解锁下游")
			continue
		}
		if n.HasActiveWorker() {
			continue // active
		}
		if selected[n.ID] || isDeferred(p.Deferred, n.ID) {
			continue
		}
		if n.Scope == model.ScopeMine && n.Status == model.StatusPending {
			if reason, cat := startBlocker(dag, n.ID); reason != "" {
				addBlock(cat, n, reason)
				continue
			}
		}
		if n.Scope == model.ScopeMine && opts.HasSource != nil && !opts.HasSource(n) {
			addBlock("review", n, "缺少有效来源锚点或 decision")
			continue
		}
		if n.Status == model.StatusMocked && mockUpstream(dag, n.ID) != "" {
			addBlock("external", n, "等待 Mock 上游就绪："+mockUpstream(dag, n.ID))
			continue
		}
		if n.Status == model.StatusImplemented || n.Status == model.StatusReviewed {
			vs := evaluateGates(n)
			if len(vs) == 0 {
				continue
			}
			cat := "review"
			reasons := []string{}
			for _, v := range vs {
				reasons = append(reasons, v.Message)
				if v.Code == "mocked_edge" || v.Code == "stale_edge" || v.Code == "upstream_missing" {
					cat = "external"
				}
				if v.Code == "upstream_not_done" {
					switch firstUndoneUpstreamScope(dag, n.ID) {
					case model.ScopeTodo:
						cat = "todo"
					case model.ScopeExternal, model.ScopeCollaborator:
						cat = "external"
					}
				}
			}
			addBlock(cat, n, strings.Join(reasons, "；"))
			continue
		}
		if n.Status == model.StatusPending || n.Status == model.StatusChangesRequested {
			addBlock("review", n, "无合法可派发项（检查 hold/租约/依赖）")
		}
	}
	sortBlockers(p.Blocked.WaitingApproval)
	sortBlockers(p.Blocked.WaitingReview)
	sortBlockers(p.Blocked.WaitingUpstream)
	sortBlockers(p.Blocked.WaitingExternal)
	sortBlockers(p.Blocked.WaitingTodo)
	sortBlockers(p.Blocked.CircuitBroken)
	sortBlockers(p.Blocked.OutOfScope)

	switch {
	case len(p.Items) > 0:
		p.Status = "READY"
	case len(p.Active) > 0 || len(p.Deferred) > 0:
		p.Status = "RUNNING"
	default:
		p.Status = "QUIESCENT"
	}
	return p
}

const syncBindingsInstruction = "仅维护 `.reqboard/` 绑定归属：先核对代码、commit 与目标状态，仅处理本次报告中的 Broken/Orphan；失效绑定用 `reqboard unbind <binding-id>` 解除或改绑。对非 done 节点用 `reqboard bind --keep-status` 或 `reqboard bind --batch -`（顶层设 keep_status:true）；对已 done（非 hold）的 mine 节点同步本需求内新改动或失效绑定，用 `reqboard bind --keep-status --mark-stale` 或 `reqboard bind --batch -`（顶层设 keep_status:true, mark_stale:true），保持 done 不重开、不自签 done，由 CLI 自动标 stale 交后续独立复核（refresh_stale）。目标为 proposed 或 hold 时不改其归属或状态；严禁 `node update` 改 status、严禁重开再 done、严禁自行 `reqboard done`、严禁先 unbind 再发现无法重绑。以 `reqboard check --all` 复核本次 Broken/Orphan，不以清零其他门禁为目标。严禁 `git checkout` 回退、修改或删除业务代码；确属超出本需求 PRD 的越界改动时不动代码并升级人工确认（human_required）。"

// syncBindingsHost selects one real mine node as the workspace-level host for
// the single P0 sync_bindings maintenance candidate. Preference order:
// broken-binding owner, orphan-diff in-scope owner, then first schedulable mine
// node by ID. Out-of-scope/deprecated/held/actively-leased nodes never host.
func syncBindingsHost(dag *model.DAG, bindings *model.Bindings, rep *audit.Report, eligible func(*model.Node) bool) *model.Node {
	if dag == nil || rep == nil {
		return nil
	}
	if len(rep.Broken) > 0 {
		for _, bb := range rep.Broken {
			if n := dag.Node(bb.NodeID); eligible(n) {
				return n
			}
		}
	}
	sorted := make([]*model.Node, 0, len(dag.Nodes))
	for _, n := range dag.Nodes {
		if n != nil {
			sorted = append(sorted, n)
		}
	}
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].ID < sorted[j].ID })
	if len(rep.Orphan) > 0 {
		for _, e := range rep.Orphan {
			for _, n := range sorted {
				if eligible(n) && audit.InNodeScope(e, n, bindings) {
					return n
				}
			}
		}
	}
	for _, n := range sorted {
		if eligible(n) {
			return n
		}
	}
	return nil
}

func syncBindingsReason(rep *audit.Report) string {
	reason := fmt.Sprintf("存在 %d 处失效绑定、%d 处未归因改动", len(rep.Broken), len(rep.Orphan))
	samples := make([]string, 0, 3)
	for _, bb := range rep.Broken {
		if len(samples) >= 3 {
			break
		}
		sample := fmt.Sprintf("%s:%s::%s", bb.Repo, bb.File, bb.Symbol)
		if bb.BindingID != "" {
			sample = bb.BindingID + " " + sample
		}
		if bb.Reason != "" {
			sample += "（" + bb.Reason + "）"
		}
		samples = append(samples, sample)
	}
	for _, e := range rep.Orphan {
		if len(samples) >= 3 {
			break
		}
		samples = append(samples, fmt.Sprintf("%s:%s::%s", e.Repo, e.File, e.Symbol))
	}
	if len(samples) > 0 {
		reason += "：" + strings.Join(samples, "；")
	}
	return reason
}

func mockUpstream(dag *model.DAG, id string) string {
	for _, edge := range dag.InEdges(id) {
		if edge.Kind == model.EdgeMocked {
			if upstream := dag.Node(edge.From); upstream == nil || upstream.Status != model.StatusDone {
				return edge.From
			}
		}
	}
	return ""
}

// startBlocker explains why a mine node cannot start yet and returns its
// blocker category ("external" | "todo" | "upstream"). Every unfinished hard
// upstream (mine, external, collaborator) gates startup to prevent speculative
// rework against unlanded contracts; mocked edges are the single uniform escape
// hatch for parallel development behind a stub. TODO hard edges only block
// startup when tagged `block-start`.
func startBlocker(dag *model.DAG, nodeID string) (reason string, category string) {
	var reasons []string
	for _, e := range dag.InEdges(nodeID) {
		if e.Kind != model.EdgeHard {
			continue
		}
		from := dag.Node(e.From)
		if from == nil {
			continue
		}
		if from.Status == model.StatusDone || from.Status == model.StatusDeprecated {
			continue
		}
		switch from.Scope {
		case model.ScopeExternal, model.ScopeCollaborator:
			category = "external"
			reasons = append(reasons, fmt.Sprintf(
				"等待外部节点 %s (%s) 标记 done，或将该边改为 mocked 后再并行开发",
				from.ID, from.Title,
			))
		case model.ScopeTodo:
			if !from.HasTag("block-start") {
				continue
			}
			if category == "" {
				category = "todo"
			}
			reasons = append(reasons, fmt.Sprintf(
				"等待前置 TODO %s (%s) 完成（tag block-start 阻塞开工）；完成后 `reqboard done %s`",
				from.ID, from.Title, from.ID,
			))
		case model.ScopeMine:
			if category == "" {
				category = "upstream"
			}
			reasons = append(reasons, fmt.Sprintf(
				"等待上游节点 %s (%s) 完结，或将该边改为 mocked 后再并行开发",
				from.ID, from.Title,
			))
		}
	}
	return strings.Join(reasons, "；"), category
}

// firstUndoneUpstreamScope returns the scope of the first not-done blocking
// upstream. It is used to classify Gate-1 violations into the right blocked
// bucket (external vs todo).
func firstUndoneUpstreamScope(dag *model.DAG, nodeID string) string {
	for _, e := range dag.InEdges(nodeID) {
		if !model.BlockingEdge(e.Kind) {
			continue
		}
		from := dag.Node(e.From)
		if from == nil || from.Status == model.StatusDone {
			continue
		}
		return from.Scope
	}
	return ""
}

func isDeferred(def []Item, id string) bool {
	for _, d := range def {
		if d.NodeID == id {
			return true
		}
	}
	return false
}

func sortBlockers(bs []Blocker) {
	sort.SliceStable(bs, func(i, j int) bool { return bs[i].NodeID < bs[j].NodeID })
}

func appendUnique(in []string, s string) []string {
	for _, x := range in {
		if x == s {
			return in
		}
	}
	return append(in, s)
}

// packageKeys returns repo|package keys used for mutual exclusion.
func packageKeys(n *model.Node, bindings *model.Bindings) []string {
	set := map[string]bool{}
	for _, b := range bindings.BindingsForNode(n.ID) {
		dir := path.Dir(strings.TrimPrefix(b.File, "./"))
		if dir == "." {
			dir = ""
		}
		set[b.Repo+"|"+dir] = true
	}
	if l := bindings.LeaseFor(n.ID); l != nil {
		for _, ptn := range l.Patterns {
			repo, dir := patternKey(ptn)
			set[repo+"|"+dir] = true
		}
	}
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// PatternsConflict reports whether two lease glob patterns overlap at the
// repo/package level (reused by `claim` so conflict detection matches dispatch).
func PatternsConflict(a, b string) bool {
	ar, ad := patternKey(a)
	br, bd := patternKey(b)
	return keysConflict(ar+"|"+ad, br+"|"+bd)
}

type ownedKey struct {
	key, owner string
}

// Return a reproducible witness even when several leases overlap the same key.
func conflictingOwner(key, self string, held []ownedKey) string {
	owner := ""
	for _, lock := range held {
		if lock.owner != self && (owner == "" || lock.owner < owner) && keysConflict(key, lock.key) {
			owner = lock.owner
		}
	}
	return owner
}

func keysConflict(a, b string) bool {
	ar, ad := splitKey(a)
	br, bd := splitKey(b)
	if ar != "*" && br != "*" && ar != br {
		return false
	}
	if ad == bd || ad == "" || bd == "" {
		return true
	}
	// A broad lease such as `repo:src/**` must also exclude nested packages.
	if strings.HasPrefix(bd, ad+"/") || strings.HasPrefix(ad, bd+"/") {
		return true
	}
	return false
}

func splitKey(k string) (string, string) {
	parts := strings.SplitN(k, "|", 2)
	if len(parts) == 2 {
		return parts[0], parts[1]
	}
	return parts[0], ""
}

func patternKey(pattern string) (string, string) {
	pattern = strings.TrimSpace(pattern)
	parts := strings.SplitN(pattern, ":", 2)
	repo, p := "*", pattern
	if len(parts) == 2 {
		repo, p = parts[0], parts[1]
	}
	if i := strings.IndexAny(p, "*?["); i >= 0 {
		prefix := p[:i]
		if j := strings.LastIndex(prefix, "/"); j >= 0 {
			p = prefix[:j]
		} else {
			p = ""
		}
	} else {
		p = path.Dir(p)
		if p == "." {
			p = ""
		}
	}
	return repo, strings.Trim(p, "/")
}
