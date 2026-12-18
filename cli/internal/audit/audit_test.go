package audit

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"reqboard/internal/model"
	"reqboard/internal/testutil"
)

func setup(t *testing.T) (*model.Config, string, *model.DAG, *model.Bindings, string) {
	t.Helper()
	root := t.TempDir()
	repo := testutil.NewRepo(t, root, "api", map[string]string{
		"svc/issue.go":      "package svc\n\nfunc CreateIssue() string {\n\treturn \"old\"\n}\n\nfunc CloseIssue() string {\n\treturn \"cancel\"\n}\n",
		"svc/issue_mock.go": "package svc\n\nfunc MockCreate() string {\n\treturn \"mock\"\n}\n",
		"api/issue.thrift":  "struct Issue {\n  1: string id\n}\n",
	})
	s := testutil.InitWorkspace(t, root, "req", []model.Repo{repo})
	cfg, err := s.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	dag := model.NewDAG("req")
	a := testutil.AddNode(dag, "rb-a", "提单", model.ScopeMine, model.StatusInProgress)
	b := testutil.AddNode(dag, "rb-b", "废弃查询", model.ScopeMine, model.StatusDeprecated)
	c := testutil.AddNode(dag, "rb-c", "断链", model.ScopeMine, model.StatusPending)
	d := testutil.AddNode(dag, "rb-d", "队友节点", model.ScopeMine, model.StatusInProgress)
	e := testutil.AddNode(dag, "rb-e", "契约", model.ScopeMine, model.StatusPending)
	bindings := model.NewBindings()
	add := func(id, node, file, symbol string) {
		bindings.Bindings = append(bindings.Bindings, model.Binding{
			ID: id, NodeID: node, Repo: "api", File: file, Granularity: model.GranularitySymbol,
			Symbol: symbol, Role: model.RoleImpl, Why: "test", BoundAt: model.Now(),
		})
	}
	add("bd-1", a.ID, "svc/issue.go", "CreateIssue")
	add("bd-2", b.ID, "svc/issue.go", "CloseIssue")
	add("bd-3", c.ID, "svc/issue.go", "MissingSymbol")
	add("bd-4", e.ID, "api/issue.thrift", "Issue")
	bindings.Leases = []model.Lease{
		{NodeID: a.ID, SessionID: "s-a", Patterns: []string{"api:svc/**"}},
		{NodeID: d.ID, SessionID: "s-d", Patterns: []string{"api:other/**"}},
	}
	testutil.SaveDAG(t, s, dag)
	testutil.SaveBindings(t, s, bindings)

	// Working-tree changes.
	repoPath := filepath.Join(root, "api")
	testutil.Write(t, filepath.Join(repoPath, "svc/issue.go"),
		"package svc\n\nfunc CreateIssue() string {\n\treturn \"new\"\n}\n\nfunc CloseIssue() string {\n\treturn \"cancel-v2\"\n}\n")
	testutil.Write(t, filepath.Join(repoPath, "svc/teammate.go"),
		"package svc\n\nfunc TeammateWork() string {\n\treturn \"wip\"\n}\n")
	testutil.Write(t, filepath.Join(repoPath, "other/teammate.go"),
		"package other\n\nfunc OtherWork() string {\n\treturn \"wip\"\n}\n")
	testutil.Write(t, filepath.Join(repoPath, "pkg/orphan.go"),
		"package pkg\n\nfunc SneakyOverscope() string {\n\treturn \"x\"\n}\n")
	testutil.Write(t, filepath.Join(repoPath, "svc/issue_mock.go"),
		"package svc\n\nfunc MockCreate() string {\n\treturn \"mock-v2\"\n}\n")
	testutil.Write(t, filepath.Join(repoPath, "api/issue.thrift"),
		"struct Issue {\n  1: string id\n  2: string title\n}\n")
	return cfg, root, dag, bindings, repoPath
}

