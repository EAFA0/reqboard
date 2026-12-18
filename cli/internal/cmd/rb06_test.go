package cmd

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"reqboard/internal/audit"
	"reqboard/internal/testutil"
)

// setupVerificationFixture creates a verification node (tag e2e) bound to the
// CreateIssue symbol so code association can be checked.
func setupVerificationFixture(t *testing.T) (*fixture, string) {
	t.Helper()
	f := setupCLI(t)
	out := mustCLI(t, f.root, "node", "add",
		"--title", "Acceptance run", "--scope", "mine", "--prd-ref", "p:1-2", "--tag", "e2e", "--json")
	id := jsonMap(t, out)["node"].(map[string]interface{})["id"].(string)
	mustCLI(t, f.root, "bind", id,
		"--repo", "api", "--file", "svc/issue.go", "--symbol", "CreateIssue", "--role", "impl", "--why", "verify create")
	return f, id
}

func writeIssueBody(t *testing.T, f *fixture, body string) {
	t.Helper()
	testutil.Write(t, filepath.Join(f.repoPath, "svc/issue.go"),
		"package svc\n\nfunc CreateIssue() string {\n\treturn \""+body+"\"\n}\n\nfunc CloseIssue() string {\n\treturn \"cancel\"\n}\n")
}

func nodeFingerprint(t *testing.T, f *fixture, id string) string {
	t.Helper()
	cfg, _ := f.store.LoadConfig()
	dag, _ := f.store.LoadDAG()
	bindings, _ := f.store.LoadBindings()
	rep := audit.Run(cfg, f.root, dag, bindings, audit.Options{All: true})
	fp, bound, err := audit.NodeFingerprint(rep, bindings, dag, id)
	if err != nil {
		t.Fatalf("fingerprint %s: %v", id, err)
	}
	if bound == 0 || fp == "" {
		t.Fatalf("no fingerprint computed for %s (repos=%+v)", id, rep.Repos)
	}
	return fp
}

func TestVerificationConclusionBlocks(t *testing.T) {
	f, id := setupVerificationFixture(t)
	writeIssueBody(t, f, "new")

	cases := []struct {
		name     string
		evidence string
		wantCode string
	}{
		{"scoped with gap", `{"verdict":"PASS_SCOPED","remaining_gaps":["scenario B not executed"]}`, "verification_residual"},
		{"scoped only", `{"verdict":"PASS_SCOPED"}`, "verification_not_passed"},
		{"unknown verdict", `{"verdict":"BYPASS"}`, "verification_not_passed"},
		{"null verdict", `{"verdict":null}`, "verification_not_passed"},
		{"empty verdict", `{"verdict":""}`, "verification_not_passed"},
		{"pass synonym", `{"verdict":"PASSED"}`, "verification_not_passed"},
		{"pass without code", `{"verdict":"PASS"}`, "verification_code_unbound"},
		{"non_pass item", `{"non_pass":true}`, "verification_not_passed"},
		{"nested fail under pass", `{"verdict":"PASS","conclusion":{"verdict":"FAIL"}}`, "verification_evidence_unreadable"},
	}
	for _, tc := range cases {
		out, errOut, code := cli(t, f.root, "done", id, "--evidence", tc.evidence)
		if code == 0 {
			t.Fatalf("%s: done should be blocked, stdout=%s", tc.name, out)
		}
		if !strings.Contains(errOut, tc.wantCode) {
			t.Fatalf("%s: expected %s in gate output, got:\n%s", tc.name, tc.wantCode, errOut)
		}
	}
}

