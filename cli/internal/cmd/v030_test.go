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

const sourceMarkdown = `# 评审补充

## 1 口径确认

- 草稿工单在审核发布后即可见。
- 其余口径不变。
`

func addSourceFixture(t *testing.T, f *fixture) {
	t.Helper()
	p := filepath.Join(f.root, "meeting.md")
	testutil.Write(t, p, sourceMarkdown)
	mustCLI(t, f.root, "source", "add", p, "--id", "meeting-review",
		"--title", "评审补充口径", "--kind", "meeting", "--url", "https://example.com/review", "--actor", "human")
}

func TestSourceAddListAndStatus(t *testing.T) {
	f := setupCLI(t)
	addSourceFixture(t, f)

	raw, err := f.store.ReadFile("sources/meeting-review.md")
	if err != nil {
		t.Fatalf("source file missing: %v", err)
	}
	if !strings.Contains(string(raw), "<!-- @meeting-review:1-2 -->") {
		t.Fatalf("source anchors not namespaced:\n%s", raw)
	}
	dag, _ := f.store.LoadDAG()
	src := dag.Source("meeting-review")
	if src == nil || src.Title != "评审补充口径" || src.Kind != "meeting" || src.File != "sources/meeting-review.md" {
		t.Fatalf("source not registered: %+v", src)
	}

	out := mustCLI(t, f.root, "source", "list", "--json")
	list := jsonMap(t, out)["sources"].([]interface{})
	if len(list) != 1 {
		t.Fatalf("sources = %v", list)
	}
	view := list[0].(map[string]interface{})
	if view["id"] != "meeting-review" || view["blocks"].(float64) != 4 {
		t.Fatalf("source list view = %v", view)
	}

	status := jsonMap(t, mustCLI(t, f.root, "status", "--json"))
	sources := status["sources"].([]interface{})
	if len(sources) != 1 {
		t.Fatalf("status sources = %v", sources)
	}
	srcView := sources[0].(map[string]interface{})
	if srcView["kind"] != "meeting" || srcView["url"] != "https://example.com/review" {
		t.Fatalf("status source view = %v", srcView)
	}
	blocks := srcView["blocks"].([]interface{})
	if len(blocks) != 4 {
		t.Fatalf("status source blocks = %d", len(blocks))
	}
	first := blocks[0].(map[string]interface{})
	for _, key := range []string{"anchor", "kind", "level", "text", "node_ids"} {
		if _, ok := first[key]; !ok {
			t.Fatalf("block missing %q: %v", key, first)
		}
	}
	// Supplemental sources never inflate the main-PRD coverage accounting.
	cov := status["prd"].(map[string]interface{})["coverage"].(map[string]interface{})
	if cov["percent"].(float64) != 100 || cov["unmapped"].(float64) != 0 {
		t.Fatalf("main PRD coverage polluted by source: %v", cov)
	}
}

func TestSourceAddValidationAndTextInput(t *testing.T) {
	f := setupCLI(t)
	p := filepath.Join(f.root, "meeting.md")
	testutil.Write(t, p, sourceMarkdown)

	if _, errOut, code := cli(t, f.root, "source", "add", p, "--id", "p", "--actor", "human"); code == 0 || !strings.Contains(errOut, "reserved") {
		t.Fatalf("id p not rejected: %s", errOut)
	}
	if _, _, code := cli(t, f.root, "source", "add", p, "--id", "bad id", "--actor", "human"); code == 0 {
		t.Fatal("invalid slug not rejected")
	}
	if _, _, code := cli(t, f.root, "source", "add", p, "--id", "ok", "--kind", "nope", "--actor", "human"); code == 0 {
		t.Fatal("invalid kind not rejected")
	}
	if _, _, code := cli(t, f.root, "source", "add", p, "--id", "ok", "--url", "file:///etc/passwd", "--actor", "human"); code == 0 {
		t.Fatal("non-http url not rejected")
	}
	addSourceFixture(t, f)
	if _, errOut, code := cli(t, f.root, "source", "add", p, "--id", "meeting-review", "--actor", "human"); code == 0 || !strings.Contains(errOut, "already exists") {
		t.Fatalf("duplicate source not rejected: %s", errOut)
	}

	// --text is the paste-from-clipboard path.
	out := mustCLI(t, f.root, "source", "add", "--text", "# 群聊拍板\n\n- 先做可见性。\n",
		"--id", "chat-review", "--kind", "chat", "--actor", "human", "--json")
	got := jsonMap(t, out)["source"].(map[string]interface{})
	if got["id"] != "chat-review" || got["title"] != "群聊拍板" {
		t.Fatalf("text source = %v", got)
	}
	// stdin via `-` is the paste-a-long-meeting-notes path.
	oldStdin := os.Stdin
	r, w, _ := os.Pipe()
	_, _ = w.WriteString("# 会议纪要\n\n- stdin 来源。\n")
	_ = w.Close()
	os.Stdin = r
	defer func() { os.Stdin = oldStdin }()
	mustCLI(t, f.root, "source", "add", "-", "--id", "stdin-review", "--kind", "meeting", "--actor", "human")
	dag, _ := f.store.LoadDAG()
	if dag.Source("stdin-review") == nil {
		t.Fatal("stdin source not registered")
	}
}

