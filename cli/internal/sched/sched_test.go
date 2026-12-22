package sched

import (
	"strings"
	"testing"

	"reqboard/internal/audit"
	"reqboard/internal/model"
	"reqboard/internal/testutil"
)

func TestPriorityAndOrdering(t *testing.T) {
	d := model.NewDAG("req")
	testutil.AddNode(d, "rb-a", "A", model.ScopeMine, model.StatusPending)
	testutil.AddNode(d, "rb-b", "B", model.ScopeMine, model.StatusPending)
	testutil.AddNode(d, "rb-c", "C", model.ScopeMine, model.StatusPending)
	testutil.AddNode(d, "rb-d", "D", model.ScopeMine, model.StatusChangesRequested)
	testutil.AddNode(d, "rb-e", "E", model.ScopeMine, model.StatusPending)
	d.Node("rb-e").Stale = true
	testutil.AddNode(d, "rb-f", "F", model.ScopeMine, model.StatusDeprecated)
	testutil.AddEdge(d, "ed-1", "rb-a", "rb-b", model.EdgeHard, "")
	testutil.AddEdge(d, "ed-2", "rb-a", "rb-c", model.EdgeHard, "")

	rep := &audit.Report{ToDelete: []audit.Entry{{Repo: "api", File: "x.go", Symbol: "Old", NodeIDs: []string{"rb-f"}}}}
	p := Compute(d, model.NewBindings(), rep, Options{MaxParallel: 10})
	if p.Status != "READY" {
		t.Fatalf("status = %s", p.Status)
	}
	var kinds []string
	for _, it := range p.Items {
		kinds = append(kinds, it.Kind)
	}
	want := []string{"cleanup_debris", "fix_review", "refresh_stale", "implement"}
	if len(kinds) != len(want) {
		t.Fatalf("kinds = %v, want %v", kinds, want)
	}
	for i := range want {
		if kinds[i] != want[i] {
			t.Fatalf("kinds = %v, want %v", kinds, want)
		}
	}
	// Hard mine -> mine dependencies gate downstream startup until rb-a is done
	// (or explicitly switched to a mocked edge for parallel development).
	if p.Items[3].NodeID != "rb-a" {
		t.Fatalf("first implement = %s, want rb-a", p.Items[3].NodeID)
	}
	if len(p.Blocked.WaitingUpstream) != 2 {
		t.Fatalf("expected rb-b & rb-c waiting on upstream rb-a, got %+v", p.Blocked.WaitingUpstream)
	}
	// Switching ed-2 to mocked explicitly unblocks rb-c in parallel.
	d.Edge("ed-2").Kind = model.EdgeMocked
	p2 := Compute(d, model.NewBindings(), rep, Options{MaxParallel: 10})
	foundC := false
	for _, it := range p2.Items {
		if it.NodeID == "rb-c" && it.Kind == "implement" {
			foundC = true
		}
	}
	if !foundC {
		t.Fatalf("mocked mine -> mine edge should allow parallel dispatch of rb-c: %+v", p2.Items)
	}
}

func TestLeaseMutex(t *testing.T) {
	d := model.NewDAG("req")
	testutil.AddNode(d, "rb-a", "A", model.ScopeMine, model.StatusPending)
	testutil.AddNode(d, "rb-b", "B", model.ScopeMine, model.StatusPending)
	b := model.NewBindings()
	for i, id := range []string{"rb-a", "rb-b"} {
		b.Bindings = append(b.Bindings, model.Binding{
			ID: "bd-" + id, NodeID: id, Repo: "api", File: "svc/x.go", Symbol: "X" + string(rune('0'+i)),
			Granularity: "symbol", Role: "impl", Why: "x", BoundAt: model.Now(),
		})
	}
	p := Compute(d, b, &audit.Report{}, Options{MaxParallel: 4})
	if len(p.Items) != 1 || len(p.Deferred) != 1 {
		t.Fatalf("items=%+v deferred=%+v", p.Items, p.Deferred)
	}
	if p.Deferred[0].DeferReason == "" {
		t.Fatal("defer reason missing")
	}

	// An active in_progress lease from another node blocks both.
	other := testutil.AddNode(d, "rb-other", "Other", model.ScopeMine, model.StatusInProgress)
	b.Leases = []model.Lease{{NodeID: "rb-other", SessionID: "s-other", Patterns: []string{"api:svc/**"}}}
	p = Compute(d, b, &audit.Report{}, Options{MaxParallel: 4})
	if len(p.Items) != 0 || len(p.Deferred) != 2 {
		t.Fatalf("active lease should defer all: items=%+v deferred=%+v", p.Items, p.Deferred)
	}

	// Once the lease owner leaves in_progress (e.g. implemented), any stale
	// lease is ignored so waiting nodes unblock automatically.
	other.Status = model.StatusImplemented
	p = Compute(d, b, &audit.Report{}, Options{MaxParallel: 4})
	if len(p.Items) != 1 {
		t.Fatalf("stale lease from implemented node should not block dispatch: items=%+v deferred=%+v", p.Items, p.Deferred)
	}
}

