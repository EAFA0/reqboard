package prd

import (
	"strings"
	"testing"
)

const samplePRD = `# 工单可见性需求

## 3.1 提单

### 3.1.1 基础提单
- 用户可创建工单。
- 创建工单需校验标题与所属项目。

### 3.1.2 归档
归档不在本期范围。

| 场景 | 规则 |
| --- | --- |
| 公开工单 | 提交后可见 |
| 草稿工单 | 发布后可见 |

` + "```go\n// <!-- @p:fake-anchor -->\nfunc Demo() {}\n```\n" + `
## 3.2 查询
工单列表需要展示状态。
`

func TestParseAnchorsStable(t *testing.T) {
	doc, err := Parse([]byte(samplePRD))
	if err != nil {
		t.Fatal(err)
	}
	if len(doc.Blocks) == 0 {
		t.Fatal("no blocks")
	}
	anchors := doc.Anchors()
	want := []string{"p:h1-1", "p:3.1-1", "p:3.1.1-1", "p:3.1.1-2", "p:3.1.1-3", "p:3.1.2-1", "p:3.1.2-2", "p:3.1.2-3", "p:3.1.2-4", "p:3.1.2-5", "p:3.1.2-6", "p:3.2-1", "p:3.2-2"}
	if len(anchors) != len(want) {
		t.Fatalf("anchors = %v, want %d entries", anchors, len(want))
	}
	for i := range want {
		if anchors[i] != want[i] {
			t.Fatalf("anchor[%d] = %q, want %q (all=%v)", i, anchors[i], want[i], anchors)
		}
	}
	// Anchor-like text inside a code fence must survive as content.
	found := false
	for _, b := range doc.Blocks {
		if b.Kind == KindCode && strings.Contains(b.Text, "@p:fake-anchor") {
			found = true
		}
	}
	if !found {
		t.Fatal("code fence lost anchor-like content")
	}

	rendered := doc.Render()
	again, err := Parse(rendered)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(again.Anchors(), ",") != strings.Join(anchors, ",") {
		t.Fatalf("anchors not stable across render/parse:\n%s", rendered)
	}
	// Table separator must be preserved inside the header block.
	if !strings.Contains(string(rendered), "| 场景 | 规则 |\n| --- | --- |") {
		t.Fatalf("table separator lost:\n%s", rendered)
	}
}

func TestSyncModifiedAddedDeleted(t *testing.T) {
	oldDoc, err := Parse([]byte(samplePRD))
	if err != nil {
		t.Fatal(err)
	}
	newMarkdown := strings.Replace(samplePRD, "- 创建工单需校验标题与所属项目。", "- 创建工单需校验标题、所属项目与标签配额。", 1)
	newMarkdown = strings.Replace(newMarkdown, "工单列表需要展示状态。", "工单列表需要展示状态与筛选。", 1)
	newMarkdown += "\n### 3.3 新增规则\n这是新增段落。\n"
	newMarkdown = strings.Replace(newMarkdown, "归档不在本期范围。\n", "", 1)
	newDoc, err := Parse([]byte(newMarkdown))
	if err != nil {
		t.Fatal(err)
	}
	res := Sync(oldDoc, newDoc)
	if len(res.Modified) != 2 {
		t.Fatalf("modified = %d (%+v), want 2", len(res.Modified), res.Modified)
	}
	if len(res.Added) == 0 {
		t.Fatal("expected added blocks")
	}
	if len(res.Deleted) != 1 {
		t.Fatalf("deleted = %d, want 1", len(res.Deleted))
	}
	if res.Deleted[0].Anchor != "p:3.1.2-2" {
		t.Fatalf("deleted anchor = %s, want p:3.1.2-2", res.Deleted[0].Anchor)
	}
	// Modified anchors must be preserved.
	for _, p := range res.Modified {
		if p.Old.Anchor != p.New.Anchor {
			t.Fatalf("anchor changed on modify: %s -> %s", p.Old.Anchor, p.New.Anchor)
		}
	}
	// The deleted paragraph's anchor must not be reused.
	for _, b := range newDoc.Blocks {
		if b.Anchor == "p:3.1.2-2" && strings.Contains(b.Text, "新增") {
			t.Fatalf("reused deleted anchor: %+v", b)
		}
	}
}

