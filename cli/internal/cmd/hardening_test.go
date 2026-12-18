package cmd

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"reqboard/internal/model"
	"reqboard/internal/testutil"
)

func TestNodeUpdateBlocksDoneBypassPaths(t *testing.T) {
	// mine -> prerequisite scope + done in one update must be rejected.
	for _, scope := range []string{model.ScopeExternal, model.ScopeCollaborator, model.ScopeTodo} {
		f := setupCLI(t)
		_, errOut, code := cli(t, f.root, "node", "update", "rb-a", "--scope", scope, "--status", "done")
		if code == 0 {
			t.Fatalf("mine->%s + done must be rejected", scope)
		}
		if !strings.Contains(errOut, "reqboard done") && !strings.Contains(errOut, "前置") {
			t.Fatalf("scope=%s unexpected error: %s", scope, errOut)
		}
		dag, _ := f.store.LoadDAG()
		if n := dag.Node("rb-a"); n.Scope != model.ScopeMine || n.Status == model.StatusDone {
			t.Fatalf("rejected update mutated node: %+v", n)
		}
	}

	// Non-prerequisite mine node cannot be marked done directly.
	f := setupCLI(t)
	if _, errOut, code := cli(t, f.root, "node", "update", "rb-a", "--status", "done"); code == 0 || !strings.Contains(errOut, "reqboard done") {
		t.Fatalf("mine status=done must be rejected: code=%d err=%s", code, errOut)
	}

	// A mine node with execution traces cannot be washed into prerequisite scope.
	traceCases := []struct {
		name    string
		prepare func(t *testing.T, f *fixture)
	}{
		{"bindings", func(t *testing.T, f *fixture) {
			mustCLI(t, f.root, "bind", "rb-a", "--repo", "api", "--file", "svc/issue.go", "--symbol", "CreateIssue", "--role", "impl", "--why", "prd")
		}},
		{"lease", func(t *testing.T, f *fixture) {
			mustCLI(t, f.root, "claim", "rb-a", "--session", "s-lease", "--lease", "api:svc/**")
		}},
		{"status", func(t *testing.T, f *fixture) {
			mustCLI(t, f.root, "node", "update", "rb-a", "--status", "implemented")
		}},
		{"evidence", func(t *testing.T, f *fixture) {
			dag, _ := f.store.LoadDAG()
			dag.Node("rb-a").Evidence.TraceIDs = []string{"trace-1"}
			if err := f.store.SaveDAG(dag); err != nil {
				t.Fatal(err)
			}
		}},
		{"review_notes", func(t *testing.T, f *fixture) {
			dag, _ := f.store.LoadDAG()
			dag.Node("rb-a").ReviewNotes = []model.ReviewNote{{ID: "rv-1", Status: "open", Comment: "pending"}}
			if err := f.store.SaveDAG(dag); err != nil {
				t.Fatal(err)
			}
		}},
	}
	for _, tc := range traceCases {
		t.Run("wash-"+tc.name, func(t *testing.T) {
			f := setupCLI(t)
			tc.prepare(t, f)
			_, errOut, code := cli(t, f.root, "node", "update", "rb-a", "--scope", "external")
			if code == 0 || !strings.Contains(errOut, "洗白") {
				t.Fatalf("mine->external with %s trace must be rejected: code=%d err=%s", tc.name, code, errOut)
			}
			dag, _ := f.store.LoadDAG()
			if dag.Node("rb-a").Scope != model.ScopeMine {
				t.Fatalf("rejected scope wash mutated node: %+v", dag.Node("rb-a"))
			}
		})
	}
}