func TestStableOverlappingLeaseOwner(t *testing.T) {
	d := model.NewDAG("req")
	testutil.AddNode(d, "target", "Root change", model.ScopeMine, model.StatusPending)
	b := model.NewBindings()
	b.Bindings = []model.Binding{{NodeID: "target", Repo: "api", File: "root.go"}}
	for _, id := range []string{"worker-b", "worker-a"} {
		testutil.AddNode(d, id, id, model.ScopeMine, model.StatusInProgress)
		b.Leases = append(b.Leases, model.Lease{NodeID: id, Patterns: []string{"api:" + id + "/**"}})
	}
	for i := 0; i < 2; i++ {
		p := Compute(d, b, &audit.Report{}, Options{MaxParallel: 4})
		if len(p.Items) != 0 || len(p.Deferred) != 1 || p.Deferred[0].DeferReason != "与活跃租约冲突：api| 由 worker-a 持有" {
			t.Fatalf("unexpected dispatch: items=%v deferred=%v", p.Items, p.Deferred)
		}
		b.Leases[0], b.Leases[1] = b.Leases[1], b.Leases[0]
	}
}

func TestLeasePrefixConflict(t *testing.T) {
	d := model.NewDAG("req")
	testutil.AddNode(d, "rb-a", "A", model.ScopeMine, model.StatusPending)
	testutil.AddNode(d, "rb-b", "B", model.ScopeMine, model.StatusPending)
	testutil.AddNode(d, "rb-owner", "Owner", model.ScopeMine, model.StatusInProgress)
	b := model.NewBindings()
	b.Bindings = []model.Binding{{ID: "bd-a", NodeID: "rb-a", Repo: "api", File: "svc/sub/x.go", Symbol: "X", Granularity: "symbol", Role: "impl", Why: "x", BoundAt: model.Now()}}
	b.Leases = []model.Lease{{NodeID: "rb-owner", SessionID: "s-owner", Patterns: []string{"api:svc/**"}}}
	p := Compute(d, b, &audit.Report{}, Options{MaxParallel: 4})
	for _, it := range p.Items {
		if it.NodeID == "rb-a" {
			t.Fatalf("nested package under broad lease should be deferred: %+v", p.Items)
		}
	}
	found := false
	for _, it := range p.Deferred {
		if it.NodeID == "rb-a" {
			found = true
		}
	}
	if !found {
		t.Fatalf("rb-a not deferred: %+v", p.Deferred)
	}
}

func TestCircuitBreaker(t *testing.T) {
	d := model.NewDAG("req")
	n := testutil.AddNode(d, "rb-a", "A", model.ScopeMine, model.StatusPending)
	n.Attempts = 2
	n.LastError = "permission denied"
	p := Compute(d, model.NewBindings(), &audit.Report{}, Options{MaxParallel: 4})
	if p.Status != "QUIESCENT" {
		t.Fatalf("status = %s", p.Status)
	}
	if len(p.Blocked.CircuitBroken) != 1 || p.Blocked.CircuitBroken[0].NodeID != "rb-a" {
		t.Fatalf("circuit = %+v", p.Blocked.CircuitBroken)
	}
}

func TestQuiescentBlockers(t *testing.T) {
	d := model.NewDAG("req")
	testutil.AddNode(d, "rb-prop", "待批", model.ScopeMine, model.StatusProposed)
	testutil.AddNode(d, "rb-ext", "外部", model.ScopeExternal, model.StatusPending)
	i := testutil.AddNode(d, "rb-impl", "实现中", model.ScopeMine, model.StatusImplemented)
	i.ReviewNotes = []model.ReviewNote{{ID: "rv-1", Status: "open", Comment: "改"}}
	testutil.AddEdge(d, "ed-1", "rb-ext", "rb-impl", model.EdgeMocked, "AuthService 未确认")
	r := testutil.AddNode(d, "rb-rev", "待完结", model.ScopeMine, model.StatusReviewed)
	r.ReviewNotes = []model.ReviewNote{{ID: "rv-2", Status: "open", Comment: "x"}}
	h := testutil.AddNode(d, "rb-hold", "暂停", model.ScopeMine, model.StatusPending)
	h.Hold = true
	cb := testutil.AddNode(d, "rb-cb", "熔断", model.ScopeMine, model.StatusPending)
	cb.Attempts = 2
	cb.LastError = "env broken"
	testutil.AddNode(d, "rb-red", "本期不做", model.ScopeOutOfScope, model.StatusPending)

	p := Compute(d, model.NewBindings(), &audit.Report{}, Options{MaxParallel: 4})
	if p.Status != "QUIESCENT" {
		t.Fatalf("status = %s, items=%+v active=%+v", p.Status, p.Items, p.Active)
	}
	if len(p.Blocked.WaitingApproval) != 1 {
		t.Fatalf("approval = %+v", p.Blocked.WaitingApproval)
	}
	if len(p.Blocked.WaitingExternal) == 0 {
		t.Fatalf("external = %+v", p.Blocked.WaitingExternal)
	}
	if len(p.Blocked.WaitingReview) == 0 {
		t.Fatalf("review = %+v", p.Blocked.WaitingReview)
	}
	if len(p.Blocked.CircuitBroken) != 1 {
		t.Fatalf("circuit = %+v", p.Blocked.CircuitBroken)
	}
	if len(p.Blocked.OutOfScope) != 1 || p.Blocked.OutOfScope[0].NodeID != "rb-red" {
		t.Fatalf("out_of_scope = %+v", p.Blocked.OutOfScope)
	}
	for _, b := range p.Blocked.WaitingReview {
		if b.NodeID == "rb-red" {
			t.Fatalf("out_of_scope node leaked into waiting_review: %+v", p.Blocked.WaitingReview)
		}
	}
}

