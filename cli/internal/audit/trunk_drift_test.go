package audit

import (
	"path/filepath"
	"strings"
	"testing"

	"reqboard/internal/gitx"
	"reqboard/internal/model"
	"reqboard/internal/testutil"
)

// orphanKeys returns "file:symbol" for every orphan entry so tests can assert
// the exact surviving set without depending on ordering.
func orphanKeys(entries []Entry) map[string]bool {
	out := map[string]bool{}
	for _, e := range entries {
		out[e.File+":"+e.Symbol] = true
	}
	return out
}

func assertOrphans(t *testing.T, rep *Report, want map[string]bool) {
	t.Helper()
	got := orphanKeys(rep.Orphan)
	if len(got) != len(want) {
		t.Fatalf("orphan = %+v, want keys %v", rep.Orphan, want)
	}
	for k := range want {
		if !got[k] {
			t.Fatalf("missing orphan %s, got %+v", k, rep.Orphan)
		}
	}
}

// Scenario 1: feature branch stacked on feature branch, then master is merged
// into it. Trunk-only edits (new cfg.yaml, HelperFromMaster) must not surface as
// orphans, while the branch's own unbound edits must stay.
func TestAuditDropsTrunkDriftOnStackedFeature(t *testing.T) {
	root := t.TempDir()
	repo := testutil.NewRepo(t, root, "api", map[string]string{
		"app.go": "package app\n\nfunc FeatureFunc() string { return \"v1\" }\n\nfunc HelperFromMaster() string { return \"m1\" }\n",
	})
	repoPath := filepath.Join(root, "api")

	testutil.Git(t, repoPath, "checkout", "-q", "-b", "feature-a")
	testutil.Write(t, filepath.Join(repoPath, "feature_a.go"), "package app\n\nfunc FeatureAOnly() string { return \"a\" }\n")
	testutil.Commit(t, repoPath, "feature a")
	baseA := strings.TrimSpace(testutil.Git(t, repoPath, "rev-parse", "HEAD"))

	testutil.Git(t, repoPath, "checkout", "-q", "master")
	testutil.Write(t, filepath.Join(repoPath, "cfg.yaml"), "flag: true\n")
	testutil.Write(t, filepath.Join(repoPath, "app.go"),
		"package app\n\nfunc FeatureFunc() string { return \"v1\" }\n\nfunc HelperFromMaster() string { return \"m2\" }\n")
	testutil.Commit(t, repoPath, "master advances")

	testutil.Git(t, repoPath, "checkout", "-q", "-b", "feature-b", "feature-a")
	testutil.Git(t, repoPath, "merge", "-q", "--no-ff", "-m", "merge master", "master")
	testutil.Write(t, filepath.Join(repoPath, "app.go"),
		"package app\n\nfunc FeatureFunc() string { return \"v2\" }\n\nfunc HelperFromMaster() string { return \"m2\" }\n")
	testutil.Write(t, filepath.Join(repoPath, "orphan.go"), "package app\n\nfunc OrphanHelper() string { return \"x\" }\n")

	repo.BaseRef = baseA
	s := testutil.InitWorkspace(t, root, "req", []model.Repo{repo})
	cfg, err := s.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	dag := model.NewDAG("req")
	testutil.AddNode(dag, "rb-a", "feature a", model.ScopeMine, model.StatusInProgress)
	bindings := model.NewBindings()
	testutil.SaveDAG(t, s, dag)
	testutil.SaveBindings(t, s, bindings)

	if got := gitx.MergedTrunkBase(repoPath, baseA); got == "" {
		t.Fatal("MergedTrunkBase should detect the merged master commit")
	}

	rep := Run(cfg, root, dag, bindings, Options{All: true})
	assertOrphans(t, rep, map[string]bool{
		"app.go:FeatureFunc":     true,
		"orphan.go:OrphanHelper": true,
	})
	if len(rep.ToDelete) != 0 || len(rep.Broken) != 0 || len(rep.Forbidden) != 0 {
		t.Fatalf("other buckets must stay untouched: to_delete=%+v broken=%+v forbidden=%+v", rep.ToDelete, rep.Broken, rep.Forbidden)
	}
}

