package gate

import (
	"strings"
	"testing"

	"reqboard/internal/audit"
	"reqboard/internal/model"
)

func baseDAG() (*model.DAG, *model.Bindings) {
	d := model.NewDAG("req")
	a := &model.Node{ID: "rb-a", Title: "上游", Scope: model.ScopeMine, Status: model.StatusDone}
	b := &model.Node{ID: "rb-b", Title: "下游", Scope: model.ScopeMine, Status: model.StatusReviewed}
	d.AddNode(a)
	d.AddNode(b)
	d.AddEdge(&model.Edge{ID: "ed-1", From: "rb-a", To: "rb-b", Kind: model.EdgeHard})
	return d, model.NewBindings()
}

func codes(vs []Violation) map[string]bool {
	m := map[string]bool{}
	for _, v := range vs {
		m[v.Code] = true
	}
	return m
}

func TestAllGatesPass(t *testing.T) {
	d, b := baseDAG()
	if vs := Evaluate(d, b, &audit.Report{}, "rb-b"); len(vs) != 0 {
		t.Fatalf("expected pass, got %+v", vs)
	}
}

func TestGate1UpstreamNotDone(t *testing.T) {
	d, b := baseDAG()
	d.Node("rb-a").Status = model.StatusInProgress
	vs := Evaluate(d, b, &audit.Report{}, "rb-b")
	if !codes(vs)["upstream_not_done"] {
		t.Fatalf("violations = %+v", vs)
	}
}

func TestGate1PrerequisiteTodoNotDone(t *testing.T) {
	d, b := baseDAG()
	todo := &model.Node{ID: "rb-todo", Title: "DDL: issues add priority_level", Scope: model.ScopeTodo, Status: model.StatusPending, Tags: []string{"ddl"}}
	d.AddNode(todo)
	d.AddEdge(&model.Edge{ID: "ed-2", From: "rb-todo", To: "rb-b", Kind: model.EdgeHard})

	vs := Evaluate(d, b, &audit.Report{}, "rb-b")
	var found *Violation
	for i := range vs {
		if vs[i].Code == "upstream_not_done" && strings.Contains(vs[i].Message, "前置 TODO") {
			found = &vs[i]
		}
	}
	if found == nil {
		t.Fatalf("Gate 1 should explicitly report the unfinished prerequisite TODO: %+v", vs)
	}
	if !strings.Contains(found.Correction, "reqboard done rb-todo") {
		t.Fatalf("todo correction = %q", found.Correction)
	}

	todo.Status = model.StatusDone
	if vs := Evaluate(d, b, &audit.Report{}, "rb-b"); len(vs) != 0 {
		t.Fatalf("done todo should satisfy Gate 1: %+v", vs)
	}
}

func TestGate2MockDebt(t *testing.T) {
	d, b := baseDAG()
	d.Edges[0].Kind = model.EdgeMocked
	d.Edges[0].Note = "AuthService 未确认"
	n := d.Node("rb-b")
	n.SelfMocks = []model.SelfMock{{ID: "mk-01", Desc: "先 mock 项目服务", Resolved: false}}
	b.Bindings = []model.Binding{{ID: "bd-1", NodeID: "rb-b", Repo: "api", File: "svc/x.go", Symbol: "X", Role: model.RoleMock}}
	vs := Evaluate(d, b, &audit.Report{}, "rb-b")
	c := codes(vs)
	for _, want := range []string{"mocked_edge", "self_mock", "mock_binding"} {
		if !c[want] {
			t.Fatalf("missing %s in %+v", want, vs)
		}
	}
}

func TestGate3StaleAndOpenNotes(t *testing.T) {
	d, b := baseDAG()
	n := d.Node("rb-b")
	n.Stale = true
	n.StaleReason = "PRD 改了"
	n.ReviewNotes = []model.ReviewNote{{ID: "rv-01", Status: "open", Comment: "改成排除语义"}}
	vs := Evaluate(d, b, &audit.Report{}, "rb-b")
	c := codes(vs)
	if c["stale_node"] {
		t.Fatalf("stale is a pure marker and must not block Gate 3: %+v", vs)
	}
	if !c["open_review_note"] {
		t.Fatalf("expected open_review_note violation, got %+v", vs)
	}
	// Resolved notes do not block even if stale is still set (done clears stale automatically).
	n.ReviewNotes[0].Status = "resolved"
	vs = Evaluate(d, b, &audit.Report{}, "rb-b")
	if len(vs) != 0 {
		t.Fatalf("resolved note + stale must not block Gate 3: %+v", vs)
	}
}

func TestGate4CodeCleanliness(t *testing.T) {
	d, b := baseDAG()
	b.Bindings = []model.Binding{{ID: "bd-1", NodeID: "rb-b", Repo: "api", File: "svc/x.go", Symbol: "X", Role: model.RoleImpl}}
	rep := &audit.Report{
		Scope:    "all",
		Broken:   []audit.BrokenBinding{{BindingID: "bd-9", NodeID: "rb-b", Repo: "api", File: "svc/x.go", Symbol: "Gone", Reason: "symbol not found"}},
		Orphan:   []audit.Entry{{Repo: "api", File: "svc/x.go", Symbol: "Sneaky", Added: 3}},
		ToDelete: []audit.Entry{{Repo: "api", File: "svc/x.go", Symbol: "Old", NodeIDs: []string{"rb-b"}}},
	}
	vs := Evaluate(d, b, rep, "rb-b")
	c := codes(vs)
	for _, want := range []string{"broken_binding", "orphan_diff", "to_delete"} {
		if !c[want] {
			t.Fatalf("missing %s in %+v", want, vs)
		}
	}
	if !strings.Contains(Format("rb-b", "下游", vs), "[REQBOARD BLOCKED]") {
		t.Fatal("format header missing")
	}
}

func TestGateIgnoresOtherNodesDebris(t *testing.T) {
	d, b := baseDAG()
	rep := &audit.Report{
		Scope:    "all",
		ToDelete: []audit.Entry{{Repo: "api", File: "svc/x.go", Symbol: "Old", NodeIDs: []string{"rb-other"}}},
		Broken:   []audit.BrokenBinding{{BindingID: "bd-9", NodeID: "rb-other"}},
	}
	if vs := Evaluate(d, b, rep, "rb-b"); len(vs) != 0 {
		t.Fatalf("other node's debris must not block: %+v", vs)
	}
}

func TestGate1ExternalUpstreamDoesNotSuggestClaim(t *testing.T) {
	d := model.NewDAG("req")
	ext := &model.Node{ID: "ext-1", Title: "外部契约", Scope: model.ScopeExternal, Status: model.StatusPending}
	mine := &model.Node{ID: "mine-1", Title: "我方模块", Scope: model.ScopeMine, Status: model.StatusReviewed}
	d.AddNode(ext)
	d.AddNode(mine)
	d.AddEdge(&model.Edge{ID: "ed-ext", From: "ext-1", To: "mine-1", Kind: model.EdgeHard})

	vs := Evaluate(d, model.NewBindings(), &audit.Report{}, "mine-1")
	if len(vs) != 1 || vs[0].Code != "upstream_not_done" {
		t.Fatalf("expected upstream_not_done, got %+v", vs)
	}
	if strings.Contains(vs[0].Correction, "reqboard claim ext-1") {
		t.Fatalf("external upstream correction must not tell worker to claim external node: %s", vs[0].Correction)
	}
	if !strings.Contains(vs[0].Correction, "reqboard done ext-1") {
		t.Fatalf("expected done/mocked guidance for external upstream: %s", vs[0].Correction)
	}
}