func TestPlanImportRejectsMineDone(t *testing.T) {
	f := setupCLI(t)
	planPath := filepath.Join(f.root, "mine_done.json")
	testutil.Write(t, planPath, `{"nodes":[{"id":"rb-mine-done","title":"直接 done","scope":"mine","status":"done","prd_refs":["p:1-2"]}]}`)
	_, errOut, code := cli(t, f.root, "plan", "import", planPath)
	if code == 0 || !strings.Contains(errOut, "reqboard done") {
		t.Fatalf("plan import mine done must be rejected: code=%d err=%s", code, errOut)
	}
	dag, _ := f.store.LoadDAG()
	if dag.Node("rb-mine-done") != nil {
		t.Fatal("rejected plan import mutated DAG")
	}

	// Plan import must not launder an existing mine node with bindings into a
	// prerequisite scope either.
	fBind := setupCLI(t)
	mustCLI(t, fBind.root, "bind", "rb-a", "--repo", "api", "--file", "svc/issue.go", "--symbol", "CreateIssue", "--role", "impl", "--why", "prd")
	washPlan := filepath.Join(fBind.root, "wash.json")
	testutil.Write(t, washPlan, `{"nodes":[{"id":"rb-a","title":"基础提单","scope":"external"}]}`)
	if _, errOut, code := cli(t, fBind.root, "plan", "import", washPlan); code == 0 || !strings.Contains(errOut, "execution traces") {
		t.Fatalf("plan import mine scope wash with bindings must be rejected: code=%d err=%s", code, errOut)
	}
	dagBind, _ := fBind.store.LoadDAG()
	if dagBind.Node("rb-a").Scope != model.ScopeMine {
		t.Fatalf("rejected plan import wash mutated scope: %+v", dagBind.Node("rb-a"))
	}

	// Prerequisite nodes may still be imported as done.
	extPlan := filepath.Join(f.root, "ext_done.json")
	testutil.Write(t, extPlan, `{"nodes":[{"id":"rb-ext-done","title":"外部已就绪","scope":"external","status":"done"}]}`)
	mustCLI(t, f.root, "plan", "import", extPlan)
	dag, _ = f.store.LoadDAG()
	if n := dag.Node("rb-ext-done"); n == nil || n.Status != model.StatusDone {
		t.Fatalf("prerequisite done import should be allowed, got %+v", n)
	}
}

func TestPlanPatchNodeUpdateGuards(t *testing.T) {
	// scope + done in one plan patch must be rejected atomically.
	f := setupCLI(t)
	spec := `{"node_update":[{"id":"rb-a","scope":"external","status":"done"}]}`
	_, errOut, code := cliStdin(t, f.root, spec, "plan", "patch", "-")
	if code == 0 || (!strings.Contains(errOut, "reqboard done") && !strings.Contains(errOut, "前置")) {
		t.Fatalf("plan patch scope+done must be rejected: code=%d err=%s", code, errOut)
	}
	dag, _ := f.store.LoadDAG()
	if n := dag.Node("rb-a"); n.Scope != model.ScopeMine || n.Status == model.StatusDone {
		t.Fatalf("rejected plan patch mutated node: %+v", n)
	}

	// Existing binding / execution trace must block scope washing via plan patch too.
	f2 := setupCLI(t)
	mustCLI(t, f2.root, "bind", "rb-a", "--repo", "api", "--file", "svc/issue.go", "--symbol", "CreateIssue", "--role", "impl", "--why", "prd")
	_, errOut, code = cliStdin(t, f2.root, `{"node_update":[{"id":"rb-a","scope":"external"}]}`, "plan", "patch", "-")
	if code == 0 || !strings.Contains(errOut, "洗白") {
		t.Fatalf("plan patch wash with bindings must be rejected: code=%d err=%s", code, errOut)
	}
	dag, _ = f2.store.LoadDAG()
	if dag.Node("rb-a").Scope != model.ScopeMine {
		t.Fatalf("rejected plan patch scope wash mutated node: %+v", dag.Node("rb-a"))
	}
}

