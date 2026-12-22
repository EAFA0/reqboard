package cmd

import (
	"strings"
	"testing"

	"reqboard/internal/model"
)

func markNodeDone(t *testing.T, f *fixture, id string) {
	t.Helper()
	dag, err := f.store.LoadDAG()
	if err != nil {
		t.Fatal(err)
	}
	n := dag.Node(id)
	if n == nil {
		t.Fatalf("node %s missing", id)
	}
	n.Status = model.StatusDone
	n.Stale = false
	n.StaleReason = ""
	if err := f.store.SaveDAG(dag); err != nil {
		t.Fatal(err)
	}
}

func assertNoDoneEvents(t *testing.T, f *fixture) {
	t.Helper()
	events, err := f.store.Events(0)
	if err != nil {
		t.Fatal(err)
	}
	for _, ev := range events {
		if ev.Action == "done" || strings.HasPrefix(ev.Action, "done.") {
			t.Fatalf("unexpected done event after controlled bind sync: %+v", ev)
		}
	}
}

func TestBindDoneNodeRejectsWithoutMarkStale(t *testing.T) {
	f := setupCLI(t)
	markNodeDone(t, f, "rb-a")

	cases := []struct {
		name string
		args []string
	}{
		{"plain", []string{"bind", "rb-a", "--repo", "api", "--file", "svc/issue.go", "--symbol", "CreateIssue", "--why", "PRD 1"}},
		{"keep-status-only", []string{"bind", "rb-a", "--repo", "api", "--file", "svc/issue.go", "--symbol", "CreateIssue", "--why", "PRD 1", "--keep-status"}},
		{"mark-stale-only", []string{"bind", "rb-a", "--repo", "api", "--file", "svc/issue.go", "--symbol", "CreateIssue", "--why", "PRD 1", "--mark-stale"}},
	}
	for _, tc := range cases {
		_, errOut, code := cli(t, f.root, tc.args...)
		if code == 0 || !strings.Contains(errOut, "节点已 done") {
			t.Fatalf("%s: done node bind must be rejected with original message, code=%d err=%s", tc.name, code, errOut)
		}
	}

	spec := `{"keep_status":true,"bind":[{"node_id":"rb-a","repo":"api","file":"svc/issue.go","symbols":["CreateIssue"],"why":"PRD 1"}]}`
	_, errOut, code := cliStdin(t, f.root, spec, "bind", "--batch", "-")
	if code == 0 || !strings.Contains(errOut, "节点已 done") {
		t.Fatalf("batch without mark_stale must reject done node, code=%d err=%s", code, errOut)
	}

	dag, _ := f.store.LoadDAG()
	if n := dag.Node("rb-a"); n.Status != model.StatusDone || n.Stale {
		t.Fatalf("rejected binds mutated done node: %+v", n)
	}
	bindings, _ := f.store.LoadBindings()
	if len(bindings.BindingsForNode("rb-a")) != 0 {
		t.Fatalf("rejected binds left bindings: %+v", bindings.Bindings)
	}
}

