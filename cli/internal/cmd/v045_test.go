package cmd

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"reqboard/internal/model"
	"reqboard/internal/testutil"
)

// writeBulkSymbols creates an untracked production file whose changed symbols
// cover core funcs, const/var chunks and helper funcs, then binds them to node.
func writeBulkSymbols(t *testing.T, f *fixture, nodeID string, funcs, consts, helpers int) {
	t.Helper()
	var sb strings.Builder
	sb.WriteString("package svc\n\n")
	for i := 0; i < funcs; i++ {
		sb.WriteString(fmt.Sprintf("func Core%02d() {}\n", i))
	}
	for i := 0; i < consts; i++ {
		sb.WriteString(fmt.Sprintf("const Const%02d = %d\n", i, i))
	}
	for i := 0; i < consts/3; i++ {
		sb.WriteString(fmt.Sprintf("var Var%02d = %d\n", i, i))
	}
	for i := 0; i < helpers; i++ {
		sb.WriteString(fmt.Sprintf("func Helper%02d() {}\n", i))
	}
	testutil.Write(t, filepath.Join(f.repoPath, "svc", "bulk.go"), sb.String())

	bindings, err := f.store.LoadBindings()
	if err != nil {
		t.Fatal(err)
	}
	existing := map[string]bool{}
	for _, b := range bindings.Bindings {
		existing[b.ID] = true
	}
	add := func(symbol, role string) {
		id := "bd-" + strings.ToLower(symbol)
		if existing[id] {
			return
		}
		existing[id] = true
		bindings.Bindings = append(bindings.Bindings, model.Binding{
			ID:      id,
			NodeID:  nodeID,
			Repo:    "api",
			File:    "svc/bulk.go",
			Symbol:  symbol,
			Role:    role,
			Why:     "oversized 计数口径测试夹具",
			BoundAt: model.Now(),
		})
	}
	for i := 0; i < funcs; i++ {
		add(fmt.Sprintf("Core%02d", i), model.RoleImpl)
	}
	for i := 0; i < consts; i++ {
		add(fmt.Sprintf("Const%02d", i), model.RoleImpl)
	}
	for i := 0; i < consts/3; i++ {
		add(fmt.Sprintf("Var%02d", i), model.RoleImpl)
	}
	for i := 0; i < helpers; i++ {
		add(fmt.Sprintf("Helper%02d", i), model.RoleHelper)
	}
	if err := f.store.SaveBindings(bindings); err != nil {
		t.Fatal(err)
	}
}

func warningsByCode(payload map[string]interface{}, code string) []map[string]interface{} {
	raw, _ := payload["dag_warnings"].([]interface{})
	var out []map[string]interface{}
	for _, item := range raw {
		w, _ := item.(map[string]interface{})
		if w != nil && w["code"] == code {
			out = append(out, w)
		}
	}
	return out
}

// TestLargeBusinessNodeDoesNotTriggerOversizedWarning ensures multi-repo or
// large business features with >20 symbols are not pushed into mechanical
// DAG fragmentation by a symbol-count lint.
func TestLargeBusinessNodeDoesNotTriggerOversizedWarning(t *testing.T) {
	f := setupCLI(t)
	writeBulkSymbols(t, f, "rb-a", 35, 15, 5)

	for _, args := range [][]string{{"status", "--json"}, {"check", "--all", "--json"}} {
		payload := jsonMap(t, mustCLI(t, f.root, args...))
		if hits := warningsByCode(payload, "oversized_node"); len(hits) != 0 {
			t.Fatalf("%v should not emit oversized_node warning: %v", args, hits)
		}
	}
}

func TestDetectUnanchoredMineWarnings(t *testing.T) {
	dag := &model.DAG{
		Nodes: []*model.Node{
			{ID: "bare", Title: "裸代码节点", Scope: model.ScopeMine, Status: model.StatusPending},
			{ID: "with-prd", Title: "有 PRD 锚点", Scope: model.ScopeMine, Status: model.StatusPending, PRDRefs: []string{"p:1-2"}},
			{ID: "with-ref", Title: "有拍板依据", Scope: model.ScopeMine, Status: model.StatusPending, Refs: []model.ExternalRef{{ID: "ref-1", Kind: "decision", Title: "拍板", Quote: "确认按当前口径"}}},
			{ID: "deprecated", Title: "已废弃", Scope: model.ScopeMine, Status: model.StatusDeprecated},
			{ID: "proposed", Title: "待批节点", Scope: model.ScopeMine, Status: model.StatusProposed},
			{ID: "todo", Title: "联调备忘", Scope: model.ScopeTodo, Status: model.StatusPending},
			{ID: "external", Title: "外部依赖", Scope: model.ScopeExternal, Status: model.StatusPending},
		},
	}
	warnings := detectUnanchoredMineWarnings(dag)
	if len(warnings) != 1 || warnings[0].NodeID != "bare" || warnings[0].Code != "unanchored_mine_node" {
		t.Fatalf("unexpected unanchored warnings = %+v", warnings)
	}
	if warnings[0].Severity != "warning" || !strings.Contains(warnings[0].Message, "prd_refs") {
		t.Fatalf("unexpected warning payload = %+v", warnings[0])
	}
}

// TestUnanchoredMineWarningSurfacesInStatusAndCheck covers the CLI wiring so a
// split child that forgot to inherit prd_refs is visible without --json parsing
// of internal helpers.
func TestUnanchoredMineWarningSurfacesInStatusAndCheck(t *testing.T) {
	f := setupCLI(t)
	dag, err := f.store.LoadDAG()
	if err != nil {
		t.Fatal(err)
	}
	dag.Nodes = append(dag.Nodes, &model.Node{
		ID: "rb-bare", Title: "拆分遗漏锚点", Scope: model.ScopeMine, Status: model.StatusPending,
	})
	if err := f.store.SaveDAG(dag); err != nil {
		t.Fatal(err)
	}

	for _, args := range [][]string{{"status", "--json"}, {"check", "--all", "--json"}} {
		payload := jsonMap(t, mustCLI(t, f.root, args...))
		hits := warningsByCode(payload, "unanchored_mine_node")
		if len(hits) != 1 || hits[0]["node_id"] != "rb-bare" {
			t.Fatalf("%v missing unanchored warning: %v", args, hits)
		}
	}

	// Adding a prd_ref clears the soft warning.
	dag.Node("rb-bare").PRDRefs = []string{"p:1-2"}
	if err := f.store.SaveDAG(dag); err != nil {
		t.Fatal(err)
	}
	payload := jsonMap(t, mustCLI(t, f.root, "status", "--json"))
	if hits := warningsByCode(payload, "unanchored_mine_node"); len(hits) != 0 {
		t.Fatalf("anchored node should not warn: %v", hits)
	}
}