func TestSourceAnchorClaimAndRefsInjection(t *testing.T) {
	f := setupCLI(t)
	addSourceFixture(t, f)
	mustCLI(t, f.root, "node", "update", "rb-a",
		"--prd-ref", "p:1-2", "--prd-ref", "p:1-3", "--prd-ref", "meeting-review:1-2")

	out := mustCLI(t, f.root, "claim", "rb-a", "--session", "s-1")
	for _, want := range []string{
		"[补充依据 — 与主 PRD 冲突时仅按人类拍板 decision 覆写，否则禁自行裁决，先列冲突向人类确认]",
		"草稿工单在审核发布后即可见",
		"评审补充口径",
		"@meeting-review:1-2",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("claim missing %q:\n%s", want, out)
		}
	}

	refOut := mustCLI(t, f.root, "ref", "add", "rb-a", "--title", "评审拍板", "--kind", "decision",
		"--url", "https://example.com/decision", "--quote", "先按补充口径实现", "--actor", "human", "--json")
	ref := jsonMap(t, refOut)["ref"].(map[string]interface{})
	if ref["id"] != "rf-01" || ref["kind"] != "decision" || ref["quote"] != "先按补充口径实现" {
		t.Fatalf("ref = %v", ref)
	}
	out = mustCLI(t, f.root, "claim", "rb-a", "--session", "s-2")
	for _, want := range []string{"人类拍板结论（最高优先级", "[decision] 评审拍板", "https://example.com/decision", "原话: 先按补充口径实现"} {
		if !strings.Contains(out, want) {
			t.Fatalf("claim missing ref %q:\n%s", want, out)
		}
	}
	if strings.Index(out, "人类拍板结论") > strings.Index(out, "锚定 PRD 原文") {
		t.Fatalf("human decision ref must appear BEFORE PRD body in claim:\n%s", out)
	}
	claimJSON := jsonMap(t, mustCLI(t, f.root, "claim", "rb-a", "--session", "s-3", "--json"))
	sourceBlocks := claimJSON["source_blocks"].([]interface{})
	if len(sourceBlocks) != 1 || sourceBlocks[0].(map[string]interface{})["source_id"] != "meeting-review" {
		t.Fatalf("claim source_blocks = %v", sourceBlocks)
	}
	if len(claimJSON["refs"].([]interface{})) != 1 {
		t.Fatalf("claim refs = %v", claimJSON["refs"])
	}

	mustCLI(t, f.root, "ref", "remove", "rb-a", "rf-01", "--actor", "human")
	dag, _ := f.store.LoadDAG()
	if len(dag.Node("rb-a").Refs) != 0 {
		t.Fatalf("ref remove left = %+v", dag.Node("rb-a").Refs)
	}
}

func TestRefAddDecisionAllowedForAgent(t *testing.T) {
	f := setupCLI(t)

	// v0.6.0 removes the pseudo human wall: agents may record decision refs,
	// but a decision must carry the verbatim quote.
	if _, errOut, code := cli(t, f.root, "ref", "add", "rb-a", "--title", "空口拍板", "--kind", "decision"); code == 0 || !strings.Contains(errOut, "quote") {
		t.Fatalf("empty-quote decision ref must be rejected: code=%d err=%s", code, errOut)
	}
	mustCLI(t, f.root, "ref", "add", "rb-a", "--title", "评审拍板", "--kind", "decision", "--quote", "按当前口径执行")

	// Ordinary reference links remain supported.
	mustCLI(t, f.root, "ref", "add", "rb-a", "--title", "评审链接", "--kind", "url", "--url", "https://example.com/ref")

	dag, _ := f.store.LoadDAG()
	refs := dag.Node("rb-a").Refs
	if len(refs) != 2 || refs[0].Kind != model.RefDecision || refs[0].Quote != "按当前口径执行" || refs[1].Kind != model.RefURL {
		t.Fatalf("unexpected refs: %+v", refs)
	}
}

func TestPlanImportAcceptsSourceAnchorsAndRefsOnlyLeaf(t *testing.T) {
	f := setupCLI(t)
	addSourceFixture(t, f)
	planPath := filepath.Join(f.root, "plan_v3.json")
	testutil.Write(t, planPath, `{"nodes":[
 {"id":"rb-src","title":"补充口径节点","scope":"mine","prd_refs":["meeting-review:1-2"],"depends_on":["rb-a"]},
 {"id":"rb-ref","title":"仅拍板依据节点","scope":"mine","refs":[{"kind":"decision","title":"评审拍板","quote":"先按补充口径实现"}]}
]}`)
	mustCLI(t, f.root, "plan", "import", planPath, "--actor", "human")
	dag, _ := f.store.LoadDAG()
	if refs := dag.Node("rb-src").PRDRefs; len(refs) != 1 || refs[0] != "meeting-review:1-2" {
		t.Fatalf("source anchor refs = %v", refs)
	}
	refNode := dag.Node("rb-ref")
	if len(refNode.Refs) != 1 || refNode.Refs[0].ID == "" || refNode.Refs[0].Kind != "decision" {
		t.Fatalf("refs-only leaf = %+v", refNode)
	}

	badPath := filepath.Join(f.root, "plan_bad.json")
	testutil.Write(t, badPath, `{"nodes":[{"id":"rb-ghost","title":"幽灵来源","scope":"mine","prd_refs":["ghost:1-2"]}]}`)
	if _, errOut, code := cli(t, f.root, "plan", "import", badPath); code == 0 || !strings.Contains(errOut, "ghost:1-2") {
		t.Fatalf("unregistered source anchor not rejected: %s", errOut)
	}
}

func TestSourceSyncCascadesStale(t *testing.T) {
	f := setupCLI(t)
	addSourceFixture(t, f)
	mustCLI(t, f.root, "node", "update", "rb-a",
		"--prd-ref", "p:1-2", "--prd-ref", "p:1-3", "--prd-ref", "meeting-review:1-2")
	newPath := filepath.Join(f.root, "meeting_v2.md")
	testutil.Write(t, newPath, strings.Replace(sourceMarkdown, "- 草稿工单在审核发布后即可见。", "- 草稿工单在审核发布且流转规则通过后即可见。", 1))
	out := mustCLI(t, f.root, "source", "sync", "meeting-review", newPath, "--actor", "human", "--json")
	m := jsonMap(t, out)
	if len(m["modified"].([]interface{})) != 1 {
		t.Fatalf("modified = %v", m["modified"])
	}
	stale := m["stale_nodes"].(map[string]interface{})
	if _, ok := stale["rb-a"]; !ok {
		t.Fatalf("referencing node not stale: %v", stale)
	}
	if _, ok := stale["rb-b"]; !ok {
		t.Fatalf("downstream node not stale: %v", stale)
	}
	dag, _ := f.store.LoadDAG()
	if !dag.Node("rb-a").Stale || !strings.Contains(dag.Node("rb-a").StaleReason, "meeting-review") {
		t.Fatalf("rb-a stale state = %+v", dag.Node("rb-a"))
	}
}