func TestVerificationFingerprintSuccessAndDrift(t *testing.T) {
	f, id := setupVerificationFixture(t)
	writeIssueBody(t, f, "new")

	fp := nodeFingerprint(t, f, id)
	mustCLI(t, f.root, "done", id, "--evidence", fmt.Sprintf(`{"verdict":"PASS","code_fingerprint":%q}`, fp))

	// Same evidence now refers to stale code; check must surface the drift both
	// workspace-wide and for the single node.
	writeIssueBody(t, f, "changed-after-verification")

	out, _, code := cli(t, f.root, "check", "--all", "--json")
	if code == 0 {
		t.Fatalf("check --all must fail on code drift:\n%s", out)
	}
	if !strings.Contains(out, "verification_code_changed") {
		t.Fatalf("check --all missing verification_code_changed:\n%s", out)
	}
	out, _, code = cli(t, f.root, "check", "--node", id, "--json")
	if code == 0 || !strings.Contains(out, "verification_code_changed") {
		t.Fatalf("check --node missing verification_code_changed (code=%d):\n%s", code, out)
	}
}

func TestVerificationCommitAssociation(t *testing.T) {
	// HEAD matches but the working tree moved past it: the commit cannot prove
	// the current content.
	f, id := setupVerificationFixture(t)
	writeIssueBody(t, f, "new")
	head := strings.TrimSpace(testutil.Git(t, f.repoPath, "rev-parse", "HEAD"))
	_, errOut, code := cli(t, f.root, "done", id, "--evidence", fmt.Sprintf(`{"verdict":"PASS","commit":%q}`, head))
	if code == 0 || !strings.Contains(errOut, "verification_code_changed") {
		t.Fatalf("uncommitted change past HEAD must fail code association (code=%d):\n%s", code, errOut)
	}

	// Commit the change so HEAD contains the verified content: now it passes.
	f2, id2 := setupVerificationFixture(t)
	writeIssueBody(t, f2, "new")
	testutil.Commit(t, f2.repoPath, "impl create issue")
	head2 := strings.TrimSpace(testutil.Git(t, f2.repoPath, "rev-parse", "HEAD"))
	mustCLI(t, f2.root, "done", id2, "--evidence", fmt.Sprintf(`{"verdict":"PASS","commit":%q}`, head2))
}

// setupPureAcceptanceFixture builds impl (owns code) -> accept (tag e2e, owns no
// code) so acceptance can inherit the implementation's code ownership.
func setupPureAcceptanceFixture(t *testing.T) (f *fixture, implID, acceptID string) {
	t.Helper()
	f = setupCLI(t)
	out := mustCLI(t, f.root, "node", "add",
		"--title", "Implement create issue", "--scope", "mine", "--prd-ref", "p:1-2", "--json")
	implID = jsonMap(t, out)["node"].(map[string]interface{})["id"].(string)
	mustCLI(t, f.root, "bind", implID,
		"--repo", "api", "--file", "svc/issue.go", "--symbol", "CreateIssue", "--role", "impl", "--why", "impl")
	out = mustCLI(t, f.root, "node", "add",
		"--title", "Acceptance run", "--scope", "mine", "--prd-ref", "p:1-3", "--tag", "e2e", "--json")
	acceptID = jsonMap(t, out)["node"].(map[string]interface{})["id"].(string)
	mustCLI(t, f.root, "edge", "add", "--from", implID, "--to", acceptID, "--kind", "hard")
	return f, implID, acceptID
}

// setupBareAcceptanceFixture builds an acceptance node with no code ownership at
// all, so only an explicit repo+commit in the report can prove the version.
func setupBareAcceptanceFixture(t *testing.T) (*fixture, string) {
	t.Helper()
	f := setupCLI(t)
	out := mustCLI(t, f.root, "node", "add",
		"--title", "Acceptance run", "--scope", "mine", "--prd-ref", "p:1-3", "--tag", "e2e", "--json")
	id := jsonMap(t, out)["node"].(map[string]interface{})["id"].(string)
	return f, id
}