func TestMaxParallelAndActive(t *testing.T) {
	d := model.NewDAG("req")
	for _, id := range []string{"rb-a", "rb-b", "rb-c"} {
		testutil.AddNode(d, id, id, model.ScopeMine, model.StatusPending)
	}
	p := Compute(d, model.NewBindings(), &audit.Report{}, Options{MaxParallel: 2})
	if len(p.Items) != 2 || len(p.Deferred) != 1 {
		t.Fatalf("items=%+v deferred=%+v", p.Items, p.Deferred)
	}
	if p.Items[0].NodeID != "rb-a" || p.Items[1].NodeID != "rb-b" {
		t.Fatalf("items = %+v", p.Items)
	}

	active := testutil.AddNode(d, "rb-live", "Live", model.ScopeMine, model.StatusInProgress)
	active.SessionID = "s-1"
	d.Node("rb-a").Status = model.StatusDone
	d.Node("rb-b").Status = model.StatusDone
	d.Node("rb-c").Status = model.StatusDone
	p = Compute(d, model.NewBindings(), &audit.Report{}, Options{MaxParallel: 2})
	if p.Status != "RUNNING" || len(p.Active) != 1 || p.Active[0].NodeID != "rb-live" {
		t.Fatalf("active plan = %+v", p)
	}
}

func TestAutoReviewAndAutoDone(t *testing.T) {
	d := model.NewDAG("req")
	testutil.AddNode(d, "rb-up", "Up", model.ScopeMine, model.StatusDone)
	testutil.AddNode(d, "rb-impl", "Impl", model.ScopeMine, model.StatusImplemented)
	rev := testutil.AddNode(d, "rb-rev", "Rev", model.ScopeMine, model.StatusReviewed)
	testutil.AddEdge(d, "ed-1", "rb-up", "rb-rev", model.EdgeHard, "")
	_ = rev
	p := Compute(d, model.NewBindings(), &audit.Report{}, Options{MaxParallel: 4})
	var kinds []string
	for _, it := range p.Items {
		kinds = append(kinds, it.Kind)
	}
	if len(kinds) != 2 || kinds[0] != "fast_review" || kinds[1] != "auto_done" {
		t.Fatalf("items = %+v", p.Items)
	}
}

func TestVerificationNodesAreDispatched(t *testing.T) {
	d := model.NewDAG("req")
	m := testutil.AddNode(d, "rb-e2e", "端到端验收", model.ScopeMine, model.StatusPending)
	m.Tags = []string{"milestone"}
	p := Compute(d, model.NewBindings(), &audit.Report{}, Options{MaxParallel: 4})
	if len(p.Items) != 1 || p.Items[0].Kind != "verify" || p.Items[0].NodeID != m.ID {
		t.Fatalf("expected verification task, got %+v", p.Items)
	}

}

func TestExternalHardDependencyWaitsForDone(t *testing.T) {
	d := model.NewDAG("req")
	testutil.AddNode(d, "rb-ext", "AuthService 接口", model.ScopeExternal, model.StatusPending)
	testutil.AddNode(d, "rb-collab", "项目侧", model.ScopeCollaborator, model.StatusPending)
	testutil.AddNode(d, "rb-mine", "提单", model.ScopeMine, model.StatusPending)
	testutil.AddEdge(d, "ed-1", "rb-ext", "rb-mine", model.EdgeHard, "")
	testutil.AddEdge(d, "ed-2", "rb-collab", "rb-mine", model.EdgeHard, "")

	p := Compute(d, model.NewBindings(), &audit.Report{}, Options{MaxParallel: 4})
	for _, it := range p.Items {
		if it.NodeID == "rb-mine" {
			t.Fatalf("hard external dependency must not enter P1: %+v", p.Items)
		}
	}
	var mine *Blocker
	for i := range p.Blocked.WaitingExternal {
		if p.Blocked.WaitingExternal[i].NodeID == "rb-mine" {
			mine = &p.Blocked.WaitingExternal[i]
		}
	}
	if mine == nil {
		t.Fatalf("rb-mine not in waiting_external: %+v", p.Blocked.WaitingExternal)
	}
	for _, want := range []string{"等待外部节点 rb-ext (AuthService 接口)", "rb-collab (项目侧)", "改为 mocked"} {
		if !strings.Contains(mine.Reason, want) {
			t.Fatalf("reason missing %q: %s", want, mine.Reason)
		}
	}

	// Once the external dependencies are done the node becomes dispatchable.
	d.Node("rb-ext").Status = model.StatusDone
	d.Node("rb-collab").Status = model.StatusDone
	p = Compute(d, model.NewBindings(), &audit.Report{}, Options{MaxParallel: 4})
	if len(p.Items) != 1 || p.Items[0].NodeID != "rb-mine" || p.Items[0].Kind != "implement" {
		t.Fatalf("external done should unlock rb-mine: items=%+v", p.Items)
	}
}