// Scenario 2: branch created from an old master, then merges the newer master.
// Pure trunk commits are dropped; the branch's own unbound edits remain.
func TestAuditDropsTrunkDriftAfterMergingNewMaster(t *testing.T) {
	root := t.TempDir()
	repo := testutil.NewRepo(t, root, "api", map[string]string{
		"app.go": "package app\n\nfunc FeatureFunc() string { return \"v1\" }\n\nfunc HelperFromMaster() string { return \"m1\" }\n",
	})
	repoPath := filepath.Join(root, "api")
	oldMaster := strings.TrimSpace(testutil.Git(t, repoPath, "rev-parse", "HEAD"))

	testutil.Git(t, repoPath, "checkout", "-q", "-b", "feature")
	testutil.Git(t, repoPath, "checkout", "-q", "master")
	testutil.Write(t, filepath.Join(repoPath, "cfg.yaml"), "flag: true\n")
	testutil.Write(t, filepath.Join(repoPath, "app.go"),
		"package app\n\nfunc FeatureFunc() string { return \"v1\" }\n\nfunc HelperFromMaster() string { return \"m2\" }\n")
	testutil.Commit(t, repoPath, "master advances")

	testutil.Git(t, repoPath, "checkout", "-q", "feature")
	testutil.Git(t, repoPath, "merge", "-q", "--no-ff", "-m", "merge master", "master")
	testutil.Write(t, filepath.Join(repoPath, "app.go"),
		"package app\n\nfunc FeatureFunc() string { return \"v2\" }\n\nfunc HelperFromMaster() string { return \"m2\" }\n")
	testutil.Write(t, filepath.Join(repoPath, "orphan.go"), "package app\n\nfunc OrphanHelper() string { return \"x\" }\n")

	repo.BaseRef = oldMaster
	s := testutil.InitWorkspace(t, root, "req", []model.Repo{repo})
	cfg, err := s.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	dag := model.NewDAG("req")
	testutil.AddNode(dag, "rb-a", "feature", model.ScopeMine, model.StatusInProgress)
	bindings := model.NewBindings()
	testutil.SaveDAG(t, s, dag)
	testutil.SaveBindings(t, s, bindings)

	if got := gitx.MergedTrunkBase(repoPath, oldMaster); got == "" {
		t.Fatal("MergedTrunkBase should detect the merged master commit")
	}

	rep := Run(cfg, root, dag, bindings, Options{All: true})
	assertOrphans(t, rep, map[string]bool{
		"app.go:FeatureFunc":     true,
		"orphan.go:OrphanHelper": true,
	})
}

// Scenario 3: an ordinary branch whose base_ref is already on trunk (or ahead
// of it) must short-circuit MergedTrunkBase and keep the original behavior.
func TestMergedTrunkBaseRegularBranchUnchanged(t *testing.T) {
	root := t.TempDir()
	repo := testutil.NewRepo(t, root, "api", map[string]string{
		"app.go": "package app\n\nfunc FeatureFunc() string { return \"v1\" }\n",
	})
	repoPath := filepath.Join(root, "api")
	masterTip := strings.TrimSpace(testutil.Git(t, repoPath, "rev-parse", "master"))

	testutil.Git(t, repoPath, "checkout", "-q", "-b", "feature")
	testutil.Write(t, filepath.Join(repoPath, "feature.go"), "package app\n\nfunc FeatureOnly() string { return \"f\" }\n")
	testutil.Commit(t, repoPath, "feature work")
	featureTip := strings.TrimSpace(testutil.Git(t, repoPath, "rev-parse", "HEAD"))

	if got := gitx.MergedTrunkBase(repoPath, masterTip); got != "" {
		t.Fatalf("base at trunk should short-circuit, got %q", got)
	}
	if got := gitx.MergedTrunkBase(repoPath, featureTip); got != "" {
		t.Fatalf("base ahead of trunk should short-circuit, got %q", got)
	}

	testutil.Write(t, filepath.Join(repoPath, "app.go"), "package app\n\nfunc FeatureFunc() string { return \"v2\" }\n")
	repo.BaseRef = "master"
	s := testutil.InitWorkspace(t, root, "req", []model.Repo{repo})
	cfg, err := s.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	dag := model.NewDAG("req")
	testutil.AddNode(dag, "rb-a", "feature", model.ScopeMine, model.StatusInProgress)
	bindings := model.NewBindings()
	testutil.SaveDAG(t, s, dag)
	testutil.SaveBindings(t, s, bindings)

	rep := Run(cfg, root, dag, bindings, Options{All: true})
	assertOrphans(t, rep, map[string]bool{
		"app.go:FeatureFunc":     true,
		"feature.go:FeatureOnly": true,
	})
}

// setupBaseNotInTrunk builds a base commit that lives on a branch (not on
// trunk) and already contains branch-only lines, then merges a newer trunk that
// changed the same symbol. This is the case where comparing only against the
// trunk tree mistakes base-only content for a branch edit.
func setupBaseNotInTrunk(t *testing.T) (string, model.Repo, string, string) {
	t.Helper()
	root := t.TempDir()
	repo := testutil.NewRepo(t, root, "api", map[string]string{
		"app.go": "package app\n\nfunc CommonInit() {\n\tInitBase()\n\tStepOne()\n\tStepTwo()\n\tStepThree()\n}\n",
	})
	repoPath := filepath.Join(root, "api")

	testutil.Git(t, repoPath, "checkout", "-q", "-b", "feature-base")
	testutil.Write(t, filepath.Join(repoPath, "app.go"),
		"package app\n\nfunc CommonInit() {\n\tInitBase()\n\tStepOne()\n\tStepTwo()\n\tStepThree()\n\tInitBranchBase()\n}\n")
	testutil.Commit(t, repoPath, "branch base work")
	baseRef := strings.TrimSpace(testutil.Git(t, repoPath, "rev-parse", "HEAD"))

	testutil.Git(t, repoPath, "checkout", "-q", "master")
	testutil.Write(t, filepath.Join(repoPath, "app.go"),
		"package app\n\nfunc CommonInit() {\n\tInitTrunk()\n\tInitBase()\n\tStepOne()\n\tStepTwo()\n\tStepThree()\n}\n")
	testutil.Commit(t, repoPath, "trunk work")

	testutil.Git(t, repoPath, "checkout", "-q", "feature-base")
	testutil.Git(t, repoPath, "merge", "-q", "--no-ff", "-m", "merge master", "master")
	repo.BaseRef = baseRef
	return root, repo, repoPath, baseRef
}

