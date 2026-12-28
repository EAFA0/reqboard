package cmd

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"reqboard/internal/model"
	"reqboard/internal/testutil"
)

func TestClaimOutWritesPureBusinessBriefAndCompactReceipt(t *testing.T) {
	f := setupCLI(t)
	briefPath := filepath.Join(t.TempDir(), "nested", "rb-a.md")

	stdout := mustCLI(t, f.root, "claim", "rb-a", "--session", "orch-1", "--out", briefPath)
	if !strings.Contains(stdout, "brief_file:") || !strings.Contains(stdout, briefPath) {
		t.Fatalf("expected compact receipt with brief_file, got:\n%s", stdout)
	}
	if strings.Contains(stdout, "—— 需求原文") || strings.Contains(stdout, "—— 锚定 PRD 原文") {
		t.Fatalf("stdout with --out should stay compact and not inline PRD text:\n%s", stdout)
	}

	raw, err := os.ReadFile(briefPath)
	if err != nil {
		t.Fatalf("expected brief file at %s: %v", briefPath, err)
	}
	brief := string(raw)
	for _, want := range []string{
		"# 任务简报：",
		"rb-a",
		"—— 需求原文",
		"## 任务与回报",
		"控制面由调度者维护",
		"增量功能若需改写共享主干控制流或既有兄弟模块行为（非纯注册/接线/透传）且未明确授权，先停手回报确认，不自行推断下沉",
	} {
		if !strings.Contains(brief, want) {
			t.Fatalf("pure brief missing %q:\n%s", want, brief)
		}
	}
	for _, forbid := range []string{
		"reqboard bind",
		"reqboard check",
		"reqboard done",
		"reqboard propose",
		"reqboard node update",
	} {
		if strings.Contains(brief, forbid) {
			t.Fatalf("pure brief must not contain CLI write instruction %q:\n%s", forbid, brief)
		}
	}

	// Verify claim still mutated status & lease properly.
	dag, err := f.store.LoadDAG()
	if err != nil {
		t.Fatal(err)
	}
	if n := dag.Node("rb-a"); n.Status != model.StatusInProgress || n.SessionID != "orch-1" {
		t.Fatalf("unexpected node state after claim --out: status=%s session=%s", n.Status, n.SessionID)
	}

	// JSON mode exposes brief_file.
	briefPath2 := filepath.Join(t.TempDir(), "rb-a-json.md")
	payload := jsonMap(t, mustCLI(t, f.root, "claim", "rb-a", "--out", briefPath2, "--json"))
	if got, _ := payload["brief_file"].(string); got != briefPath2 {
		t.Fatalf("expected brief_file=%s in json, got %q", briefPath2, got)
	}
}

func TestClaimOutRequiresPathWithoutMutatingState(t *testing.T) {
	f := setupCLI(t)
	_, _, code := cli(t, f.root, "claim", "rb-a", "--out")
	if code == 0 {
		t.Fatal("expected non-zero exit when --out has no path")
	}
	dag, derr := f.store.LoadDAG()
	if derr != nil {
		t.Fatal(derr)
	}
	if n := dag.Node("rb-a"); n.Status != model.StatusPending {
		t.Fatalf("failed claim --out must not mutate node status, got %s", n.Status)
	}
}

func TestClaimEmitsOneEventAndUndoesLeaseAndNodeTogether(t *testing.T) {
	f := setupCLI(t)
	mustCLI(t, f.root, "claim", "rb-a", "--session", "worker-1", "--lease", "api:svc/**")
	events, err := f.store.Events(0)
	if err != nil {
		t.Fatal(err)
	}
	var details []string
	for _, event := range events {
		if event.Action == "claim" && event.NodeID == "rb-a" {
			details = append(details, event.Detail)
		}
	}
	if len(details) != 1 || details[0] != "session=worker-1" {
		t.Fatalf("one claim should emit one event with the session, got %v", details)
	}
	mustCLI(t, f.root, "undo")
	dag, err := f.store.LoadDAG()
	if err != nil {
		t.Fatal(err)
	}
	bindings, err := f.store.LoadBindings()
	if err != nil {
		t.Fatal(err)
	}
	node := dag.Node("rb-a")
	if node.Status != model.StatusPending || node.SessionID != "" || bindings.LeaseFor(node.ID) != nil {
		t.Fatalf("one undo must restore node and lease: %+v, %+v", node, bindings.Leases)
	}
}

func TestReviewPackOutWritesPureBriefAndCompactReceipt(t *testing.T) {
	f := setupCLI(t)
	testutil.Write(t, filepath.Join(f.repoPath, "svc", "feat.go"), "package svc\n\nfunc HandleOrder() int { return 42 }\n")
	mustCLI(t, f.root, "bind", "rb-a", "--repo", "api", "--file", "svc/feat.go", "--symbol", "HandleOrder", "--role", "impl", "--why", "core logic")

	briefPath := filepath.Join(t.TempDir(), "rv", "rb-a.md")
	stdout := mustCLI(t, f.root, "review-pack", "rb-a", "--out", briefPath)
	if !strings.Contains(stdout, "brief_file:") || !strings.Contains(stdout, briefPath) {
		t.Fatalf("expected compact receipt with brief_file, got:\n%s", stdout)
	}
	if strings.Contains(stdout, "func HandleOrder") {
		t.Fatalf("stdout with --out should stay compact and not inline diff hunks:\n%s", stdout)
	}

	raw, err := os.ReadFile(briefPath)
	if err != nil {
		t.Fatalf("expected review brief at %s: %v", briefPath, err)
	}
	brief := string(raw)
	for _, want := range []string{
		"# 代码审查数据包：",
		"HandleOrder",
		"## 只读审查",
		"控制面由调度者维护",
		"区分纯注册/接线/透传与改写共享控制流或既有兄弟模块行为",
		"不得以“必要接入点”放行",
	} {
		if !strings.Contains(brief, want) {
			t.Fatalf("review brief missing %q:\n%s", want, brief)
		}
	}
	for _, forbid := range []string{
		"reqboard bind",
		"reqboard node review",
	} {
		if strings.Contains(brief, forbid) {
			t.Fatalf("review brief must not contain CLI command %q:\n%s", forbid, brief)
		}
	}

	// JSON mode exposes brief_file.
	briefPath2 := filepath.Join(t.TempDir(), "rv-json.md")
	payload := jsonMap(t, mustCLI(t, f.root, "review-pack", "rb-a", "--out", briefPath2, "--json"))
	if got, _ := payload["brief_file"].(string); got != briefPath2 {
		t.Fatalf("expected brief_file=%s in json, got %q", briefPath2, got)
	}

	// Missing --out value fails cleanly.
	if _, _, code := cli(t, f.root, "review-pack", "rb-a", "--out"); code == 0 {
		t.Fatal("expected non-zero exit when review-pack --out has no path")
	}
}
