package cmd

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"reqboard/internal/astx"
	"reqboard/internal/audit"
	"reqboard/internal/gate"
	"reqboard/internal/gitx"
	"reqboard/internal/model"
	"reqboard/internal/plan"
	"reqboard/internal/prd"
	"reqboard/internal/sched"
	"reqboard/internal/testutil"
)

func TestPRDSyncDetectsOperatorAndPunctuationChanges(t *testing.T) {
	oldDoc, err := prd.Parse([]byte("## 1 校验规则\n\n- 数量 >= 100 时触发限流\n- 状态 a != b 允许提交\n"))
	if err != nil {
		t.Fatal(err)
	}
	newDoc, err := prd.Parse([]byte("## 1 校验规则\n\n- 数量 <= 100 时触发限流\n- 状态 a == b 允许提交\n"))
	if err != nil {
		t.Fatal(err)
	}
	res := prd.Sync(oldDoc, newDoc)
	if len(res.Modified) != 2 {
		t.Fatalf("operator edits must be detected as Modified, got modified=%d unchanged=%d", len(res.Modified), res.Unchanged)
	}
}

func TestPlanImportAndPatchRefDecisionAndLeaseRelease(t *testing.T) {
	f := setupCLI(t)
	// 1. v0.6.0 removes the pseudo human actor wall: agent plan import may
	// record plain (default url) refs and decision refs directly.
	doc, err := prd.Parse([]byte("## 1\n\n- rule\n"))
	if err != nil {
		t.Fatal(err)
	}
	d1 := model.NewDAG("test")
	if _, err := plan.Import(d1, doc, &plan.File{
		Nodes: []plan.Node{{
			ID: "n1", Title: "无来源冒充拍板", Scope: model.ScopeMine,
			Refs: []model.ExternalRef{{Title: "我拍板了"}},
		}},
	}, plan.Options{Actor: "agent"}); err != nil {
		t.Fatalf("agent plan import with untyped ref should succeed: %v", err)
	}
	if refs := d1.Node("n1").Refs; len(refs) != 1 || refs[0].Kind != model.RefURL {
		t.Fatalf("untyped ref should default to url: %+v", refs)
	}
	d2 := model.NewDAG("test")
	if _, err := plan.Import(d2, doc, &plan.File{
		Nodes: []plan.Node{{
			ID: "n1", Title: "显式拍板", Scope: model.ScopeMine,
			Refs: []model.ExternalRef{{Kind: model.RefDecision, Title: "记录拍板", Quote: "确认按当前口径实现"}},
		}},
	}, plan.Options{Actor: "agent"}); err != nil {
		t.Fatalf("agent plan import decision ref should be allowed: %v", err)
	}
	if refs := d2.Node("n1").Refs; len(refs) != 1 || refs[0].Kind != model.RefDecision {
		t.Fatalf("decision ref not preserved: %+v", refs)
	}

	// 2. plan patch: an agent can remove a decision ref; moving status out of in_progress releases lease.
	mustCLI(t, f.root, "ref", "add", "rb-a", "--title", "人类拍板", "--kind", "decision", "--quote", "确认按当前口径实现", "--actor", "human")
	dag, _ := f.store.LoadDAG()
	refID := dag.Node("rb-a").Refs[0].ID

	patchFile := filepath.Join(f.root, "rm-decision.json")
	testutil.Write(t, patchFile, `{"ref_remove":[{"node_id":"rb-a","id":"`+refID+`"}]}`)
	if _, errOut, code := cli(t, f.root, "plan", "patch", patchFile); code != 0 {
		t.Fatalf("agent ref_remove on decision ref should succeed, code=%d err=%s", code, errOut)
	}
	dag, _ = f.store.LoadDAG()
	if len(dag.Node("rb-a").Refs) != 0 {
		t.Fatalf("decision ref not removed: %+v", dag.Node("rb-a").Refs)
	}

	mustCLI(t, f.root, "claim", "rb-a", "--session", "s-patch", "--lease", "api:svc/**")
	bBefore, _ := f.store.LoadBindings()
	if bBefore.LeaseFor("rb-a") == nil {
		t.Fatal("expected active lease after claim")
	}
	releasePatch := filepath.Join(f.root, "release.json")
	testutil.Write(t, releasePatch, `{"node_update":[{"id":"rb-a","status":"implemented"}]}`)
	mustCLI(t, f.root, "plan", "patch", releasePatch)
	bAfter, _ := f.store.LoadBindings()
	if bAfter.LeaseFor("rb-a") != nil {
		t.Fatalf("expected plan patch node_update leaving in_progress to release lease, got %+v", bAfter.Leases)
	}
}

func TestUndoRestoresSupplementalSourceFiles(t *testing.T) {
	f := setupCLI(t)
	mustCLI(t, f.root, "source", "add", "--id", "meeting", "--title", "评审纪要", "--kind", "meeting",
		"--text", "## 1 结论\n\n- 保持兼容旧参数\n", "--actor", "human")
	srcPath := filepath.Join(f.root, ".reqboard", "sources", "meeting.md")
	if _, err := os.Stat(srcPath); err != nil {
		t.Fatalf("expected source markdown file to exist: %v", err)
	}
	mustCLI(t, f.root, "source", "remove", "meeting", "--force", "--actor", "human")
	if _, err := os.Stat(srcPath); !os.IsNotExist(err) {
		t.Fatalf("expected source markdown file to be removed, got err=%v", err)
	}
	mustCLI(t, f.root, "undo", "--actor", "human")
	raw, err := os.ReadFile(srcPath)
	if err != nil || !strings.Contains(string(raw), "保持兼容旧参数") {
		t.Fatalf("expected undo to restore sources/meeting.md, err=%v content=%q", err, string(raw))
	}
	dag, _ := f.store.LoadDAG()
	if dag.Source("meeting") == nil {
		t.Fatal("expected undo to restore source entry in dag.json")
	}
}