func runAllWithRepo(t *testing.T, root string, repo model.Repo) *Report {
	t.Helper()
	s := testutil.InitWorkspace(t, root, "req", []model.Repo{repo})
	cfg, err := s.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	dag := model.NewDAG("req")
	testutil.AddNode(dag, "rb-a", "feature", model.ScopeMine, model.StatusInProgress)
	bindings := model.NewBindings()
	testutil.SaveDAG(t, s, dag)
	testutil.SaveBindings(t, s, bindings)
	return Run(cfg, root, dag, bindings, Options{All: true})
}

// The only change relative to base is the merged trunk line, even though the
// symbol also contains base-only lines: it must be dropped.
func TestAuditDropsTrunkDriftWhenBaseHasBranchOnlyLines(t *testing.T) {
	root, repo, repoPath, baseRef := setupBaseNotInTrunk(t)
	if got := gitx.MergedTrunkBase(repoPath, baseRef); got == "" {
		t.Fatal("MergedTrunkBase should detect the merged master commit")
	}
	rep := runAllWithRepo(t, root, repo)
	if len(rep.Orphan) != 0 {
		t.Fatalf("trunk-only change should be filtered, got %+v", rep.Orphan)
	}
}

// A branch edit on top of the same symbol must never be filtered just because
// the base also contains branch-only lines.
func TestAuditKeepsBranchEditWhenBaseHasBranchOnlyLines(t *testing.T) {
	root, repo, repoPath, _ := setupBaseNotInTrunk(t)
	testutil.Write(t, filepath.Join(repoPath, "app.go"),
		"package app\n\nfunc CommonInit() {\n\tInitTrunk()\n\tInitBase()\n\tStepOne()\n\tStepTwo()\n\tStepThree()\n\tInitBranchBase()\n\tInitBranchOwn()\n}\n")
	rep := runAllWithRepo(t, root, repo)
	assertOrphans(t, rep, map[string]bool{"app.go:CommonInit": true})
}

func TestAuditKeepsReorderedBranchCallsAfterTrunkMerge(t *testing.T) {
	root, repo, repoPath, _ := setupBaseNotInTrunk(t)
	testutil.Write(t, filepath.Join(repoPath, "app.go"),
		"package app\n\nfunc CommonInit() {\n\tInitTrunk()\n\tInitBase()\n\tStepTwo()\n\tStepOne()\n\tStepThree()\n\tInitBranchBase()\n}\n")
	assertOrphans(t, runAllWithRepo(t, root, repo), map[string]bool{"app.go:CommonInit": true})
}

func TestAuditDropsTrunkDriftOutsideConflictedPaths(t *testing.T) {
	root := t.TempDir()
	repo := testutil.NewRepo(t, root, "api", map[string]string{
		"settings.yaml": "mode: default\n",
		"own.go":        "package app\nfunc Own() int { return 1 }\n",
	})
	repoPath := filepath.Join(root, "api")

	testutil.Git(t, repoPath, "checkout", "-q", "-b", "feature-base")
	testutil.Write(t, filepath.Join(repoPath, "settings.yaml"), "mode: branch\n")
	testutil.Commit(t, repoPath, "feature base config")
	repo.BaseRef = strings.TrimSpace(testutil.Git(t, repoPath, "rev-parse", "HEAD"))

	testutil.Git(t, repoPath, "checkout", "-q", "master")
	testutil.Write(t, filepath.Join(repoPath, "settings.yaml"), "mode: trunk\n")
	testutil.Write(t, filepath.Join(repoPath, "trunk.yaml"), "flag: true\n")
	testutil.Commit(t, repoPath, "trunk config")

	testutil.Git(t, repoPath, "checkout", "-q", "-b", "feature", "feature-base")
	testutil.Git(t, repoPath, "merge", "-q", "--no-ff", "-X", "ours", "-m", "merge trunk", "master")
	testutil.Write(t, filepath.Join(repoPath, "settings.yaml"), "mode: resolved\n")
	testutil.Write(t, filepath.Join(repoPath, "own.go"), "package app\nfunc Own() int { return 2 }\n")

	assertOrphans(t, runAllWithRepo(t, root, repo), map[string]bool{
		"own.go:Own":           true,
		"settings.yaml:(file)": true,
	})
}
