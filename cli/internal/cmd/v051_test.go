package cmd

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPRDIgnoreSupportsSupplementalSourceAndFiltersSearchClaimReviewDone(t *testing.T) {
	f := setupCLI(t)
	srcText := "# 评审纪要\n\n- 错误结论：确认方式枚举 1 为线下、2 为线上（已被后续纠偏）。\n- 有效结论：保留幂等键校验。\n"
	mustCLI(t, f.root, "source", "add", "--id", "meeting-err", "--title", "评审纪要", "--kind", "meeting", "--text", srcText, "--actor", "human")

	// Find the anchor for the superseded enum conclusion.
	searchBefore := jsonMap(t, mustCLI(t, f.root, "prd", "search", "错误结论", "--json"))
	if int(searchBefore["count"].(float64)) != 1 {
		t.Fatalf("expected 1 hit before ignore, got %v", searchBefore)
	}
	badAnchor := searchBefore["matches"].([]interface{})[0].(map[string]interface{})["anchor"].(string)
	if !strings.HasPrefix(badAnchor, "meeting-err:") {
		t.Fatalf("unexpected source anchor %q", badAnchor)
	}

	// Create a mine node anchored ONLY to badAnchor.
	mustCLI(t, f.root, "node", "add", "--id", "rb-enum", "--title", "确认方式枚举", "--scope", "mine", "--prd-ref", badAnchor)

	// Mark the superseded source paragraph as ignored (supports leading @).
	mustCLI(t, f.root, "prd", "ignore", "@"+badAnchor)

	// 1. prd search skips ignored source paragraph by default, unless --include-ignored.
	searchAfter := jsonMap(t, mustCLI(t, f.root, "prd", "search", "错误结论", "--json"))
	if int(searchAfter["count"].(float64)) != 0 || int(searchAfter["skipped_ignored"].(float64)) != 1 {
		t.Fatalf("ignored source paragraph should be filtered from prd search: %v", searchAfter)
	}
	searchInc := jsonMap(t, mustCLI(t, f.root, "prd", "search", "错误结论", "--include-ignored", "--json"))
	if int(searchInc["count"].(float64)) != 1 {
		t.Fatalf("--include-ignored should return ignored paragraph: %v", searchInc)
	}

	// The superseded paragraph cannot authorize a claim or completion.
	for _, action := range []string{"claim", "done"} {
		if _, errOut, code := cli(t, f.root, action, "rb-enum"); code == 0 || !strings.Contains(errOut, "missing_source_basis") {
			t.Fatalf("%s accepted an ignored source: code=%d err=%s", action, code, errOut)
		}
	}
	mustCLI(t, f.root, "node", "update", "rb-enum", "--add-prd-ref", "p:1-2")
	for _, action := range []string{"claim", "review-pack"} {
		brief := filepath.Join(t.TempDir(), action+".md")
		mustCLI(t, f.root, action, "rb-enum", "--out", brief)
		raw, err := os.ReadFile(brief)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(raw), badAnchor) || strings.Contains(string(raw), "1 为线下") {
			t.Fatalf("%s leaked the ignored source:\n%s", action, raw)
		}
	}

	// 4. --undo restores it cleanly, and plan patch prd_ignore also accepts source anchors.
	mustCLI(t, f.root, "prd", "ignore", badAnchor, "--undo")
	searchRestored := jsonMap(t, mustCLI(t, f.root, "prd", "search", "错误结论", "--json"))
	if int(searchRestored["count"].(float64)) != 1 {
		t.Fatalf("expected unignored source paragraph to reappear in search: %v", searchRestored)
	}
	if _, errOut, code := cliStdin(t, f.root, `{"prd_ignore":["`+badAnchor+`"]}`, "plan", "patch", "-"); code != 0 {
		t.Fatalf("plan patch prd_ignore failed on source anchor: %s", errOut)
	}
}