func TestSyncHeadingRenameKeepsChildrenAnchors(t *testing.T) {
	oldMarkdown := "# 需求\n\n## 3.1 提单\n\n- 用户可以创建工单。\n- 创建工单需校验标题与所属项目。\n"
	newMarkdown := "# 需求\n\n## 3.1 提单流程\n\n- 用户可以创建工单。\n- 创建工单需校验标题与所属项目。\n"
	oldDoc, _ := Parse([]byte(oldMarkdown))
	newDoc, _ := Parse([]byte(newMarkdown))
	res := Sync(oldDoc, newDoc)
	if len(res.Modified) != 1 {
		t.Fatalf("modified = %d, want 1 (heading only): %+v", len(res.Modified), res.Modified)
	}
	if res.Modified[0].Old.Anchor != res.Modified[0].New.Anchor {
		t.Fatal("heading anchor not preserved")
	}
	for _, b := range newDoc.Blocks {
		if strings.HasPrefix(b.Text, "- ") {
			if b.Anchor == "" || strings.Contains(b.Anchor, "~") {
				t.Fatalf("child anchor not preserved: %+v", b)
			}
		}
	}
	// Children must keep their old anchors.
	if newDoc.Blocks[2].Anchor != oldDoc.Blocks[2].Anchor || newDoc.Blocks[3].Anchor != oldDoc.Blocks[3].Anchor {
		t.Fatalf("child anchors changed: old=%v new=%v", oldDoc.Anchors(), newDoc.Anchors())
	}
}

func TestSyncWhitespaceOnlyIsUnchanged(t *testing.T) {
	oldMarkdown := "## 1 规则\n\n工单必须校验项目。\n"
	newMarkdown := "## 1 规则\n\n工单必须校验项目。   \n"
	oldDoc, _ := Parse([]byte(oldMarkdown))
	newDoc, _ := Parse([]byte(newMarkdown))
	res := Sync(oldDoc, newDoc)
	if len(res.Modified) != 0 || len(res.Added) != 0 || len(res.Deleted) != 0 {
		t.Fatalf("whitespace-only change should be unchanged: %+v", res)
	}
}

func TestSimilarity(t *testing.T) {
	if Similarity("工单必须校验项目", "工单必须校验项目") != 1 {
		t.Fatal("identical similarity != 1")
	}
	if Similarity("工单必须校验项目", "完全不同的内容") >= 0.4 {
		t.Fatal("unrelated text scored too high")
	}
	if Similarity("工单必须校验项目", "工单必须校验项目与流转规则") <= 0.5 {
		t.Fatal("near-identical text scored too low")
	}
}

func TestParseListContinuation(t *testing.T) {
	md := "## 1 规则\n\n- 第一条规则\n  续行内容\n- 第二条规则\n"
	doc, _ := Parse([]byte(md))
	if len(doc.Blocks) != 3 {
		t.Fatalf("blocks = %d, want 3: %+v", len(doc.Blocks), doc.Blocks)
	}
	if !strings.Contains(doc.Blocks[1].Text, "续行内容") {
		t.Fatalf("list continuation lost: %+v", doc.Blocks[1])
	}
}

func TestInitWithPrefixGeneratesNamespaceAnchors(t *testing.T) {
	md := "## 1 评审\n\n- 先按补充口径实现。\n- 保留原文。\n"
	doc, err := InitWithPrefix([]byte(md), "meeting-review")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"meeting-review:1-1", "meeting-review:1-2", "meeting-review:1-3"}
	if got := doc.Anchors(); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("anchors = %v, want %v", got, want)
	}
	// The generic parser must round-trip any namespace losslessly.
	again, err := Parse(doc.Render())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(again.Anchors(), ",") != strings.Join(want, ",") {
		t.Fatalf("round-trip anchors = %v", again.Anchors())
	}
	if again.Blocks[0].Text != doc.Blocks[0].Text {
		t.Fatalf("round-trip text changed: %q", again.Blocks[0].Text)
	}
}

func TestSyncWithPrefixKeepsNamespaceOnModifiedAndAdded(t *testing.T) {
	oldDoc, err := InitWithPrefix([]byte("## 1 评审\n\n- 先按补充口径实现。\n- 保留。\n"), "mt")
	if err != nil {
		t.Fatal(err)
	}
	newRaw := []byte("## 1 评审\n\n- 先按补充口径实现（含永久删除）。\n- 保留。\n- 新增。\n")
	res, err := SyncWithPrefix(oldDoc, newRaw, "mt")
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Modified) != 1 || len(res.Added) != 1 {
		t.Fatalf("modified=%d added=%d", len(res.Modified), len(res.Added))
	}
	if res.Modified[0].New.Anchor != res.Modified[0].Old.Anchor {
		t.Fatalf("modified anchor changed: %s -> %s", res.Modified[0].Old.Anchor, res.Modified[0].New.Anchor)
	}
	for _, b := range res.Document.Blocks {
		if !strings.HasPrefix(b.Anchor, "mt:") {
			t.Fatalf("anchor %q escaped the mt namespace", b.Anchor)
		}
	}
	if strings.Contains(res.Added[0].Anchor, "p:") {
		t.Fatalf("added block reused the main p namespace: %s", res.Added[0].Anchor)
	}
}

func TestParseWithPrefixRejectsInvalidPrefix(t *testing.T) {
	if _, err := ParseWithPrefix([]byte("x"), "bad prefix"); err == nil {
		t.Fatal("invalid prefix not rejected")
	}
}