func TestExternalMockedDependencyStillDispatches(t *testing.T) {
	d := model.NewDAG("req")
	testutil.AddNode(d, "rb-ext", "AuthService 接口", model.ScopeExternal, model.StatusPending)
	testutil.AddNode(d, "rb-mine", "提单", model.ScopeMine, model.StatusPending)
	testutil.AddEdge(d, "ed-1", "rb-ext", "rb-mine", model.EdgeMocked, "AuthService 先 mock")

	p := Compute(d, model.NewBindings(), &audit.Report{}, Options{MaxParallel: 4})
	found := false
	for _, it := range p.Items {
		if it.NodeID == "rb-mine" && it.Kind == "implement" {
			found = true
		}
	}
	if !found {
		t.Fatalf("mocked external dependency should stay in P1: %+v", p.Items)
	}
	for _, b := range p.Blocked.WaitingExternal {
		if b.NodeID == "rb-mine" {
			t.Fatalf("mocked dependency leaked into waiting_external: %+v", p.Blocked.WaitingExternal)
		}
	}
}

func TestMineHardDependencyBlocksStartUnlessMocked(t *testing.T) {
	d := model.NewDAG("req")
	testutil.AddNode(d, "rb-a", "A", model.ScopeMine, model.StatusPending)
	testutil.AddNode(d, "rb-b", "B", model.ScopeMine, model.StatusPending)
	testutil.AddEdge(d, "ed-1", "rb-a", "rb-b", model.EdgeHard, "")

	p := Compute(d, model.NewBindings(), &audit.Report{}, Options{MaxParallel: 4})
	if len(p.Items) != 1 || p.Items[0].NodeID != "rb-a" {
		t.Fatalf("mine --hard--> mine must gate downstream startup until upstream is done: items=%+v", p.Items)
	}
	if len(p.Blocked.WaitingUpstream) != 1 || p.Blocked.WaitingUpstream[0].NodeID != "rb-b" {
		t.Fatalf("expected rb-b in waiting_upstream, got %+v", p.Blocked.WaitingUpstream)
	}

	// Explicit mocked edge allows parallel startup behind a stub.
	d.Edge("ed-1").Kind = model.EdgeMocked
	p = Compute(d, model.NewBindings(), &audit.Report{}, Options{MaxParallel: 4})
	if len(p.Items) != 2 {
		t.Fatalf("mine --mocked--> mine should allow parallel startup: items=%+v", p.Items)
	}

	// Hard edge unlocks automatically once upstream is done.
	d.Edge("ed-1").Kind = model.EdgeHard
	d.Node("rb-a").Status = model.StatusDone
	p = Compute(d, model.NewBindings(), &audit.Report{}, Options{MaxParallel: 4})
	if len(p.Items) != 1 || p.Items[0].NodeID != "rb-b" {
		t.Fatalf("done upstream should unlock rb-b: items=%+v", p.Items)
	}
}

func TestTodoDoesNotBlockStartByDefault(t *testing.T) {
	d := model.NewDAG("req")
	testutil.AddNode(d, "rb-todo", "DDL: issues add priority_level", model.ScopeTodo, model.StatusPending)
	testutil.AddNode(d, "rb-mine", "提单", model.ScopeMine, model.StatusPending)
	testutil.AddEdge(d, "ed-1", "rb-todo", "rb-mine", model.EdgeHard, "")

	p := Compute(d, model.NewBindings(), &audit.Report{}, Options{MaxParallel: 4})
	found := false
	for _, it := range p.Items {
		if it.NodeID == "rb-mine" && it.Kind == "implement" {
			found = true
		}
		if it.NodeID == "rb-todo" {
			t.Fatalf("todo node must not enter the P1 coding queue: %+v", p.Items)
		}
	}
	if !found {
		t.Fatalf("todo --hard--> mine must not block P1 start by default: %+v", p.Items)
	}
	if len(p.Blocked.WaitingTodo) != 1 || p.Blocked.WaitingTodo[0].NodeID != "rb-todo" {
		t.Fatalf("todo node should be listed in waiting_todo: %+v", p.Blocked.WaitingTodo)
	}
}

