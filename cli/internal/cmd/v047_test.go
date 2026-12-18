package cmd

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"reqboard/internal/testutil"
)

func gitCommitAs(t *testing.T, repo, authorName, authorEmail, committerName, committerEmail, msg string) {
	t.Helper()
	testutil.Git(t, repo, "add", "-A")
	cmd := exec.Command("git", "-C", repo, "commit", "-q", "-m", msg)
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME="+authorName,
		"GIT_AUTHOR_EMAIL="+authorEmail,
		"GIT_COMMITTER_NAME="+committerName,
		"GIT_COMMITTER_EMAIL="+committerEmail,
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git commit as %s failed: %v\n%s", authorEmail, err, string(out))
	}
}

func bucketSymbols(t *testing.T, payload map[string]interface{}, bucket string) map[string][]string {
	t.Helper()
	buckets, _ := payload["buckets"].(map[string]interface{})
	raw, _ := buckets[bucket].([]interface{})
	res := map[string][]string{}
	for _, item := range raw {
		e, _ := item.(map[string]interface{})
		if e == nil {
			continue
		}
		sym, _ := e["symbol"].(string)
		var authors []string
		if rawAuthors, ok := e["authors"].([]interface{}); ok {
			for _, a := range rawAuthors {
				if s, ok := a.(string); ok {
					authors = append(authors, s)
				}
			}
		}
		res[sym] = authors
	}
	return res
}

func TestAuthorFilterSeparatesColleagueCommitsAndSurvivesRebase(t *testing.T) {
	f := setupCLI(t)
	testutil.Git(t, f.repoPath, "config", "user.name", "Me Dev")
	testutil.Git(t, f.repoPath, "config", "user.email", "me@example.com")
	testutil.Git(t, f.repoPath, "checkout", "-q", "-b", "feat/shared")

	// Colleague commits a standalone file; committer is set to Me Dev to
	// simulate a rebased shared branch (Author must win over Committer).
	testutil.Write(t, filepath.Join(f.repoPath, "svc", "alice.go"), "package svc\n\nfunc AliceFeature() int { return 1 }\n")
	gitCommitAs(t, f.repoPath, "Alice", "alice@example.com", "Me Dev", "me@example.com", "alice feature")

	// Default only_my_commits=true: AliceFeature goes to other_authors, violations=0.
	out, errOut, code := cli(t, f.root, "check", "--all", "--json")
	if code != 0 {
		t.Fatalf("check should pass when only colleague commits exist: code=%d out=%s err=%s", code, out, errOut)
	}
	payload := jsonMap(t, out)
	if v := payload["violations"].(float64); v != 0 {
		t.Fatalf("expected 0 violations, got %v", v)
	}
	if orphans := bucketSymbols(t, payload, "orphan"); len(orphans) != 0 {
		t.Fatalf("expected 0 orphans, got %v", orphans)
	}
	others := bucketSymbols(t, payload, "other_authors")
	if authors, ok := others["AliceFeature"]; !ok || len(authors) != 1 || authors[0] != "Alice" {
		t.Fatalf("expected AliceFeature attributed to Alice in other_authors, got %v", others)
	}

	// Text output explains the hidden colleague count transparently.
	textOut := mustCLI(t, f.root, "check", "--all")
	if !strings.Contains(textOut, "已按提交人隐藏他人未归属改动 1 处（Alice）") {
		t.Fatalf("expected transparent other-author notice in check output:\n%s", textOut)
	}

	// One-off --all-authors moves AliceFeature back into orphan.
	allOut, _, allCode := cli(t, f.root, "check", "--all", "--all-authors", "--json")
	if allCode == 0 {
		t.Fatalf("expected violations with --all-authors, got exit 0:\n%s", allOut)
	}
	allOrphans := bucketSymbols(t, jsonMap(t, allOut), "orphan")
	if authors, ok := allOrphans["AliceFeature"]; !ok || len(authors) != 1 || authors[0] != "Alice" {
		t.Fatalf("expected AliceFeature in orphan under --all-authors, got %v", allOrphans)
	}

	// Explicit binding always stays visible in attributed regardless of author.
	mustCLI(t, f.root, "bind", "rb-a", "--repo", "api", "--file", "svc/alice.go", "--symbol", "AliceFeature", "--role", "impl", "--why", "adopted")
	boundPayload := jsonMap(t, mustCLI(t, f.root, "check", "--all", "--json"))
	attr := bucketSymbols(t, boundPayload, "attributed")
	if authors, ok := attr["AliceFeature"]; !ok || len(authors) != 1 || authors[0] != "Alice" {
		t.Fatalf("bound colleague symbol must stay in attributed with author label, got %v", attr)
	}
	if others := bucketSymbols(t, boundPayload, "other_authors"); len(others) != 0 {
		t.Fatalf("bound symbol should not appear in other_authors, got %v", others)
	}
}

