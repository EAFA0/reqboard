package cmd

import (
	"fmt"
	"strings"
	"testing"

	"reqboard/internal/model"
)

// TestPlanPatchTransactionalBatch covers one stdin JSON that mixes every
// supported operation, then proves a single undo restores the whole batch.
func TestPlanPatchTransactionalBatch(t *testing.T) {
	f := setupCLI(t)
	mustCLI(t, f.root, "node", "review", "rb-a", "--request-changes",
		"--target", "api:svc/issue.go::CreateIssue", "--note", "第一条待修复")
	mustCLI(t, f.root, "node", "review", "rb-a", "--request-changes",
		"--target", "api:svc/issue.go::CloseIssue", "--note", "第二条待修复")

	dag, err := f.store.LoadDAG()
	if err != nil {
		t.Fatal(err)
	}
	ids := reviewNoteIDs(dag.Node("rb-a").ReviewNotes)
	if len(ids) != 2 {
		t.Fatalf("expected 2 review notes, got %v", ids)
	}
	dagBefore := dagSnapshot(t, f)

	spec := fmt.Sprintf(`{
 "node_add":[
  {"id":"rb-new","title":"新增校验节点","description":"校验标题与所属项目","scope":"mine","prd_refs":["@p:1-2"],"tags":["core"],"blocks":["rb-b"]}
 ],
 "node_update":[
  {"id":"rb-a","title":"基础提单（更新）","stale":false,"stale_reason":"","hold":false,"add_prd_refs":["p:2-2"],"add_tags":["v2"]}
 ],
 "edge_add":[
  {"from":"rb-a","to":"rb-new","kind":"hard","note":""}
 ],
 "ref_add":[
  {"node_id":"rb-a","kind":"url","title":"接口约定","url":"https://example.com/spec","quote":"见第 3 节"}
 ],
 "review_resolve":[{"node_id":"rb-a","ids":["%s"]}],
 "review_move":[{"from":"rb-a","to":"rb-b","ids":["%s"]}],
 "prd_ignore":["@p:1-1"],
 "prd_unignore":["@p:1-2"]
}`, ids[0], ids[1])

	out, errOut, code := cliStdin(t, f.root, spec, "plan", "patch", "-", "--actor", "human", "--json")
	if code != 0 {
		t.Fatalf("plan patch failed (%d): %s %s", code, out, errOut)
	}
	counts := jsonMap(t, out)["counts"].(map[string]interface{})
	for key, want := range map[string]int{
		"node_add": 1, "node_update": 1, "block_edges": 1, "edge_add": 1,
		"ref_add": 1, "review_resolve": 1, "review_move": 1,
		"prd_ignore": 1, "prd_unignore": 1,
	} {
		if got := int(counts[key].(float64)); got != want {
			t.Fatalf("counts[%s] = %d, want %d (%v)", key, got, want, counts)
		}
	}

	dag, err = f.store.LoadDAG()
	if err != nil {
		t.Fatal(err)
	}
	added := dag.Node("rb-new")
	if added == nil {
		t.Fatal("rb-new not created")
	}
	if len(added.PRDRefs) != 1 || added.PRDRefs[0] != "p:1-2" {
		t.Fatalf("node_add prd_refs not normalized: %v", added.PRDRefs)
	}
	if !dagHasEdge(dag, "rb-new", "rb-b") || !dagHasEdge(dag, "rb-a", "rb-new") {
		t.Fatalf("expected block edge and explicit edge, got %+v", dag.Edges)
	}
	a := dag.Node("rb-a")
	if a.Title != "基础提单（更新）" {
		t.Fatalf("node_update title = %q", a.Title)
	}
	if !containsString(a.PRDRefs, "p:2-2") || !containsString(a.Tags, "v2") {
		t.Fatalf("incremental refs/tags not applied: %+v %+v", a.PRDRefs, a.Tags)
	}
	if len(a.Refs) != 1 || a.Refs[0].Kind != model.RefURL || a.Refs[0].URL != "https://example.com/spec" {
		t.Fatalf("ref_add not applied: %+v", a.Refs)
	}
	if got := a.ReviewNotes; len(got) != 1 || got[0].ID != ids[0] || got[0].Status != "resolved" {
		t.Fatalf("review_resolve not applied: %+v", got)
	}
	b := dag.Node("rb-b")
	if len(b.ReviewNotes) != 1 || b.ReviewNotes[0].Comment != "第二条待修复" {
		t.Fatalf("review_move not applied: %+v", b.ReviewNotes)
	}
	if !containsString(dag.IgnoredPRDRefs, "p:1-1") || containsString(dag.IgnoredPRDRefs, "p:1-2") {
		t.Fatalf("prd ignore/unignore not applied: %v", dag.IgnoredPRDRefs)
	}

	// Exactly one undo must roll back the entire batch.
	mustCLI(t, f.root, "undo")
	if got := dagSnapshot(t, f); got != dagBefore {
		t.Fatalf("single undo did not restore dag.json\nwant:\n%s\ngot:\n%s", dagBefore, got)
	}
}

