package cmd

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"reqboard/internal/testutil"
)

func TestResolveUISSHHost(t *testing.T) {
	t.Setenv("REQBOARD_SSH_HOST", "")
	if got := resolveUISSHHost(ParseArgs(nil)); got != "" {
		t.Fatalf("default ssh host = %q, want empty", got)
	}

	t.Setenv("REQBOARD_SSH_HOST", "env-host")
	if got := resolveUISSHHost(ParseArgs(nil)); got != "env-host" {
		t.Fatalf("env ssh host = %q, want env-host", got)
	}
	if got := resolveUISSHHost(ParseArgs([]string{"--ssh-host", "flag-host"})); got != "flag-host" {
		t.Fatalf("flag ssh host = %q, want flag-host", got)
	}
	if got := resolveUISSHHost(ParseArgs([]string{"--ssh-host=flag-host"})); got != "flag-host" {
		t.Fatalf("flag= ssh host = %q, want flag-host", got)
	}
	if got := resolveUISSHHost(ParseArgs([]string{"--ssh-host", "  flag-host  "})); got != "flag-host" {
		t.Fatalf("trimmed ssh host = %q, want flag-host", got)
	}
}

func TestNormalizeUIAddrLoopbackOnly(t *testing.T) {
	good := map[string]string{
		"":                 "127.0.0.1:4318",
		"127.0.0.1:4318":   "127.0.0.1:4318",
		":4318":            "127.0.0.1:4318",
		"localhost:4318":   "localhost:4318",
		"[::1]:4318":       "[::1]:4318",
		"  localhost:5000": "localhost:5000",
	}
	for input, want := range good {
		got, err := normalizeUIAddr(input)
		if err != nil || got != want {
			t.Fatalf("normalizeUIAddr(%q) = %q, %v; want %q", input, got, err, want)
		}
	}
	bad := []string{
		"0.0.0.0:4318",
		"10." + "0.0.1:4318",
		"192." + "168.1.5:4318",
		"example.com:4318",
	}
	for _, input := range bad {
		_, err := normalizeUIAddr(input)
		if err == nil || !strings.Contains(err.Msg, "reqboard ui 仅允许监听本机 loopback") {
			t.Fatalf("normalizeUIAddr(%q) err = %v, want loopback rejection", input, err)
		}
	}
	if _, err := normalizeUIAddr("127.0.0.1"); err == nil {
		t.Fatal("missing port must be rejected")
	}
}

func TestRunUIRejectsNonLoopbackAddr(t *testing.T) {
	for _, addr := range []string{"0.0.0.0:4318", "10." + "0.0.1:4318"} {
		err := runUI(ParseArgs([]string{"--addr", addr}), nil)
		if err == nil || !strings.Contains(err.Msg, "reqboard ui 仅允许监听本机 loopback") {
			t.Fatalf("runUI --addr %s err = %v, want loopback rejection", addr, err)
		}
	}
}

func TestBuildFileDiffSecurityAndBounds(t *testing.T) {
	f := setupCLI(t)
	testutil.Write(t, filepath.Join(f.repoPath, "svc", "stable.go"),
		"package svc\n\nfunc Stable() string {\n\treturn \"UNCHANGED_FULL_BODY_SENTINEL\"\n}\n")
	testutil.Commit(t, f.repoPath, "add stable")
	testutil.Write(t, filepath.Join(f.repoPath, "svc", "issue.go"),
		"package svc\n\nfunc CreateIssue() string {\n\treturn \"v3\"\n}\n\nfunc CloseIssue() string {\n\treturn \"cancel\"\n}\n")

	data, err := BuildFileDiff(f.root, "api", "svc/issue.go", "CreateIssue", 0, 3)
	if err != nil || data["ok"] != true {
		t.Fatalf("BuildFileDiff valid = %v, err=%v", data, err)
	}
	if data["focus_line"].(int) != 3 || data["added"].(int) != 1 {
		t.Fatalf("unexpected diff result: %v", data)
	}
	if hunks, _ := data["hunks"].([]diffHunk); len(hunks) == 0 {
		t.Fatalf("expected hunks: %v", data)
	}

	// Unchanged file: no hunks and no full file content leak.
	unchanged, err := BuildFileDiff(f.root, "api", "svc/stable.go", "", 0, 3)
	if err != nil || unchanged["ok"] != true {
		t.Fatalf("unchanged diff = %v, err=%v", unchanged, err)
	}
	if hunks, _ := unchanged["hunks"].([]diffHunk); len(hunks) != 0 {
		t.Fatalf("unchanged file must not return full-file hunks: %v", unchanged)
	}
	raw, _ := json.Marshal(unchanged)
	if strings.Contains(string(raw), "UNCHANGED_FULL_BODY_SENTINEL") {
		t.Fatal("unchanged full content leaked from BuildFileDiff")
	}

	if _, err := BuildFileDiff(f.root, "missing", "svc/issue.go", "", 0, 3); err == nil || err.Code != 404 {
		t.Fatalf("unregistered repo err = %v, want 404", err)
	}
	for _, badFile := range []string{
		"../outside.go",
		"svc/../../secret.go",
		"/etc/passwd",
		"svc\\issue.go",
		"svc/issue.go\x00.txt",
	} {
		if _, err := BuildFileDiff(f.root, "api", badFile, "", 0, 3); err == nil || err.Code != 400 {
			t.Fatalf("bad file %q err = %v, want 400", badFile, err)
		}
	}
	secret := filepath.Join(f.root, "secret.go")
	if werr := os.WriteFile(secret, []byte("package secret\n"), 0o644); werr != nil {
		t.Fatal(werr)
	}
	if lerr := os.Symlink(secret, filepath.Join(f.repoPath, "svc", "escape.go")); lerr != nil {
		t.Fatal(lerr)
	}
	if _, err := BuildFileDiff(f.root, "api", "svc/escape.go", "", 0, 3); err == nil || err.Code != 403 {
		t.Fatalf("symlink escape err = %v, want 403", err)
	}

	// Binary files only expose the binary marker and path.
	if werr := os.WriteFile(filepath.Join(f.repoPath, "svc", "blob.bin"), []byte{0, 1, 2, 3, 0, 4}, 0o644); werr != nil {
		t.Fatal(werr)
	}
	bin, err := BuildFileDiff(f.root, "api", "svc/blob.bin", "", 0, 3)
	if err != nil || bin["binary"] != true {
		t.Fatalf("binary diff = %v, err=%v", bin, err)
	}
	if hunks, _ := bin["hunks"].([]diffHunk); len(hunks) != 0 {
		t.Fatalf("binary diff must not include text hunks: %v", bin)
	}

	// Oversized diffs are safely truncated below the response budget.
	var big strings.Builder
	for i := 0; i < 12000; i++ {
		big.WriteString("0123456789abcdef0123456789abcdef0123456789abcdef0123456789\n")
	}
	if werr := os.WriteFile(filepath.Join(f.repoPath, "svc", "big.txt"), []byte(big.String()), 0o644); werr != nil {
		t.Fatal(werr)
	}
	large, err := BuildFileDiff(f.root, "api", "svc/big.txt", "", 0, 3)
	if err != nil || large["truncated"] != true {
		t.Fatalf("large diff truncated = %v, err=%v", large["truncated"], err)
	}
	encoded, _ := json.Marshal(large)
	if len(encoded) > maxDiffResponseBytes {
		t.Fatalf("truncated response = %d bytes, want <= %d", len(encoded), maxDiffResponseBytes)
	}
}
