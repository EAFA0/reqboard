// Package gitx runs real git diffs and exposes hunks for attribution.
package gitx

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// Hunk is one unified diff hunk.
type Hunk struct {
	OldStart int      `json:"old_start"`
	OldCount int      `json:"old_count"`
	NewStart int      `json:"new_start"`
	NewCount int      `json:"new_count"`
	Header   string   `json:"header"`
	Lines    []string `json:"lines,omitempty"`
}

// FileDiff is the change set of one file relative to the base ref.
type FileDiff struct {
	Path      string `json:"path"`
	OldPath   string `json:"old_path,omitempty"`
	Status    string `json:"status"` // added | modified | deleted | untracked
	Added     int    `json:"added"`
	Deleted   int    `json:"deleted"`
	Binary    bool   `json:"binary,omitempty"`
	Untracked bool   `json:"untracked,omitempty"`
	Hunks     []Hunk `json:"hunks,omitempty"`
}

var hunkRe = regexp.MustCompile(`^@@ -(\d+)(?:,(\d+))? \+(\d+)(?:,(\d+))? @@(.*)$`)

// MergeBase returns the common ancestor of ref and HEAD. Diffing against this
// SHA is the three-dot semantics: it includes committed branch changes plus
// uncommitted working-tree changes, without reporting base-branch-only commits
// as reverse deletions.
func MergeBase(repoPath, ref string) (string, error) {
	out, err := run(repoPath, "merge-base", ref, "HEAD")
	if err != nil {
		return "", err
	}
	sha := strings.TrimSpace(out)
	if sha == "" {
		return "", fmt.Errorf("git merge-base %s HEAD returned no ancestor", ref)
	}
	return sha, nil
}

// ResolveBase returns the merge-base SHA for baseRef, falling back to the
// original ref when merge-base cannot be computed (detached/odd histories).
func ResolveBase(repoPath, baseRef string) string {
	if strings.TrimSpace(baseRef) == "" {
		return "HEAD"
	}
	if sha, err := MergeBase(repoPath, baseRef); err == nil && sha != "" {
		return sha
	}
	return baseRef
}

// IsAncestor reports whether ancestor is an ancestor of (or equal to)
// descendant. Any git error (including unrelated histories) yields false.
func IsAncestor(repoPath, ancestor, descendant string) bool {
	if strings.TrimSpace(ancestor) == "" || strings.TrimSpace(descendant) == "" {
		return false
	}
	cmd := exec.Command("git", "-C", repoPath, "merge-base", "--is-ancestor", ancestor, descendant)
	return cmd.Run() == nil
}

// trunkCandidates are the default trunk refs probed in priority order.
var trunkCandidates = []string{"origin/master", "origin/main", "master", "main"}

// MergedTrunkBase returns the merge-base of HEAD and the default trunk when the
// branch has merged trunk commits newer than resolvedBase (for example, it
// merged origin/master after forking from an older feature base). A diff
// against resolvedBase then also reports trunk-only edits as orphans; callers
// can re-check orphan entries against the returned SHA to drop that drift.
//
// It returns "" for ordinary branches (the trunk fork point is already
// contained in resolvedBase) so they keep the original diff with no extra git
// work beyond the cheap ancestor probe.
func MergedTrunkBase(repoPath, resolvedBase string) string {
	if strings.TrimSpace(resolvedBase) == "" {
		return ""
	}
	for _, ref := range trunkCandidates {
		trunk, err := ResolveCommit(repoPath, ref)
		if err != nil || trunk == "" {
			continue
		}
		m, err := MergeBase(repoPath, trunk)
		if err != nil || m == "" {
			return ""
		}
		if m == resolvedBase || IsAncestor(repoPath, m, resolvedBase) {
			return ""
		}
		return m
	}
	return ""
}

// Collect returns all working-tree changes of a repo against baseRef, including
// untracked files. Generated files are NOT filtered here (the audit layer does
// that so callers can see the raw set).
func Collect(repoPath, baseRef string) ([]FileDiff, error) {
	if baseRef == "" {
		baseRef = "HEAD"
	}
	base := ResolveBase(repoPath, baseRef)
	return CollectAt(repoPath, base)
}