func TestPureAcceptanceUsesHardDependencyCode(t *testing.T) {
	f, implID, acceptID := setupPureAcceptanceFixture(t)
	writeIssueBody(t, f, "new")
	testutil.Commit(t, f.repoPath, "impl create issue")
	head := strings.TrimSpace(testutil.Git(t, f.repoPath, "rev-parse", "HEAD"))
	mustCLI(t, f.root, "done", implID)

	// The acceptance node owns no code, so ownership falls back to its direct
	// hard dependency; the commit containing the current file proves the version.
	mustCLI(t, f.root, "done", acceptID, "--evidence", fmt.Sprintf(`{"verdict":"PASS","commit":%q}`, head))

	// The same fallback works for a fingerprint computed from the dependency.
	f2, impl2, accept2 := setupPureAcceptanceFixture(t)
	writeIssueBody(t, f2, "new")
	testutil.Commit(t, f2.repoPath, "impl create issue")
	mustCLI(t, f2.root, "done", impl2)
	fp := nodeFingerprint(t, f2, accept2)
	mustCLI(t, f2.root, "done", accept2, "--evidence", fmt.Sprintf(`{"verdict":"PASS","code_fingerprint":%q}`, fp))

	// Drift after capture must still block the acceptance node.
	writeIssueBody(t, f2, "changed-after-verification")
	out, _, code := cli(t, f2.root, "check", "--node", accept2, "--json")
	if code == 0 || !strings.Contains(out, "verification_code_changed") {
		t.Fatalf("drift must block pure acceptance node (code=%d):\n%s", code, out)
	}
}

func TestVerificationFingerprintIncludesHardUpstreamWithOwnTestBinding(t *testing.T) {
	f := setupCLI(t)
	out := mustCLI(t, f.root, "node", "add",
		"--title", "Implement create issue", "--scope", "mine", "--prd-ref", "p:1-2", "--json")
	implID := jsonMap(t, out)["node"].(map[string]interface{})["id"].(string)
	mustCLI(t, f.root, "bind", implID,
		"--repo", "api", "--file", "svc/issue.go", "--symbol", "CreateIssue", "--role", "impl", "--why", "impl")

	out = mustCLI(t, f.root, "node", "add",
		"--title", "Acceptance run", "--scope", "mine", "--prd-ref", "p:1-3", "--tag", "e2e", "--json")
	acceptID := jsonMap(t, out)["node"].(map[string]interface{})["id"].(string)
	mustCLI(t, f.root, "edge", "add", "--from", implID, "--to", acceptID, "--kind", "hard")

	testutil.Write(t, filepath.Join(f.repoPath, "svc/accept_test.go"),
		"package svc\n\nimport \"testing\"\n\nfunc TestCreateIssueAcceptance(t *testing.T) {}\n")
	mustCLI(t, f.root, "bind", acceptID,
		"--repo", "api", "--file", "svc/accept_test.go", "--symbol", "TestCreateIssueAcceptance", "--role", "test", "--why", "acceptance test")

	writeIssueBody(t, f, "new")
	testutil.Commit(t, f.repoPath, "impl create issue with acceptance test")
	mustCLI(t, f.root, "done", implID)

	fp := nodeFingerprint(t, f, acceptID)
	mustCLI(t, f.root, "done", acceptID, "--evidence", fmt.Sprintf(`{"verdict":"PASS","code_fingerprint":%q}`, fp))

	// Changing only the upstream implementation file must change the acceptance
	// fingerprint even though the acceptance node has its own test binding.
	writeIssueBody(t, f, "changed-after-verification")
	fp2 := nodeFingerprint(t, f, acceptID)
	if fp2 == fp {
		t.Fatalf("acceptance fingerprint did not change after upstream implementation edit")
	}
	outCheck, _, code := cli(t, f.root, "check", "--node", acceptID, "--json")
	if code == 0 || !strings.Contains(outCheck, "verification_code_changed") {
		t.Fatalf("upstream implementation drift must invalidate old PASS (code=%d):\n%s", code, outCheck)
	}
}

func TestPureAcceptanceRepoCommitProof(t *testing.T) {
	f, id := setupBareAcceptanceFixture(t)
	writeIssueBody(t, f, "new")
	testutil.Commit(t, f.repoPath, "impl create issue")
	head := strings.TrimSpace(testutil.Git(t, f.repoPath, "rev-parse", "HEAD"))

	// No bindings and no dependencies: an explicit repo+commit proves the repo is
	// still checked out at the captured commit with a clean tracked tree.
	mustCLI(t, f.root, "done", id, "--evidence", fmt.Sprintf(`{"verdict":"PASS","repo":"api","commit":%q}`, head))

	// A tracked change after capture must invalidate that proof.
	writeIssueBody(t, f, "changed-after-verification")
	out, _, code := cli(t, f.root, "check", "--node", id, "--json")
	if code == 0 || !strings.Contains(out, "verification_code_changed") {
		t.Fatalf("dirty tree after repo+commit capture must block (code=%d):\n%s", code, out)
	}
}

