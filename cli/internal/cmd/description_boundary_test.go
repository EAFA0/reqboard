package cmd

import (
	"strings"
	"testing"

	"reqboard/internal/model"
)

func TestDescriptionAndSummaryLengthLimits(t *testing.T) {
	f := setupCLI(t)

	longDesc := strings.Repeat("文", model.MaxDescRunes+1)
	if _, errOut, code := cli(t, f.root, "node", "update", "rb-a", "--description", longDesc); code == 0 || !strings.Contains(errOut, "过长") {
		t.Fatalf("description over %d runes not blocked: code=%d err=%s", model.MaxDescRunes, code, errOut)
	}
	mustCLI(t, f.root, "node", "update", "rb-a", "--description", strings.Repeat("文", model.MaxDescRunes))

	longSummary := strings.Repeat("进", model.MaxSummaryRunes+1)
	if _, errOut, code := cli(t, f.root, "node", "update", "rb-a", "--summary", longSummary); code == 0 || !strings.Contains(errOut, "过长") {
		t.Fatalf("summary over %d runes not blocked: code=%d err=%s", model.MaxSummaryRunes, code, errOut)
	}
	mustCLI(t, f.root, "node", "update", "rb-a", "--summary", strings.Repeat("进", model.MaxSummaryRunes))
}

func TestDescriptionLifecycleGuard(t *testing.T) {
	f := setupCLI(t)

	// pending / proposed keep the old behavior: silent description rewrite allowed.
	mustCLI(t, f.root, "node", "update", "rb-a", "--description", "稳定定义 A")
	mustCLI(t, f.root, "node", "update", "rb-a", "--description", "稳定定义 A2")
	mustCLI(t, f.root, "node", "update", "rb-b", "--status", "proposed", "--description", "稳定定义 B")
	mustCLI(t, f.root, "node", "update", "rb-b", "--description", "稳定定义 B2")

	// human actors may always redefine.
	mustCLI(t, f.root, "node", "update", "rb-b", "--status", "implemented")
	mustCLI(t, f.root, "node", "update", "rb-b", "--description", "稳定定义 B3", "--actor", "human")

	// Non-human rewrites are blocked in execution/post-planning states.
	mustCLI(t, f.root, "node", "update", "rb-a", "--description", "稳定定义 A3")
	for _, status := range []string{"mocked", "implemented", "reviewed", "changes_requested"} {
		mustCLI(t, f.root, "node", "update", "rb-a", "--status", status)
		_, errOut, code := cli(t, f.root, "node", "update", "rb-a", "--description", "改写 "+status)
		if code == 0 || !strings.Contains(errOut, "--redefine") {
			t.Fatalf("status %s: non-human description rewrite not blocked: code=%d err=%s", status, code, errOut)
		}
	}
	mustCLI(t, f.root, "node", "update", "rb-a", "--description", "重新定义 A", "--redefine")
	// summary is the supported progress channel in execution states.
	mustCLI(t, f.root, "node", "update", "rb-a", "--summary", "当前进展：实现完成，等待复核")

	// done nodes are protected too; prerequisite scope can enter done directly.
	out := mustCLI(t, f.root, "node", "add", "--title", "外部契约", "--scope", "external", "--description", "外部契约稳定定义", "--json")
	id := jsonMap(t, out)["node"].(map[string]interface{})["id"].(string)
	mustCLI(t, f.root, "node", "update", id, "--status", "done")
	if _, errOut, code := cli(t, f.root, "node", "update", id, "--description", "外部契约改写"); code == 0 || !strings.Contains(errOut, "--redefine") {
		t.Fatalf("done: non-human description rewrite not blocked: code=%d err=%s", code, errOut)
	}
	mustCLI(t, f.root, "node", "update", id, "--description", "外部契约重定义", "--redefine")

	// Empty descriptions stay writable so agents can fill the contract once.
	mustCLI(t, f.root, "node", "update", "rb-c", "--status", "implemented")
	mustCLI(t, f.root, "node", "update", "rb-c", "--description", "范围外归档行为")
}