func TestCoverageExcludesDeprecatedAndMatchesStatus(t *testing.T) {
	f := setupCLI(t)
	// Deprecate rb-b so its PRD anchor becomes unmapped rather than falsely covered.
	mustCLI(t, f.root, "node", "deprecate", "rb-b", "--reason", "方案取消", "--actor", "human")
	dag, _ := f.store.LoadDAG()
	rawPRD, _ := f.store.ReadFile("prd.md")
	doc, _ := prd.Parse(rawPRD)
	planCov := plan.ComputeCoverage(dag, doc)

	out := mustCLI(t, f.root, "status", "--json")
	m := jsonMap(t, out)
	statusCov := m["prd"].(map[string]interface{})["coverage"].(map[string]interface{})
	if int(statusCov["covered"].(float64)) != planCov.Covered || int(statusCov["unmapped"].(float64)) != len(planCov.Unmapped) {
		t.Fatalf("status coverage %v diverged from plan.ComputeCoverage %+v", statusCov, planCov)
	}
	if len(planCov.Unmapped) == 0 {
		t.Fatalf("deprecated node's PRD anchor must be reported as unmapped, got %+v", planCov)
	}

	// Verify url-only mine node triggers unanchored_mine_node warning (matching done gate).
	mustCLI(t, f.root, "node", "add", "--id", "rb-urlonly", "--title", "仅外链节点", "--scope", "mine", "--actor", "human")
	mustCLI(t, f.root, "ref", "add", "rb-urlonly", "--title", "普通外链", "--kind", "url", "--url", "https://example.com/doc")
	out2 := mustCLI(t, f.root, "status", "--json")
	m2 := jsonMap(t, out2)
	warns := m2["dag_warnings"].([]interface{})
	found := false
	for _, w := range warns {
		wm := w.(map[string]interface{})
		if wm["code"] == "unanchored_mine_node" && wm["node_id"] == "rb-urlonly" {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected unanchored_mine_node warning for url-only mine node, got %v", warns)
	}
}

func TestSchedMockedWithoutSessionEntersQuiescentAndGate1DeprecatedUpstream(t *testing.T) {
	d := model.NewDAG("sched-test")
	d.AddNode(&model.Node{
		ID: "rb-dep", Title: "已废弃上游", Scope: model.ScopeMine, Status: model.StatusDeprecated,
		PRDRefs: []string{"p:1-1"},
	})
	d.AddNode(&model.Node{
		ID: "rb-mock", Title: "暂停中的 Mock 节点", Scope: model.ScopeMine, Status: model.StatusMocked,
		Hold: true, SessionID: "", PRDRefs: []string{"p:1-2"},
	})
	d.AddEdge(&model.Edge{ID: "ed-dep", From: "rb-dep", To: "rb-mock", Kind: model.EdgeHard})

	p := sched.Compute(d, model.NewBindings(), nil, sched.Options{MaxParallel: 4})
	if p.Status != "QUIESCENT" || len(p.Active) != 0 {
		t.Fatalf("unclaimed held mocked node must not keep dispatch RUNNING: status=%s active=%+v", p.Status, p.Active)
	}

	vs := gate.Evaluate(d, model.NewBindings(), nil, "rb-mock")
	foundDep := false
	for _, v := range vs {
		if v.Code == "upstream_deprecated" && strings.Contains(v.Correction, "edge remove ed-dep") {
			foundDep = true
		}
	}
	if !foundDep {
		t.Fatalf("expected Gate 1 upstream_deprecated violation with edge remove hint, got %+v", vs)
	}
}

func TestAuditNodeStatsFilesDedupAndStoreEmptyIgnoreGlobs(t *testing.T) {
	f := setupCLI(t)
	// Modify two symbols in the SAME file and bind both to rb-a.
	testutil.Write(t, filepath.Join(f.repoPath, "svc/issue.go"),
		"package svc\n\nfunc CreateIssue() string {\n\treturn \"v2\"\n}\n\nfunc CloseIssue() string {\n\treturn \"v2\"\n}\n")
	mustCLI(t, f.root, "bind", "rb-a", "--repo", "api", "--file", "svc/issue.go",
		"--symbol", "CreateIssue,CloseIssue", "--role", "impl", "--why", "test dedup")
	cfg, _ := f.store.LoadConfig()
	dag, _ := f.store.LoadDAG()
	bindings, _ := f.store.LoadBindings()
	rep := audit.Run(cfg, f.root, dag, bindings, audit.Options{All: true})
	if rep.NodeStats["rb-a"].Files != 1 {
		t.Fatalf("NodeStats.Files = %d, want 1 (deduplicated per file)", rep.NodeStats["rb-a"].Files)
	}

	// Explicit empty IgnoreGlobs must survive LoadConfig without being overwritten by defaults.
	cfg.IgnoreGlobs = []string{}
	if err := f.store.SaveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	reloaded, err := f.store.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if len(reloaded.IgnoreGlobs) != 0 {
		t.Fatalf("explicit empty IgnoreGlobs overwritten with %v", reloaded.IgnoreGlobs)
	}
}

func TestAstxGoDocCommentOnlyEditAttributesToSymbol(t *testing.T) {
	oldSrc := []byte("package svc\n\n// CreateIssue old doc.\nfunc CreateIssue() string {\n\treturn \"ok\"\n}\n")
	newSrc := []byte("package svc\n\n// CreateIssue updated doc.\nfunc CreateIssue() string {\n\treturn \"ok\"\n}\n")
	oldSyms, err := astx.ParseGo("svc/issue.go", oldSrc)
	if err != nil {
		t.Fatal(err)
	}
	newSyms, err := astx.ParseGo("svc/issue.go", newSrc)
	if err != nil {
		t.Fatal(err)
	}
	if len(newSyms) != 1 || newSyms[0].Start != 4 || newSyms[0].DocStart != 3 {
		t.Fatalf("unexpected parsed symbols: %+v", newSyms)
	}
	hunks := []gitx.Hunk{{
		OldStart: 3, OldCount: 1, NewStart: 3, NewCount: 1,
		Lines: []string{"-// CreateIssue old doc.", "+// CreateIssue updated doc."},
	}}
	hits := astx.ProjectDiff(oldSrc, newSrc, oldSyms, newSyms, hunks)
	if len(hits) != 1 || hits[0].Symbol.Name != "CreateIssue" {
		t.Fatalf("doc-only edit should attribute to CreateIssue, got %+v", hits)
	}
}

func TestParseArgsDashDashValuesAndDiffCommand(t *testing.T) {
	a := ParseArgs([]string{"--note", "-- non-flag text", "--why", "---"})
	if a.Str("note") != "-- non-flag text" || a.Str("why") != "---" {
		t.Fatalf("ParseArgs failed on -- values: note=%q why=%q", a.Str("note"), a.Str("why"))
	}

	f := setupCLI(t)
	testutil.Write(t, filepath.Join(f.repoPath, "svc/issue.go"),
		"package svc\n\nfunc CreateIssue() string {\n\treturn \"v3\"\n}\n\nfunc CloseIssue() string {\n\treturn \"cancel\"\n}\n")
	out := mustCLI(t, f.root, "diff", "--repo", "api", "--file", "svc/issue.go", "--symbol", "CreateIssue", "--context", "3", "--json")
	m := jsonMap(t, out)
	if m["ok"] != true || int(m["focus_line"].(float64)) != 3 || int(m["added"].(float64)) != 1 {
		t.Fatalf("unexpected reqboard diff output: %v", m)
	}
}

func TestNodeMergePreservesMockedEdgeEvidenceAndOpenSelfMocks(t *testing.T) {
	f := setupCLI(t)
	// Add a source node rb-merge-src and an upstream external node rb-ext.
	mustCLI(t, f.root, "node", "add", "--id", "rb-merge-src", "--title", "并入节点", "--scope", "mine", "--prd-ref", "p:1-2")
	mustCLI(t, f.root, "node", "add", "--id", "rb-ext", "--title", "外部接口", "--scope", "external")
	mustCLI(t, f.root, "edge", "add", "--from", "rb-ext", "--to", "rb-b", "--kind", "hard")
	mustCLI(t, f.root, "edge", "add", "--from", "rb-ext", "--to", "rb-merge-src", "--kind", "mocked", "--note", "等外部联调")

	// Add an open SelfMock on rb-merge-src and a resolved one with the same Desc on rb-b,
	// plus Evidence on rb-merge-src so merge must preserve both.
	dag, err := f.store.LoadDAG()
	if err != nil {
		t.Fatal(err)
	}
	dag.Node("rb-b").SelfMocks = []model.SelfMock{{ID: "mk-01", Desc: "stub auth", Resolved: true}}
	dag.Node("rb-merge-src").SelfMocks = []model.SelfMock{{ID: "mk-01", Desc: "stub auth", Resolved: false}}
	dag.Node("rb-merge-src").Evidence = model.Evidence{TestCases: []string{"go test ./svc passed"}, TraceIDs: []string{"trace-42"}}
	if err := f.store.SaveDAGNoUndo(dag); err != nil {
		t.Fatal(err)
	}

	mustCLI(t, f.root, "node", "merge", "rb-merge-src", "--into", "rb-b", "--actor", "human")
	dag, err = f.store.LoadDAG()
	if err != nil {
		t.Fatal(err)
	}
	b := dag.Node("rb-b")
	if b == nil {
		t.Fatal("target rb-b missing after merge")
	}
	// Edge rb-ext -> rb-b must keep conservative mocked priority over hard.
	var extEdge *model.Edge
	for _, ed := range dag.Edges {
		if ed.From == "rb-ext" && ed.To == "rb-b" {
			extEdge = ed
			break
		}
	}
	if extEdge == nil || extEdge.Kind != model.EdgeMocked {
		t.Fatalf("expected merged edge rb-ext -> rb-b to stay mocked, got %+v", extEdge)
	}
	// Evidence from rb-c must be preserved.
	if len(b.Evidence.TestCases) != 1 || b.Evidence.TestCases[0] != "go test ./svc passed" ||
		len(b.Evidence.TraceIDs) != 1 || b.Evidence.TraceIDs[0] != "trace-42" {
		t.Fatalf("merged evidence lost: %+v", b.Evidence)
	}
	// Unresolved self mock must not be dropped when target had a resolved one with same desc.
	if len(b.PendingMocks()) != 1 || b.PendingMocks()[0].Desc != "stub auth" {
		t.Fatalf("open self mock lost during merge: %+v", b.SelfMocks)
	}
}

func TestReviewPackUntrackedFileAndShiftedHunkSeparation(t *testing.T) {
	f := setupCLI(t)
	// 1. Untracked new Go file bound to rb-a must appear in review-pack diff.
	testutil.Write(t, filepath.Join(f.repoPath, "svc/new_feature.go"),
		"package svc\n\nfunc BrandNew() string {\n\treturn \"fresh\"\n}\n")
	mustCLI(t, f.root, "bind", "rb-a", "--repo", "api", "--file", "svc/new_feature.go",
		"--symbol", "BrandNew", "--role", "impl", "--why", "新能力")

	// 2. Shift lines above CloseIssue without changing CloseIssue itself; only CreateIssue changed.
	testutil.Write(t, filepath.Join(f.repoPath, "svc/issue.go"),
		"package svc\n\nfunc CreateIssue() string {\n\t// extra line 1\n\t// extra line 2\n\t// extra line 3\n\t// extra line 4\n\t// extra line 5\n\treturn \"v4\"\n}\n\nfunc CloseIssue() string {\n\treturn \"cancel\"\n}\n")
	mustCLI(t, f.root, "bind", "rb-a", "--repo", "api", "--file", "svc/issue.go",
		"--symbol", "CloseIssue", "--role", "impl", "--why", "未改动符号")

	out := mustCLI(t, f.root, "review-pack", "rb-a", "--json")
	m := jsonMap(t, out)
	sections, _ := m["diffs"].([]interface{})
	var sawUntracked bool
	for _, raw := range sections {
		sec, _ := raw.(map[string]interface{})
		if sec["file"] == "svc/new_feature.go" {
			hunks, _ := sec["hunks"].([]interface{})
			if len(hunks) > 0 {
				sawUntracked = true
			}
		}
		if sec["file"] == "svc/issue.go" && sec["symbol"] == "CloseIssue" {
			hunks, _ := sec["hunks"].([]interface{})
			if len(hunks) != 0 {
				t.Fatalf("unrelated shifted hunk bled into unchanged CloseIssue: %+v", hunks)
			}
		}
	}
	if !sawUntracked {
		t.Fatalf("expected untracked svc/new_feature.go diff hunks in review-pack: %v", sections)
	}
}

func TestGuardsApprovalResetAttemptsIgnoredSourceMockAndUndo(t *testing.T) {
	f := setupCLI(t)

	// 1. v0.6.0 removes the pseudo human wall: agents may approve/reject
	// proposals, reset circuit-breaker attempts, clear stale and toggle hold.
	mustCLI(t, f.root, "propose", "--from", "rb-a", "--prd-ref", "p:1-2", "--title", "待审提案", "--reason", "发现缺口")
	mustCLI(t, f.root, "propose", "--from", "rb-a", "--prd-ref", "p:1-2", "--title", "待驳回提案", "--reason", "范围外")
	dag, _ := f.store.LoadDAG()
	var approveID, rejectID string
	for _, n := range dag.Nodes {
		if n.Status != model.StatusProposed {
			continue
		}
		switch n.Title {
		case "待审提案":
			approveID = n.ID
		case "待驳回提案":
			rejectID = n.ID
		}
	}
	if approveID == "" || rejectID == "" {
		t.Fatalf("proposed nodes not found: approve=%q reject=%q", approveID, rejectID)
	}
	mustCLI(t, f.root, "node", "approve", approveID)
	mustCLI(t, f.root, "node", "reject", rejectID, "--reason", "nope")
	dag, _ = f.store.LoadDAG()
	if dag.Node(approveID).Status != model.StatusPending {
		t.Fatalf("agent approve failed: %+v", dag.Node(approveID))
	}
	if dag.Node(rejectID).Status != model.StatusDeprecated {
		t.Fatalf("agent reject failed: %+v", dag.Node(rejectID))
	}

	mustCLI(t, f.root, "node", "update", "rb-a", "--reset-attempts")
	mustCLI(t, f.root, "node", "update", "rb-a", "--stale=true", "--reason", "PRD 规则变更")
	mustCLI(t, f.root, "node", "update", "rb-a", "--stale=false")
	dag, _ = f.store.LoadDAG()
	if dag.Node("rb-a").Stale {
		t.Fatalf("agent clear stale failed: %+v", dag.Node("rb-a"))
	}

	// Agents may also toggle hold via node update or plan patch.
	mustCLI(t, f.root, "node", "update", "rb-a", "--hold=true")
	statusOut := mustCLI(t, f.root, "status", "--json")
	sm := jsonMap(t, statusOut)
	dagPayload := sm["dag"].(map[string]interface{})
	foundHold := false
	for _, raw := range dagPayload["nodes"].([]interface{}) {
		item := raw.(map[string]interface{})
		if item["id"] == "rb-a" && item["hold"] == true {
			foundHold = true
		}
	}
	if !foundHold {
		t.Fatalf("expected rb-a hold in status dag snapshot, got %v", dagPayload["nodes"])
	}
	mustCLI(t, f.root, "node", "update", "rb-a", "--hold=false")
	if _, errOut, code := cliStdin(t, f.root, `{"node_update":[{"id":"rb-a","hold":true}]}`, "plan", "patch", "-"); code != 0 {
		t.Fatalf("agent plan patch hold should be allowed: code=%d err=%s", code, errOut)
	}
	mustCLI(t, f.root, "node", "update", "rb-a", "--hold=false")

	// 2. Ignored-only prd_ref can be attached, but done still enforces G3
	// missing_source_basis because ignored anchors are not a live source basis.
	mustCLI(t, f.root, "prd", "ignore", "p:1-3", "--actor", "human")
	out := mustCLI(t, f.root, "node", "add", "--id", "rb-ignored", "--title", "只挂已忽略锚点", "--scope", "mine", "--prd-ref", "p:1-3", "--json")
	if got := jsonMap(t, out)["node"].(map[string]interface{})["id"]; got != "rb-ignored" {
		t.Fatalf("node add with ignored anchor should succeed, got %v", got)
	}
	if _, errOut, code := cli(t, f.root, "done", "rb-ignored"); code == 0 || !strings.Contains(errOut, "missing_source_basis") {
		t.Fatalf("done on ignored-only anchor should fail G3: code=%d err=%s", code, errOut)
	}
	// Undo the node add, then undo prd ignore cleanly.
	mustCLI(t, f.root, "undo")
	mustCLI(t, f.root, "undo")
	dag, _ = f.store.LoadDAG()
	if len(dag.IgnoredPRDRefs) != 0 {
		t.Fatalf("undo should restore IgnoredPRDRefs, got %v", dag.IgnoredPRDRefs)
	}

	// 3. node review --request-changes releases lease.
	mustCLI(t, f.root, "claim", "rb-a", "--session", "s-rev", "--lease", "api:svc/**")
	mustCLI(t, f.root, "node", "review", "rb-a", "--request-changes", "--note", "fix it", "--actor", "human")
	bindings, _ := f.store.LoadBindings()
	if len(bindings.Leases) != 0 {
		t.Fatalf("node review --request-changes should release leases, got %+v", bindings.Leases)
	}

	// 4. edge update (mocked -> discovered) and edge remove (mocked) mark downstream stale.
	dag, _ = f.store.LoadDAG()
	var edgeID string
	for _, ed := range dag.Edges {
		if ed.From == "rb-a" && ed.To == "rb-b" {
			edgeID = ed.ID
			break
		}
	}
	mustCLI(t, f.root, "edge", "update", edgeID, "--kind", "mocked", "--actor", "human")
	mustCLI(t, f.root, "edge", "update", edgeID, "--kind", "discovered", "--actor", "human")
	dag, _ = f.store.LoadDAG()
	if !dag.Node("rb-b").Stale {
		t.Fatal("switching mocked edge to discovered must mark downstream rb-b stale")
	}
	mustCLI(t, f.root, "node", "update", "rb-b", "--stale=false", "--actor", "human")
	mustCLI(t, f.root, "edge", "update", edgeID, "--kind", "mocked", "--actor", "human")
	mustCLI(t, f.root, "edge", "remove", edgeID, "--actor", "human")
	dag, _ = f.store.LoadDAG()
	if !dag.Node("rb-b").Stale {
		t.Fatal("removing mocked edge must mark downstream rb-b stale")
	}

	// 5. mock resolve (self mock) releases lease when leaving mocked -> implemented.
	mustCLI(t, f.root, "claim", "rb-a", "--session", "s-mk", "--lease", "api:svc/**")
	mustCLI(t, f.root, "mock", "add", "rb-a", "--desc", "temp stub")
	mustCLI(t, f.root, "mock", "resolve", "rb-a")
	bindings, _ = f.store.LoadBindings()
	if len(bindings.Leases) != 0 {
		t.Fatalf("mock resolve leaving mocked -> implemented should release leases, got %+v", bindings.Leases)
	}

	// 6. source add + undo removes .reqboard/sources/<id>.md atomically; source sync + undo restores old text.
	mustCLI(t, f.root, "source", "add", "--id", "notes", "--title", "评审记录", "--text", "# 结论\n\n第一版结论。\n", "--actor", "human")
	srcPath := filepath.Join(f.root, ".reqboard", "sources", "notes.md")
	if _, err := os.Stat(srcPath); err != nil {
		t.Fatalf("expected source file at %s: %v", srcPath, err)
	}
	mustCLI(t, f.root, "undo", "--actor", "human")
	if _, err := os.Stat(srcPath); !os.IsNotExist(err) {
		t.Fatalf("undo after source add should remove %s, got err=%v", srcPath, err)
	}
	// Re-add, sync, then undo sync: must restore v1 text.
	mustCLI(t, f.root, "source", "add", "--id", "notes", "--title", "评审记录", "--text", "# 结论\n\n第一版结论。\n", "--actor", "human")
	v2File := filepath.Join(f.root, "notes_v2.md")
	testutil.Write(t, v2File, "# 结论\n\n第二版结论。\n")
	mustCLI(t, f.root, "source", "sync", "notes", v2File, "--actor", "human")
	mustCLI(t, f.root, "undo", "--actor", "human")
	restored, err := os.ReadFile(srcPath)
	if err != nil || !strings.Contains(string(restored), "第一版结论") {
		t.Fatalf("undo after source sync should restore v1 text, got %q err=%v", string(restored), err)
	}
}

func TestConstraintsGlobalPartialPruningForbidAndUndo(t *testing.T) {
	f := setupCLI(t)
	globalRule := "复用现有主流程，禁止按来源枚举 by-case 开新分支"
	partialRule := "工单创建校验复用 svc/issue.go 统一入口"
	partialAvoid := "禁止新建独立校验器或绕过旧鉴权直接落库"

	// 1. v0.6.0 removes the pseudo human wall: agents may maintain pruning
	// constraints directly (the objective --avoid/--forbid requirement stays).
	mustCLI(t, f.root, "constraint", "add", "--rule", globalRule, "--avoid", "禁止复制粘贴主流程")

	// 2. Human adds a partial constraint scoped to rb-a with forbid_globs.
	mustCLI(t, f.root, "constraint", "add",
		"--rule", partialRule,
		"--avoid", partialAvoid,
		"--node", "rb-a",
		"--forbid", "api:legacy/**",
		"--actor", "human")

	// 3. rb-a receives BOTH global and partial constraints in claim (--out) and review-pack (--out).
	claimBriefA := filepath.Join(f.root, "claim-a.md")
	mustCLI(t, f.root, "claim", "rb-a", "--session", "s-cs-a", "--out", claimBriefA)
	briefA, err := os.ReadFile(claimBriefA)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"全局约束", globalRule, "局部约束", partialRule, partialAvoid, "api:legacy/**"} {
		if !strings.Contains(string(briefA), want) {
			t.Fatalf("rb-a claim brief missing %q:\n%s", want, string(briefA))
		}
	}

	// 4. rb-b receives ONLY the global constraint, NOT rb-a's partial constraint.
	claimBriefB := filepath.Join(f.root, "claim-b.md")
	mustCLI(t, f.root, "claim", "rb-b", "--session", "s-cs-b", "--out", claimBriefB)
	briefB, err := os.ReadFile(claimBriefB)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(briefB), globalRule) {
		t.Fatalf("rb-b claim brief missing global rule:\n%s", string(briefB))
	}
	if strings.Contains(string(briefB), partialRule) {
		t.Fatalf("rb-b claim brief should NOT include rb-a partial constraint:\n%s", string(briefB))
	}

	rvBrief := filepath.Join(f.root, "rv-a.md")
	mustCLI(t, f.root, "review-pack", "rb-a", "--out", rvBrief)
	rvBytes, err := os.ReadFile(rvBrief)
	if err != nil || !strings.Contains(string(rvBytes), partialRule) || !strings.Contains(string(rvBytes), "审查红线") {
		t.Fatalf("review-pack --out missing scoped constraints: err=%v body=%s", err, string(rvBytes))
	}

	// 5. Hard gate blocks `done` if a bound file matches a constraint's forbid_globs.
	testutil.Write(t, filepath.Join(f.repoPath, "legacy/old.go"), "package legacy\n\nfunc LegacyTouch() {}\n")
	mustCLI(t, f.root, "bind", "rb-a", "--repo", "api", "--file", "legacy/old.go", "--symbol", "LegacyTouch", "--role", "impl", "--why", "test forbid")
	_, errOut, code := cli(t, f.root, "done", "rb-a")
	if code == 0 || !strings.Contains(errOut, "forbidden_path") || !strings.Contains(errOut, "api:legacy/**") {
		t.Fatalf("done should fail on forbidden_path constraint: code=%d err=%s", code, errOut)
	}

	// 6. Max length, pruning requirement (avoid|forbid), and global cap (8) enforced; update/remove/undo work cleanly.
	if _, errOut, code := cli(t, f.root, "constraint", "add", "--rule", "某日用户签收纯业务结论", "--actor", "human"); code == 0 || !strings.Contains(errOut, "剪枝目标") {
		t.Fatalf("constraint without avoid or forbid must be rejected: code=%d err=%s", code, errOut)
	}
	longRule := strings.Repeat("约", model.MaxConstraintRunes+1)
	if _, errOut, code := cli(t, f.root, "constraint", "add", "--rule", longRule, "--avoid", "x", "--actor", "human"); code == 0 || !strings.Contains(errOut, "过长") {
		t.Fatalf("oversized constraint should be rejected: code=%d err=%s", code, errOut)
	}
	updatedRule := "复用主流程，禁止按渠道枚举开新分支"
	mustCLI(t, f.root, "constraint", "update", "cs-01", "--rule", updatedRule, "--actor", "human")
	dag, _ := f.store.LoadDAG()
	if len(dag.Constraints) != 2 || dag.Constraints[0].Rule != updatedRule {
		t.Fatalf("unexpected constraints after update: %+v", dag.Constraints)
	}
	mustCLI(t, f.root, "constraint", "remove", "cs-01", "--actor", "human")
	dag, _ = f.store.LoadDAG()
	if len(dag.Constraints) != 1 || dag.Constraints[0].ID != "cs-02" {
		t.Fatalf("unexpected constraints after remove: %+v", dag.Constraints)
	}
	mustCLI(t, f.root, "undo", "--actor", "human")
	dag, _ = f.store.LoadDAG()
	if len(dag.Constraints) != 2 || dag.Constraints[0].Rule != updatedRule {
		t.Fatalf("undo should restore removed constraint, got %+v", dag.Constraints)
	}
}