func TestRawJSONEvidenceIsNotBlocked(t *testing.T) {
	f, id := setupVerificationFixture(t)
	writeIssueBody(t, f, "new")
	// A plain log/test JSON dump is ordinary evidence, not a structured
	// conclusion, so it must not trigger the verification protocol.
	mustCLI(t, f.root, "done", id, "--evidence", `{"level":"info","msg":"ran the suite"}`)
}

func TestUnreadableJSONEvidenceBlocks(t *testing.T) {
	f, id := setupVerificationFixture(t)
	writeIssueBody(t, f, "new")
	_, errOut, code := cli(t, f.root, "done", id, "--evidence", "does-not-exist.json")
	if code == 0 || !strings.Contains(errOut, "verification_evidence_unreadable") {
		t.Fatalf("missing json conclusion must block (code=%d):\n%s", code, errOut)
	}
}

func TestSettleCompleteBlocksScopedConclusion(t *testing.T) {
	f, id := setupVerificationFixture(t)
	writeIssueBody(t, f, "new")

	spec := map[string]interface{}{
		"complete": []map[string]interface{}{{
			"node_id":  id,
			"evidence": []string{`{"verdict":"PASS_SCOPED","remaining_gaps":["scenario B not executed"]}`},
		}},
	}
	raw, _ := json.Marshal(spec)
	path := filepath.Join(t.TempDir(), "settle.json")
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	out := mustCLI(t, f.root, "settle", "--batch", path, "--json")
	if !strings.Contains(out, "verification_residual") {
		t.Fatalf("settle complete should report verification_residual:\n%s", out)
	}
	outcomes := jsonMap(t, out)["outcomes"].([]interface{})
	if len(outcomes) != 1 || outcomes[0].(map[string]interface{})["action"] != "implemented" {
		t.Fatalf("blocked complete should fall back to implemented:\n%s", out)
	}
}

func TestSettleReviewAutoDoneRequiresPassingConclusion(t *testing.T) {
	f, id := setupVerificationFixture(t)
	writeIssueBody(t, f, "new")
	fp := nodeFingerprint(t, f, id)

	spec := map[string]interface{}{
		"review": []map[string]interface{}{{
			"node_id":   id,
			"pass":      true,
			"auto_done": true,
			"evidence":  []string{fmt.Sprintf(`{"verdict":"PASS","code_fingerprint":%q}`, fp)},
		}},
	}
	raw, _ := json.Marshal(spec)
	path := filepath.Join(t.TempDir(), "settle-review.json")
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	out := mustCLI(t, f.root, "settle", "--batch", path, "--json")
	outcomes := jsonMap(t, out)["outcomes"].([]interface{})
	if len(outcomes) != 1 || outcomes[0].(map[string]interface{})["action"] != "done" {
		t.Fatalf("review pass + auto_done with a valid conclusion should reach done:\n%s", out)
	}
}

func nodeEvidence(t *testing.T, f *fixture, id string) (trace, tests, extra []string) {
	t.Helper()
	out := mustCLI(t, f.root, "node", "show", id, "--json")
	node := jsonMap(t, out)["node"].(map[string]interface{})
	ev, _ := node["evidence"].(map[string]interface{})
	strs := func(key string) []string {
		raw, _ := ev[key].([]interface{})
		var out []string
		for _, v := range raw {
			if s, ok := v.(string); ok {
				out = append(out, s)
			}
		}
		return out
	}
	return strs("trace_ids"), strs("test_cases"), strs("extra")
}