func TestTodoBlockStartTagBlocksP1(t *testing.T) {
	d := model.NewDAG("req")
	todo := testutil.AddNode(d, "rb-todo", "DDL: issues add priority_level", model.ScopeTodo, model.StatusPending)
	todo.Tags = []string{"ddl", "block-start"}
	testutil.AddNode(d, "rb-mine", "提单", model.ScopeMine, model.StatusPending)
	testutil.AddEdge(d, "ed-1", "rb-todo", "rb-mine", model.EdgeHard, "")

	p := Compute(d, model.NewBindings(), &audit.Report{}, Options{MaxParallel: 4})
	for _, it := range p.Items {
		if it.NodeID == "rb-mine" {
			t.Fatalf("block-start todo must block P1: %+v", p.Items)
		}
	}
	var blocked *Blocker
	for i := range p.Blocked.WaitingTodo {
		if p.Blocked.WaitingTodo[i].NodeID == "rb-mine" {
			blocked = &p.Blocked.WaitingTodo[i]
		}
	}
	if blocked == nil {
		t.Fatalf("blocked mine node missing from waiting_todo: %+v", p.Blocked)
	}
	if !strings.Contains(blocked.Reason, "前置 TODO") || !strings.Contains(blocked.Reason, "block-start") {
		t.Fatalf("todo block reason = %q", blocked.Reason)
	}

	// Marking the TODO done releases the P1 start gate.
	todo.Status = model.StatusDone
	p = Compute(d, model.NewBindings(), &audit.Report{}, Options{MaxParallel: 4})
	if len(p.Items) != 1 || p.Items[0].NodeID != "rb-mine" {
		t.Fatalf("done todo should unlock P1: %+v", p.Items)
	}
}

func TestP0SkipsNonMineStaleAndDispatchesIdleMockedStale(t *testing.T) {
	d := model.NewDAG("req")
	oos := testutil.AddNode(d, "oos-1", "红线不改", model.ScopeOutOfScope, model.StatusPending)
	oos.SetStale("PRD 已变更")
	todo := testutil.AddNode(d, "todo-1", "DDL", model.ScopeTodo, model.StatusPending)
	todo.SetStale("PRD 已变更")
	ext := testutil.AddNode(d, "ext-1", "CRM", model.ScopeExternal, model.StatusPending)
	ext.SetStale("PRD 已变更")

	idleMock := testutil.AddNode(d, "mine-idle", "空闲 mocked", model.ScopeMine, model.StatusMocked)
	idleMock.SessionID = ""
	idleMock.SetStale("PRD 已变更")

	busyMock := testutil.AddNode(d, "mine-busy", "运行中 mocked", model.ScopeMine, model.StatusMocked)
	busyMock.SessionID = "s-active"
	busyMock.SetStale("PRD 已变更")

	p := Compute(d, model.NewBindings(), &audit.Report{}, Options{MaxParallel: 4})
	if len(p.Items) != 1 || p.Items[0].NodeID != "mine-idle" || p.Items[0].Kind != "refresh_stale" {
		t.Fatalf("expected only idle mocked stale mine node in P0, got %+v", p.Items)
	}
}

func TestStaleImplementedAndReviewedNodesGoToWaitingReviewWithoutLooping(t *testing.T) {
	d := model.NewDAG("req")
	impl := testutil.AddNode(d, "n-impl", "已实现待重核", model.ScopeMine, model.StatusImplemented)
	impl.SetStale("PRD 段落微调")
	rev := testutil.AddNode(d, "n-rev", "已审待重核", model.ScopeMine, model.StatusReviewed)
	rev.SetStale("上游方案微调")

	// A pending stale node blocked by an undone external hard edge must wait.
	ext := testutil.AddNode(d, "ext-1", "外部依赖", model.ScopeExternal, model.StatusPending)
	pendBlocked := testutil.AddNode(d, "n-pend-blk", "外部卡住的待开发", model.ScopeMine, model.StatusPending)
	pendBlocked.SetStale("PRD 段落微调")
	testutil.AddEdge(d, "ed-ext", ext.ID, pendBlocked.ID, model.EdgeHard, "")

	// Pass 1: stale nodes on implemented/reviewed enter P0 refresh_stale
	// so push_goal automatically inspects and finishes them.
	p1 := Compute(d, model.NewBindings(), &audit.Report{}, Options{MaxParallel: 4})
	if p1.Status != "READY" || len(p1.Items) != 2 {
		t.Fatalf("expected 2 stale items dispatched in P0, got status=%s items=%+v", p1.Status, p1.Items)
	}
	for _, it := range p1.Items {
		if it.Kind != "refresh_stale" {
			t.Fatalf("expected refresh_stale kind, got %+v", it)
		}
	}

	// Stale alone never nags humans in HumanActions.
	if actions := ComputeHumanActions(d); len(actions) != 0 {
		t.Fatalf("stale nodes must not nag humans in HumanActions, got %+v", actions)
	}

	// Pass 2: once Agent completes or clears stale, dispatch moves to QUIESCENT
	// with only the externally blocked pending node waiting.
	impl.Status = model.StatusDone
	impl.ClearStale()
	rev.Status = model.StatusDone
	rev.ClearStale()
	p2 := Compute(d, model.NewBindings(), &audit.Report{}, Options{MaxParallel: 4})
	if p2.Status != "QUIESCENT" || len(p2.Items) != 0 {
		t.Fatalf("expected QUIESCENT after stale nodes finish, got status=%s items=%+v", p2.Status, p2.Items)
	}
	foundExtBlock := false
	for _, b := range p2.Blocked.WaitingExternal {
		if b.NodeID == "n-pend-blk" {
			foundExtBlock = true
		}
	}
	if !foundExtBlock {
		t.Fatalf("expected pending stale node with external hard blocker in WaitingExternal, got %+v", p2.Blocked.WaitingExternal)
	}

	// Pass 3: a subsequent SetStale on a reopened node re-enters P0.
	impl.Status = model.StatusImplemented
	impl.SetStale("PRD 二次变更")
	p3 := Compute(d, model.NewBindings(), &audit.Report{}, Options{MaxParallel: 4})
	if p3.Status != "READY" || len(p3.Items) != 1 || p3.Items[0].NodeID != "n-impl" {
		t.Fatalf("expected re-staled node to re-enter P0, got status=%s items=%+v", p3.Status, p3.Items)
	}
}