func TestAuditAllBuckets(t *testing.T) {
	cfg, root, dag, bindings, _ := setup(t)
	rep := Run(cfg, root, dag, bindings, Options{All: true})

	if len(rep.Attributed) != 2 {
		t.Fatalf("attributed = %+v", rep.Attributed)
	}
	attr := map[string]Entry{}
	for _, e := range rep.Attributed {
		attr[e.Symbol] = e
	}
	if e, ok := attr["CreateIssue"]; !ok || e.Added != 1 || e.Deleted != 1 || e.NodeIDs[0] != "rb-a" {
		t.Fatalf("CreateIssue attribution = %+v", e)
	}
	if e, ok := attr["Issue"]; !ok || e.NodeIDs[0] != "rb-e" {
		t.Fatalf("thrift Issue attribution = %+v", e)
	}

	if len(rep.ToDelete) != 1 || rep.ToDelete[0].Symbol != "CloseIssue" || rep.ToDelete[0].NodeIDs[0] != "rb-b" {
		t.Fatalf("to_delete = %+v", rep.ToDelete)
	}
	if len(rep.Orphan) != 1 || rep.Orphan[0].Symbol != "SneakyOverscope" || rep.Orphan[0].Added != 5 {
		t.Fatalf("orphan = %+v", rep.Orphan)
	}
	if len(rep.Leased) != 2 {
		t.Fatalf("leased = %+v", rep.Leased)
	}
	if len(rep.Broken) != 1 || rep.Broken[0].BindingID != "bd-3" {
		t.Fatalf("broken = %+v", rep.Broken)
	}
	if len(rep.Broken[0].Available) == 0 {
		t.Fatal("broken binding should list real symbols")
	}
	if len(rep.Ignored) != 1 || rep.Ignored[0] != "api:svc/issue_mock.go" {
		t.Fatalf("ignored = %+v", rep.Ignored)
	}
	if rep.ChangedFiles != 5 {
		t.Fatalf("changed_files = %d, want 5 (ignored generated file excluded)", rep.ChangedFiles)
	}
	if rep.NodeStats["rb-a"].Added == 0 || rep.NodeStats["rb-a"].Deleted == 0 {
		t.Fatalf("node stats = %+v", rep.NodeStats)
	}
	if rep.Violations == 0 {
		t.Fatal("expected violations")
	}
}

func TestAuditNodeScope(t *testing.T) {
	cfg, root, dag, bindings, _ := setup(t)

	rep := Run(cfg, root, dag, bindings, Options{NodeID: "rb-a"})
	if len(rep.Attributed) != 1 || rep.Attributed[0].Symbol != "CreateIssue" {
		t.Fatalf("node attributed = %+v", rep.Attributed)
	}
	if len(rep.Orphan) != 1 || rep.Orphan[0].Symbol != "TeammateWork" {
		t.Fatalf("node own-lease orphan = %+v", rep.Orphan)
	}
	if len(rep.ToDelete) != 0 || len(rep.Broken) != 0 {
		t.Fatalf("node a should not see other buckets: %+v %+v", rep.ToDelete, rep.Broken)
	}

	rep = Run(cfg, root, dag, bindings, Options{NodeID: "rb-b"})
	if len(rep.ToDelete) != 1 || rep.ToDelete[0].Symbol != "CloseIssue" {
		t.Fatalf("deprecated node to_delete = %+v", rep.ToDelete)
	}
	if len(rep.Orphan) != 0 {
		t.Fatalf("deprecated node orphans = %+v", rep.Orphan)
	}

	rep = Run(cfg, root, dag, bindings, Options{NodeID: "rb-c"})
	if len(rep.Broken) != 1 {
		t.Fatalf("broken node = %+v", rep.Broken)
	}
	if len(rep.Orphan) != 0 {
		t.Fatalf("node c orphans = %+v", rep.Orphan)
	}
}

func TestAuditRepoError(t *testing.T) {
	root := t.TempDir()
	s := testutil.InitWorkspace(t, root, "req", []model.Repo{{Name: "gone", Path: "missing", BaseRef: "master"}})
	cfg, _ := s.LoadConfig()
	rep := Run(cfg, root, model.NewDAG("req"), model.NewBindings(), Options{All: true})
	if len(rep.Repos) != 1 || rep.Repos[0].Error == "" {
		t.Fatalf("repos = %+v", rep.Repos)
	}
	if rep.Violations == 0 {
		t.Fatal("missing repo should count as violation")
	}
}