func TestHoldBlocksDoneSettleAndPrerequisiteUpdate(t *testing.T) {
	f := setupCLI(t)
	mustCLI(t, f.root, "node", "update", "rb-a", "--hold", "true")

	if _, errOut, code := cli(t, f.root, "done", "rb-a"); code == 0 || !strings.Contains(errOut, "hold") {
		t.Fatalf("done on held node must be blocked: code=%d err=%s", code, errOut)
	}
	if _, errOut, code := cliStdin(t, f.root, `{"complete":[{"node_id":"rb-a"}]}`, "settle", "--batch", "-"); code == 0 || !strings.Contains(errOut, "hold") {
		t.Fatalf("settle complete on held node must be blocked: code=%d err=%s", code, errOut)
	}
	if _, errOut, code := cliStdin(t, f.root, `{"review":[{"node_id":"rb-a","pass":true,"auto_done":true}]}`, "settle", "--batch", "-"); code == 0 || !strings.Contains(errOut, "hold") {
		t.Fatalf("settle review auto_done on held node must be blocked: code=%d err=%s", code, errOut)
	}
	dag, _ := f.store.LoadDAG()
	if dag.Node("rb-a").Status == model.StatusDone {
		t.Fatalf("held node must not reach done: %+v", dag.Node("rb-a"))
	}
	// done --force remains the explicit escape hatch.
	mustCLI(t, f.root, "done", "rb-a", "--force")
	dag, _ = f.store.LoadDAG()
	if dag.Node("rb-a").Status != model.StatusDone {
		t.Fatalf("done --force should bypass hold: %+v", dag.Node("rb-a"))
	}

	// Prerequisite node update / plan patch status=done also respects hold.
	f2 := setupCLI(t)
	out := mustCLI(t, f2.root, "node", "add", "--title", "外部依赖", "--scope", "external", "--prd-ref", "p:3-2", "--json")
	extID := jsonMap(t, out)["node"].(map[string]interface{})["id"].(string)
	mustCLI(t, f2.root, "node", "update", extID, "--hold", "true")
	if _, errOut, code := cli(t, f2.root, "node", "update", extID, "--status", "done"); code == 0 || !strings.Contains(errOut, "hold") {
		t.Fatalf("prerequisite node update status=done on hold must be blocked: code=%d err=%s", code, errOut)
	}
	spec := fmt.Sprintf(`{"node_update":[{"id":%q,"status":"done"}]}`, extID)
	if _, errOut, code := cliStdin(t, f2.root, spec, "plan", "patch", "-"); code == 0 || !strings.Contains(errOut, "hold") {
		t.Fatalf("plan patch prerequisite status=done on hold must be blocked: code=%d err=%s", code, errOut)
	}
	dag2, _ := f2.store.LoadDAG()
	if dag2.Node(extID).Status == model.StatusDone {
		t.Fatalf("held prerequisite must not reach done: %+v", dag2.Node(extID))
	}
	mustCLI(t, f2.root, "node", "update", extID, "--hold", "false", "--status", "done")
	dag2, _ = f2.store.LoadDAG()
	if dag2.Node(extID).Status != model.StatusDone {
		t.Fatalf("clearing hold and marking prerequisite done should succeed: %+v", dag2.Node(extID))
	}
}

func TestDoneBlocksOwnLeaseOutOfScopeOrphan(t *testing.T) {
	f := setupCLI(t)
	mustCLI(t, f.root, "claim", "rb-a", "--session", "s-solo-lease", "--lease", "api:svc/**")
	raw, err := os.ReadFile(filepath.Join(f.repoPath, "svc/issue.go"))
	if err != nil {
		t.Fatal(err)
	}
	testutil.Write(t, filepath.Join(f.repoPath, "svc/issue.go"),
		strings.Replace(string(raw), "return \"old\"", "return \"new\"", 1))
	testutil.Write(t, filepath.Join(f.repoPath, "pkg/sneaky.go"),
		"package pkg\n\nfunc SneakyLeaseEscape() {}\n")
	mustCLI(t, f.root, "bind", "rb-a", "--repo", "api", "--file", "svc/issue.go", "--symbol", "CreateIssue", "--role", "impl", "--why", "prd")

	_, errOut, code := cli(t, f.root, "done", "rb-a")
	if code == 0 || !strings.Contains(errOut, "orphan_diff") || !strings.Contains(errOut, "SneakyLeaseEscape") {
		t.Fatalf("solo explicit-lease out-of-scope edit must block done: code=%d err=%s", code, errOut)
	}
}