func TestP2SkipsNonMineImplementedOrReviewed(t *testing.T) {
	d := model.NewDAG("req")
	ext := testutil.AddNode(d, "ext-impl", "外部已实现", model.ScopeExternal, model.StatusImplemented)
	collab := testutil.AddNode(d, "collab-rev", "协作已审", model.ScopeCollaborator, model.StatusReviewed)
	_, _ = ext, collab
	mine := testutil.AddNode(d, "mine-impl", "我方已实现", model.ScopeMine, model.StatusImplemented)
	_ = mine

	p := Compute(d, model.NewBindings(), &audit.Report{}, Options{MaxParallel: 4})
	if len(p.Items) != 1 || p.Items[0].NodeID != "mine-impl" || p.Items[0].Kind != "fast_review" {
		t.Fatalf("expected only mine node in P2 fast_review, got %+v", p.Items)
	}
}

func TestComputeHumanActionsPriorityAndCategories(t *testing.T) {
	d := model.NewDAG("req")
	testutil.AddNode(d, "n-prop", "提案功能", model.ScopeMine, model.StatusProposed)

	cb := testutil.AddNode(d, "n-cb", "熔断功能", model.ScopeMine, model.StatusPending)
	cb.Attempts = CircuitBreakerAttempts
	cb.LastError = "compile failed"

	rev := testutil.AddNode(d, "n-rev", "待审功能", model.ScopeMine, model.StatusImplemented)
	rev.ReviewNotes = []model.ReviewNote{{ID: "rv-01", Author: "human", Status: "open", Comment: "补边界单测"}}

	st := testutil.AddNode(d, "n-stale", "重核功能", model.ScopeMine, model.StatusReviewed)
	st.SetStale("PRD 规则调整")

	hd := testutil.AddNode(d, "n-hold", "暂停功能", model.ScopeMine, model.StatusPending)
	hd.Hold = true

	// Deprecated nodes and done held nodes must not leak into human actions.
	dep := testutil.AddNode(d, "n-dep", "已废弃", model.ScopeMine, model.StatusDeprecated)
	dep.Hold = true
	dep.SetStale("ignored")

	actions := ComputeHumanActions(d)
	if len(actions) != 3 {
		t.Fatalf("expected 3 human actions (proposed/circuit/hold only, no review/stale nag), got %+v", actions)
	}
	wantOrder := []struct {
		id   string
		kind string
	}{
		{"n-prop", "proposed"},
		{"n-cb", "circuit"},
		{"n-hold", "hold"},
	}
	for i, w := range wantOrder {
		if actions[i].NodeID != w.id || len(actions[i].Tags) == 0 || actions[i].Tags[0].Kind != w.kind {
			t.Fatalf("actions[%d] = %+v, want %s/%s", i, actions[i], w.id, w.kind)
		}
	}
}

func TestRepoRootLeaseConflictsWithNestedPackage(t *testing.T) {
	if !PatternsConflict("api:**", "api:svc/order/handler.go") {
		t.Fatal("repo-wide lease api:** must conflict with nested package api:svc/order/handler.go")
	}
	if !PatternsConflict("api:svc/order/handler.go", "api:**") {
		t.Fatal("nested package must conflict with repo-wide lease api:**")
	}
	if PatternsConflict("api:**", "other:svc/order/handler.go") {
		t.Fatal("different repos must not conflict")
	}
}