func TestDoneBlocksCrossFileOrphanWhenSolo(t *testing.T) {
	f := setupCLI(t)
	// Claim rb-a WITHOUT explicit --lease, modify a bound file and sneak an
	// unrelated new file into the workspace.
	mustCLI(t, f.root, "claim", "rb-a", "--session", "s-solo")
	rawIssue, err := os.ReadFile(filepath.Join(f.repoPath, "svc/issue.go"))
	if err != nil {
		t.Fatal(err)
	}
	testutil.Write(t, filepath.Join(f.repoPath, "svc/issue.go"),
		strings.Replace(string(rawIssue), "return \"create\"", "return \"ok\"", 1))
	testutil.Write(t, filepath.Join(f.repoPath, "svc/sneaky.go"),
		"package svc\n\nfunc SneakyExtra() {}\n")
	mustCLI(t, f.root, "bind", "rb-a", "--repo", "api", "--file", "svc/issue.go", "--symbol", "CreateIssue", "--role", "impl", "--why", "prd")

	_, errOut, code := cli(t, f.root, "done", "rb-a")
	if code == 0 || !strings.Contains(errOut, "orphan_diff") || !strings.Contains(errOut, "SneakyExtra") {
		t.Fatalf("solo done should block unattributed cross-file edit: code=%d err=%s", code, errOut)
	}

	// While another concurrent worker (rb-b) is actively in_progress, rb-a's
	// done stays scoped to rb-a so it does not falsely collide with rb-b's
	// still-unattributed edits.
	mustCLI(t, f.root, "claim", "rb-b", "--session", "s-peer")
	mustCLI(t, f.root, "done", "rb-a")
}