// MF-1: an already-done node can re-verify; --replace-evidence drops stale
// conclusions while preserving trace/test/note evidence.
func TestReverifyReplaceSupersedesStaleConclusion(t *testing.T) {
	f, id := setupVerificationFixture(t)
	writeIssueBody(t, f, "new")
	testutil.Commit(t, f.repoPath, "impl create issue")
	headA := strings.TrimSpace(testutil.Git(t, f.repoPath, "rev-parse", "HEAD"))
	mustCLI(t, f.root, "done", id,
		"--evidence", fmt.Sprintf(`{"verdict":"PASS","commit":%q}`, headA),
		"--evidence", "trace_id:trace-1", "--evidence", "test:TestCreateIssue")

	writeIssueBody(t, f, "newer")
	testutil.Commit(t, f.repoPath, "update create issue")
	headB := strings.TrimSpace(testutil.Git(t, f.repoPath, "rev-parse", "HEAD"))

	out := mustCLI(t, f.root, "done", id,
		"--evidence", fmt.Sprintf(`{"verdict":"PASS","commit":%q}`, headB),
		"--replace-evidence", "--json")
	if jsonMap(t, out)["status"] != "done" {
		t.Fatalf("re-verification with replacement should stay done:\n%s", out)
	}
	trace, tests, extra := nodeEvidence(t, f, id)
	joined := strings.Join(extra, "\n")
	if strings.Contains(joined, headA) {
		t.Fatalf("stale conclusion with commit %s must be replaced:\n%s", headA, joined)
	}
	if !strings.Contains(joined, headB) {
		t.Fatalf("new conclusion with commit %s missing:\n%s", headB, joined)
	}
	if len(trace) != 1 || trace[0] != "trace-1" {
		t.Fatalf("trace evidence must be preserved, got %v", trace)
	}
	if len(tests) != 1 || tests[0] != "TestCreateIssue" {
		t.Fatalf("test evidence must be preserved, got %v", tests)
	}
}

// MF-1: without explicit replacement the stale conclusion still blocks, so a
// new PASS cannot silently mask an outdated one.
func TestReverifyWithoutReplaceKeepsStaleConclusion(t *testing.T) {
	f, id := setupVerificationFixture(t)
	writeIssueBody(t, f, "new")
	testutil.Commit(t, f.repoPath, "impl create issue")
	headA := strings.TrimSpace(testutil.Git(t, f.repoPath, "rev-parse", "HEAD"))
	mustCLI(t, f.root, "done", id, "--evidence", fmt.Sprintf(`{"verdict":"PASS","commit":%q}`, headA))

	writeIssueBody(t, f, "newer")
	testutil.Commit(t, f.repoPath, "update create issue")
	headB := strings.TrimSpace(testutil.Git(t, f.repoPath, "rev-parse", "HEAD"))
	_, errOut, code := cli(t, f.root, "done", id, "--evidence", fmt.Sprintf(`{"verdict":"PASS","commit":%q}`, headB))
	if code == 0 || !strings.Contains(errOut, "verification_code_changed") {
		t.Fatalf("stale conclusion must keep blocking without --replace-evidence (code=%d):\n%s", code, errOut)
	}
}

// MF-1: a failed re-verification of an already-done node must reopen it instead
// of leaving a stale done state.
func TestReverifyFailureReopensDoneNode(t *testing.T) {
	f, id := setupVerificationFixture(t)
	writeIssueBody(t, f, "new")
	testutil.Commit(t, f.repoPath, "impl create issue")
	head := strings.TrimSpace(testutil.Git(t, f.repoPath, "rev-parse", "HEAD"))
	mustCLI(t, f.root, "done", id, "--evidence", fmt.Sprintf(`{"verdict":"PASS","commit":%q}`, head))

	_, errOut, code := cli(t, f.root, "done", id,
		"--evidence", `{"verdict":"PASS_SCOPED","remaining_gaps":["regression"]}`, "--replace-evidence")
	if code == 0 || !strings.Contains(errOut, "verification_not_passed") {
		t.Fatalf("failing re-verification must return an error (code=%d):\n%s", code, errOut)
	}
	out := mustCLI(t, f.root, "node", "show", id, "--json")
	node := jsonMap(t, out)["node"].(map[string]interface{})
	if node["status"] == "done" {
		t.Fatalf("failed re-verification must not leave the node done:\n%s", out)
	}
	if node["status"] != "implemented" {
		t.Fatalf("failed re-verification should reopen as implemented, got %v", node["status"])
	}
}

