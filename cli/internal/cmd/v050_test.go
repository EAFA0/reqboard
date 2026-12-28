package cmd

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"reqboard/internal/model"
	"reqboard/internal/testutil"
)

func TestActiveMineNodeDoneRequiresValidSourceBasis(t *testing.T) {
	f := setupCLI(t)

	// 1. v0.6.0 allows creating an unanchored active mine node, but the done
	// gate G3 still requires a live source basis.
	bareOut := mustCLI(t, f.root, "node", "add", "--id", "rb-bare", "--title", "凭空造功能", "--scope", "mine", "--json")
	if got := jsonMap(t, bareOut)["node"].(map[string]interface{})["id"]; got != "rb-bare" {
		t.Fatalf("node add = %v", got)
	}
	if _, errOut, code := cli(t, f.root, "done", "rb-bare"); code == 0 || !strings.Contains(errOut, "missing_source_basis") {
		t.Fatalf("expected unanchored mine node done to fail G3: code=%d err=%s", code, errOut)
	}

	// 2. Proposed mine node without --prd-ref is allowed (awaits approval).
	mustCLI(t, f.root, "node", "add", "--id", "rb-idea", "--title", "待拍板想法", "--scope", "mine", "--status", "proposed")

	// 3. Any actor can add a mine node without --prd-ref; G3 still applies at done.
	mustCLI(t, f.root, "node", "add", "--id", "rb-human", "--title", "手动加点", "--scope", "mine", "--actor", "human")

	// 4. Clearing all prd_refs from an active mine node is allowed; done then fails G3.
	mustCLI(t, f.root, "node", "update", "rb-a", "--rm-prd-ref", "p:1-2", "--rm-prd-ref", "p:1-3")
	dag, _ := f.store.LoadDAG()
	if len(dag.Node("rb-a").PRDRefs) != 0 {
		t.Fatalf("expected all prd_refs cleared, got %v", dag.Node("rb-a").PRDRefs)
	}
	if _, errOut, code := cli(t, f.root, "done", "rb-a"); code == 0 || !strings.Contains(errOut, "missing_source_basis") {
		t.Fatalf("expected done after clearing all prd_refs to fail G3: code=%d err=%s", code, errOut)
	}

	// 5. plan patch can add an unanchored active mine node; done still fails G3.
	if out, errOut, code := cliStdin(t, f.root, `{"node_add":[{"id":"rb-patch-bare","title":"无源节点","scope":"mine"}]}`, "plan", "patch", "-"); code != 0 {
		t.Fatalf("agent plan patch unanchored node should succeed: %s %s", out, errOut)
	}
	if _, errOut, code := cli(t, f.root, "done", "rb-patch-bare"); code == 0 || !strings.Contains(errOut, "missing_source_basis") {
		t.Fatalf("expected plan-patch unanchored mine node done to fail G3: code=%d err=%s", code, errOut)
	}

	// 6. plan import allows a non-leaf active mine node with only a plain url
	// ref; anchor validation still applies to supplied prd_refs.
	badPlan := filepath.Join(f.root, "bad_nonleaf.json")
	testutil.Write(t, badPlan, `{"nodes":[
	  {"id":"rb-mid","title":"无源中间节点","scope":"mine","refs":[{"kind":"url","title":"普通外链","url":"https://example.com"}]},
	  {"id":"rb-tail","title":"叶子","scope":"mine","prd_refs":["p:1-2"],"depends_on":["rb-mid"]}
	]}`)
	if out, errOut, code := cli(t, f.root, "plan", "import", badPlan); code != 0 {
		t.Fatalf("plan import with url-only mine node should succeed: %s %s", out, errOut)
	}
	dag, _ = f.store.LoadDAG()
	if dag.Node("rb-mid") == nil || dag.Node("rb-tail") == nil {
		t.Fatalf("plan import did not add rb-mid/rb-tail")
	}
	if _, errOut, code := cli(t, f.root, "done", "rb-mid"); code == 0 || !strings.Contains(errOut, "missing_source_basis") {
		t.Fatalf("expected url-only mine node done to fail G3: code=%d err=%s", code, errOut)
	}

	// 7. reqboard done blocks a legacy mine node lacking both live prd_refs and decision ref.
	if _, errOut, code := cli(t, f.root, "done", "rb-human"); code == 0 || !strings.Contains(errOut, "missing_source_basis") {
		t.Fatalf("expected done on unanchored mine node to fail with missing_source_basis: code=%d err=%s", code, errOut)
	}

	// 8. Adding a decision ref satisfies source basis and unblocks done.
	mustCLI(t, f.root, "ref", "add", "rb-human", "--title", "评审拍板", "--kind", "decision", "--quote", "确认纳入本期", "--actor", "human")
	mustCLI(t, f.root, "done", "rb-human")

	// 9. A dangling prd_ref that no longer resolves in prd.md still blocks done.
	dag, err := f.store.LoadDAG()
	if err != nil {
		t.Fatal(err)
	}
	dag.AddNode(&model.Node{
		ID: "rb-ghost-ref", Title: "悬空锚点节点", Scope: model.ScopeMine, Status: model.StatusImplemented,
		PRDRefs: []string{"p:deleted-999"},
	})
	if err := f.store.SaveDAG(dag); err != nil {
		t.Fatal(err)
	}
	if _, errOut, code := cli(t, f.root, "done", "rb-ghost-ref"); code == 0 || !strings.Contains(errOut, "missing_source_basis") {
		t.Fatalf("expected done on node with only missing prd_ref to fail: code=%d err=%s", code, errOut)
	}
}