func TestPromptDispatchPrepareAndSettleBatch(t *testing.T) {
	f := setupCLI(t)

	// 1. CLI built-in prompt catalog + render + workspace override.
	listData := jsonMap(t, mustCLI(t, f.root, "prompt", "list", "--json"))
	if int(listData["count"].(float64)) < 5 {
		t.Fatalf("expected built-in prompts, got %v", listData["count"])
	}
	rendered := jsonMap(t, mustCLI(t, f.root, "prompt", "render", "node_work", "--node", "rb-a", "--json"))
	if !strings.Contains(rendered["prompt"].(string), "rb-a") || rendered["overridden"] != false {
		t.Fatalf("unexpected rendered prompt: %+v", rendered)
	}
	overrideFile := filepath.Join(f.root, ".reqboard", "prompts", "node_work.md")
	testutil.Write(t, overrideFile, "自定义推进 {nodeId} ({nodeTitle})")
	rendered = jsonMap(t, mustCLI(t, f.root, "prompt", "render", "node_work", "--node", "rb-a", "--json"))
	if rendered["prompt"] != "自定义推进 rb-a (基础提单)" || rendered["overridden"] != true {
		t.Fatalf("expected workspace prompt override, got %+v", rendered)
	}

	// 2. dispatch --prepare-dir writes pure-business briefs and claims wave in one shot.
	prepDir := filepath.Join(f.root, "briefs")
	disp := jsonMap(t, mustCLI(t, f.root, "dispatch", "--max-parallel", "2", "--prepare-dir", prepDir, "--json"))
	items := disp["items"].([]interface{})
	if len(items) == 0 {
		t.Fatalf("expected dispatchable items, got %+v", disp)
	}
	first := items[0].(map[string]interface{})
	briefPath, _ := first["brief_file"].(string)
	if briefPath == "" {
		t.Fatalf("expected brief_file from dispatch --prepare-dir, got %+v", first)
	}
	rawBrief, err := os.ReadFile(briefPath)
	if err != nil || !strings.Contains(string(rawBrief), "# 任务简报") {
		t.Fatalf("prepared brief invalid: err=%v body=%s", err, string(rawBrief))
	}
	dag, _ := f.store.LoadDAG()
	if dag.Node(first["node_id"].(string)).Status != model.StatusInProgress {
		t.Fatalf("expected prepared node to be in_progress, got %s", dag.Node(first["node_id"].(string)).Status)
	}

	// 3. settle --batch atomically binds + evaluates gates + marks done in one shot.
	rawIssue, err := os.ReadFile(filepath.Join(f.repoPath, "svc/issue.go"))
	if err != nil {
		t.Fatal(err)
	}
	testutil.Write(t, filepath.Join(f.repoPath, "svc/issue.go"),
		strings.Replace(string(rawIssue), "return \"create\"", "return \"settled\"", 1))
	specPath := filepath.Join(f.root, "settle.json")
	testutil.Write(t, specPath, `{
		"bind": [{"node_id": "rb-a", "repo": "api", "file": "svc/issue.go", "symbols": ["CreateIssue"], "role": "impl", "why": "PRD 1.1"}],
		"complete": [{"node_id": "rb-a", "evidence": ["test:TestSettle"]}]
	}`)
	settleOut := jsonMap(t, mustCLI(t, f.root, "settle", "--batch", specPath, "--json"))
	outcomes := settleOut["outcomes"].([]interface{})
	if len(outcomes) != 1 || outcomes[0].(map[string]interface{})["action"] != "done" {
		t.Fatalf("expected rb-a settled to done, got %+v", settleOut)
	}
	dag, _ = f.store.LoadDAG()
	if dag.Node("rb-a").Status != model.StatusDone {
		t.Fatalf("rb-a status = %s, want done", dag.Node("rb-a").Status)
	}

}