func TestAuthorFilterMixedFileBlamesPerSymbol(t *testing.T) {
	f := setupCLI(t)
	testutil.Git(t, f.repoPath, "config", "user.name", "Me Dev")
	testutil.Git(t, f.repoPath, "config", "user.email", "me@example.com")
	testutil.Git(t, f.repoPath, "checkout", "-q", "-b", "feat/mixed")

	// Alice adds AliceHelper to an existing file.
	testutil.Write(t, filepath.Join(f.repoPath, "svc", "issue.go"),
		"package svc\n\nfunc CreateIssue() string {\n\treturn \"old\"\n}\n\nfunc CloseIssue() string {\n\treturn \"cancel\"\n}\n\nfunc AliceHelper() string {\n\treturn \"alice\"\n}\n")
	gitCommitAs(t, f.repoPath, "Alice", "alice@example.com", "Alice", "alice@example.com", "alice adds helper")

	// Me commits MyCommitted to the SAME file.
	testutil.Write(t, filepath.Join(f.repoPath, "svc", "issue.go"),
		"package svc\n\nfunc CreateIssue() string {\n\treturn \"old\"\n}\n\nfunc CloseIssue() string {\n\treturn \"cancel\"\n}\n\nfunc AliceHelper() string {\n\treturn \"alice\"\n}\n\nfunc MyCommitted() string {\n\treturn \"mine\"\n}\n")
	gitCommitAs(t, f.repoPath, "Me Dev", "me@example.com", "Me Dev", "me@example.com", "me adds committed func")

	// Me also leaves MyUncommitted in the working tree of the SAME file.
	testutil.Write(t, filepath.Join(f.repoPath, "svc", "issue.go"),
		"package svc\n\nfunc CreateIssue() string {\n\treturn \"old\"\n}\n\nfunc CloseIssue() string {\n\treturn \"cancel\"\n}\n\nfunc AliceHelper() string {\n\treturn \"alice\"\n}\n\nfunc MyCommitted() string {\n\treturn \"mine\"\n}\n\nfunc MyUncommitted() string {\n\treturn \"wip\"\n}\n")

	out, _, code := cli(t, f.root, "check", "--all", "--json")
	if code == 0 {
		t.Fatalf("expected orphan violations for my unbound symbols:\n%s", out)
	}
	payload := jsonMap(t, out)
	orphans := bucketSymbols(t, payload, "orphan")
	others := bucketSymbols(t, payload, "other_authors")

	if _, ok := others["AliceHelper"]; !ok {
		t.Fatalf("expected AliceHelper in other_authors, got others=%v orphans=%v", others, orphans)
	}
	if _, ok := orphans["AliceHelper"]; ok {
		t.Fatalf("AliceHelper must not pollute orphan in mixed file: %v", orphans)
	}
	if _, ok := orphans["MyCommitted"]; !ok {
		t.Fatalf("expected MyCommitted in orphan, got %v", orphans)
	}
	if _, ok := orphans["MyUncommitted"]; !ok {
		t.Fatalf("expected MyUncommitted (working tree) in orphan, got %v", orphans)
	}
}

func TestFilterSetOnlyMineAuthorsAndReset(t *testing.T) {
	f := setupCLI(t)
	testutil.Git(t, f.repoPath, "config", "user.name", "Me Dev")
	testutil.Git(t, f.repoPath, "config", "user.email", "me@example.com")
	testutil.Git(t, f.repoPath, "checkout", "-q", "-b", "feat/filter")

	testutil.Write(t, filepath.Join(f.repoPath, "svc", "bob.go"), "package svc\n\nfunc BobOnly() int { return 2 }\n")
	gitCommitAs(t, f.repoPath, "Bob", "bob@example.com", "Bob", "bob@example.com", "bob commit")

	// Default filter has only_my_commits=true.
	defFilter := filterFromJSON(t, mustCLI(t, f.root, "filter", "show", "--json"))
	if defFilter["only_my_commits"] != true {
		t.Fatalf("default only_my_commits = %v", defFilter["only_my_commits"])
	}

	// Disable only_my_commits -> BobOnly becomes orphan.
	setFilter := filterFromJSON(t, mustCLI(t, f.root, "filter", "set", "--only-mine=false", "--json"))
	if setFilter["only_my_commits"] != false {
		t.Fatalf("only_my_commits after set false = %v", setFilter["only_my_commits"])
	}
	out, _, code := cli(t, f.root, "check", "--all", "--json")
	if code == 0 {
		t.Fatal("expected violation when only_my_commits=false")
	}
	if orphans := bucketSymbols(t, jsonMap(t, out), "orphan"); orphans["BobOnly"] == nil {
		t.Fatalf("expected BobOnly in orphan when only_my_commits=false, got %v", orphans)
	}

	// Enable only_my_commits with explicit --authors bob@example.com -> BobOnly treated as mine.
	mustCLI(t, f.root, "filter", "set", "--only-mine=true", "--authors", "bob@example.com")
	out2, _, code2 := cli(t, f.root, "check", "--all", "--json")
	if code2 == 0 {
		t.Fatal("expected BobOnly to match explicit --authors bob@example.com")
	}
	if orphans := bucketSymbols(t, jsonMap(t, out2), "orphan"); orphans["BobOnly"] == nil {
		t.Fatalf("expected BobOnly in orphan when bob is in my_authors, got %v", orphans)
	}

	// Reset restores only_my_commits=true and clears my_authors -> BobOnly back in other_authors.
	resetFilter := filterFromJSON(t, mustCLI(t, f.root, "filter", "set", "--reset", "--json"))
	if resetFilter["only_my_commits"] != true {
		t.Fatalf("only_my_commits after reset = %v", resetFilter["only_my_commits"])
	}
	if _, hasAuthors := resetFilter["my_authors"]; hasAuthors {
		t.Fatalf("my_authors should be cleared after reset, got %v", resetFilter["my_authors"])
	}
	resOut := mustCLI(t, f.root, "check", "--all", "--json")
	if others := bucketSymbols(t, jsonMap(t, resOut), "other_authors"); others["BobOnly"] == nil {
		t.Fatalf("expected BobOnly back in other_authors after reset, got %v", others)
	}
}