func TestSourceRemoveGuardsReferences(t *testing.T) {
	f := setupCLI(t)
	addSourceFixture(t, f)
	mustCLI(t, f.root, "node", "update", "rb-a",
		"--prd-ref", "p:1-2", "--prd-ref", "p:1-3", "--prd-ref", "meeting-review:1-2")
	if _, errOut, code := cli(t, f.root, "source", "remove", "meeting-review", "--actor", "human"); code == 0 || !strings.Contains(errOut, "--force") {
		t.Fatalf("referenced source not guarded: %s", errOut)
	}
	out := mustCLI(t, f.root, "source", "remove", "meeting-review", "--force", "--actor", "human", "--json")
	if jsonMap(t, out)["stripped_refs"].(float64) != 1 {
		t.Fatalf("stripped refs = %v", out)
	}
	dag, _ := f.store.LoadDAG()
	if dag.Source("meeting-review") != nil {
		t.Fatal("source still registered")
	}
	for _, r := range dag.Node("rb-a").PRDRefs {
		if strings.HasPrefix(r, "meeting-review:") {
			t.Fatalf("dangling source ref left: %s", r)
		}
	}
	if _, err := f.store.ReadFile("sources/meeting-review.md"); err == nil {
		t.Fatal("source file not removed")
	}
}

func TestSourceMutationsAllowedForAgent(t *testing.T) {
	f := setupCLI(t)
	p := filepath.Join(f.root, "agent-grounding.md")
	testutil.Write(t, p, "# Agent 代码调研\n\n- 疑似口径。\n")

	// v0.6.0 removes the pseudo human wall: agents may add/sync/remove sources.
	mustCLI(t, f.root, "source", "add", p, "--id", "code-grounding")
	addSourceFixture(t, f)
	mustCLI(t, f.root, "source", "sync", "meeting-review", p)
	mustCLI(t, f.root, "source", "remove", "meeting-review", "--force")
	// Read-only source list remains available.
	mustCLI(t, f.root, "source", "list", "--json")
}

func TestDetectOrphanPrerequisiteWarnings(t *testing.T) {
	dag := &model.DAG{
		Nodes: []*model.Node{
			{ID: "mine-a", Title: "我方核心功能", Scope: model.ScopeMine, Status: model.StatusPending},
			{ID: "ext-linked", Title: "真外部依赖", Scope: model.ScopeExternal, Status: model.StatusPending},
			{ID: "todo-linked", Title: "阻塞发布的 DDL", Scope: model.ScopeTodo, Status: model.StatusPending},
			{ID: "collab-orphan", Title: "他端独立改造", Scope: model.ScopeCollaborator, Status: model.StatusPending},
			{ID: "ext-orphan", Title: "无下游外部依赖", Scope: model.ScopeExternal, Status: model.StatusPending},
			{ID: "todo-standalone", Title: "独立联调备忘", Scope: model.ScopeTodo, Status: model.StatusPending},
			{ID: "todo-chain", Title: "TODO 连向 TODO", Scope: model.ScopeTodo, Status: model.StatusPending},
			{ID: "oos-other", Title: "明确红线", Scope: model.ScopeOutOfScope, Status: model.StatusPending},
			{ID: "collab-dep", Title: "已废弃协作", Scope: model.ScopeCollaborator, Status: model.StatusDeprecated},
		},
		Edges: []*model.Edge{
			{ID: "e1", From: "ext-linked", To: "mine-a", Kind: model.EdgeHard},
			{ID: "e2", From: "todo-linked", To: "mine-a", Kind: model.EdgeHard},
			// Edge pointing to non-mine node does not count as blocking mine work.
			{ID: "e3", From: "collab-orphan", To: "oos-other", Kind: model.EdgeHard},
			{ID: "e4", From: "todo-chain", To: "todo-standalone", Kind: model.EdgeHard},
		},
	}
	warnings := detectOrphanPrerequisiteWarnings(dag)
	if len(warnings) != 4 {
		t.Fatalf("expected 4 warnings, got %+v", warnings)
	}
	want := []struct {
		id   string
		code string
	}{
		{"collab-orphan", "orphan_prerequisite"},
		{"ext-orphan", "orphan_prerequisite"},
		{"todo-chain", "orphan_todo"},
		{"todo-standalone", "orphan_todo"},
	}
	for i, w := range warnings {
		if w.NodeID != want[i].id || w.Code != want[i].code {
			t.Fatalf("warning[%d] = (%s, %s), want (%s, %s)", i, w.NodeID, w.Code, want[i].id, want[i].code)
		}
	}
}

func TestAgentWriteGuardrailsAndReviewEvidence(t *testing.T) {
	f := setupCLI(t)

	// 1. Agents may file review notes without evidence, but a supplied anchor
	// must still resolve and is injected into claim output.
	mustCLI(t, f.root, "node", "review", "rb-a", "--request-changes", "--note", "缺少规则校验")
	if _, errOut, code := cli(t, f.root, "node", "review", "rb-a", "--request-changes", "--prd-ref", "p:non-existent", "--note", "缺少规则校验"); code == 0 || !strings.Contains(errOut, "锚点") {
		t.Fatalf("agent review with unknown prd-ref not blocked: code=%d err=%s", code, errOut)
	}
	mustCLI(t, f.root, "node", "review", "rb-a", "--request-changes", "--prd-ref", "p:3-2", "--note", "未按 3-2 口径限制")
	claimOut := mustCLI(t, f.root, "claim", "rb-a", "--session", "s-rv")
	if !strings.Contains(claimOut, "prd_ref=p:3-2") || !strings.Contains(claimOut, "需求原文 (@p:3-2):") {
		t.Fatalf("claim output missing prd_ref evidence quote:\n%s", claimOut)
	}
	// Human notes follow the same path.
	mustCLI(t, f.root, "node", "review", "rb-b", "--request-changes", "--note", "人工补一句", "--actor", "human")

	// 2. Text length limits are objective and apply to every actor.
	longTitle := strings.Repeat("长", model.MaxTitleRunes+1)
	if _, errOut, code := cli(t, f.root, "node", "add", "--title", longTitle, "--prd-ref", "p:3-2"); code == 0 || !strings.Contains(errOut, "过长") {
		t.Fatalf("long title not blocked: code=%d err=%s", code, errOut)
	}
	longDesc := strings.Repeat("文", model.MaxDescRunes+1)
	if _, errOut, code := cli(t, f.root, "node", "update", "rb-a", "--description", longDesc); code == 0 || !strings.Contains(errOut, "过长") {
		t.Fatalf("long description not blocked: code=%d err=%s", code, errOut)
	}
	if _, errOut, code := cli(t, f.root, "node", "update", "rb-a", "--description", longDesc, "--actor", "human"); code == 0 || !strings.Contains(errOut, "过长") {
		t.Fatalf("long description must be blocked for human too: code=%d err=%s", code, errOut)
	}

	longNote := strings.Repeat("注", model.MaxReviewCommentRunes+1)
	if _, errOut, code := cli(t, f.root, "node", "review", "rb-a", "--request-changes", "--target", "svc/a.go::F", "--note", longNote); code == 0 || !strings.Contains(errOut, "过长") {
		t.Fatalf("long review note not blocked: code=%d err=%s", code, errOut)
	}

	// 3. Agents may add standalone todos; structural todo rules still apply.
	t1 := jsonMap(t, mustCLI(t, f.root, "todo", "add", "T1", "--json"))["node"].(map[string]interface{})["id"].(string)
	t2 := jsonMap(t, mustCLI(t, f.root, "todo", "add", "T2", "--json"))["node"].(map[string]interface{})["id"].(string)
	if _, errOut, code := cli(t, f.root, "edge", "add", "--from", t1, "--to", t2); code == 0 || !strings.Contains(errOut, "TODO -> TODO") {
		t.Fatalf("todo -> todo edge not blocked: code=%d err=%s", code, errOut)
	}
	longEdgeNote := strings.Repeat("边", model.MaxEdgeNoteRunes+1)
	if _, errOut, code := cli(t, f.root, "edge", "add", "--from", t1, "--to", "rb-a", "--note", longEdgeNote); code == 0 || !strings.Contains(errOut, "过长") {
		t.Fatalf("long edge note not blocked: code=%d err=%s", code, errOut)
	}
	mustCLI(t, f.root, "edge", "add", "--from", t1, "--to", "rb-a", "--note", "DDL 先就绪")
}