func TestReviewPackPrioritizesModifiedBaseSymbolsAndAntiSelfEndorsement(t *testing.T) {
	f := setupCLI(t)
	// Modify existing master function CreateIssue AND add a brand new file/function BrandNewFunc.
	testutil.Write(t, filepath.Join(f.repoPath, "svc", "issue.go"),
		"package svc\n\nfunc CreateIssue() string {\n\treturn \"changed-existing\"\n}\n\nfunc CloseIssue() string {\n\treturn \"cancel\"\n}\n")
	testutil.Write(t, filepath.Join(f.repoPath, "svc", "new_feat.go"),
		"package svc\n\nfunc BrandNewFunc() int { return 7 }\n")

	mustCLI(t, f.root, "bind", "rb-a", "--repo", "api", "--file", "svc/issue.go", "--symbol", "CreateIssue", "--role", "impl", "--why", "adapt existing")
	mustCLI(t, f.root, "bind", "rb-a", "--repo", "api", "--file", "svc/new_feat.go", "--symbol", "BrandNewFunc", "--role", "impl", "--why", "new logic")

	briefPath := filepath.Join(t.TempDir(), "rv-rb-a.md")
	mustCLI(t, f.root, "review-pack", "rb-a", "--out", briefPath)
	payload := jsonMap(t, mustCLI(t, f.root, "review-pack", "rb-a", "--json"))

	// JSON diffs expose deterministic change_kind.
	diffs := payload["diffs"].([]interface{})
	kinds := map[string]string{}
	for _, raw := range diffs {
		m := raw.(map[string]interface{})
		kinds[m["symbol"].(string)] = m["change_kind"].(string)
	}
	if kinds["CreateIssue"] != "modified" || kinds["BrandNewFunc"] != "added" {
		t.Fatalf("unexpected review-pack change_kinds: %v", kinds)
	}

	rawBrief, err := os.ReadFile(briefPath)
	if err != nil {
		t.Fatal(err)
	}
	brief := string(rawBrief)
	modIdx := strings.Index(brief, "—— 存量符号修改 / 删除")
	addIdx := strings.Index(brief, "—— 新增符号")
	if modIdx < 0 || addIdx < 0 || modIdx > addIdx {
		t.Fatalf("modified base symbols section must appear before added symbols section:\n%s", brief)
	}
	if !strings.Contains(brief, "不能作为需求依据") {
		t.Fatalf("review-pack brief should include anti-self-endorsement rule:\n%s", brief)
	}
	for _, want := range []string{
		"区分纯注册/接线/透传与改写共享控制流/既有兄弟行为",
		"无明确方案或人类决策背书即判越界",
		"不得以“必要接入点”放行",
	} {
		if !strings.Contains(brief, want) {
			t.Fatalf("review-pack brief missing tightened boundary rule %q:\n%s", want, brief)
		}
	}
}