// MF-1: settle complete honours replace_evidence and does not hide failure.
func TestSettleCompleteReplaceEvidence(t *testing.T) {
	f, id := setupVerificationFixture(t)
	writeIssueBody(t, f, "new")
	testutil.Commit(t, f.repoPath, "impl create issue")
	headA := strings.TrimSpace(testutil.Git(t, f.repoPath, "rev-parse", "HEAD"))
	mustCLI(t, f.root, "done", id, "--evidence", fmt.Sprintf(`{"verdict":"PASS","commit":%q}`, headA))

	writeIssueBody(t, f, "newer")
	testutil.Commit(t, f.repoPath, "update create issue")
	headB := strings.TrimSpace(testutil.Git(t, f.repoPath, "rev-parse", "HEAD"))

	spec := map[string]interface{}{
		"complete": []map[string]interface{}{{
			"node_id":          id,
			"replace_evidence": true,
			"evidence":         []string{fmt.Sprintf(`{"verdict":"PASS","commit":%q}`, headB)},
		}},
	}
	raw, _ := json.Marshal(spec)
	path := filepath.Join(t.TempDir(), "settle-replace.json")
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	out := mustCLI(t, f.root, "settle", "--batch", path, "--json")
	outcomes := jsonMap(t, out)["outcomes"].([]interface{})
	if len(outcomes) != 1 || outcomes[0].(map[string]interface{})["action"] != "done" {
		t.Fatalf("settle replace_evidence should reach done:\n%s", out)
	}
	_, _, extra := nodeEvidence(t, f, id)
	if strings.Contains(strings.Join(extra, "\n"), headA) {
		t.Fatalf("settle replace_evidence must drop the stale conclusion:\n%v", extra)
	}
	events, err := f.store.Events(0)
	if err != nil {
		t.Fatal(err)
	}
	audited := false
	for _, e := range events {
		if e.Action == "evidence.replace" && strings.Contains(e.Detail, headA) {
			audited = true
			break
		}
	}
	if !audited {
		t.Fatalf("settle must audit which evidence was replaced (commit %s), events=%+v", headA, events)
	}
}

// MF-1: settle review.auto_done also audits the evidence it replaces.
func TestSettleReviewAutoDoneReplaceAudit(t *testing.T) {
	f, id := setupVerificationFixture(t)
	writeIssueBody(t, f, "new")
	persistFailingConclusion(t, f, id)
	fp := nodeFingerprint(t, f, id)

	spec := map[string]interface{}{
		"review": []map[string]interface{}{{
			"node_id":          id,
			"pass":             true,
			"auto_done":        true,
			"replace_evidence": true,
			"evidence":         []string{fmt.Sprintf(`{"verdict":"PASS","code_fingerprint":%q}`, fp)},
		}},
	}
	raw, _ := json.Marshal(spec)
	path := filepath.Join(t.TempDir(), "settle-review-replace.json")
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	out := mustCLI(t, f.root, "settle", "--batch", path, "--json")
	outcomes := jsonMap(t, out)["outcomes"].([]interface{})
	if len(outcomes) != 1 || outcomes[0].(map[string]interface{})["action"] != "done" {
		t.Fatalf("review.auto_done replace_evidence should reach done:\n%s", out)
	}
	events, err := f.store.Events(0)
	if err != nil {
		t.Fatal(err)
	}
	audited := false
	for _, e := range events {
		if e.Action == "evidence.replace" && strings.Contains(e.Detail, `"verdict":"FAIL"`) {
			audited = true
			break
		}
	}
	if !audited {
		t.Fatalf("review.auto_done must audit which evidence was replaced, events=%+v", events)
	}
}

// MF-2: free-form "[note] ..." evidence is ordinary and must not block.
func TestNoteEvidenceDoesNotBlock(t *testing.T) {
	f, id := setupVerificationFixture(t)
	writeIssueBody(t, f, "new")
	mustCLI(t, f.root, "done", id, "--evidence", "[note] ran the acceptance suite manually")
}