func TestNodeReviewPRDRefStripsLeadingAt(t *testing.T) {
	f := setupCLI(t)
	// 与 `prd show` 一致：--prd-ref @p:3-2 等价于 p:3-2。
	mustCLI(t, f.root, "node", "review", "rb-a", "--request-changes", "--prd-ref", "@p:3-2", "--note", "按 @ 锚点口径校验")
	dag, err := f.store.LoadDAG()
	if err != nil {
		t.Fatal(err)
	}
	n := dag.Node("rb-a")
	if n == nil {
		t.Fatal("rb-a missing")
	}
	found := false
	for _, r := range n.ReviewNotes {
		if r.PRDRef == "@p:3-2" {
			t.Fatalf("review prd_ref kept leading @: %q", r.PRDRef)
		}
		if r.PRDRef == "p:3-2" {
			found = true
		}
	}
	if !found {
		t.Fatalf("review prd_ref = %+v, want p:3-2", n.ReviewNotes)
	}
}

func TestSessionIDClearedOnLeaveInProgressSoIdleMockedDispatches(t *testing.T) {
	f := setupCLI(t)
	mustCLI(t, f.root, "claim", "rb-a", "--session", "s-worker")
	mustCLI(t, f.root, "node", "update", "rb-a", "--status", "mocked")
	dag, _ := f.store.LoadDAG()
	if got := dag.Node("rb-a").SessionID; got != "" {
		t.Fatalf("expected SessionID cleared on leaving in_progress, got %q", got)
	}
	plan := jsonMap(t, mustCLI(t, f.root, "dispatch", "--max-parallel", "4", "--json"))
	found := false
	for _, raw := range plan["items"].([]interface{}) {
		if raw.(map[string]interface{})["node_id"] == "rb-a" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected idle mocked rb-a to be dispatchable, got %v", plan["items"])
	}
}

func TestNodeShowIncrementalUpdatePrdShowAndMultiBind(t *testing.T) {
	f := setupCLI(t)
	addSourceFixture(t, f)
	mustCLI(t, f.root, "node", "update", "rb-a", "--stale=true", "--reason", "上游变更待核", "--tag", "core", "--actor", "human")

	// 1. node list --stale --json includes stale_reason
	listOut := mustCLI(t, f.root, "node", "list", "--stale", "--json")
	listData := jsonMap(t, listOut)
	listed := listData["nodes"].([]interface{})
	if len(listed) != 1 || listed[0].(map[string]interface{})["stale_reason"] != "上游变更待核" {
		t.Fatalf("expected stale_reason in node list --stale, got %+v", listed)
	}

	// 2. node update incremental refs & tags (supports leading @) and blocks mixing
	mustCLI(t, f.root, "node", "update", "rb-a", "--add-prd-ref", "@meeting-review:1-1", "--add-tag", "urgent", "--add-tag", "api")
	mustCLI(t, f.root, "node", "update", "rb-a", "--rm-prd-ref", "p:1-3", "--rm-tag", "core")
	if _, _, code := cli(t, f.root, "node", "update", "rb-a", "--prd-ref", "p:1-2", "--add-prd-ref", "meeting-review:1-1"); code == 0 {
		t.Fatal("expected mixing --prd-ref and --add-prd-ref to fail")
	}
	if _, _, code := cli(t, f.root, "node", "update", "rb-a", "--tag", "x", "--add-tag", "y"); code == 0 {
		t.Fatal("expected mixing --tag and --add-tag to fail")
	}

	// 3. node show (single & multiple, text + json)
	showJSON := jsonMap(t, mustCLI(t, f.root, "node", "show", "rb-a", "--json"))
	nodeObj := showJSON["node"].(map[string]interface{})
	if nodeObj["stale_reason"] != "上游变更待核" {
		t.Fatalf("unexpected stale_reason in node show: %v", nodeObj["stale_reason"])
	}
	prdBlocks := showJSON["prd_blocks"].([]interface{})
	if len(prdBlocks) != 2 || prdBlocks[0].(map[string]interface{})["anchor"] != "p:1-2" || prdBlocks[1].(map[string]interface{})["anchor"] != "meeting-review:1-1" {
		t.Fatalf("expected [p:1-2, meeting-review:1-1] after incremental add/rm, got %v", prdBlocks)
	}
	multiOut := mustCLI(t, f.root, "node", "show", "rb-a", "rb-b", "--json")
	multiJSON := jsonMap(t, multiOut)
	if int(multiJSON["count"].(float64)) != 2 {
		t.Fatalf("expected 2 nodes in multi show, got %v", multiJSON)
	}

	// 4. prd show <anchor...> & --unmapped
	prdOut := jsonMap(t, mustCLI(t, f.root, "prd", "show", "@p:1-3", "meeting-review:1-1", "--json"))
	if int(prdOut["count"].(float64)) != 2 {
		t.Fatalf("expected 2 prd blocks, got %v", prdOut)
	}
	unmappedOut := jsonMap(t, mustCLI(t, f.root, "prd", "show", "--unmapped", "--json"))
	if int(unmappedOut["count"].(float64)) < 1 {
		t.Fatalf("expected p:3-2 in unmapped after removal from rb-a, got %v", unmappedOut)
	}

	// 5. multi-symbol bind in one call (repeatable --symbol and comma-separated)
	if _, _, code := cli(t, f.root, "bind", "rb-a", "--repo", "api", "--file", "svc/issue.go", "--symbol", "CreateIssue,CloseIssue", "--partial", "block", "--why", "multi"); code == 0 {
		t.Fatal("expected --partial with multiple symbols to be rejected")
	}
	if _, errOut, code := cli(t, f.root, "bind", "rb-a", "--repo", "api", "--file", "svc/issue.go", "--symbol", "CreateIssue", "--symbol", "NoSuchFunc", "--why", "bad"); code == 0 || !strings.Contains(errOut, "NoSuchFunc") {
		t.Fatalf("expected missing symbol hint for NoSuchFunc, got code=%d err=%s", code, errOut)
	}
	bindOut := mustCLI(t, f.root, "bind", "rb-a", "--repo", "api", "--file", "svc/issue.go", "--symbol", "CreateIssue,CloseIssue", "--why", "同一文件多符号")
	if !strings.Contains(bindOut, "批量挂载：新增 2 条") {
		t.Fatalf("unexpected multi-bind output:\n%s", bindOut)
	}
	showAfterBind := jsonMap(t, mustCLI(t, f.root, "node", "show", "rb-a", "--json"))
	if len(showAfterBind["bindings"].([]interface{})) != 2 {
		t.Fatalf("expected 2 bindings on rb-a, got %v", showAfterBind["bindings"])
	}
}