func TestStaleVerificationNodeIsDispatched(t *testing.T) {
	d := model.NewDAG("req")
	m := testutil.AddNode(d, "rb-e2e", "端到端验收", model.ScopeMine, model.StatusPending)
	m.Tags = []string{"milestone"}
	m.SetStale("PRD 变更")
	p := Compute(d, model.NewBindings(), &audit.Report{}, Options{MaxParallel: 4})
	if len(p.Items) != 1 || p.Items[0].Kind != "refresh_stale" || p.Items[0].NodeID != m.ID {
		t.Fatalf("expected verification refresh, got %+v", p.Items)
	}

}

func TestSyncBindingsPrefersBrokenBindingOwnerAndMergesWorkspaceItem(t *testing.T) {
	d := model.NewDAG("req")
	testutil.AddNode(d, "rb-a", "A", model.ScopeMine, model.StatusPending)
	testutil.AddNode(d, "rb-b", "B", model.ScopeMine, model.StatusImplemented)
	testutil.AddNode(d, "rb-dep", "Deprecated", model.ScopeMine, model.StatusDeprecated)
	rep := &audit.Report{
		Broken: []audit.BrokenBinding{
			{BindingID: "bd-dep", NodeID: "rb-dep", Repo: "api", File: "a.go", Symbol: "Old", Reason: "symbol not found in file"},
			{BindingID: "bd-b", NodeID: "rb-b", Repo: "api", File: "b.go", Symbol: "Renamed", Reason: "symbol not found in file"},
		},
		Orphan: []audit.Entry{
			{Repo: "api", File: "a.go", Symbol: "OrphanA"},
			{Repo: "api", File: "b.go", Symbol: "OrphanB"},
		},
	}
	p := Compute(d, model.NewBindings(), rep, Options{MaxParallel: 10})
	var syncItems []Item
	for _, it := range p.Items {
		if it.Kind == "sync_bindings" {
			syncItems = append(syncItems, it)
		}
	}
	if len(syncItems) != 1 {
		t.Fatalf("expected exactly one workspace-level sync_bindings item, got %+v", p.Items)
	}
	it := syncItems[0]
	if it.Priority != 0 || it.NodeID != "rb-b" || it.Command != "reqboard check --all" {
		t.Fatalf("unexpected sync_bindings item: %+v", it)
	}
	if !strings.Contains(it.Title, "B") || !strings.Contains(it.Title, "同步绑定归属") {
		t.Fatalf("title = %q", it.Title)
	}
	for _, want := range []string{"存在 2 处失效绑定、2 处未归因改动", "api:b.go::Renamed", "api:a.go::OrphanA"} {
		if !strings.Contains(it.Reason, want) {
			t.Fatalf("reason missing %q: %s", want, it.Reason)
		}
	}
	for _, want := range []string{"reqboard unbind", "reqboard bind", "reqboard check --all", "git checkout", "human_required"} {
		if !strings.Contains(it.Instruction, want) {
			t.Fatalf("instruction missing %q: %s", want, it.Instruction)
		}
	}
}

func TestSyncBindingsFallsBackToOrphanScopeThenSortedMineNode(t *testing.T) {
	d := model.NewDAG("req")
	testutil.AddNode(d, "rb-z", "Z", model.ScopeMine, model.StatusPending)
	held := testutil.AddNode(d, "rb-a", "A", model.ScopeMine, model.StatusPending)
	held.Hold = true
	testutil.AddNode(d, "rb-b", "B", model.ScopeMine, model.StatusPending)
	testutil.AddNode(d, "rb-oos", "OOS", model.ScopeOutOfScope, model.StatusPending)

	bindings := model.NewBindings()
	bindings.Bindings = append(bindings.Bindings, model.Binding{
		ID: "bd-b", NodeID: "rb-b", Repo: "api", File: "svc/b.go", Symbol: "B",
		Granularity: "symbol", Role: "impl", Why: "x", BoundAt: model.Now(),
	})
	rep := &audit.Report{
		Orphan: []audit.Entry{{Repo: "api", File: "svc/b.go", Symbol: "Orphan"}},
	}
	p := Compute(d, bindings, rep, Options{MaxParallel: 10})
	if len(p.Items) == 0 || p.Items[0].Kind != "sync_bindings" || p.Items[0].NodeID != "rb-b" {
		t.Fatalf("expected orphan-scope host rb-b, got %+v", p.Items)
	}

	// No in-scope binding match: fall back to first sorted non-hold mine node.
	rep.Orphan = []audit.Entry{{Repo: "api", File: "other.go", Symbol: "Other"}}
	p = Compute(d, bindings, rep, Options{MaxParallel: 10})
	if len(p.Items) == 0 || p.Items[0].Kind != "sync_bindings" || p.Items[0].NodeID != "rb-b" {
		t.Fatalf("expected deterministic fallback host rb-b, got %+v", p.Items)
	}
	// rb-b done/hold still leaves rb-z as deterministic host; held rb-a never hosts.
	d.Node("rb-b").Hold = true
	p = Compute(d, bindings, rep, Options{MaxParallel: 10})
	if len(p.Items) == 0 || p.Items[0].Kind != "sync_bindings" || p.Items[0].NodeID != "rb-z" {
		t.Fatalf("expected fallback host rb-z, got %+v", p.Items)
	}
}