// maxUntrackedReadBytes caps how large an untracked file we read into memory
// when checking for binary content / counting lines (guards against huge
// untracked logs or artifacts OOMing `reqboard status`/`check`).
const maxUntrackedReadBytes = 16 << 20 // 16 MiB

// MergedAuditTree returns the merge result and paths whose contents are unresolved.
// Synthetic objects live in the caller's temporary directory, never in the audited repo.
func MergedAuditTree(repoPath, base, trunk, objects string) (string, []string, error) {
	source, err := run(repoPath, "rev-parse", "--path-format=absolute", "--git-path", "objects")
	if err != nil {
		return "", nil, err
	}
	if err := os.MkdirAll(filepath.Join(objects, "info"), 0700); err != nil {
		return "", nil, err
	}
	if err := os.WriteFile(filepath.Join(objects, "info", "alternates"), []byte(source), 0600); err != nil {
		return "", nil, err
	}
	cmd := gitCommand(repoPath, objects, "merge-tree", "--write-tree", "--name-only", "--no-messages", "-z", base, trunk)
	out, err := cmd.Output()
	if err == nil {
		return strings.TrimRight(string(out), "\x00\n"), nil, nil
	}
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 1 || !bytes.HasSuffix(out, []byte{0}) {
		return "", nil, err
	}
	tree, paths, _ := strings.Cut(strings.TrimSuffix(string(out), "\x00"), "\x00")
	if tree == "" || paths == "" {
		return "", nil, err
	}
	return tree, strings.Split(paths, "\x00"), nil
}

// CollectAt is Collect with an already-resolved base SHA, so callers that cache
// the merge-base per repo never re-run ResolveBase for every file/operation.
func CollectAt(repoPath, base string) ([]FileDiff, error) {
	return CollectAtWithObjects(repoPath, base, "")
}

// CollectAtWithObjects can compare the working tree with a private audit tree.
func CollectAtWithObjects(repoPath, base, objects string) ([]FileDiff, error) {
	if base == "" {
		base = "HEAD"
	}
	out, err := runWithObjects(repoPath, objects, "-c", "core.quotepath=false", "diff", "--unified=0", "--no-color", "--no-ext-diff", "--no-prefix", base, "--")
	if err != nil {
		return nil, fmt.Errorf("git diff in %s: %w", repoPath, err)
	}
	files := parseDiff(out)

	untracked, err := run(repoPath, "-c", "core.quotepath=false", "ls-files", "--others", "--exclude-standard", "-z")
	if err != nil {
		return nil, fmt.Errorf("git ls-files in %s: %w", repoPath, err)
	}
	for _, p := range strings.Split(untracked, "\x00") {
		if p == "" {
			continue
		}
		abs := filepath.Join(repoPath, p)
		st, serr := os.Stat(abs)
		if serr != nil || st.IsDir() {
			continue
		}
		if st.Size() > maxUntrackedReadBytes {
			files = append(files, FileDiff{Path: p, Status: "untracked", Untracked: true, Binary: true})
			continue
		}
		data, err := os.ReadFile(abs)
		if err != nil {
			continue
		}
		if bytes.IndexByte(data, 0) >= 0 {
			files = append(files, FileDiff{Path: p, Status: "untracked", Untracked: true, Binary: true})
			continue
		}
		n := countLines(data)
		files = append(files, FileDiff{Path: p, Status: "untracked", Untracked: true, Added: n})
	}
	return files, nil
}

func countLines(data []byte) int {
	if len(data) == 0 {
		return 0
	}
	n := bytes.Count(data, []byte("\n"))
	if data[len(data)-1] != '\n' {
		n++
	}
	return n
}