func TestMultiWorkerLeaseFileStaysLeased(t *testing.T) {
	f := setupCLI(t)
	mustCLI(t, f.root, "claim", "rb-a", "--session", "s-a", "--lease", "api:svc/**")
	mustCLI(t, f.root, "claim", "rb-b", "--session", "s-b", "--lease", "api:pkg/**")
	raw, err := os.ReadFile(filepath.Join(f.repoPath, "svc/issue.go"))
	if err != nil {
		t.Fatal(err)
	}
	testutil.Write(t, filepath.Join(f.repoPath, "svc/issue.go"),
		strings.Replace(string(raw), "return \"old\"", "return \"new\"", 1))
	testutil.Write(t, filepath.Join(f.repoPath, "pkg/teammate.go"),
		"package pkg\n\nfunc TeammateLeaseWork() {}\n")
	mustCLI(t, f.root, "bind", "rb-a", "--repo", "api", "--file", "svc/issue.go", "--symbol", "CreateIssue", "--role", "impl", "--why", "prd")

	out := jsonMap(t, mustCLI(t, f.root, "check", "--node", "rb-a", "--json"))
	leased := out["buckets"].(map[string]interface{})["leased"].([]interface{})
	found := false
	for _, raw := range leased {
		m := raw.(map[string]interface{})
		if m["file"] == "pkg/teammate.go" {
			found = true
		}
	}
	if !found {
		t.Fatalf("other worker lease file should remain in leased bucket: %+v", leased)
	}
	mustCLI(t, f.root, "done", "rb-a")
}

func TestSoloOwnLeasePartialForbiddenFallback(t *testing.T) {
	f := setupCLI(t)
	mustCLI(t, f.root, "claim", "rb-a", "--session", "s-solo", "--lease", "api:svc/**")
	mustCLI(t, f.root, "constraint", "add", "--rule", "禁止修改 legacy 目录", "--avoid", "绕过旧链路",
		"--node", "rb-a", "--forbid", "api:legacy/**", "--actor", "human")
	testutil.Write(t, filepath.Join(f.repoPath, "legacy/bad.go"), "package legacy\n\nfunc Bad() {}\n")

	out, _, code := cli(t, f.root, "check", "--node", "rb-a", "--json")
	if code == 0 {
		t.Fatalf("partial forbidden path must be reported for solo node with own lease: %s", out)
	}
	m := jsonMap(t, out)
	forb := m["buckets"].(map[string]interface{})["forbidden"].([]interface{})
	if len(forb) == 0 {
		t.Fatalf("expected forbidden hit in solo own-lease fallback: %+v", m["buckets"])
	}
}

func TestEmptyQuoteLegacyDecisionDoesNotSatisfySourceGate(t *testing.T) {
	f := setupCLI(t)
	mustCLI(t, f.root, "node", "add", "--id", "rb-legacy-decision", "--title", "空壳拍板", "--scope", "mine")
	dag, _ := f.store.LoadDAG()
	n := dag.Node("rb-legacy-decision")
	n.Refs = []model.ExternalRef{{ID: "rf-01", Kind: model.RefDecision, Title: "旧空壳拍板", AddedAt: model.Now()}}
	if err := f.store.SaveDAG(dag); err != nil {
		t.Fatal(err)
	}
	if _, errOut, code := cli(t, f.root, "done", "rb-legacy-decision"); code == 0 || !strings.Contains(errOut, "missing_source_basis") {
		t.Fatalf("legacy empty-quote decision must not satisfy source gate: code=%d err=%s", code, errOut)
	}
	st := jsonMap(t, mustCLI(t, f.root, "status", "--json"))
	found := false
	for _, raw := range st["dag_warnings"].([]interface{}) {
		m := raw.(map[string]interface{})
		if m["code"] == "unanchored_mine_node" && m["node_id"] == "rb-legacy-decision" {
			found = true
		}
	}
	if !found {
		t.Fatalf("empty-quote decision should trigger unanchored_mine_node warning: %v", st["dag_warnings"])
	}
}