// MF-3: a raw report whose verdicts are nested must stay ordinary evidence.
func TestNestedReportDoesNotBlock(t *testing.T) {
	f, id := setupVerificationFixture(t)
	writeIssueBody(t, f, "new")
	mustCLI(t, f.root, "done", id, "--evidence", `{"results":[{"verdict":"FAIL"}],"total":1}`)
}

// MF-4: the fingerprint command produces a value usable in a conclusion, and
// fails clearly when the node owns no code.
func TestFingerprintCommand(t *testing.T) {
	f, id := setupVerificationFixture(t)
	writeIssueBody(t, f, "new")
	out := mustCLI(t, f.root, "fingerprint", id, "--json")
	fp, _ := jsonMap(t, out)["fingerprint"].(string)
	if fp == "" {
		t.Fatalf("fingerprint command returned no fingerprint:\n%s", out)
	}
	mustCLI(t, f.root, "done", id, "--evidence", fmt.Sprintf(`{"verdict":"PASS","code_fingerprint":%q}`, fp))

	bare, bareID := setupBareAcceptanceFixture(t)
	_, errOut, code := cli(t, bare.root, "fingerprint", bareID)
	if code == 0 || !strings.Contains(errOut, "no bound code") {
		t.Fatalf("fingerprint without bindings must fail clearly (code=%d):\n%s", code, errOut)
	}
}

// MF-5: check counts every verification violation, not just the node count.
func TestCheckCountsVerificationViolations(t *testing.T) {
	f, id := setupVerificationFixture(t)
	writeIssueBody(t, f, "new")
	spec := map[string]interface{}{
		"complete": []map[string]interface{}{{
			"node_id":  id,
			"evidence": []string{`{"verdict":"FAIL"}`, `{"verdict":"PASS_SCOPED"}`},
		}},
	}
	raw, _ := json.Marshal(spec)
	path := filepath.Join(t.TempDir(), "settle-count.json")
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	mustCLI(t, f.root, "settle", "--batch", path, "--json")

	out, _, code := cli(t, f.root, "check", "--node", id, "--json")
	if code == 0 {
		t.Fatalf("check must fail with verification violations:\n%s", out)
	}
	m := jsonMap(t, out)
	if got := m["verification_violations"].(float64); got != 2 {
		t.Fatalf("verification_violations = %v, want 2 (actual violations, not node count)", got)
	}
	if got := m["verification_nodes"].(float64); got != 1 {
		t.Fatalf("verification_nodes = %v, want 1", got)
	}
}

func sliceContains(items []string, want string) bool {
	for _, s := range items {
		if s == want {
			return true
		}
	}
	return false
}

// persistFailingConclusion seeds a node with an old failing conclusion plus
// ordinary test evidence, simulating a previously-recorded FAIL that a later
// replacement must not silently erase.
func persistFailingConclusion(t *testing.T, f *fixture, id string) {
	t.Helper()
	spec := map[string]interface{}{
		"complete": []map[string]interface{}{{
			"node_id":  id,
			"evidence": []string{`{"verdict":"FAIL","remaining_gaps":["regression"]}`, "test:TestCreateIssue"},
		}},
	}
	raw, _ := json.Marshal(spec)
	path := filepath.Join(t.TempDir(), "settle-seed.json")
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	mustCLI(t, f.root, "settle", "--batch", path, "--json")
}

