package gitx

import (
	"path/filepath"
	"testing"

	"reqboard/internal/testutil"
)

func TestParseDiffKeepsHeaderLikeHunkLines(t *testing.T) {
	cases := []struct {
		name, patch, path string
		added, deleted    int
	}{
		{
			name:  "deleted SQL comment",
			patch: "diff --git spec.md spec.md\ndeleted file mode 100644\n--- spec.md\n+++ /dev/null\n@@ -1,2 +0,0 @@\n--- SQL comment\n-SELECT 1;\n",
			path:  "spec.md", deleted: 2,
		},
		{
			name:  "added header-like content",
			patch: "diff --git new.md new.md\nnew file mode 100644\n--- /dev/null\n+++ new.md\n@@ -0,0 +1,2 @@\n+++ content\n+value\n",
			path:  "new.md", added: 2,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			files := parseDiff(tc.patch)
			if len(files) != 1 {
				t.Fatalf("files = %+v, want one file", files)
			}
			fd := files[0]
			if fd.Path != tc.path || fd.Added != tc.added || fd.Deleted != tc.deleted {
				t.Fatalf("diff = %+v, want %s +%d/-%d", fd, tc.path, tc.added, tc.deleted)
			}
			if len(fd.Hunks) != 1 || len(fd.Hunks[0].Lines) < 2 {
				t.Fatalf("hunk content lost: %+v", fd.Hunks)
			}
		})
	}
}

func TestParseDiffBinaryFileKeepsPath(t *testing.T) {
	// Binary diffs carry no ---/+++ lines; without the diff --git /
	// "Binary files" path recovery the whole file was dropped from audit.
	patch := "diff --git assets/logo.bin assets/logo.bin\n" +
		"index 83db48f..f0b2f3a 100644\n" +
		"Binary files assets/logo.bin and assets/logo.bin differ\n"
	files := parseDiff(patch)
	if len(files) != 1 {
		t.Fatalf("files = %+v, want one binary file", files)
	}
	fd := files[0]
	if !fd.Binary || fd.Path != "assets/logo.bin" {
		t.Fatalf("binary diff = %+v, want Binary=true Path=assets/logo.bin", fd)
	}

	added := "diff --git new.bin new.bin\nnew file mode 100644\n" +
		"Binary files /dev/null and new.bin differ\n"
	af := parseDiff(added)
	if len(af) != 1 || af[0].Path != "new.bin" || af[0].Status != "added" {
		t.Fatalf("added binary diff = %+v", af)
	}
}

func TestParseDiffBinaryFilesLineWithSpaces(t *testing.T) {
	oldP, newP, ok := parseBinaryFilesLine("Binary files a/dir/my asset.bin and b/dir/my asset.bin differ")
	if !ok || oldP != "a/dir/my asset.bin" || newP != "b/dir/my asset.bin" {
		t.Fatalf("got %q %q %v", oldP, newP, ok)
	}
}