func TestAuditDeletedBaseFileAndSymbolAttribution(t *testing.T) {
	root := t.TempDir()
	repo := testutil.NewRepo(t, root, "api", map[string]string{
		"svc/migrated.go": "package svc\n\nfunc IsCustomerVisible() bool { return true }\n",
		"svc/issue.go":    "package svc\n\nconst DeadLimit = 10\n\nfunc Keep() {}\n",
	})
	s := testutil.InitWorkspace(t, root, "req", []model.Repo{repo})
	cfg, _ := s.LoadConfig()
	dag := model.NewDAG("req")
	testutil.AddNode(dag, "rb-a", "A", model.ScopeMine, model.StatusInProgress)
	b := model.NewBindings()
	b.Bindings = append(b.Bindings,
		// Legitimate deletion of a base file and a base constant: must attribute cleanly without BrokenBinding.
		model.Binding{ID: "bd-1", NodeID: "rb-a", Repo: "api", File: "svc/migrated.go", Granularity: "symbol", Symbol: "IsCustomerVisible", Role: "impl", Why: "migrated", BoundAt: model.Now()},
		model.Binding{ID: "bd-2", NodeID: "rb-a", Repo: "api", File: "svc/issue.go", Granularity: "symbol", Symbol: "DeadLimit", Role: "impl", Why: "removed dead const", BoundAt: model.Now()},
		// Deleted branch-only file (never existed in base): must still report as BrokenBinding.
		model.Binding{ID: "bd-3", NodeID: "rb-a", Repo: "api", File: "svc/renamed_wip.go", Granularity: "symbol", Symbol: "TempFunc", Role: "impl", Why: "old wip", BoundAt: model.Now()},
	)
	testutil.SaveDAG(t, s, dag)
	testutil.SaveBindings(t, s, b)
	if err := os.Remove(filepath.Join(root, "api", "svc", "migrated.go")); err != nil {
		t.Fatal(err)
	}
	testutil.Write(t, filepath.Join(root, "api", "svc", "issue.go"), "package svc\n\nfunc Keep() {}\n")

	rep := Run(cfg, root, dag, b, Options{All: true})
	if len(rep.Orphan) != 0 {
		t.Fatalf("deleted base file/const should not be orphan: %+v", rep.Orphan)
	}
	if len(rep.Attributed) != 2 {
		t.Fatalf("expected 2 attributed deletions, got %+v", rep.Attributed)
	}
	if len(rep.Broken) != 1 || rep.Broken[0].BindingID != "bd-3" {
		t.Fatalf("only branch-only missing file should be broken, got %+v", rep.Broken)
	}
}

func TestAuditExcludesUnboundTestsByDefault(t *testing.T) {
	cfg, root, dag, bindings, repoPath := setup(t)
	testutil.Write(t, filepath.Join(repoPath, "pkg/issue_test.go"),
		"package svc\n\nimport \"testing\"\n\nfunc TestCreateIssue(t *testing.T) {}\n")

	rep := Run(cfg, root, dag, bindings, Options{All: true})
	if !rep.Filter.ExcludeTests {
		t.Fatal("exclude_tests should default to true")
	}
	found := false
	for _, f := range rep.Ignored {
		if f == "api:pkg/issue_test.go" {
			found = true
		}
	}
	if !found {
		t.Fatalf("test file not reported as ignored: %+v", rep.Ignored)
	}
	for _, e := range rep.Orphan {
		if e.File == "pkg/issue_test.go" {
			t.Fatalf("test file leaked into orphan diff: %+v", e)
		}
	}
}