func TestPlanPatchAtomicRejectionLeavesStateUntouched(t *testing.T) {
	f := setupCLI(t)

	cases := []struct {
		name string
		spec string
		want string
	}{
		{
			name: "cycle in batch",
			spec: `{"node_add":[{"id":"rb-x","title":"新节点","scope":"mine","prd_refs":["p:1-2"]}],"edge_add":[{"from":"rb-b","to":"rb-a","kind":"hard"}]}`,
			want: "DAG",
		},
		{
			name: "unknown node in ref_add",
			spec: `{"ref_add":[{"node_id":"rb-ghost","kind":"url","title":"坏节点"}]}`,
			want: "node not found",
		},
		{
			name: "unknown review note",
			spec: `{"review_resolve":[{"node_id":"rb-a","ids":["rv-99"]}]}`,
			want: "不存在批注",
		},
		{
			name: "constraint without pruning target",
			spec: `{"constraint_add":[{"scope":"global","rule":"纯业务结论"}]}`,
			want: "剪枝目标",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			before := dagSnapshot(t, f)
			_, errOut, code := cliStdin(t, f.root, tc.spec, "plan", "patch", "-")
			if code == 0 || !strings.Contains(errOut, tc.want) {
				t.Fatalf("batch not rejected (code=%d, want %q): %s", code, tc.want, errOut)
			}
			if got := dagSnapshot(t, f); got != before {
				t.Fatalf("dag.json mutated by rejected batch:\n%s", got)
			}
		})
	}
}

// TestPlanPatchAllowsAgentDecisionResolveAndReopen covers the v0.6.0 removal
// of pseudo human actor walls: agents may record decision refs, resolve human
// notes, and reopen a done node through one atomic plan patch.
func TestPlanPatchAllowsAgentDecisionResolveAndReopen(t *testing.T) {
	f := setupCLI(t)
	mustCLI(t, f.root, "node", "review", "rb-a", "--request-changes", "--note", "人类批注", "--actor", "human")
	dag, err := f.store.LoadDAG()
	if err != nil {
		t.Fatal(err)
	}
	humanNote := dag.Node("rb-a").ReviewNotes[len(dag.Node("rb-a").ReviewNotes)-1].ID
	dag.Node("rb-a").Status = model.StatusDone
	if err := f.store.SaveDAG(dag); err != nil {
		t.Fatal(err)
	}

	spec := fmt.Sprintf(`{
		"ref_add":[{"node_id":"rb-a","kind":"decision","title":"Agent 拍板","quote":"确认按当前口径实现"}],
		"review_resolve":[{"node_id":"rb-a","ids":["%s"]}],
		"node_update":[{"id":"rb-a","status":"pending"}]
	}`, humanNote)
	if out, errOut, code := cliStdin(t, f.root, spec, "plan", "patch", "-", "--json"); code != 0 {
		t.Fatalf("agent plan patch should succeed (%d): %s %s", code, out, errOut)
	}
	dag, _ = f.store.LoadDAG()
	a := dag.Node("rb-a")
	if a.Status != model.StatusPending {
		t.Fatalf("agent reopen failed: %+v", a)
	}
	hasDecision := false
	for _, r := range a.Refs {
		if r.Kind == model.RefDecision {
			hasDecision = true
		}
	}
	if !hasDecision {
		t.Fatalf("decision ref not added: %+v", a.Refs)
	}
	for _, r := range a.ReviewNotes {
		if r.ID == humanNote && r.Status != "resolved" {
			t.Fatalf("human note not resolved by agent: %+v", r)
		}
	}
}

func TestNodeShowMultiID(t *testing.T) {
	f := setupCLI(t)

	// Multiple positional ids.
	m := jsonMap(t, mustCLI(t, f.root, "node", "show", "rb-a", "rb-b", "--json"))
	if m["ok"] != true || int(m["count"].(float64)) != 2 {
		t.Fatalf("multi positional = %v", m)
	}
	if nodes := m["nodes"].([]interface{}); len(nodes) != 2 {
		t.Fatalf("nodes = %v", nodes)
	}

	// Comma-separated ids.
	m = jsonMap(t, mustCLI(t, f.root, "node", "show", "rb-a,rb-b", "--json"))
	if int(m["count"].(float64)) != 2 {
		t.Fatalf("comma-separated = %v", m)
	}

	// Duplicates collapse to one unique id, preserving the single-id shape.
	m = jsonMap(t, mustCLI(t, f.root, "node", "show", "rb-a", "rb-a", "--json"))
	if _, ok := m["node"]; !ok {
		t.Fatalf("deduped single id should use single-node payload: %v", m)
	}
	if _, ok := m["count"]; ok {
		t.Fatalf("deduped single id should not emit count: %v", m)
	}

	// Single-id compatibility: unchanged top-level payload.
	single := jsonMap(t, mustCLI(t, f.root, "node", "show", "rb-a", "--json"))
	if _, ok := single["node"]; !ok {
		t.Fatalf("single id payload missing node: %v", single)
	}
	if _, ok := single["count"]; ok {
		t.Fatalf("single id payload should not have count: %v", single)
	}

	// Text mode separates each node clearly.
	text := mustCLI(t, f.root, "node", "show", "rb-a", "rb-b")
	if !strings.Contains(text, "[REQBOARD NODE] rb-a") || !strings.Contains(text, "[REQBOARD NODE] rb-b") {
		t.Fatalf("multi text output missing node headers:\n%s", text)
	}
	if !strings.Contains(text, strings.Repeat("-", 72)) {
		t.Fatalf("multi text output missing separator:\n%s", text)
	}

	// Any missing id fails loudly without partial output.
	_, errOut, code := cli(t, f.root, "node", "show", "rb-a", "rb-ghost")
	if code == 0 || !strings.Contains(errOut, "rb-ghost") {
		t.Fatalf("missing id not rejected: code=%d err=%s", code, errOut)
	}
}

func containsString(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}