func TestClaimContextCompactRedlinesBindingsAndCheckIgnoredCap(t *testing.T) {
	f := setupCLI(t)
	// Make redline rb-c carry a description; claim must NOT dump raw PRD paragraphs of redlines.
	mustCLI(t, f.root, "node", "update", "rb-c", "--description", "归档功能明确排期下期", "--actor", "human")
	mustCLI(t, f.root, "node", "update", "rb-a", "--stale=true", "--reason", "补充口径新增一条", "--actor", "human")
	mustCLI(t, f.root, "bind", "rb-a", "--repo", "api", "--file", "svc/issue.go", "--symbol", "CreateIssue", "--why", "提单入口")

	claimOut := mustCLI(t, f.root, "claim", "rb-a", "--session", "s-ctx")
	for _, want := range []string{
		"stale_reason: 补充口径新增一条",
		"repos: api=api",
		"本节点已有绑定（bindings）",
		"api:svc/issue.go::CreateIssue [role=impl]",
		"归档功能明确排期下期",
		"--role impl|mock",
		"释放租约",
	} {
		if !strings.Contains(claimOut, want) {
			t.Fatalf("claim output missing %q:\n%s", want, claimOut)
		}
	}
	if strings.Contains(claimOut, "--role impl|mock|test") {
		t.Fatalf("claim output still contains contradictory impl|mock|test:\n%s", claimOut)
	}

	// Create 7 ignored test files in api repo; check text caps at 5 while JSON returns all 7.
	for i := 1; i <= 7; i++ {
		testutil.Write(t, filepath.Join(f.repoPath, "svc", fmt.Sprintf("extra_%d_test.go", i)), "package svc\n")
	}
	checkText := mustCLI(t, f.root, "check", "--all")
	if !strings.Contains(checkText, "已过滤文件 7 个") || !strings.Contains(checkText, "… 等共 7 个") {
		t.Fatalf("expected capped ignored summary in check text:\n%s", checkText)
	}
	checkJSON := jsonMap(t, mustCLI(t, f.root, "check", "--all", "--json"))
	if len(checkJSON["ignored_files"].([]interface{})) != 7 {
		t.Fatalf("expected all 7 ignored_files in json, got %v", checkJSON["ignored_files"])
	}
}

func TestRichContextToolsReviewPackNeighborsHistoryAndPrdSearch(t *testing.T) {
	f := setupCLI(t)
	addSourceFixture(t, f)
	mustCLI(t, f.root, "node", "update", "rb-a", "--description", "提单入口需校验标题与所属项目", "--add-prd-ref", "meeting-review:1-1", "--actor", "human")
	mustCLI(t, f.root, "ref", "add", "rb-a", "--title", "评审拍板", "--kind", "decision", "--quote", "先做主流程校验", "--actor", "human")
	mustCLI(t, f.root, "bind", "rb-a", "--repo", "api", "--file", "svc/issue.go", "--symbol", "CreateIssue", "--why", "主入口")

	// 1. node show --neighbors --history returns downstream rb-b, upstream bindings, and history events
	showOut := mustCLI(t, f.root, "node", "show", "rb-b", "--neighbors", "--history", "--json")
	showJSON := jsonMap(t, showOut)
	neighbors := showJSON["neighbors"].([]interface{})
	if len(neighbors) != 1 {
		t.Fatalf("expected 1 upstream neighbor on rb-b, got %v", neighbors)
	}
	nb := neighbors[0].(map[string]interface{})
	if nb["id"] != "rb-a" || nb["relation"] != "upstream" {
		t.Fatalf("unexpected neighbor: %v", nb)
	}
	nbBinds := nb["bindings"].([]interface{})
	if len(nbBinds) != 1 || nbBinds[0] != "api:svc/issue.go::CreateIssue" {
		t.Fatalf("expected neighbor bindings summary, got %v", nbBinds)
	}
	showText := mustCLI(t, f.root, "node", "show", "rb-a", "--history")
	if !strings.Contains(showText, "history (") {
		t.Fatalf("expected history section in node show output:\n%s", showText)
	}

	// 2. review-pack resolves supplemental source anchors without [MISSING] and includes description + refs + in_edges
	rpText := mustCLI(t, f.root, "review-pack", "rb-a")
	if strings.Contains(rpText, "[MISSING] meeting-review:1-1") {
		t.Fatalf("review-pack failed to resolve supplemental anchor:\n%s", rpText)
	}
	for _, want := range []string{"提单入口需校验标题与所属项目", "评审补充口径", "先做主流程校验"} {
		if !strings.Contains(rpText, want) {
			t.Fatalf("review-pack missing %q:\n%s", want, rpText)
		}
	}
	rpB := mustCLI(t, f.root, "review-pack", "rb-b")
	if !strings.Contains(rpB, "上游入边") || !strings.Contains(rpB, "rb-a") {
		t.Fatalf("review-pack for rb-b missing upstream edge:\n%s", rpB)
	}

	// 3. prd search finds hits across main prd.md and supplemental sources with node_ids
	searchJSON := jsonMap(t, mustCLI(t, f.root, "prd", "search", "审核发布", "--json"))
	if int(searchJSON["count"].(float64)) != 1 {
		t.Fatalf("expected 1 match for 审核发布, got %v", searchJSON)
	}
	mainSearch := jsonMap(t, mustCLI(t, f.root, "prd", "search", "创建工单", "--json"))
	if int(mainSearch["count"].(float64)) < 1 {
		t.Fatalf("expected main PRD search hit for 创建工单, got %v", mainSearch)
	}
}