func parseDiff(out string) []FileDiff {
	var files []FileDiff
	var cur *FileDiff
	var hunk *Hunk
	finalizeHunk := func() {
		if cur != nil && hunk != nil {
			cur.Hunks = append(cur.Hunks, *hunk)
			hunk = nil
		}
	}
	finalizeFile := func() {
		finalizeHunk()
		if cur == nil {
			return
		}
		if cur.Path == "" {
			cur.Path = cur.OldPath
		}
		if cur.Path == "" {
			cur = nil
			return
		}
		if cur.Status == "" {
			if cur.OldPath == "" || cur.OldPath == cur.Path {
				cur.Status = "modified"
			}
		}
		files = append(files, *cur)
		cur = nil
	}

	for _, line := range strings.Split(out, "\n") {
		switch {
		case strings.HasPrefix(line, "diff --git "):
			finalizeFile()
			cur = &FileDiff{Hunks: []Hunk{}}
			if oldP, newP := parseDiffGitHeader(line); newP != "" {
				// Defaults only: --- / +++ and rename lines refine them for
				// text diffs. Binary diffs have neither, so these are the only
				// path source for them.
				cur.OldPath = oldP
				cur.Path = newP
			}
		case cur == nil:
			continue
		case strings.HasPrefix(line, "new file mode"):
			cur.Status = "added"
		case strings.HasPrefix(line, "deleted file mode"):
			cur.Status = "deleted"
		case hunk == nil && strings.HasPrefix(line, "rename from "):
			cur.OldPath = cleanPath(strings.TrimPrefix(line, "rename from "))
			if cur.Status == "" {
				cur.Status = "renamed"
			}
		case hunk == nil && strings.HasPrefix(line, "rename to "):
			cur.Path = cleanPath(strings.TrimPrefix(line, "rename to "))
			if cur.Status == "" {
				cur.Status = "renamed"
			}
		case strings.HasPrefix(line, "Binary files ") || strings.HasPrefix(line, "GIT binary patch"):
			cur.Binary = true
			if oldP, newP, ok := parseBinaryFilesLine(line); ok {
				if oldP != "" && oldP != "/dev/null" {
					cur.OldPath = oldP
				}
				if newP != "" && newP != "/dev/null" {
					cur.Path = newP
				}
			}
		case hunk == nil && strings.HasPrefix(line, "--- "):
			p := strings.TrimSpace(strings.TrimPrefix(line, "--- "))
			if p != "/dev/null" {
				cur.OldPath = cleanPath(p)
			}
		case hunk == nil && strings.HasPrefix(line, "+++ "):
			p := strings.TrimSpace(strings.TrimPrefix(line, "+++ "))
			if p == "/dev/null" {
				cur.Status = "deleted"
			} else {
				cur.Path = cleanPath(p)
			}
		case strings.HasPrefix(line, "@@ "):
			finalizeHunk()
			m := hunkRe.FindStringSubmatch(line)
			if m == nil {
				continue
			}
			os, _ := strconv.Atoi(m[1])
			oc := 1
			if m[2] != "" {
				oc, _ = strconv.Atoi(m[2])
			}
			ns, _ := strconv.Atoi(m[3])
			nc := 1
			if m[4] != "" {
				nc, _ = strconv.Atoi(m[4])
			}
			hunk = &Hunk{OldStart: os, OldCount: oc, NewStart: ns, NewCount: nc, Header: line, Lines: []string{}}
		case hunk != nil:
			hunk.Lines = append(hunk.Lines, line)
			if strings.HasPrefix(line, "+") {
				cur.Added++
			} else if strings.HasPrefix(line, "-") {
				cur.Deleted++
			}
		}
	}
	finalizeFile()
	return files
}

func cleanPath(p string) string {
	p = strings.TrimSpace(p)
	if i := strings.IndexByte(p, '\t'); i >= 0 {
		p = p[:i]
	}
	if strings.HasPrefix(p, `"`) && strings.HasSuffix(p, `"`) {
		if u, err := strconv.Unquote(p); err == nil {
			p = u
		}
	}
	return filepath.ToSlash(p)
}

// parseDiffGitHeader extracts the old/new paths from a "diff --git ..."
// header. The audit invokes git with --no-prefix, so the common form is
// "diff --git OLD NEW"; the default a/ b/ form is accepted too. Paths may
// contain spaces; the separator is therefore the last " b/" marker for the
// prefixed form and a best-effort last space otherwise.
func parseDiffGitHeader(line string) (oldPath, newPath string) {
	rest := strings.TrimSpace(strings.TrimPrefix(line, "diff --git "))
	if rest == "" {
		return "", ""
	}
	if strings.HasPrefix(rest, `"`) {
		parts := splitQuotedPair(rest)
		if len(parts) == 2 {
			return cleanPath(parts[0]), cleanPath(parts[1])
		}
	}
	if strings.HasPrefix(rest, "a/") {
		if i := strings.LastIndex(rest, " b/"); i >= 0 {
			return cleanPath(rest[2:i]), cleanPath(rest[i+3:])
		}
	}
	if i := strings.LastIndex(rest, " "); i >= 0 {
		return cleanPath(rest[:i]), cleanPath(rest[i+1:])
	}
	return "", cleanPath(rest)
}