func TestAuditExplicitBindExemptsDefaultNoiseFilters(t *testing.T) {
	cfg, root, dag, bindings, repoPath := setup(t)
	// Explicitly bound hand-written mock: must survive the default mock globs.
	testutil.Write(t, filepath.Join(repoPath, "svc/mock_provider.go"),
		"package svc\n\nfunc NewMockProvider() string {\n\treturn \"real-mock\"\n}\n")
	bindings.Bindings = append(bindings.Bindings, model.Binding{
		ID: "bd-mock", NodeID: "rb-a", Repo: "api", File: "svc/mock_provider.go",
		Granularity: model.GranularitySymbol, Symbol: "NewMockProvider",
		Role: model.RoleMock, Why: "手写业务 mock", BoundAt: model.Now(),
	})
	// Explicitly bound test file: exclude_tests applies globally so tests stay
	// hidden from attributed stats without reporting false Broken Bindings.
	testutil.Write(t, filepath.Join(repoPath, "pkg/issue_test.go"),
		"package svc\n\nimport \"testing\"\n\nfunc TestCreateIssue(t *testing.T) {}\n")
	bindings.Bindings = append(bindings.Bindings, model.Binding{
		ID: "bd-test", NodeID: "rb-a", Repo: "api", File: "pkg/issue_test.go",
		Granularity: model.GranularityFile, Role: model.RoleTest, Why: "unit test", BoundAt: model.Now(),
	})
	// Unbound mock still follows the default ignore globs.
	testutil.Write(t, filepath.Join(repoPath, "svc/mock_other.go"),
		"package svc\n\nfunc OtherMock() string {\n\treturn \"noise\"\n}\n")

	rep := Run(cfg, root, dag, bindings, Options{All: true})
	foundTestIgnored := false
	for _, f := range rep.Ignored {
		if f == "api:svc/mock_provider.go" {
			t.Fatalf("explicit mock binding was swallowed by default ignore globs: %+v", rep.Ignored)
		}
		if f == "api:pkg/issue_test.go" {
			foundTestIgnored = true
		}
	}
	if !foundTestIgnored {
		t.Fatalf("bound test file should still be excluded when exclude_tests=true: %+v", rep.Ignored)
	}
	for _, bb := range rep.Broken {
		if bb.File == "pkg/issue_test.go" {
			t.Fatalf("filtered test binding must not report as broken: %+v", bb)
		}
	}
	foundMock := false
	for _, e := range rep.Attributed {
		if e.File == "svc/mock_provider.go" && e.Symbol == "NewMockProvider" {
			foundMock = true
		}
	}
	if !foundMock {
		t.Fatalf("explicitly bound mock not attributed: %+v", rep.Attributed)
	}
	foundNoise := false
	for _, f := range rep.Ignored {
		if f == "api:svc/mock_other.go" {
			foundNoise = true
		}
	}
	if !foundNoise {
		t.Fatalf("unbound mock_other.go should stay ignored: %+v", rep.Ignored)
	}
}

func TestAuditExcludeTestsOptOut(t *testing.T) {
	cfg, root, dag, bindings, repoPath := setup(t)
	no := false
	cfg.ExcludeTests = &no
	testutil.Write(t, filepath.Join(repoPath, "pkg/issue_test.go"),
		"package svc\n\nimport \"testing\"\n\nfunc TestCreateIssue(t *testing.T) {}\n")

	rep := Run(cfg, root, dag, bindings, Options{All: true})
	if rep.Filter.ExcludeTests {
		t.Fatal("exclude_tests should be false after opt-out")
	}
	found := false
	for _, e := range rep.Orphan {
		if e.File == "pkg/issue_test.go" {
			found = true
		}
	}
	if !found {
		t.Fatalf("test file should surface as orphan when exclusion is off: %+v", rep.Orphan)
	}
}

func TestAuditIncludeGlobsAllowList(t *testing.T) {
	cfg, root, dag, bindings, _ := setup(t)
	cfg.IncludeGlobs = []string{"svc/**"}

	rep := Run(cfg, root, dag, bindings, Options{All: true})
	if len(rep.Filter.IncludeGlobs) != 1 || rep.Filter.IncludeGlobs[0] != "svc/**" {
		t.Fatalf("filter include_globs = %+v", rep.Filter.IncludeGlobs)
	}
	for _, e := range append(append([]Entry{}, rep.Attributed...), rep.Orphan...) {
		if !strings.HasPrefix(e.File, "svc/") {
			t.Fatalf("file outside include allow-list leaked into audit: %+v", e)
		}
	}
	found := false
	for _, f := range rep.Ignored {
		if f == "api:api/issue.thrift" {
			found = true
		}
	}
	if !found {
		t.Fatalf("file outside include allow-list not reported as ignored: %+v", rep.Ignored)
	}
}

func TestEffectiveFilterDefaults(t *testing.T) {
	f := EffectiveFilter(&model.Config{})
	if !f.ExcludeTests || len(f.IncludeGlobs) != 0 || len(f.IgnoreGlobs) != 0 {
		t.Fatalf("defaults = %+v", f)
	}
	yes := false
	f = EffectiveFilter(&model.Config{ExcludeTests: &yes, IncludeGlobs: []string{"*.go"}, IgnoreGlobs: []string{"vendor/**"}})
	if f.ExcludeTests || len(f.IncludeGlobs) != 1 || len(f.IgnoreGlobs) != 1 {
		t.Fatalf("explicit = %+v", f)
	}
}