func TestBindDoneNodeWithKeepStatusAndMarkStale(t *testing.T) {
	f := setupCLI(t)
	markNodeDone(t, f, "rb-a")
	markNodeDone(t, f, "rb-b")

	out := mustCLI(t, f.root, "bind", "rb-a", "--repo", "api", "--file", "svc/issue.go",
		"--symbol", "CreateIssue", "--why", "PRD 1", "--keep-status", "--mark-stale", "--json")
	if jsonMap(t, out)["stale"] != true {
		t.Fatalf("single bind JSON missing stale=true: %s", out)
	}
	dag, _ := f.store.LoadDAG()
	n := dag.Node("rb-a")
	if n.Status != model.StatusDone || !n.Stale {
		t.Fatalf("single controlled bind should keep done and mark stale: %+v", n)
	}
	if !strings.Contains(n.StaleReason, "api:svc/issue.go::CreateIssue") || !strings.Contains(n.StaleReason, "独立复核") {
		t.Fatalf("single stale reason not traceable: %q", n.StaleReason)
	}
	bindings, _ := f.store.LoadBindings()
	if len(bindings.BindingsForNode("rb-a")) != 1 {
		t.Fatalf("single controlled bind did not persist binding: %+v", bindings.BindingsForNode("rb-a"))
	}

	spec := `{"keep_status":true,"mark_stale":true,"bind":[{"node_id":"rb-b","repo":"api","file":"svc/issue.go","symbols":["CloseIssue"],"why":"PRD 3"}]}`
	out, errOut, code := cliStdin(t, f.root, spec, "bind", "--batch", "-", "--json")
	if code != 0 {
		t.Fatalf("batch controlled bind failed (%d): %s %s", code, out, errOut)
	}
	if jsonMap(t, out)["ok"] != true {
		t.Fatalf("batch JSON missing ok: %s", out)
	}
	dag, _ = f.store.LoadDAG()
	nb := dag.Node("rb-b")
	if nb.Status != model.StatusDone || !nb.Stale {
		t.Fatalf("batch controlled bind should keep done and mark stale: %+v", nb)
	}
	if !strings.Contains(nb.StaleReason, "api:svc/issue.go::CloseIssue") || !strings.Contains(nb.StaleReason, "独立复核") {
		t.Fatalf("batch stale reason not traceable: %q", nb.StaleReason)
	}
	bindings, _ = f.store.LoadBindings()
	if len(bindings.BindingsForNode("rb-b")) != 1 {
		t.Fatalf("batch controlled bind did not persist binding: %+v", bindings.BindingsForNode("rb-b"))
	}
	assertNoDoneEvents(t, f)
}

func TestBindDoneHoldNodeRejectsMarkStale(t *testing.T) {
	f := setupCLI(t)
	markNodeDone(t, f, "rb-a")
	dag, _ := f.store.LoadDAG()
	dag.Node("rb-a").Hold = true
	if err := f.store.SaveDAG(dag); err != nil {
		t.Fatal(err)
	}

	_, errOut, code := cli(t, f.root, "bind", "rb-a", "--repo", "api", "--file", "svc/issue.go",
		"--symbol", "CreateIssue", "--why", "PRD 1", "--keep-status", "--mark-stale")
	if code == 0 || !strings.Contains(errOut, "hold") {
		t.Fatalf("done+hold node must reject mark-stale sync, code=%d err=%s", code, errOut)
	}
	dag, _ = f.store.LoadDAG()
	if n := dag.Node("rb-a"); n.Status != model.StatusDone || n.Stale {
		t.Fatalf("rejected hold bind mutated node: %+v", n)
	}
	bindings, _ := f.store.LoadBindings()
	if len(bindings.BindingsForNode("rb-a")) != 0 {
		t.Fatalf("rejected hold bind left bindings: %+v", bindings.Bindings)
	}
}

func TestBindBatchUnbindDoneNodeMarksStale(t *testing.T) {
	f := setupCLI(t)
	markNodeDone(t, f, "rb-a")
	bindings, err := f.store.LoadBindings()
	if err != nil {
		t.Fatal(err)
	}
	bindings.Bindings = append(bindings.Bindings, model.Binding{
		ID: "bd-broken-done", NodeID: "rb-a", Repo: "api", File: "svc/issue.go",
		Symbol: "GoneSymbol", Granularity: model.GranularitySymbol,
		Role: model.RoleImpl, Why: "dead", BoundAt: model.Now(),
	})
	if err := f.store.SaveBindings(bindings); err != nil {
		t.Fatal(err)
	}

	spec := `{"unbind_broken":true,"keep_status":true,"mark_stale":true}`
	out, errOut, code := cliStdin(t, f.root, spec, "bind", "--batch", "-", "--json")
	if code != 0 {
		t.Fatalf("batch unbind done node failed (%d): %s %s", code, out, errOut)
	}
	dag, _ := f.store.LoadDAG()
	n := dag.Node("rb-a")
	if n.Status != model.StatusDone || !n.Stale {
		t.Fatalf("batch unbind should keep done and mark stale: %+v", n)
	}
	if n.StaleReason != "已完结节点移除失效绑定，待独立复核" {
		t.Fatalf("unexpected stale reason: %q", n.StaleReason)
	}
	bindings, _ = f.store.LoadBindings()
	if len(bindings.BindingsForNode("rb-a")) != 0 {
		t.Fatalf("broken binding not removed: %+v", bindings.Bindings)
	}
	assertNoDoneEvents(t, f)
}