func reviewNoteIDs(notes []model.ReviewNote) []string {
	out := make([]string, 0, len(notes))
	for _, r := range notes {
		out = append(out, r.ID)
	}
	return out
}

func TestNodeReviewResolveClosesOnlyRequestedNotes(t *testing.T) {
	f := setupCLI(t)
	mustCLI(t, f.root, "node", "review", "rb-a", "--request-changes", "--target", "api:svc/issue.go::CreateIssue", "--note", "第一条待修复")
	mustCLI(t, f.root, "node", "review", "rb-a", "--request-changes", "--target", "api:svc/issue.go::CloseIssue", "--note", "第二条待修复")

	dag, err := f.store.LoadDAG()
	if err != nil {
		t.Fatal(err)
	}
	ids := reviewNoteIDs(dag.Node("rb-a").ReviewNotes)
	if len(ids) != 2 {
		t.Fatalf("expected 2 notes, got %v", ids)
	}

	out := mustCLI(t, f.root, "node", "review", "rb-a", "--resolve", ids[0], "--json")
	got := jsonMap(t, out)
	if len(got["resolved"].([]interface{})) != 1 || got["resolved"].([]interface{})[0] != ids[0] {
		t.Fatalf("resolved = %v", got["resolved"])
	}
	if got["open_notes_remaining"].(float64) != 1 {
		t.Fatalf("remaining open = %v", got["open_notes_remaining"])
	}

	dag, _ = f.store.LoadDAG()
	notes := dag.Node("rb-a").ReviewNotes
	if notes[0].Status != "resolved" || notes[0].ResolvedAt == "" {
		t.Fatalf("first note not resolved: %+v", notes[0])
	}
	if notes[1].Status != "open" {
		t.Fatalf("second note should stay open: %+v", notes[1])
	}

	// Missing ids must fail loudly.
	if _, errOut, code := cli(t, f.root, "node", "review", "rb-a", "--resolve", "rv-99"); code == 0 || !strings.Contains(errOut, "不存在批注") {
		t.Fatalf("missing note id not rejected: code=%d err=%s", code, errOut)
	}

	// v0.6.0: human-authored notes can also be resolved by an agent after the fix.
	mustCLI(t, f.root, "node", "review", "rb-a", "--request-changes", "--note", "人类批注", "--actor", "human")
	dag, _ = f.store.LoadDAG()
	humanID := dag.Node("rb-a").ReviewNotes[len(dag.Node("rb-a").ReviewNotes)-1].ID
	mustCLI(t, f.root, "node", "review", "rb-a", "--resolve", humanID)
	dag, _ = f.store.LoadDAG()
	for _, r := range dag.Node("rb-a").ReviewNotes {
		if r.ID == humanID && r.Status != "resolved" {
			t.Fatalf("agent resolve did not close human note: %+v", r)
		}
	}
}

func TestNodeReviewMovePreservesHumanAuthorAndMarksStale(t *testing.T) {
	f := setupCLI(t)
	// Target already owns rv-01, forcing the moved note to get a fresh id.
	mustCLI(t, f.root, "node", "review", "rb-b", "--request-changes", "--note", "目标节点已有批注", "--actor", "human")
	mustCLI(t, f.root, "node", "update", "rb-b", "--status", "implemented")
	mustCLI(t, f.root, "node", "review", "rb-a", "--request-changes", "--note", "源节点人类批注", "--actor", "human")

	dag, err := f.store.LoadDAG()
	if err != nil {
		t.Fatal(err)
	}
	srcNote := dag.Node("rb-a").ReviewNotes[0]
	if srcNote.Author != "human" {
		t.Fatalf("source note author = %q", srcNote.Author)
	}

	out := mustCLI(t, f.root, "node", "review", "rb-a", "--move", srcNote.ID, "--to", "rb-b", "--json")
	got := jsonMap(t, out)
	moves := got["moved"].([]interface{})
	if len(moves) != 1 {
		t.Fatalf("moved = %v", moves)
	}
	mv := moves[0].(map[string]interface{})
	if mv["from"] != srcNote.ID || mv["to"] == srcNote.ID {
		t.Fatalf("expected id conflict remap, got %v", mv)
	}
	if got["stale_target"] != true {
		t.Fatalf("target should be stale after moving open note: %v", got)
	}

	dag, _ = f.store.LoadDAG()
	if len(dag.Node("rb-a").ReviewNotes) != 0 {
		t.Fatalf("source notes not removed: %+v", dag.Node("rb-a").ReviewNotes)
	}
	var moved *model.ReviewNote
	for i := range dag.Node("rb-b").ReviewNotes {
		r := &dag.Node("rb-b").ReviewNotes[i]
		if r.ID == mv["to"] {
			moved = r
		}
	}
	if moved == nil {
		t.Fatalf("moved note missing on target: %+v", dag.Node("rb-b").ReviewNotes)
	}
	if moved.Author != "human" || moved.Status != "open" || moved.Comment != srcNote.Comment || moved.CreatedAt != srcNote.CreatedAt {
		t.Fatalf("moved note lost fields: %+v", *moved)
	}
	if !dag.Node("rb-b").Stale || !strings.Contains(dag.Node("rb-b").StaleReason, "迁入未解决批注") {
		t.Fatalf("target stale state = %+v", dag.Node("rb-b"))
	}

	// v0.6.0: agents may resolve the moved human note after fixing it.
	mustCLI(t, f.root, "node", "review", "rb-b", "--resolve", moved.ID)
	dag, _ = f.store.LoadDAG()
	for _, r := range dag.Node("rb-b").ReviewNotes {
		if r.ID == moved.ID && r.Status != "resolved" {
			t.Fatalf("agent resolve did not close moved human note: %+v", r)
		}
	}

	if _, _, code := cli(t, f.root, "node", "review", "rb-a", "--move", "rv-01", "--to", "rb-a"); code == 0 {
		t.Fatal("moving to the same node should fail")
	}
	if _, _, code := cli(t, f.root, "node", "review", "rb-a", "--move", "rv-01"); code == 0 {
		t.Fatal("missing --to should fail")
	}
}

