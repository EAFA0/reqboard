package cmd

import (
	"path/filepath"
	"strings"
	"testing"

	"reqboard/internal/model"
	"reqboard/internal/testutil"
)

func TestNodeMergeLosslessAndSingleUndo(t *testing.T) {
	f := setupCLI(t)
	// Add a 3rd mine node rb-down and edges rb-a -> rb-b -> rb-down (where rb-a -> rb-b becomes a self-loop on merge).
	mustCLI(t, f.root, "node", "add", "--id", "rb-down", "--title", "下游节点", "--scope", "mine", "--prd-ref", "p:1-2")
	mustCLI(t, f.root, "edge", "add", "--from", "rb-b", "--to", "rb-down", "--kind", "hard")

	// Attach a human decision ref, an open review note, a self_mock, and bindings to rb-b.
	mustCLI(t, f.root, "ref", "add", "rb-b", "--title", "核心拍板", "--kind", "decision", "--quote", "必须保留原口径", "--actor", "human")
	mustCLI(t, f.root, "node", "review", "rb-b", "--request-changes", "--note", "边界待补", "--target", "CloseIssue", "--actor", "human")
	mustCLI(t, f.root, "mock", "add", "rb-b", "--desc", "临时 mock")

	testutil.Write(t, filepath.Join(f.repoPath, "svc", "issue.go"),
		"package svc\n\nfunc CreateIssue() string {\n\treturn \"new\"\n}\n\nfunc CloseIssue() string {\n\treturn \"closed\"\n}\n")
	mustCLI(t, f.root, "bind", "rb-a", "--repo", "api", "--file", "svc/issue.go", "--symbol", "CreateIssue", "--role", "impl", "--why", "a why")
	mustCLI(t, f.root, "node", "update", "rb-a", "--status", "implemented")
	mustCLI(t, f.root, "bind", "rb-b", "--repo", "api", "--file", "svc/issue.go", "--symbol", "CloseIssue", "--role", "helper", "--why", "b why preserved")

	// Non-human agent merges rb-b into rb-a (must preserve human decision ref without --actor human!).
	out := mustCLI(t, f.root, "node", "merge", "rb-b", "--into", "rb-a", "--json")
	payload := jsonMap(t, out)
	if payload["ok"] != true {
		t.Fatalf("merge failed: %s", out)
	}

	dag, err := f.store.LoadDAG()
	if err != nil {
		t.Fatal(err)
	}
	if dag.Node("rb-b") != nil {
		t.Fatal("merged source node rb-b should be deleted")
	}
	target := dag.Node("rb-a")
	if target == nil {
		t.Fatal("target rb-a missing")
	}
	hasDecision := false
	for _, r := range target.Refs {
		if r.Kind == model.RefDecision && r.Title == "核心拍板" && r.Quote == "必须保留原口径" {
			hasDecision = true
		}
	}
	if !hasDecision {
		t.Fatalf("human decision ref was not preserved on merge: %+v", target.Refs)
	}
	if len(target.OpenNotes()) != 1 || target.OpenNotes()[0].Comment != "边界待补" {
		t.Fatalf("review notes not preserved: %+v", target.ReviewNotes)
	}
	if !target.Stale {
		t.Fatal("migrating open review note into implemented target should mark stale")
	}
	if len(target.SelfMocks) != 1 || target.SelfMocks[0].Desc != "临时 mock" {
		t.Fatalf("self_mocks not preserved: %+v", target.SelfMocks)
	}
	// Edge rb-a -> rb-b must be dropped (no self-loop), rb-b -> rb-down redirected to rb-a -> rb-down.
	hasRedirected := false
	for _, ed := range dag.Edges {
		if ed.From == ed.To {
			t.Fatalf("self-loop leaked after merge: %+v", ed)
		}
		if ed.From == "rb-a" && ed.To == "rb-down" {
			hasRedirected = true
		}
	}
	if !hasRedirected {
		t.Fatalf("expected redirected edge rb-a -> rb-down, got %+v", dag.Edges)
	}

	// Verify bindings moved directly with original role & why intact.
	bindings, err := f.store.LoadBindings()
	if err != nil {
		t.Fatal(err)
	}
	movedOK := false
	for _, b := range bindings.BindingsForNode("rb-a") {
		if b.Symbol == "CloseIssue" && b.Role == model.RoleHelper && b.Why == "b why preserved" {
			movedOK = true
		}
	}
	if !movedOK {
		t.Fatalf("CloseIssue binding not moved cleanly to rb-a: %+v", bindings.Bindings)
	}

	// A SINGLE reqboard undo must restore BOTH dag.json and bindings.json.
	mustCLI(t, f.root, "undo")
	dagAfterUndo, err := f.store.LoadDAG()
	if err != nil {
		t.Fatal(err)
	}
	if dagAfterUndo.Node("rb-b") == nil {
		t.Fatal("single undo should restore rb-b in dag.json")
	}
	bindingsAfterUndo, err := f.store.LoadBindings()
	if err != nil {
		t.Fatal(err)
	}
	if len(bindingsAfterUndo.BindingsForNode("rb-b")) != 1 {
		t.Fatalf("single undo should restore rb-b binding in bindings.json, got %+v", bindingsAfterUndo.Bindings)
	}
}