// splitQuotedPair parses two double-quoted git paths separated by whitespace.
func splitQuotedPair(s string) []string {
	var out []string
	for len(s) > 0 {
		s = strings.TrimLeft(s, " \t")
		if !strings.HasPrefix(s, `"`) {
			break
		}
		end := 1
		for end < len(s) {
			if s[end] == '\\' {
				end += 2
				continue
			}
			if s[end] == '"' {
				break
			}
			end++
		}
		if end >= len(s) {
			break
		}
		out = append(out, s[1:end])
		s = s[end+1:]
	}
	return out
}

// parseBinaryFilesLine parses "Binary files OLD and NEW differ" (git may
// quote paths). It returns false for the "GIT binary patch" marker.
func parseBinaryFilesLine(line string) (oldPath, newPath string, ok bool) {
	const prefix = "Binary files "
	if !strings.HasPrefix(line, prefix) {
		return "", "", false
	}
	body := strings.TrimPrefix(line, prefix)
	body = strings.TrimSuffix(body, " differ")
	if i := strings.LastIndex(body, " and "); i >= 0 {
		return cleanPath(body[:i]), cleanPath(body[i+5:]), true
	}
	return "", "", false
}

func run(repoPath string, args ...string) (string, error) {
	return runWithObjects(repoPath, "", args...)
}

func runWithObjects(repoPath, objects string, args ...string) (string, error) {
	cmd := gitCommand(repoPath, objects, args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg != "" {
			return "", fmt.Errorf("%v: %s", err, msg)
		}
		return "", err
	}
	return string(out), nil
}

func gitCommand(repoPath, objects string, args ...string) *exec.Cmd {
	cmd := exec.Command("git", append([]string{"-C", repoPath}, args...)...)
	if objects != "" {
		cmd.Env = append(os.Environ(), "GIT_OBJECT_DIRECTORY="+objects, "GIT_OPTIONAL_LOCKS=0")
	}
	return cmd
}

// ShowFile returns the content of a file at a ref.
func ShowFile(repoPath, ref, path string) ([]byte, error) {
	return ShowFileWithObjects(repoPath, ref, path, "")
}

func ShowFileWithObjects(repoPath, ref, path, objects string) ([]byte, error) {
	out, err := runWithObjects(repoPath, objects, "show", ref+":"+path)
	if err != nil {
		return nil, err
	}
	return []byte(out), nil
}

// DiffFile returns hunks for one file at a chosen context size.
func DiffFile(repoPath, baseRef, path string, context int) ([]Hunk, error) {
	if context < 0 {
		context = 0
	}
	base := ResolveBase(repoPath, baseRef)
	out, err := run(repoPath, "-c", "core.quotepath=false", "diff", fmt.Sprintf("--unified=%d", context), "--no-color", "--no-ext-diff", "--no-prefix", base, "--", path)
	if err != nil {
		return nil, err
	}
	files := parseDiff(out)
	if len(files) == 0 {
		return []Hunk{}, nil
	}
	return files[0].Hunks, nil
}

// CollectFile returns a FileDiff for one file with contextLines of unified
// context, falling back to untracked file contents or clean working-tree
// contents when no diff hunks exist.
func CollectFile(repoPath, baseRef, relPath string, contextLines int) (*FileDiff, string, error) {
	return collectFile(repoPath, baseRef, relPath, contextLines, true)
}

// CollectFileDiff is like CollectFile but never returns unchanged working-tree
// contents as a synthetic full-file hunk. It is the safe read-only primitive
// for diff viewers that must only expose real git diff hunks.
func CollectFileDiff(repoPath, baseRef, relPath string, contextLines int) (*FileDiff, string, error) {
	return collectFile(repoPath, baseRef, relPath, contextLines, false)
}