func TestNodeReviewRequestChangesCascadesStaleDownstream(t *testing.T) {
	f := setupCLI(t)
	mustCLI(t, f.root, "node", "update", "rb-b", "--status", "implemented")
	mustCLI(t, f.root, "node", "add", "--id", "rb-d", "--title", "待开发下游", "--scope", "mine", "--prd-ref", "p:3-2")
	mustCLI(t, f.root, "node", "add", "--id", "rb-e", "--title", "已审下游", "--scope", "mine", "--prd-ref", "p:3-2")
	mustCLI(t, f.root, "node", "update", "rb-e", "--status", "reviewed")
	mustCLI(t, f.root, "edge", "add", "--from", "rb-a", "--to", "rb-d")
	mustCLI(t, f.root, "edge", "add", "--from", "rb-a", "--to", "rb-e")

	out := mustCLI(t, f.root, "node", "review", "rb-a", "--request-changes", "--target", "api:svc/issue.go::CreateIssue", "--note", "上游返工", "--json")
	got := jsonMap(t, out)
	cascaded := got["cascaded_stale"].([]interface{})
	if len(cascaded) != 2 || cascaded[0] != "rb-b" || cascaded[1] != "rb-e" {
		t.Fatalf("cascaded_stale = %v", cascaded)
	}
	dag, _ := f.store.LoadDAG()
	for _, id := range []string{"rb-b", "rb-e"} {
		n := dag.Node(id)
		if !n.Stale || !strings.Contains(n.StaleReason, "上游节点 rb-a 被打回返工") {
			t.Fatalf("%s not cascaded stale: %+v", id, n)
		}
	}
	if dag.Node("rb-d").Stale {
		t.Fatalf("pending downstream should not be stale: %+v", dag.Node("rb-d"))
	}
}

func TestDetectReviewNoteWarnings(t *testing.T) {
	dag := &model.DAG{
		Nodes: []*model.Node{
			{
				ID: "rb-source", Title: "拆前节点", Scope: model.ScopeMine, Status: model.StatusImplemented,
				ReviewNotes: []model.ReviewNote{
					{ID: "rv-01", Author: "human", Status: "open", Target: "api:svc/issue.go::TicketScope.RunFirstQuery", Comment: "错位批注"},
					{ID: "rv-02", Author: "agent", Status: "resolved", Target: "api:svc/issue.go::TicketScope.RunFirstQuery", Comment: "已关闭"},
				},
			},
			{ID: "rb-other", Title: "拆后节点", Scope: model.ScopeMine, Status: model.StatusPending},
			{
				ID: "rb-done", Title: "已完成节点", Scope: model.ScopeMine, Status: model.StatusDone,
				ReviewNotes: []model.ReviewNote{{ID: "rv-03", Author: "human", Status: "open", Comment: "残留批注"}},
			},
			{
				ID: "rb-reviewed", Title: "已审节点", Scope: model.ScopeMine, Status: model.StatusReviewed,
				ReviewNotes: []model.ReviewNote{{ID: "rv-04", Author: "agent", Status: "open", Comment: "残留批注"}},
			},
			{
				ID: "rb-impl", Title: "实现完成待人类审", Scope: model.ScopeMine, Status: model.StatusImplemented,
				ReviewNotes: []model.ReviewNote{{ID: "rv-05", Author: "human", Status: "open", Comment: "正常待审"}},
			},
		},
	}
	bindings := &model.Bindings{Bindings: []model.Binding{
		{ID: "bd-01", NodeID: "rb-other", Repo: "api", File: "svc/issue.go", Symbol: "TicketScope.RunFirstQuery"},
	}}

	misplaced := detectMisplacedReviewNoteWarnings(dag, bindings)
	if len(misplaced) != 1 || misplaced[0].NodeID != "rb-source" || misplaced[0].Code != "misplaced_review_note" {
		t.Fatalf("misplaced warnings = %+v", misplaced)
	}
	msg := misplaced[0].Message
	for _, want := range []string{"rv-01", "TicketScope.RunFirstQuery", "rb-other", "reqboard node review rb-source --move rv-01 --to rb-other"} {
		if !strings.Contains(msg, want) {
			t.Fatalf("misplaced message missing %q: %s", want, msg)
		}
	}

	done := detectOpenReviewOnDoneWarnings(dag)
	if len(done) != 2 || done[0].NodeID != "rb-done" || done[1].NodeID != "rb-reviewed" {
		t.Fatalf("open_review_on_done warnings = %+v", done)
	}
	for _, w := range done {
		if w.Code != "open_review_on_done" || w.Severity != "warning" {
			t.Fatalf("unexpected warning: %+v", w)
		}
	}
	// implemented + human note must never be flagged.
	for _, w := range done {
		if w.NodeID == "rb-impl" {
			t.Fatalf("implemented node should not be flagged: %+v", w)
		}
	}
}

