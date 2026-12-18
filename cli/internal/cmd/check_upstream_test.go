package cmd

import (
	"testing"

	"reqboard/internal/model"
)

// rb-a673: a done downstream node must not stay silently green in `check --all`
// once its blocking (non-verification) upstream is reopened. Scoped `--node`
// remains a local self-check and intentionally does not enforce upstream status.
func TestCheckAllFlagsDoneDownstreamOnReopenedUpstream(t *testing.T) {
	f := setupCLI(t)

	dag, err := f.store.LoadDAG()
	if err != nil {
		t.Fatal(err)
	}
	dag.Node("rb-a").Status = model.StatusDone
	dag.Node("rb-b").Status = model.StatusDone
	if err := f.store.SaveDAG(dag); err != nil {
		t.Fatal(err)
	}

	// Fully done: no upstream violations, workspace green.
	out, _, code := cli(t, f.root, "check", "--all", "--json")
	if code != 0 {
		t.Fatalf("check --all should pass when all nodes done, code=%d out=%s", code, out)
	}
	m := jsonMap(t, out)
	if n := m["upstream_violation_count"].(float64); n != 0 {
		t.Fatalf("expected 0 upstream violations when all done, got %v", n)
	}

	// Reopen the upstream (rb-a is a plain implementation node, not a verification node).
	dag, err = f.store.LoadDAG()
	if err != nil {
		t.Fatal(err)
	}
	dag.Node("rb-a").Status = model.StatusImplemented
	if err := f.store.SaveDAG(dag); err != nil {
		t.Fatal(err)
	}

	out, _, code = cli(t, f.root, "check", "--all", "--json")
	if code == 0 {
		t.Fatalf("check --all must be red when done downstream rb-b sits on reopened upstream rb-a")
	}
	m = jsonMap(t, out)
	if m["ok"].(bool) {
		t.Fatalf("ok should be false, got %v", m["ok"])
	}
	if n := m["upstream_violation_count"].(float64); n < 1 {
		t.Fatalf("expected >=1 upstream violation, got %v", n)
	}
	uv, ok := m["upstream_violations"].(map[string]interface{})
	if !ok {
		t.Fatalf("upstream_violations not an object: %v", m["upstream_violations"])
	}
	if uv["rb-b"] == nil {
		t.Fatalf("expected rb-b flagged in upstream_violations, got %v", uv)
	}

	// Scoped --node stays a local self-check: it does not enforce upstream status.
	nodeOut, _, nodeCode := cli(t, f.root, "check", "--node", "rb-b", "--json")
	if nodeCode != 0 {
		t.Fatalf("check --node rb-b should remain green (local self-check), code=%d out=%s", nodeCode, nodeOut)
	}
}