func TestConstraintMergeRedirectPatchCompactStatusAndAllSymbolsGuard(t *testing.T) {
	f := setupCLI(t)

	// 1. Add a partial constraint targeting rb-b, then merge rb-b into rb-a:
	//    constraint's nodes must redirect from rb-b -> rb-a cleanly.
	mustCLI(t, f.root, "constraint", "add", "--rule", "局部剪枝规则", "--avoid", "禁止旁路调用", "--node", "rb-b", "--actor", "human")
	mustCLI(t, f.root, "node", "merge", "rb-b", "--into", "rb-a", "--actor", "human")
	dag, _ := f.store.LoadDAG()
	if len(dag.Constraints) != 1 || len(dag.Constraints[0].Nodes) != 1 || dag.Constraints[0].Nodes[0] != "rb-a" {
		t.Fatalf("expected partial constraint redirected to rb-a after merge, got %+v", dag.Constraints)
	}

	// 2. plan patch supports atomic constraint_add / update / remove for agents.
	patchFile := filepath.Join(f.root, "cs-patch.json")
	testutil.Write(t, patchFile, `{
		"constraint_add": [{"scope":"global","rule":"全局补丁规则","avoid":"禁止绕路"}],
		"constraint_update": [{"id":"cs-01","tags":["core"]}]
	}`)
	if _, errOut, code := cli(t, f.root, "plan", "patch", patchFile); code != 0 {
		t.Fatalf("agent plan patch constraints should be allowed: code=%d err=%s", code, errOut)
	}
	dag, _ = f.store.LoadDAG()
	if len(dag.Constraints) != 2 || len(dag.Constraints[0].Tags) != 1 || dag.Constraints[0].Tags[0] != "core" {
		t.Fatalf("unexpected constraints after plan patch: %+v", dag.Constraints)
	}

	// 3. status --compact --json omits full PRD blocks and canvas positions.
	compact := jsonMap(t, mustCLI(t, f.root, "status", "--compact", "--json"))
	if _, hasPRD := compact["prd"]; hasPRD {
		t.Fatalf("compact status should omit full prd blocks: %+v", compact)
	}
	if _, hasEvents := compact["events"]; hasEvents {
		t.Fatalf("compact status should omit event history")
	}
	nodes := compact["nodes"].([]interface{})
	if len(nodes) == 0 {
		t.Fatal("compact status missing nodes")
	}
	if _, hasPos := nodes[0].(map[string]interface{})["position"]; hasPos {
		t.Fatalf("compact status should omit UI position coords: %+v", nodes[0])
	}

	// 4. --all-symbols on an existing modified file touching 2+ symbols is blocked unless --force.
	testutil.Write(t, filepath.Join(f.repoPath, "svc/issue.go"),
		"package svc\n\nfunc CreateIssue() string {\n\treturn \"v2\"\n}\n\nfunc CloseIssue() string {\n\treturn \"v2\"\n}\n")
	if _, errOut, code := cli(t, f.root, "bind", "rb-a", "--repo", "api", "--file", "svc/issue.go", "--all-symbols", "--why", "multi"); code == 0 || !strings.Contains(errOut, "CreateIssue") || !strings.Contains(errOut, "CloseIssue") {
		t.Fatalf("expected multi-symbol modified file --all-symbols to be blocked with symbol list: code=%d err=%s", code, errOut)
	}
	mustCLI(t, f.root, "bind", "rb-a", "--repo", "api", "--file", "svc/issue.go", "--all-symbols", "--force", "--why", "intentional full file")
}