func TestCollectUsesMergeBaseWhenBaseBranchAdvanced(t *testing.T) {
	root := t.TempDir()
	repo := filepath.Join(root, "repo")
	testutil.Write(t, filepath.Join(repo, "a.txt"), "base\n")
	testutil.Git(t, repo, "init", "-q", "-b", "master")
	testutil.Git(t, repo, "config", "user.email", "test@example.com")
	testutil.Git(t, repo, "config", "user.name", "ReqBoard Test")
	testutil.Git(t, repo, "add", "-A")
	testutil.Git(t, repo, "commit", "-q", "-m", "base")

	testutil.Git(t, repo, "checkout", "-q", "-b", "feature")
	testutil.Write(t, filepath.Join(repo, "a.txt"), "base\nfeature\n")
	testutil.Git(t, repo, "add", "-A")
	testutil.Git(t, repo, "commit", "-q", "-m", "feature change")

	// The base branch advances after the feature branch was cut. A two-dot
	// diff against master would report b.txt as a reverse deletion.
	testutil.Git(t, repo, "checkout", "-q", "master")
	testutil.Write(t, filepath.Join(repo, "b.txt"), "master-only\n")
	testutil.Git(t, repo, "add", "-A")
	testutil.Git(t, repo, "commit", "-q", "-m", "master moved ahead")
	testutil.Git(t, repo, "checkout", "-q", "feature")

	// Uncommitted worktree changes must still be included.
	testutil.Write(t, filepath.Join(repo, "a.txt"), "base\nfeature\nworktree\n")

	files, err := Collect(repo, "master")
	if err != nil {
		t.Fatal(err)
	}
	for _, fd := range files {
		if fd.Path == "b.txt" {
			t.Fatalf("master-only commit leaked as a reverse deletion: %+v", fd)
		}
	}
	var a *FileDiff
	for i := range files {
		if files[i].Path == "a.txt" {
			a = &files[i]
		}
	}
	if a == nil {
		t.Fatalf("a.txt change missing: %+v", files)
	}
	if a.Added != 2 || a.Deleted != 0 {
		t.Fatalf("a.txt diff = +%d/-%d, want +2/-0 (feature commit + worktree)", a.Added, a.Deleted)
	}
}

func TestResolveBaseFallsBackGracefully(t *testing.T) {
	root := t.TempDir()
	repo := filepath.Join(root, "repo")
	testutil.Write(t, filepath.Join(repo, "a.txt"), "base\n")
	testutil.Git(t, repo, "init", "-q", "-b", "master")
	testutil.Git(t, repo, "config", "user.email", "test@example.com")
	testutil.Git(t, repo, "config", "user.name", "ReqBoard Test")
	testutil.Git(t, repo, "add", "-A")
	testutil.Git(t, repo, "commit", "-q", "-m", "base")

	sha := ResolveBase(repo, "master")
	if len(sha) != 40 {
		t.Fatalf("ResolveBase(master) = %q, want a 40-char SHA", sha)
	}
	if got := ResolveBase(repo, "does-not-exist"); got != "does-not-exist" {
		t.Fatalf("ResolveBase fallback = %q, want the original ref", got)
	}
}

func TestCollectPreservesABPrefixDirsChinesePathsAndPureRename(t *testing.T) {
	root := t.TempDir()
	repo := filepath.Join(root, "repo")
	testutil.Write(t, filepath.Join(repo, "a/foo.go"), "package a\n\nfunc Foo() int { return 1 }\n")
	testutil.Write(t, filepath.Join(repo, "b/old.txt"), "same content\n")
	testutil.Write(t, filepath.Join(repo, "文档/说明.md"), "旧内容\n")
	testutil.Git(t, repo, "init", "-q", "-b", "master")
	testutil.Git(t, repo, "config", "user.email", "test@example.com")
	testutil.Git(t, repo, "config", "user.name", "ReqBoard Test")
	testutil.Git(t, repo, "add", "-A")
	testutil.Git(t, repo, "commit", "-q", "-m", "base")

	testutil.Write(t, filepath.Join(repo, "a/foo.go"), "package a\n\nfunc Foo() int { return 2 }\n")
	testutil.Git(t, repo, "mv", "b/old.txt", "b/new.txt")
	testutil.Write(t, filepath.Join(repo, "文档/说明.md"), "新内容\n")

	files, err := Collect(repo, "master")
	if err != nil {
		t.Fatal(err)
	}
	byPath := map[string]FileDiff{}
	for _, fd := range files {
		byPath[fd.Path] = fd
	}
	if _, ok := byPath["a/foo.go"]; !ok {
		t.Fatalf("expected top-level a/foo.go preserved, got %+v", files)
	}
	if rn, ok := byPath["b/new.txt"]; !ok || rn.Status != "renamed" || rn.OldPath != "b/old.txt" {
		t.Fatalf("expected pure rename b/old.txt -> b/new.txt, got %+v", files)
	}
	if _, ok := byPath["文档/说明.md"]; !ok {
		t.Fatalf("expected unquoted UTF-8 path 文档/说明.md, got %+v", files)
	}
}