func TestReviewNoteWarningsSurfaceInStatusAndCheck(t *testing.T) {
	f := setupCLI(t)
	dag, err := f.store.LoadDAG()
	if err != nil {
		t.Fatal(err)
	}
	dag.Node("rb-a").Status = model.StatusDone
	dag.Node("rb-a").ReviewNotes = append(dag.Node("rb-a").ReviewNotes, model.ReviewNote{
		ID: "rv-01", Author: "human", Status: "open", Target: "api:svc/issue.go::CloseIssue", Comment: "错位批注",
	})
	dag.Node("rb-b").Status = model.StatusDone
	dag.Node("rb-b").ReviewNotes = append(dag.Node("rb-b").ReviewNotes, model.ReviewNote{
		ID: "rv-02", Author: "human", Status: "open", Comment: "完成后残留",
	})
	if err := f.store.SaveDAG(dag); err != nil {
		t.Fatal(err)
	}
	bindings, err := f.store.LoadBindings()
	if err != nil {
		t.Fatal(err)
	}
	bindings.Bindings = append(bindings.Bindings, model.Binding{
		ID: "bd-01", NodeID: "rb-b", Repo: "api", File: "svc/issue.go", Symbol: "CloseIssue", Role: model.RoleImpl, Why: "测试夹具",
	})
	if err := f.store.SaveBindings(bindings); err != nil {
		t.Fatal(err)
	}

	warningCodes := func(payload map[string]interface{}) map[string]string {
		out := map[string]string{}
		raw, _ := payload["dag_warnings"].([]interface{})
		for _, item := range raw {
			w, _ := item.(map[string]interface{})
			if w == nil {
				continue
			}
			out[w["code"].(string)] = w["node_id"].(string)
		}
		return out
	}

	statusCodes := warningCodes(jsonMap(t, mustCLI(t, f.root, "status", "--json")))
	if statusCodes["misplaced_review_note"] != "rb-a" {
		t.Fatalf("status missing misplaced warning: %v", statusCodes)
	}
	if statusCodes["open_review_on_done"] != "rb-b" {
		t.Fatalf("status missing open-on-done warning: %v", statusCodes)
	}

	checkCodes := warningCodes(jsonMap(t, mustCLI(t, f.root, "check", "--all", "--json")))
	if checkCodes["misplaced_review_note"] != "rb-a" || checkCodes["open_review_on_done"] != "rb-b" {
		t.Fatalf("check missing review-note warnings: %v", checkCodes)
	}
}

func TestPRDInitReinitRequiresExplicitFlagAndUndoRestoresAnchors(t *testing.T) {
	f := setupCLI(t)
	before, err := f.store.ReadFile("prd.md")
	if err != nil {
		t.Fatal(err)
	}
	reinitPath := filepath.Join(f.root, "prd_reinit.md")
	testutil.Write(t, reinitPath, "# 工单可见性需求\n\n## 1 提单\n\n- 重建后的唯一条款。\n")

	// Existing anchors are only rebuilt via the explicit --reinit-anchors flag.
	// A generic --force must not silently bypass this safety check.
	for _, args := range [][]string{
		{"prd", "init", reinitPath, "--force"},
		{"prd", "init", reinitPath},
	} {
		_, errOut, code := cli(t, f.root, args...)
		if code == 0 || !strings.Contains(errOut, "prd sync") {
			t.Fatalf("%v should be blocked with sync guidance, code=%d err=%s", args, code, errOut)
		}
		if got, _ := f.store.ReadFile("prd.md"); string(got) != string(before) {
			t.Fatalf("%v mutated prd.md", args)
		}
	}

	// v0.6.0 removes the human actor wall: any actor may rebuild anchors when
	// explicitly passing --reinit-anchors, and one undo restores the old PRD.
	mustCLI(t, f.root, "prd", "init", reinitPath, "--reinit-anchors")
	rebuilt, _ := f.store.ReadFile("prd.md")
	if string(rebuilt) == string(before) || !strings.Contains(string(rebuilt), "重建后的唯一条款") {
		t.Fatalf("reinit did not rebuild prd.md:\n%s", rebuilt)
	}
	mustCLI(t, f.root, "undo")
	restored, _ := f.store.ReadFile("prd.md")
	if string(restored) != string(before) {
		t.Fatalf("undo did not restore old prd.md:\nwant:\n%s\ngot:\n%s", before, restored)
	}
}

func TestPRDSyncUndoRestoresPRDAndDAGAtomically(t *testing.T) {
	f := setupCLI(t)
	prdBefore, err := f.store.ReadFile("prd.md")
	if err != nil {
		t.Fatal(err)
	}
	dagBefore, err := f.store.ReadFile("dag.json")
	if err != nil {
		t.Fatal(err)
	}

	newMD := strings.Replace(prdMarkdown, "- 用户可创建工单。", "- 用户可创建工单（需实名）。", 1)
	newPath := filepath.Join(f.root, "prd_undo.md")
	testutil.Write(t, newPath, newMD)
	mustCLI(t, f.root, "prd", "sync", newPath)

	prdAfter, _ := f.store.ReadFile("prd.md")
	dagAfter, _ := f.store.ReadFile("dag.json")
	if string(prdAfter) == string(prdBefore) || string(dagAfter) == string(dagBefore) {
		t.Fatal("prd sync did not change prd.md/dag.json")
	}

	mustCLI(t, f.root, "undo")
	prdRestored, _ := f.store.ReadFile("prd.md")
	dagRestored, _ := f.store.ReadFile("dag.json")
	if string(prdRestored) != string(prdBefore) {
		t.Fatalf("undo prd.md mismatch:\nwant:\n%s\ngot:\n%s", prdBefore, prdRestored)
	}
	if string(dagRestored) != string(dagBefore) {
		t.Fatalf("undo dag.json mismatch:\nwant:\n%s\ngot:\n%s", dagBefore, dagRestored)
	}

	mustCLI(t, f.root, "redo")
	prdRedone, _ := f.store.ReadFile("prd.md")
	dagRedone, _ := f.store.ReadFile("dag.json")
	if string(prdRedone) != string(prdAfter) || string(dagRedone) != string(dagAfter) {
		t.Fatal("redo did not restore the post-sync prd.md + dag.json")
	}
}
