package cmd

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"reqboard/internal/model"
	"reqboard/internal/testutil"
)

func cliStdin(t *testing.T, root, stdin string, args ...string) (string, string, int) {
	t.Helper()
	old := os.Stdin
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.WriteString(stdin); err != nil {
		t.Fatal(err)
	}
	_ = w.Close()
	os.Stdin = r
	defer func() {
		os.Stdin = old
		_ = r.Close()
	}()
	return cli(t, root, args...)
}

func bindingsSnapshot(t *testing.T, f *fixture) string {
	t.Helper()
	raw, err := f.store.ReadFile("bindings.json")
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func dagSnapshot(t *testing.T, f *fixture) string {
	t.Helper()
	raw, err := f.store.ReadFile("dag.json")
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func bindingIDs(t *testing.T, f *fixture) []string {
	t.Helper()
	bindings, err := f.store.LoadBindings()
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, b := range bindings.Bindings {
		ids = append(ids, b.ID)
	}
	return ids
}

func TestUnbindMultiIDIsAtomic(t *testing.T) {
	f := setupCLI(t)
	mustCLI(t, f.root, "bind", "rb-a", "--repo", "api", "--file", "svc/issue.go", "--symbol", "CreateIssue,CloseIssue", "--why", "多符号批量")

	ids := bindingIDs(t, f)
	if len(ids) != 2 {
		t.Fatalf("expected 2 bindings, got %v", ids)
	}

	// One missing id must reject the whole call without partial deletion.
	_, errOut, code := cli(t, f.root, "unbind", ids[0], "bd-ghost")
	if code == 0 || !strings.Contains(errOut, "bd-ghost") {
		t.Fatalf("missing id not rejected atomically: code=%d err=%s", code, errOut)
	}
	if got := bindingIDs(t, f); len(got) != 2 {
		t.Fatalf("partial deletion after rejected unbind: %v", got)
	}

	// Comma-separated multi-id removal in one write.
	out := mustCLI(t, f.root, "unbind", ids[0]+","+ids[1], "--json")
	m := jsonMap(t, out)
	if int(m["removed"].(float64)) != 2 {
		t.Fatalf("removed = %v, want 2", m["removed"])
	}
	if got := bindingIDs(t, f); len(got) != 0 {
		t.Fatalf("bindings remain after batch unbind: %v", got)
	}
}

func TestUnbindBrokenOnlyCleansBrokenBindings(t *testing.T) {
	f := setupCLI(t)
	// A normal, healthy binding that must survive.
	mustCLI(t, f.root, "bind", "rb-a", "--repo", "api", "--file", "svc/issue.go", "--symbol", "CreateIssue", "--why", "有效绑定")

	// A deprecated node still carrying a binding is a To-Delete residue, not a
	// broken binding; it must survive --broken.
	dag, err := f.store.LoadDAG()
	if err != nil {
		t.Fatal(err)
	}
	dag.Nodes = append(dag.Nodes, &model.Node{
		ID: "rb-dep", Title: "已废弃节点", Scope: model.ScopeMine, Status: model.StatusDeprecated,
		PRDRefs: []string{"p:3-2"}, SelfMocks: []model.SelfMock{}, ReviewNotes: []model.ReviewNote{},
	})
	if err := f.store.SaveDAG(dag); err != nil {
		t.Fatal(err)
	}

	bindings, err := f.store.LoadBindings()
	if err != nil {
		t.Fatal(err)
	}
	bindings.Bindings = append(bindings.Bindings,
		model.Binding{ID: "bd-dep", NodeID: "rb-dep", Repo: "api", File: "svc/issue.go", Symbol: "CloseIssue", Role: model.RoleImpl, Why: "残骸"},
		model.Binding{ID: "bd-broken-a", NodeID: "rb-a", Repo: "api", File: "svc/issue.go", Symbol: "GoneSymbolA", Role: model.RoleImpl, Why: "死绑定A"},
		model.Binding{ID: "bd-broken-b", NodeID: "rb-b", Repo: "api", File: "svc/issue.go", Symbol: "GoneSymbolB", Role: model.RoleImpl, Why: "死绑定B"},
	)
	if err := f.store.SaveBindings(bindings); err != nil {
		t.Fatal(err)
	}

	// Make the deprecated node's binding a real To-Delete diff.
	testutil.Write(t, filepath.Join(f.repoPath, "svc/issue.go"),
		"package svc\n\nfunc CreateIssue() string {\n\treturn \"old\"\n}\n\nfunc CloseIssue() string {\n\treturn \"cancel-v2\"\n}\n")
	checkBeforeOut, _, _ := cli(t, f.root, "check", "--all", "--json")
	checkBefore := jsonMap(t, checkBeforeOut)["buckets"].(map[string]interface{})
	if len(checkBefore["to_delete"].([]interface{})) == 0 {
		t.Fatalf("expected To-Delete residue before cleanup: %v", checkBefore["to_delete"])
	}

	// Scoped cleanup only touches rb-a's broken binding.
	out := mustCLI(t, f.root, "unbind", "--broken", "--node", "rb-a", "--json")
	if int(jsonMap(t, out)["removed"].(float64)) != 1 {
		t.Fatalf("scoped broken removal = %v", out)
	}
	bindings, _ = f.store.LoadBindings()
	have := map[string]bool{}
	for _, b := range bindings.Bindings {
		have[b.ID] = true
	}
	if !have["bd-dep"] {
		t.Fatal("To-Delete residue binding was wrongly removed")
	}
	if !have["bd-broken-b"] {
		t.Fatal("other node's broken binding should survive scoped cleanup")
	}
	if have["bd-broken-a"] {
		t.Fatal("scoped broken binding not removed")
	}
	healthy := false
	for _, b := range bindings.Bindings {
		if b.NodeID == "rb-a" && b.Symbol == "CreateIssue" {
			healthy = true
		}
	}
	if !healthy {
		t.Fatal("healthy binding was wrongly removed")
	}

	// Full cleanup removes the remaining broken binding, keeps residue + healthy.
	out = mustCLI(t, f.root, "unbind", "--broken", "--json")
	if int(jsonMap(t, out)["removed"].(float64)) != 1 {
		t.Fatalf("full broken removal = %v", out)
	}
	bindings, _ = f.store.LoadBindings()
	have = map[string]bool{}
	for _, b := range bindings.Bindings {
		have[b.ID] = true
	}
	if have["bd-broken-b"] || !have["bd-dep"] {
		t.Fatalf("unexpected bindings after full cleanup: %+v", bindings.Bindings)
	}
	checkAfterOut, _, _ := cli(t, f.root, "check", "--all", "--json")
	checkAfter := jsonMap(t, checkAfterOut)["buckets"].(map[string]interface{})
	if len(checkAfter["to_delete"].([]interface{})) == 0 {
		t.Fatalf("To-Delete residue should survive broken cleanup: %v", checkAfter["to_delete"])
	}

	// Idempotent when nothing is broken.
	text := mustCLI(t, f.root, "unbind", "--broken")
	if !strings.Contains(text, "无失效绑定") {
		t.Fatalf("idempotent output missing 无失效绑定:\n%s", text)
	}
}

func TestBindMultipleFilesWithAllSymbols(t *testing.T) {
	f := setupCLI(t)
	testutil.Write(t, filepath.Join(f.repoPath, "svc/a.go"), "package svc\n\nfunc Alpha() string { return \"a\" }\n")
	testutil.Write(t, filepath.Join(f.repoPath, "svc/b.go"), "package svc\n\nfunc Beta() string { return \"b\" }\n")

	// Multi-file + explicit symbol is rejected with the batch guidance.
	_, errOut, code := cli(t, f.root, "bind", "rb-a", "--repo", "api",
		"--file", "svc/a.go", "--file", "svc/b.go", "--symbol", "Alpha", "--why", "x")
	if code == 0 || !strings.Contains(errOut, "多文件绑定仅支持") {
		t.Fatalf("multi-file with symbol not rejected: code=%d err=%s", code, errOut)
	}

	out := mustCLI(t, f.root, "bind", "rb-a", "--repo", "api",
		"--file", "svc/a.go,svc/b.go", "--all-symbols", "--why", "多文件绑定")
	if !strings.Contains(out, "文件级批量挂载：新增 2 条") {
		t.Fatalf("unexpected multi-file bind output:\n%s", out)
	}
	bindings, err := f.store.LoadBindings()
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, b := range bindings.BindingsForNode("rb-a") {
		got[b.File] = b.Symbol
	}
	if got["svc/a.go"] != "Alpha" || got["svc/b.go"] != "Beta" {
		t.Fatalf("multi-file bindings = %+v", got)
	}

	// One undo rolls back the whole multi-file bind.
	mustCLI(t, f.root, "undo")
	bindings, _ = f.store.LoadBindings()
	if len(bindings.BindingsForNode("rb-a")) != 0 {
		t.Fatalf("undo left bindings: %+v", bindings.Bindings)
	}
}

func TestBindBatchCrossNodeAtomicAndUndo(t *testing.T) {
	f := setupCLI(t)
	mustCLI(t, f.root, "bind", "rb-a", "--repo", "api", "--file", "svc/issue.go", "--symbol", "CreateIssue", "--why", "待显式解绑")

	bindings, err := f.store.LoadBindings()
	if err != nil {
		t.Fatal(err)
	}
	var explicitID string
	for _, b := range bindings.Bindings {
		explicitID = b.ID
	}
	bindings.Bindings = append(bindings.Bindings,
		model.Binding{ID: "bd-broken-a", NodeID: "rb-a", Repo: "api", File: "svc/issue.go", Symbol: "GoneSymbolA", Role: model.RoleImpl, Why: "死绑定A"},
		model.Binding{ID: "bd-broken-b", NodeID: "rb-b", Repo: "api", File: "svc/issue.go", Symbol: "GoneSymbolB", Role: model.RoleImpl, Why: "死绑定B"},
	)
	if err := f.store.SaveBindings(bindings); err != nil {
		t.Fatal(err)
	}
	testutil.Write(t, filepath.Join(f.repoPath, "svc/a.go"), "package svc\n\nfunc Alpha() string { return \"a\" }\n")
	testutil.Write(t, filepath.Join(f.repoPath, "svc/b.go"), "package svc\n\nfunc Beta() string { return \"b\" }\n")

	bindingsBefore := bindingsSnapshot(t, f)
	dagBefore := dagSnapshot(t, f)

	spec := `{"unbind_broken":true,"unbind":["` + explicitID + `"],"bind":[
 {"node_id":"rb-a","repo":"api","files":["svc/a.go","svc/b.go"],"all_symbols":true,"why":"PRD 1 提单"},
 {"node_id":"rb-b","repo":"api","file":"svc/issue.go","symbols":["CloseIssue"],"why":"PRD 3 查询"}
]}`
	out, errOut, code := cliStdin(t, f.root, spec, "bind", "--batch", "-", "--json")
	if code != 0 {
		t.Fatalf("batch bind failed (%d): %s %s", code, out, errOut)
	}
	m := jsonMap(t, out)
	if int(m["unbound_broken"].(float64)) != 2 || int(m["unbound"].(float64)) != 1 {
		t.Fatalf("unexpected batch counters: %v", m)
	}
	if int(m["created"].(float64)) != 3 {
		t.Fatalf("created = %v, want 3", m["created"])
	}

	bindings, _ = f.store.LoadBindings()
	byID := map[string]model.Binding{}
	nodeSyms := map[string]map[string]bool{}
	for _, b := range bindings.Bindings {
		byID[b.ID] = b
		if nodeSyms[b.NodeID] == nil {
			nodeSyms[b.NodeID] = map[string]bool{}
		}
		nodeSyms[b.NodeID][b.File+"::"+b.Symbol] = true
	}
	if byID["bd-broken-a"].ID != "" || byID["bd-broken-b"].ID != "" || byID[explicitID].ID != "" {
		t.Fatalf("batch did not remove expected bindings: %+v", bindings.Bindings)
	}
	if !nodeSyms["rb-a"]["svc/a.go::Alpha"] || !nodeSyms["rb-a"]["svc/b.go::Beta"] {
		t.Fatalf("rb-a batch bindings = %+v", nodeSyms["rb-a"])
	}
	if !nodeSyms["rb-b"]["svc/issue.go::CloseIssue"] {
		t.Fatalf("rb-b batch bindings = %+v", nodeSyms["rb-b"])
	}
	dag, _ := f.store.LoadDAG()
	if dag.Node("rb-a").Status != model.StatusInProgress || dag.Node("rb-b").Status != model.StatusInProgress {
		t.Fatalf("batch did not move both nodes to in_progress: %s/%s", dag.Node("rb-a").Status, dag.Node("rb-b").Status)
	}

	// A single undo restores the entire batch (bindings + dag).
	mustCLI(t, f.root, "undo")
	if got := bindingsSnapshot(t, f); got != bindingsBefore {
		t.Fatalf("undo did not restore bindings.json\nwant:\n%s\ngot:\n%s", bindingsBefore, got)
	}
	if got := dagSnapshot(t, f); got != dagBefore {
		t.Fatalf("undo did not restore dag.json\nwant:\n%s\ngot:\n%s", dagBefore, got)
	}
}

func TestBindBatchAtomicRejectionLeavesStateUntouched(t *testing.T) {
	f := setupCLI(t)
	bindingsBefore := bindingsSnapshot(t, f)
	dagBefore := dagSnapshot(t, f)

	cases := []struct {
		name string
		spec string
		want string
	}{
		{
			name: "empty why",
			spec: `{"bind":[
 {"node_id":"rb-a","repo":"api","file":"svc/issue.go","symbols":["CreateIssue"],"why":"ok"},
 {"node_id":"rb-b","repo":"api","file":"svc/issue.go","symbols":["CloseIssue"],"why":""}]}`,
			want: "--why",
		},
		{
			name: "out of scope",
			spec: `{"bind":[
 {"node_id":"rb-a","repo":"api","file":"svc/issue.go","symbols":["CreateIssue"],"why":"ok"},
 {"node_id":"rb-c","repo":"api","file":"svc/issue.go","symbols":["CreateIssue"],"why":"红线"}]}`,
			want: "out_of_scope",
		},
		{
			name: "missing symbol",
			spec: `{"bind":[
 {"node_id":"rb-a","repo":"api","file":"svc/issue.go","symbols":["CreateIssue"],"why":"ok"},
 {"node_id":"rb-b","repo":"api","file":"svc/issue.go","symbols":["NoSuchSymbol"],"why":"bad"}]}`,
			want: "NoSuchSymbol",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, errOut, code := cliStdin(t, f.root, tc.spec, "bind", "--batch", "-")
			if code == 0 || !strings.Contains(errOut, tc.want) {
				t.Fatalf("batch not rejected (code=%d, want %q): %s", code, tc.want, errOut)
			}
			if got := bindingsSnapshot(t, f); got != bindingsBefore {
				t.Fatalf("bindings.json mutated by rejected batch:\n%s", got)
			}
			if got := dagSnapshot(t, f); got != dagBefore {
				t.Fatalf("dag.json mutated by rejected batch:\n%s", got)
			}
		})
	}
}