func TestNodeClearStaleAndDeleteConstraintCleanup(t *testing.T) {
	f := setupCLI(t)

	// Mark all 3 stale; put an open human review note on rb-c so --all-clean must skip it.
	dag, err := f.store.LoadDAG()
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"rb-a", "rb-b", "rb-c"} {
		n := dag.Node(id)
		n.Status = model.StatusImplemented
		n.SetStale("PRD 段落微调")
	}
	dag.Node("rb-c").ReviewNotes = []model.ReviewNote{{ID: "rv-1", Author: "human", Status: "open", Comment: "待修复边界条件"}}
	if err := f.store.SaveDAG(dag); err != nil {
		t.Fatal(err)
	}

	// v0.6.0: stale is a pure marker, so any actor may clear it.
	// --all-clean clears rb-a and rb-b, skipping rb-c (open review note).
	out := jsonMap(t, mustCLI(t, f.root, "node", "clear-stale", "--all-clean", "--json"))
	if int(out["count"].(float64)) != 2 {
		t.Fatalf("expected 2 cleared, got %+v", out)
	}
	dag, _ = f.store.LoadDAG()
	if dag.Node("rb-a").Stale || dag.Node("rb-b").Stale || !dag.Node("rb-c").Stale {
		t.Fatalf("unexpected stale flags after --all-clean: a=%v b=%v c=%v",
			dag.Node("rb-a").Stale, dag.Node("rb-b").Stale, dag.Node("rb-c").Stale)
	}

	// Single undo restores both cleared stale flags atomically.
	mustCLI(t, f.root, "undo", "--actor", "human")
	dag, _ = f.store.LoadDAG()
	if !dag.Node("rb-a").Stale || !dag.Node("rb-b").Stale {
		t.Fatalf("expected single undo to restore cleared stale flags")
	}

	// Partial constraints referencing a deleted node are pruned cleanly.
	mustCLI(t, f.root, "constraint", "add", "--rule", "共享局部约束", "--avoid", "禁止重复造轮子", "--node", "rb-b,rb-c", "--actor", "human")
	mustCLI(t, f.root, "constraint", "add", "--rule", "独占局部约束", "--avoid", "禁止手写 SQL", "--node", "rb-b", "--actor", "human")
	delOut := jsonMap(t, mustCLI(t, f.root, "node", "delete", "rb-b", "--actor", "human", "--json"))
	if int(delOut["constraints_updated"].(float64)) != 1 || int(delOut["constraints_removed"].(float64)) != 1 {
		t.Fatalf("expected 1 updated & 1 removed constraint on node delete, got %+v", delOut)
	}
	dag, _ = f.store.LoadDAG()
	if len(dag.Constraints) != 1 || len(dag.Constraints[0].Nodes) != 1 || dag.Constraints[0].Nodes[0] != "rb-c" {
		t.Fatalf("unexpected constraints after node delete: %+v", dag.Constraints)
	}

	// Stale is a pure marker: `settle` auto-clears stale when gates pass,
	// and `node clear-stale` works without requiring --actor human.
	specFile := filepath.Join(f.root, "settle-stale.json")
	testutil.Write(t, specFile, `{"complete":[{"node_id":"rb-a","summary":"已核对无实质代码偏差"}]}`)
	mustCLI(t, f.root, "settle", "--batch", specFile)
	dag, _ = f.store.LoadDAG()
	if dag.Node("rb-a").Status != model.StatusDone || dag.Node("rb-a").Stale {
		t.Fatalf("expected rb-a done with stale auto-cleared after settle, got %+v", dag.Node("rb-a"))
	}
	// Agent can also clear stale directly without --actor human.
	mustCLI(t, f.root, "node", "update", "rb-a", "--stale=true", "--reason", "二次微调")
	mustCLI(t, f.root, "node", "clear-stale", "rb-a")
	dag, _ = f.store.LoadDAG()
	if dag.Node("rb-a").Stale {
		t.Fatalf("clear-stale must clear stale without requiring --actor human: %+v", dag.Node("rb-a"))
	}

	// Node summary via settle / node update + global `reqboard summary --json`.
	sumSpec := filepath.Join(f.root, "settle-sum.json")
	testutil.Write(t, sumSpec, `{"complete":[{"node_id":"rb-a","summary":"统一收口准入门禁，不影响老接口"}]}`)
	mustCLI(t, f.root, "settle", "--batch", sumSpec)
	mustCLI(t, f.root, "node", "update", "rb-c", "--summary", "补充查询过滤条件")
	sumOut := jsonMap(t, mustCLI(t, f.root, "summary", "--json"))
	if sumOut["ok"] != true {
		t.Fatalf("summary failed: %+v", sumOut)
	}
	sumNodes := sumOut["nodes"].([]interface{})
	foundSum := false
	for _, raw := range sumNodes {
		m := raw.(map[string]interface{})
		if m["id"] == "rb-a" && m["summary"] == "统一收口准入门禁，不影响老接口" {
			foundSum = true
		}
	}
	if !foundSum {
		t.Fatalf("expected rb-a summary in `reqboard summary --json`, got %+v", sumNodes)
	}
}