func TestAuditIncludeGlobsRepoQualified(t *testing.T) {
	cfg, root, dag, bindings, _ := setup(t)
	cfg.IncludeGlobs = []string{"api:api/*.thrift"}

	rep := Run(cfg, root, dag, bindings, Options{All: true})
	if len(rep.Attributed) != 1 || rep.Attributed[0].Symbol != "Issue" {
		t.Fatalf("attributed = %+v", rep.Attributed)
	}
	if len(rep.Orphan) != 0 {
		t.Fatalf("repo-qualified include should drop non-matching files: %+v", rep.Orphan)
	}
}

// TestAuditMultiRepoConcurrentDeterministic exercises the concurrent repo
// collection path with 3 git sub-repos and asserts the merged report is stable
// across repeated runs (order must follow SortedRepos, never goroutine timing).
func TestAuditMultiRepoConcurrentDeterministic(t *testing.T) {
	root := t.TempDir()
	repos := []model.Repo{
		testutil.NewRepo(t, root, "api-a", map[string]string{
			"svc/a.go": "package svc\n\nfunc Alpha() string { return \"old\" }\n",
		}),
		testutil.NewRepo(t, root, "api-b", map[string]string{
			"svc/b.go": "package svc\n\nfunc Beta() string { return \"old\" }\n",
		}),
		testutil.NewRepo(t, root, "api-c", map[string]string{
			"svc/c.go": "package svc\n\nfunc Gamma() string { return \"old\" }\n",
		}),
	}
	s := testutil.InitWorkspace(t, root, "req", repos)
	cfg, err := s.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	dag := model.NewDAG("req")
	bindings := model.NewBindings()
	specs := []struct{ node, repo, file, symbol string }{
		{"rb-a", "api-a", "svc/a.go", "Alpha"},
		{"rb-b", "api-b", "svc/b.go", "Beta"},
		{"rb-c", "api-c", "svc/c.go", "Gamma"},
	}
	for _, sp := range specs {
		testutil.AddNode(dag, sp.node, sp.node, model.ScopeMine, model.StatusInProgress)
		bindings.Bindings = append(bindings.Bindings, model.Binding{
			ID: "bd-" + sp.node, NodeID: sp.node, Repo: sp.repo, File: sp.file,
			Granularity: model.GranularitySymbol, Symbol: sp.symbol,
			Role: model.RoleImpl, Why: "test", BoundAt: model.Now(),
		})
	}
	testutil.SaveDAG(t, s, dag)
	testutil.SaveBindings(t, s, bindings)

	for _, sp := range specs {
		testutil.Write(t, filepath.Join(root, sp.repo, sp.file),
			"package svc\n\nfunc "+sp.symbol+"() string { return \"new\" }\n")
		testutil.Write(t, filepath.Join(root, sp.repo, "pkg/orphan_"+sp.repo+".go"),
			"package pkg\n\nfunc Orphan"+sp.symbol+"() string { return \"x\" }\n")
	}

	first := Run(cfg, root, dag, bindings, Options{All: true})
	baseline, err := json.Marshal(first)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 5; i++ {
		rep := Run(cfg, root, dag, bindings, Options{All: true})
		got, merr := json.Marshal(rep)
		if merr != nil {
			t.Fatal(merr)
		}
		if string(got) != string(baseline) {
			t.Fatalf("run %d output drifted:\nfirst: %s\ngot:   %s", i, baseline, got)
		}
	}

	if len(first.Repos) != 3 {
		t.Fatalf("repos = %+v", first.Repos)
	}
	wantRepos := []string{"api-a", "api-b", "api-c"}
	for i, want := range wantRepos {
		if first.Repos[i].Name != want {
			t.Fatalf("repo order = %+v, want %v", first.Repos, wantRepos)
		}
	}
	gotSymbols := map[string]string{}
	for _, e := range first.Attributed {
		if len(e.NodeIDs) == 1 {
			gotSymbols[e.Symbol] = e.NodeIDs[0]
		}
	}
	for _, sp := range specs {
		if gotSymbols[sp.symbol] != sp.node {
			t.Fatalf("attribution for %s = %q, want %s (all=%+v)", sp.symbol, gotSymbols[sp.symbol], sp.node, gotSymbols)
		}
	}
	if len(first.Orphan) != 3 {
		t.Fatalf("orphans = %+v", first.Orphan)
	}
	if first.ChangedFiles != 6 {
		t.Fatalf("changed_files = %d, want 6", first.ChangedFiles)
	}
}