func TestNodeMergeGuards(t *testing.T) {
	f := setupCLI(t)
	// 1. Cross-scope merge (rb-c is out_of_scope -> rb-a is mine) is rejected.
	if _, _, code := cli(t, f.root, "node", "merge", "rb-c", "--into", "rb-a"); code == 0 {
		t.Fatal("expected cross-scope merge to be rejected")
	}

	// 2. Cycle-creating merge (rb-a -> rb-b -> rb-down; merging rb-down into rb-a creates rb-a -> rb-b -> rb-a) is rejected atomically.
	mustCLI(t, f.root, "node", "add", "--id", "rb-down", "--title", "下游 D", "--scope", "mine", "--prd-ref", "p:1-2")
	mustCLI(t, f.root, "edge", "add", "--from", "rb-b", "--to", "rb-down", "--kind", "hard")
	if _, _, code := cli(t, f.root, "node", "merge", "rb-down", "--into", "rb-a"); code == 0 {
		t.Fatal("expected cycle-creating merge to be rejected")
	}
	dag, _ := f.store.LoadDAG()
	if dag.Node("rb-down") == nil {
		t.Fatal("rejected cycle merge must leave rb-down untouched")
	}

	// 3. Merging an unfinished node into a done target is allowed in v0.6.0:
	// the target is reopened to implemented and marked stale for re-verification.
	dag.Node("rb-a").Status = model.StatusDone
	if err := f.store.SaveDAG(dag); err != nil {
		t.Fatal(err)
	}
	if out, errOut, code := cli(t, f.root, "node", "merge", "rb-b", "--into", "rb-a", "--json"); code != 0 {
		t.Fatalf("merge of pending node into done target should succeed: %s %s", out, errOut)
	}
	dag, _ = f.store.LoadDAG()
	target := dag.Node("rb-a")
	if target.Status != model.StatusImplemented || !target.Stale {
		t.Fatalf("expected done target reopened as implemented+stale: %+v", target)
	}
	if !strings.Contains(target.StaleReason, "rb-b") {
		t.Fatalf("stale reason should mention merged node: %q", target.StaleReason)
	}
	if dag.Node("rb-b") != nil {
		t.Fatal("merged source rb-b should be deleted")
	}
}

func TestPlanPatchNodeMergeAtomic(t *testing.T) {
	f := setupCLI(t)
	testutil.Write(t, filepath.Join(f.repoPath, "svc", "issue.go"),
		"package svc\n\nfunc CreateIssue() string {\n\treturn \"new\"\n}\n\nfunc CloseIssue() string {\n\treturn \"closed\"\n}\n")
	mustCLI(t, f.root, "bind", "rb-a", "--repo", "api", "--file", "svc/issue.go", "--symbol", "CreateIssue", "--role", "impl", "--why", "a")
	mustCLI(t, f.root, "bind", "rb-b", "--repo", "api", "--file", "svc/issue.go", "--symbol", "CloseIssue", "--role", "impl", "--why", "b")

	patchPath := filepath.Join(f.root, "merge_patch.json")
	testutil.Write(t, patchPath, `{
	  "node_add": [
	    {"id": "rb-parent", "title": "订单核心闭环", "scope": "mine", "status": "implemented", "prd_refs": ["p:1-2"]}
	  ],
	  "node_merge": [
	    {"from": ["rb-a", "rb-b"], "into": "rb-parent"}
	  ]
	}`)

	out := mustCLI(t, f.root, "plan", "patch", patchPath, "--json")
	payload := jsonMap(t, out)
	counts := payload["counts"].(map[string]interface{})
	if counts["node_merge"].(float64) != 1 || counts["nodes_absorbed"].(float64) != 2 || counts["bindings_moved"].(float64) != 2 {
		t.Fatalf("unexpected plan patch merge counts: %v", counts)
	}

	bindings, _ := f.store.LoadBindings()
	if len(bindings.BindingsForNode("rb-parent")) != 2 {
		t.Fatalf("expected 2 bindings on rb-parent, got %+v", bindings.Bindings)
	}

	// Single undo restores both rb-a/rb-b and their original bindings.
	mustCLI(t, f.root, "undo")
	dag, _ := f.store.LoadDAG()
	if dag.Node("rb-parent") != nil || dag.Node("rb-a") == nil || dag.Node("rb-b") == nil {
		t.Fatalf("undo did not restore pre-patch DAG nodes")
	}
	bindingsAfter, _ := f.store.LoadBindings()
	if len(bindingsAfter.BindingsForNode("rb-a")) != 1 || len(bindingsAfter.BindingsForNode("rb-b")) != 1 {
		t.Fatalf("undo did not restore pre-patch bindings: %+v", bindingsAfter.Bindings)
	}
}