// A replacement that deletes an old conclusion must itself carry a new
// structured conclusion; raw-only or empty replacements are rejected before any
// mutation so the old failing fact survives.
func TestReplaceEvidenceRequiresNewConclusion(t *testing.T) {
	f, id := setupVerificationFixture(t)
	writeIssueBody(t, f, "new")
	persistFailingConclusion(t, f, id)

	cases := [][]string{
		{"--replace-evidence", "--evidence", "test:OtherTest"},
		{"--replace-evidence"},
		{"--replace-evidence", "--evidence", `{"level":"info"}`},
	}
	for _, args := range cases {
		full := append([]string{"done", id}, args...)
		_, errOut, code := cli(t, f.root, full...)
		if code == 0 {
			t.Fatalf("replacement %v without a new structured conclusion must be rejected:\n%s", args, errOut)
		}
		if !strings.Contains(errOut, "structured conclusion") {
			t.Fatalf("rejection %v must explain the missing conclusion:\n%s", args, errOut)
		}
		_, _, extra := nodeEvidence(t, f, id)
		if !sliceContains(extra, `{"verdict":"FAIL","remaining_gaps":["regression"]}`) {
			t.Fatalf("illegal replacement %v must preserve the old failing conclusion, extra=%v", args, extra)
		}
	}
	out := mustCLI(t, f.root, "node", "show", id, "--json")
	if jsonMap(t, out)["node"].(map[string]interface{})["status"] == "done" {
		t.Fatalf("illegal replacement must not mark the node done:\n%s", out)
	}
}

// A legal replacement records exactly which evidence was dropped in the audit
// log so the replacement can be reconstructed later.
func TestReplaceEvidenceAuditAndSuccess(t *testing.T) {
	f, id := setupVerificationFixture(t)
	writeIssueBody(t, f, "new")
	persistFailingConclusion(t, f, id)
	fp := nodeFingerprint(t, f, id)

	mustCLI(t, f.root, "done", id,
		"--replace-evidence", "--evidence", fmt.Sprintf(`{"verdict":"PASS","code_fingerprint":%q}`, fp), "--json")

	events, err := f.store.Events(0)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, e := range events {
		if e.Action == "evidence.replace" && strings.Contains(e.Detail, `"verdict":"FAIL"`) {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("audit log must record the replaced evidence, events=%+v", events)
	}
}

// settle complete must apply the same replacement guard atomically.
func TestSettleCompleteReplaceRequiresNewConclusion(t *testing.T) {
	f, id := setupVerificationFixture(t)
	writeIssueBody(t, f, "new")
	persistFailingConclusion(t, f, id)

	spec := map[string]interface{}{
		"complete": []map[string]interface{}{{
			"node_id":          id,
			"replace_evidence": true,
			"evidence":         []string{"test:OtherTest"},
		}},
	}
	raw, _ := json.Marshal(spec)
	path := filepath.Join(t.TempDir(), "settle-illegal.json")
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	out, _, code := cli(t, f.root, "settle", "--batch", path, "--json")
	if code == 0 || !strings.Contains(out, "structured conclusion") {
		t.Fatalf("settle complete illegal replacement must be rejected (code=%d):\n%s", code, out)
	}
	_, _, extra := nodeEvidence(t, f, id)
	if !sliceContains(extra, `{"verdict":"FAIL","remaining_gaps":["regression"]}`) {
		t.Fatalf("settle complete illegal replacement must preserve old facts, extra=%v", extra)
	}
}

// settle review.auto_done must apply the same replacement guard.
func TestSettleReviewAutoDoneReplaceRequiresNewConclusion(t *testing.T) {
	f, id := setupVerificationFixture(t)
	writeIssueBody(t, f, "new")
	persistFailingConclusion(t, f, id)

	spec := map[string]interface{}{
		"review": []map[string]interface{}{{
			"node_id":          id,
			"pass":             true,
			"auto_done":        true,
			"replace_evidence": true,
			"evidence":         []string{"test:OtherTest"},
		}},
	}
	raw, _ := json.Marshal(spec)
	path := filepath.Join(t.TempDir(), "settle-review-illegal.json")
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	out, _, code := cli(t, f.root, "settle", "--batch", path, "--json")
	if code == 0 || !strings.Contains(out, "structured conclusion") {
		t.Fatalf("settle review.auto_done illegal replacement must be rejected (code=%d):\n%s", code, out)
	}
	_, _, extra := nodeEvidence(t, f, id)
	if !sliceContains(extra, `{"verdict":"FAIL","remaining_gaps":["regression"]}`) {
		t.Fatalf("settle review.auto_done illegal replacement must preserve old facts, extra=%v", extra)
	}
}