func collectFile(repoPath, baseRef, relPath string, contextLines int, includeUnchanged bool) (*FileDiff, string, error) {
	if contextLines < 0 {
		contextLines = 3
	}
	if baseRef == "" {
		baseRef = "HEAD"
	}
	base := ResolveBase(repoPath, baseRef)
	out, err := run(repoPath, "-c", "core.quotepath=false", "diff", fmt.Sprintf("--unified=%d", contextLines), "--no-color", "--no-ext-diff", "--no-prefix", base, "--", relPath)
	if err != nil {
		return nil, base, err
	}
	files := parseDiff(out)
	if len(files) > 0 {
		fd := files[0]
		return &fd, base, nil
	}
	// File may be untracked or unchanged relative to merge-base.
	abs := filepath.Join(repoPath, filepath.FromSlash(relPath))
	st, serr := os.Stat(abs)
	if serr != nil || st.IsDir() {
		return &FileDiff{Path: relPath, Status: "clean", Hunks: []Hunk{}}, base, nil
	}
	if st.Size() > maxUntrackedReadBytes {
		return &FileDiff{Path: relPath, Status: "untracked", Binary: true}, base, nil
	}
	data, rerr := os.ReadFile(abs)
	if rerr != nil {
		return &FileDiff{Path: relPath, Status: "clean", Hunks: []Hunk{}}, base, nil
	}
	if bytes.IndexByte(data, 0) >= 0 {
		return &FileDiff{Path: relPath, Status: "untracked", Binary: true}, base, nil
	}
	// Check if file is untracked by git.
	untrackedOut, _ := run(repoPath, "-c", "core.quotepath=false", "ls-files", "--others", "--exclude-standard", "--", relPath)
	isUntracked := strings.TrimSpace(untrackedOut) != ""
	rawLines := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
	if len(data) == 0 {
		rawLines = nil
	}
	fd := &FileDiff{Path: relPath, Status: "clean", Hunks: []Hunk{}}
	if isUntracked {
		fd.Status = "untracked"
		fd.Untracked = true
		fd.Added = len(rawLines)
		hLines := make([]string, 0, len(rawLines))
		for _, l := range rawLines {
			hLines = append(hLines, "+"+l)
		}
		if len(hLines) > 0 {
			fd.Hunks = append(fd.Hunks, Hunk{
				OldStart: 0, OldCount: 0, NewStart: 1, NewCount: len(hLines),
				Header: fmt.Sprintf("@@ -0,0 +1,%d @@ (untracked new file)", len(hLines)),
				Lines:  hLines,
			})
		}
		return fd, base, nil
	}
	if !includeUnchanged {
		return fd, base, nil
	}
	// Unchanged working file: return full file as context hunk so the viewer can still inspect it.
	if len(rawLines) > 0 {
		hLines := make([]string, 0, len(rawLines))
		for _, l := range rawLines {
			hLines = append(hLines, " "+l)
		}
		fd.Hunks = append(fd.Hunks, Hunk{
			OldStart: 1, OldCount: len(hLines), NewStart: 1, NewCount: len(hLines),
			Header: fmt.Sprintf("@@ -1,%d +1,%d @@ (no diff vs base)", len(hLines), len(hLines)),
			Lines:  hLines,
		})
	}
	return fd, base, nil
}

// IsRepo reports whether path is a git worktree.
func IsRepo(path string) bool {
	_, err := os.Stat(filepath.Join(path, ".git"))
	if err == nil {
		return true
	}
	// worktrees / submodules may use a .git file; git rev-parse is authoritative.
	cmd := exec.Command("git", "-C", path, "rev-parse", "--git-dir")
	return cmd.Run() == nil
}

// HeadCommit returns the current HEAD SHA of a repo.
func HeadCommit(repoPath string) (string, error) {
	out, err := run(repoPath, "rev-parse", "HEAD")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(out), nil
}

// ResolveCommit resolves a ref to a full commit SHA.
func ResolveCommit(repoPath, ref string) (string, error) {
	out, err := run(repoPath, "rev-parse", "--verify", ref+"^{commit}")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(out), nil
}

// TrackedTreeClean reports whether the repo has no staged or unstaged changes
// to tracked files.
func TrackedTreeClean(repoPath string) (bool, error) {
	out, err := run(repoPath, "status", "--porcelain", "--untracked-files=no")
	if err != nil {
		return false, err
	}
	return strings.TrimSpace(out) == "", nil
}