func TestBindAllSymbolsSkipsOtherAuthorsInMixedFile(t *testing.T) {
	f := setupCLI(t)
	testutil.Git(t, f.repoPath, "config", "user.name", "Me Dev")
	testutil.Git(t, f.repoPath, "config", "user.email", "me@example.com")
	testutil.Git(t, f.repoPath, "checkout", "-q", "-b", "feat/bind-mixed")

	// Alice commits a pure-Alice file AND adds AliceHelper in svc/issue.go.
	testutil.Write(t, filepath.Join(f.repoPath, "svc", "alice.go"), "package svc\n\nfunc AliceOnly() int { return 1 }\n")
	testutil.Write(t, filepath.Join(f.repoPath, "svc", "issue.go"),
		"package svc\n\nfunc CreateIssue() string {\n\treturn \"old\"\n}\n\nfunc CloseIssue() string {\n\treturn \"cancel\"\n}\n\nfunc AliceHelper() string {\n\treturn \"alice\"\n}\n")
	gitCommitAs(t, f.repoPath, "Alice", "alice@example.com", "Alice", "alice@example.com", "alice commits")

	// Me adds MyHandler in svc/issue.go (uncommitted working tree).
	testutil.Write(t, filepath.Join(f.repoPath, "svc", "issue.go"),
		"package svc\n\nfunc CreateIssue() string {\n\treturn \"old\"\n}\n\nfunc CloseIssue() string {\n\treturn \"cancel\"\n}\n\nfunc AliceHelper() string {\n\treturn \"alice\"\n}\n\nfunc MyHandler() string {\n\treturn \"mine\"\n}\n")

	// 1. --all-symbols on pure-Alice file is rejected under default only_my_commits=true.
	if _, _, code := cli(t, f.root, "bind", "rb-a", "--repo", "api", "--file", "svc/alice.go", "--all-symbols", "--why", "test"); code == 0 {
		t.Fatal("expected --all-symbols on pure-colleague file to fail under only_my_commits=true")
	}

	// 2. --all-symbols on mixed file binds ONLY MyHandler, skipping AliceHelper.
	mustCLI(t, f.root, "bind", "rb-a", "--repo", "api", "--file", "svc/issue.go", "--all-symbols", "--why", "my logic")
	bindings, err := f.store.LoadBindings()
	if err != nil {
		t.Fatal(err)
	}
	var syms []string
	for _, b := range bindings.BindingsForNode("rb-a") {
		syms = append(syms, b.Symbol)
	}
	if len(syms) != 1 || syms[0] != "MyHandler" {
		t.Fatalf("expected --all-symbols to bind only [MyHandler], got %v", syms)
	}

	// 3. Explicit --symbol still permits adopting a colleague's symbol intentionally.
	mustCLI(t, f.root, "bind", "rb-a", "--repo", "api", "--file", "svc/alice.go", "--symbol", "AliceOnly", "--why", "adopted")
}

func TestDispatchRecommendsOutBrief(t *testing.T) {
	f := setupCLI(t)
	payload := jsonMap(t, mustCLI(t, f.root, "dispatch", "--json"))
	items, _ := payload["items"].([]interface{})
	if len(items) == 0 {
		t.Fatalf("expected dispatch items, got %v", payload)
	}
	first := items[0].(map[string]interface{})
	cmdStr, _ := first["command"].(string)
	if !strings.Contains(cmdStr, "reqboard claim ") || !strings.Contains(cmdStr, "--out /tmp/rb-") {
		t.Fatalf("expected dispatch claim command to include --out, got %q", cmdStr)
	}
}