func TestReviewFixesAuditForbiddenSettleParityAndCompactOut(t *testing.T) {
	f := setupCLI(t)
	// 1. forbid_globs surfaces immediately in `reqboard check` and `status --compact --json`.
	mustCLI(t, f.root, "constraint", "add",
		"--rule", "禁止修改 legacy 目录",
		"--avoid", "直接在 legacy 打补丁",
		"--forbid", "api:legacy/**",
		"--actor", "human")
	testutil.Write(t, filepath.Join(f.repoPath, "legacy", "old.go"), "package legacy\n\nfunc Touch() {}\n")
	mustCLI(t, f.root, "bind", "rb-a", "--repo", "api", "--file", "legacy/old.go", "--symbol", "Touch", "--role", "impl", "--why", "forbid test")
	chkOut, _, chkCode := cli(t, f.root, "check", "--all", "--json")
	if chkCode == 0 {
		t.Fatalf("check --all must fail when forbidden path is modified: %s", chkOut)
	}
	chkJSON := jsonMap(t, chkOut)
	buckets := chkJSON["buckets"].(map[string]interface{})
	forb := buckets["forbidden"].([]interface{})
	if len(forb) != 1 {
		t.Fatalf("expected 1 forbidden hit in check, got %+v", forb)
	}
	stCompact := jsonMap(t, mustCLI(t, f.root, "status", "--compact", "--json"))
	if len(stCompact["check"].(map[string]interface{})["forbidden"].([]interface{})) != 1 {
		t.Fatalf("expected forbidden hit in status --compact --json, got %+v", stCompact["check"])
	}
	// Clean up forbidden file so subsequent tests stay clean.
	_ = os.Remove(filepath.Join(f.repoPath, "legacy", "old.go"))
	mustCLI(t, f.root, "unbind", "--broken")

	// 2. Ambiguous short method suffix in same file must NOT swallow second symbol's orphan.
	testutil.Write(t, filepath.Join(f.repoPath, "svc", "dup.go"),
		"package svc\n\ntype Alpha struct{}\nfunc (Alpha) Run() int { return 1 }\n\ntype Beta struct{}\nfunc (Beta) Run() int { return 2 }\n")
	// Manually store a short-name binding "Run" to simulate legacy/handwritten short binding.
	bindings, _ := f.store.LoadBindings()
	bindings.Bindings = append(bindings.Bindings, model.Binding{
		ID: "bd-short", NodeID: "rb-a", Repo: "api", File: "svc/dup.go",
		Granularity: model.GranularitySymbol, Symbol: "Run", Role: model.RoleImpl, Why: "ambiguous short",
	})
	_ = f.store.SaveBindings(bindings)
	cfg, _ := f.store.LoadConfig()
	dag, _ := f.store.LoadDAG()
	rep := audit.Run(cfg, f.root, dag, bindings, audit.Options{All: true})
	dupOrphans := 0
	for _, o := range rep.Orphan {
		if o.File == "svc/dup.go" && (o.Symbol == "Alpha.Run" || o.Symbol == "Beta.Run") {
			dupOrphans++
		}
	}
	if dupOrphans != 2 {
		t.Fatalf("ambiguous short suffix binding must not swallow either Alpha.Run or Beta.Run, orphans=%+v", rep.Orphan)
	}
	_ = os.Remove(filepath.Join(f.repoPath, "svc", "dup.go"))
	mustCLI(t, f.root, "unbind", "bd-short")

	// 3. claim --out --json and review-pack --out --json return compact receipts (no full PRD/hunk dump).
	testutil.Write(t, filepath.Join(f.repoPath, "svc", "issue.go"),
		"package svc\n\nfunc CreateIssue() string {\n\treturn \"compact-1\"\n}\n\nfunc CloseIssue() string {\n\treturn \"compact-2\"\n}\n")
	mustCLI(t, f.root, "bind", "rb-a", "--repo", "api", "--file", "svc/issue.go", "--symbol", "CreateIssue,CloseIssue", "--role", "impl", "--why", "compact test")

	claimBrief := filepath.Join(t.TempDir(), "rb-a.md")
	claimJSON := jsonMap(t, mustCLI(t, f.root, "claim", "rb-a", "--out", claimBrief, "--json"))
	if _, leaked := claimJSON["prd_blocks"]; leaked {
		t.Fatalf("claim --out --json must not inline prd_blocks: %+v", claimJSON)
	}
	if claimJSON["brief_file"] != claimBrief {
		t.Fatalf("claim --out --json missing brief_file: %+v", claimJSON)
	}

	rvBrief := filepath.Join(t.TempDir(), "rv-a.md")
	rvJSON := jsonMap(t, mustCLI(t, f.root, "review-pack", "rb-a", "--out", rvBrief, "--json"))
	if _, leaked := rvJSON["prd_blocks"]; leaked {
		t.Fatalf("review-pack --out --json must not inline prd_blocks: %+v", rvJSON)
	}
	if rvJSON["diffs"] != nil || rvJSON["bindings_count"] != float64(2) {
		t.Fatalf("expected counts without per-symbol data: %v", rvJSON)
	}
	rvBody, _ := os.ReadFile(rvBrief)
	if strings.Count(string(rvBody), "@@ -") != 1 || !strings.Contains(string(rvBody), "同 CloseIssue") {
		t.Fatalf("adjacent symbols sharing one hunk should deduplicate hunk body in review-pack:\n%s", string(rvBody))
	}

	// 4. settle review parity: request_changes validates prd_ref + cascades downstream stale;
	//    pass + auto_done:true goes straight to done in one shot.
	mustCLI(t, f.root, "node", "update", "rb-b", "--status", "implemented")
	badSpec := filepath.Join(t.TempDir(), "bad-review.json")
	testutil.Write(t, badSpec, `{"review":[{"node_id":"rb-a","request_changes":true,"prd_ref":"p:999-999","notes":["invalid ref"]}]}`)
	if _, _, code := cli(t, f.root, "settle", "--batch", badSpec); code == 0 {
		t.Fatal("settle review.request_changes must reject unknown prd_ref")
	}

	rejSpec := filepath.Join(t.TempDir(), "rej-review.json")
	testutil.Write(t, rejSpec, `{"review":[{"node_id":"rb-a","request_changes":true,"prd_ref":"p:1-2","notes":["需补充校验"]}]}`)
	rejOut := jsonMap(t, mustCLI(t, f.root, "settle", "--batch", rejSpec, "--json"))
	dag, _ = f.store.LoadDAG()
	if !dag.Node("rb-b").Stale {
		t.Fatalf("settle review.request_changes must cascade stale to downstream implemented node rb-b: %+v", rejOut)
	}

	passSpec := filepath.Join(t.TempDir(), "pass-autodone.json")
	testutil.Write(t, passSpec, `{"review":[{"node_id":"rb-a","pass":true,"auto_done":true}]}`)
	passOut := jsonMap(t, mustCLI(t, f.root, "settle", "--batch", passSpec, "--json"))
	dag, _ = f.store.LoadDAG()
	if dag.Node("rb-a").Status != model.StatusDone {
		t.Fatalf("settle review pass + auto_done:true should transition rb-a directly to done, got status=%s out=%+v", dag.Node("rb-a").Status, passOut)
	}

	// 5. Global constraints hard cap (MaxGlobalConstraints = 8) blocks 9th global constraint while partial still allowed.
	for i := 1; i < model.MaxGlobalConstraints; i++ {
		mustCLI(t, f.root, "constraint", "add",
			"--rule", fmt.Sprintf("全局架构红线 %d", i),
			"--avoid", fmt.Sprintf("禁止绕过路径 %d", i),
			"--actor", "human")
	}
	if _, errOut, code := cli(t, f.root, "constraint", "add",
		"--rule", "超出上限的全局规则",
		"--avoid", "禁止",
		"--actor", "human"); code == 0 || !strings.Contains(errOut, "全局约束最多保留") {
		t.Fatalf("9th global constraint must be rejected: code=%d err=%s", code, errOut)
	}
	// Partial constraint is still accepted after global cap is reached.
	mustCLI(t, f.root, "constraint", "add",
		"--rule", "仅作用于 rb-b 的局部剪枝",
		"--avoid", "禁止复制逻辑",
		"--node", "rb-b",
		"--actor", "human")
}