func TestSyncBindingsDefersWhenWorkspaceHasActiveWorker(t *testing.T) {
	d := model.NewDAG("req")
	testutil.AddNode(d, "rb-a", "A", model.ScopeMine, model.StatusPending)
	live := testutil.AddNode(d, "rb-live", "Live", model.ScopeMine, model.StatusInProgress)
	live.SessionID = "s-1"
	rep := &audit.Report{
		Broken: []audit.BrokenBinding{{BindingID: "bd-a", NodeID: "rb-a", Repo: "api", File: "a.go", Symbol: "Old"}},
	}
	p := Compute(d, model.NewBindings(), rep, Options{MaxParallel: 10})
	if len(p.Items) != 0 {
		t.Fatalf("active worker should defer sync_bindings, got items=%+v", p.Items)
	}
	found := false
	for _, it := range p.Deferred {
		if it.Kind == "sync_bindings" && it.NodeID == "rb-a" && it.Deferred {
			found = true
		}
	}
	if !found {
		t.Fatalf("sync_bindings missing from deferred: %+v", p.Deferred)
	}
	if p.Status != "RUNNING" {
		t.Fatalf("status = %s, want RUNNING", p.Status)
	}
}

func TestSyncBindingsRequiresAuthorizedHost(t *testing.T) {
	dag := model.NewDAG("req")
	testutil.AddNode(dag, "proposal", "Proposed", model.ScopeMine, model.StatusProposed)
	broken := testutil.AddNode(dag, "broken", "Broken", model.ScopeMine, model.StatusPending)
	broken.Attempts = CircuitBreakerAttempts
	testutil.AddNode(dag, "no-source", "No source", model.ScopeMine, model.StatusPending)
	report := &audit.Report{Broken: []audit.BrokenBinding{{NodeID: "proposal"}}}
	options := Options{HasSource: func(node *model.Node) bool { return node.ID != "no-source" }}
	plan := Compute(dag, model.NewBindings(), report, options)
	if len(plan.Items) != 0 {
		t.Fatalf("maintenance bypassed dispatch gates: %+v", plan.Items)
	}
	testutil.AddNode(dag, "eligible", "Authorized", model.ScopeMine, model.StatusDone)
	plan = Compute(dag, model.NewBindings(), report, options)
	if len(plan.Items) != 1 || plan.Items[0].NodeID != "eligible" ||
		plan.Items[0].Kind != "sync_bindings" {
		t.Fatalf("expected maintenance on the authorized host: %+v", plan.Items)
	}
}

func TestSyncBindingsInAllDoneWorkspacePicksDoneHost(t *testing.T) {
	dag := model.NewDAG("req")
	testutil.AddNode(dag, "rb-done-b", "Done B", model.ScopeMine, model.StatusDone)
	testutil.AddNode(dag, "rb-done-a", "Done A", model.ScopeMine, model.StatusDone)
	held := testutil.AddNode(dag, "rb-hold", "Held", model.ScopeMine, model.StatusDone)
	held.Hold = true
	testutil.AddNode(dag, "rb-proposal", "Proposed", model.ScopeMine, model.StatusProposed)
	testutil.AddNode(dag, "rb-oos", "Out of scope", model.ScopeOutOfScope, model.StatusDone)
	testutil.AddNode(dag, "rb-deprecated", "Deprecated", model.ScopeMine, model.StatusDeprecated)
	noSource := testutil.AddNode(dag, "rb-no-source", "No source", model.ScopeMine, model.StatusDone)

	report := &audit.Report{
		Broken: []audit.BrokenBinding{{BindingID: "bd-hold", NodeID: "rb-hold", Repo: "api", File: "a.go", Symbol: "Old"}},
		Orphan: []audit.Entry{{Repo: "api", File: "a.go", Symbol: "New"}},
	}
	options := Options{MaxParallel: 10, HasSource: func(node *model.Node) bool {
		return node.ID != noSource.ID
	}}
	plan := Compute(dag, model.NewBindings(), report, options)
	if len(plan.Items) != 1 {
		t.Fatalf("expected one sync_bindings item in all-done workspace, got %+v", plan.Items)
	}
	item := plan.Items[0]
	if item.Priority != 0 || item.Kind != "sync_bindings" || item.NodeID != "rb-done-a" {
		t.Fatalf("unexpected all-done sync_bindings item: %+v", item)
	}
	for _, want := range []string{"--keep-status --mark-stale", "mark_stale:true", "refresh_stale",
		"proposed", "hold", "node update", "reqboard done", "git checkout", "human_required"} {
		if !strings.Contains(item.Instruction, want) {
			t.Fatalf("instruction missing %q: %s", want, item.Instruction)
		}
	}
}
