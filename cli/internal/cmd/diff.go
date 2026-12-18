package cmd

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"reqboard/internal/gitx"
	"reqboard/internal/store"
)

const maxDiffResponseBytes = 512 * 1024

func runDiff(a *Args, rest []string) *Error {
	ctx, e := NewCtx(a)
	if e != nil {
		return e
	}
	repoName := strings.TrimSpace(a.Str("repo"))
	relFile := filepath.ToSlash(strings.TrimSpace(a.Str("file")))
	symbol := strings.TrimSpace(a.Str("symbol"))
	focusLine := a.Int("line", 0)
	ctxLines := a.Int("context", 5)
	if ctxLines < 0 {
		ctxLines = 5
	}
	if repoName == "" || relFile == "" {
		return fail("usage: reqboard diff --repo <repo> --file <path> [--symbol <sym>] [--line <n>] [--context <n>] [--json]")
	}
	data, derr := BuildFileDiff(ctx.Root, repoName, relFile, symbol, focusLine, ctxLines)
	if derr != nil {
		return fail("%v", derr.Msg)
	}
	summary := fmt.Sprintf("[REQBOARD DIFF] %s:%s (%s +%v/-%v base=%s)\n",
		repoName, relFile, data["status"], data["added"], data["deleted"], data["base_ref"])
	ctx.Emit(summary, data)
	return nil
}

// BuildFileDiff is the in-process read-only primitive shared by `reqboard diff`
// and the Web UI `/api/diff` endpoint. It enforces the configured repo
// allow-list, rejects traversal/absolute/symlink-escaping paths, and only
// returns real three-dot merge-base git diff hunks (never arbitrary full-file
// reads for unchanged files).
func BuildFileDiff(root, repoName, filePath, symbol string, line, contextLines int) (map[string]interface{}, *Error) {
	root = strings.TrimSpace(root)
	repoName = strings.TrimSpace(repoName)
	rawFile := strings.TrimSpace(filePath)
	if repoName == "" {
		return nil, &Error{Code: 400, Msg: "repo is required"}
	}
	if rawFile == "" {
		return nil, &Error{Code: 400, Msg: "file is required"}
	}
	relFile, verr := validateDiffRelPath(rawFile)
	if verr != nil {
		return nil, verr
	}
	s, serr := store.Open(root)
	if serr != nil {
		return nil, &Error{Code: 400, Msg: serr.Error()}
	}
	cfg, cerr := s.LoadConfig()
	if cerr != nil {
		return nil, &Error{Code: 500, Msg: "load config: " + cerr.Error()}
	}
	var repoPath, baseRef string
	found := false
	for _, rp := range cfg.Repos {
		if rp.Name == repoName {
			repoPath = rp.Path
			baseRef = rp.BaseRef
			found = true
			break
		}
	}
	if !found {
		return nil, &Error{Code: 404, Msg: fmt.Sprintf("repo %q 不在 config.json 中", repoName)}
	}
	if strings.TrimSpace(repoPath) == "" {
		return nil, &Error{Code: 404, Msg: fmt.Sprintf("repo %q 未配置路径", repoName)}
	}
	if !filepath.IsAbs(repoPath) {
		repoPath = filepath.Join(root, repoPath)
	}
	repoAbs, aerr := filepath.Abs(filepath.Clean(repoPath))
	if aerr != nil {
		return nil, &Error{Code: 400, Msg: fmt.Sprintf("resolve repo path: %v", aerr)}
	}
	repoEval, eerr := filepath.EvalSymlinks(repoAbs)
	if eerr != nil {
		return nil, &Error{Code: 404, Msg: fmt.Sprintf("repo path not found: %s", repoAbs)}
	}
	absPath, perr := safeRepoFilePath(repoAbs, repoEval, relFile)
	if perr != nil {
		return nil, perr
	}
	if st, serr := os.Stat(absPath); serr == nil && st.IsDir() {
		return nil, &Error{Code: 400, Msg: "file path is a directory"}
	}
	if contextLines < 0 {
		contextLines = 5
	}
	fd, baseSHA, derr := gitx.CollectFileDiff(repoAbs, baseRef, relFile, contextLines)
	if derr != nil {
		return nil, &Error{Code: 400, Msg: derr.Error()}
	}
	focusLine := line
	if focusLine <= 0 && symbol != "" {
		if raw, rerr := os.ReadFile(absPath); rerr == nil {
			focusLine = findSymbolLine(string(raw), symbol)
		}
	}
	hunks := make([]diffHunk, 0, len(fd.Hunks))
	if !fd.Binary {
		for _, h := range fd.Hunks {
			hunks = append(hunks, convertHunk(h))
		}
	}
	hunks, truncated := truncateDiffHunks(hunks, maxDiffResponseBytes)
	return map[string]interface{}{
		"ok":         true,
		"repo":       repoName,
		"file":       relFile,
		"abs_path":   absPath,
		"base_ref":   baseSHA,
		"symbol":     symbol,
		"focus_line": focusLine,
		"status":     fd.Status,
		"added":      fd.Added,
		"deleted":    fd.Deleted,
		"binary":     fd.Binary,
		"hunks":      hunks,
		"truncated":  truncated,
	}, nil
}

func validateDiffRelPath(raw string) (string, *Error) {
	if strings.ContainsRune(raw, '\x00') {
		return "", &Error{Code: 400, Msg: "invalid file path: NUL byte not allowed"}
	}
	if strings.Contains(raw, "\\") {
		return "", &Error{Code: 400, Msg: "invalid file path: backslash not allowed"}
	}
	if filepath.IsAbs(raw) || strings.HasPrefix(raw, "/") || (len(raw) >= 2 && raw[1] == ':') {
		return "", &Error{Code: 400, Msg: "invalid file path: must be relative to repo root"}
	}
	for _, seg := range strings.Split(raw, "/") {
		if seg == ".." {
			return "", &Error{Code: 400, Msg: "invalid file path: traversal not allowed"}
		}
	}
	clean := filepath.ToSlash(filepath.Clean(filepath.FromSlash(raw)))
	if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") || strings.HasPrefix(clean, "/") {
		return "", &Error{Code: 400, Msg: "invalid file path"}
	}
	return clean, nil
}

func pathWithinRepo(root, target string) bool {
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return false
	}
	if rel == "." {
		return true
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return false
	}
	return true
}

func safeRepoFilePath(repoAbs, repoEval, relFile string) (string, *Error) {
	abs := filepath.Clean(filepath.Join(repoAbs, filepath.FromSlash(relFile)))
	if !pathWithinRepo(repoAbs, abs) {
		return "", &Error{Code: 400, Msg: "invalid file path outside repo"}
	}
	if _, err := os.Lstat(abs); err == nil {
		eval, eerr := filepath.EvalSymlinks(abs)
		if eerr != nil {
			return "", &Error{Code: 403, Msg: "cannot resolve file path"}
		}
		if !pathWithinRepo(repoEval, eval) {
			return "", &Error{Code: 403, Msg: "file path escapes repo root via symlink"}
		}
		if st, serr := os.Stat(eval); serr != nil {
			return "", &Error{Code: 403, Msg: "cannot stat file path"}
		} else if st.IsDir() {
			return "", &Error{Code: 400, Msg: "file path is a directory"}
		}
		return abs, nil
	} else if !os.IsNotExist(err) {
		return "", &Error{Code: 403, Msg: "cannot inspect file path"}
	}
	// Deleted/untracked paths may not exist yet; verify the nearest existing
	// ancestor still resolves inside the repo so symlinked directories cannot
	// redirect the path outside.
	cur := abs
	var suffix []string
	for {
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		suffix = append([]string{filepath.Base(cur)}, suffix...)
		cur = parent
		ev, e := filepath.EvalSymlinks(cur)
		if e == nil {
			candidate := filepath.Join(append([]string{ev}, suffix...)...)
			if !pathWithinRepo(repoEval, candidate) {
				return "", &Error{Code: 403, Msg: "file path escapes repo root via symlink"}
			}
			break
		}
		if !os.IsNotExist(e) {
			return "", &Error{Code: 403, Msg: "cannot resolve file path"}
		}
	}
	return abs, nil
}

func truncateDiffHunks(hunks []diffHunk, maxBytes int) ([]diffHunk, bool) {
	if len(hunks) == 0 {
		return hunks, false
	}
	budget := maxBytes - 2048
	if budget < 256 {
		budget = 256
	}
	used := 0
	out := make([]diffHunk, 0, len(hunks))
	for _, h := range hunks {
		hb, _ := json.Marshal(h.Header)
		hcost := len(hb) + 48
		if used+hcost > budget {
			return out, true
		}
		nh := diffHunk{Header: h.Header, Lines: make([]diffLine, 0, len(h.Lines))}
		used += hcost
		for _, l := range h.Lines {
			lb, _ := json.Marshal(l)
			lcost := len(lb) + 1
			if used+lcost > budget {
				out = append(out, nh)
				return out, true
			}
			nh.Lines = append(nh.Lines, l)
			used += lcost
		}
		out = append(out, nh)
	}
	return out, false
}

type diffLine struct {
	Kind    string `json:"kind"` // ctx | add | del
	OldLine int    `json:"old_line"`
	NewLine int    `json:"new_line"`
	Text    string `json:"text"`
}

type diffHunk struct {
	Header string     `json:"header"`
	Lines  []diffLine `json:"lines"`
}

func convertHunk(h gitx.Hunk) diffHunk {
	out := diffHunk{Header: h.Header, Lines: make([]diffLine, 0, len(h.Lines))}
	oldN := h.OldStart
	newN := h.NewStart
	for _, raw := range h.Lines {
		if raw == `\ No newline at end of file` {
			continue
		}
		if strings.HasPrefix(raw, "+") {
			out.Lines = append(out.Lines, diffLine{Kind: "add", NewLine: newN, Text: raw[1:]})
			newN++
		} else if strings.HasPrefix(raw, "-") {
			out.Lines = append(out.Lines, diffLine{Kind: "del", OldLine: oldN, Text: raw[1:]})
			oldN++
		} else if strings.HasPrefix(raw, " ") {
			out.Lines = append(out.Lines, diffLine{Kind: "ctx", OldLine: oldN, NewLine: newN, Text: raw[1:]})
			oldN++
			newN++
		}
	}
	return out
}

func findSymbolLine(source, symbol string) int {
	if strings.TrimSpace(symbol) == "" {
		return 0
	}
	lines := strings.Split(source, "\n")
	parts := strings.Split(symbol, ".")
	name := regexp.QuoteMeta(parts[len(parts)-1])
	var cands []*regexp.Regexp
	if len(parts) > 1 {
		recv := regexp.QuoteMeta(parts[len(parts)-2])
		cands = append(cands, regexp.MustCompile(`\bfunc\s*\([^)]*\b`+recv+`\b[^)]*\)\s*`+name+`\b`))
	}
	cands = append(cands,
		regexp.MustCompile(`\bfunc\s+(?:\([^)]*\)\s*)?`+name+`\s*\(`),
		regexp.MustCompile(`\btype\s+`+name+`\b`),
		regexp.MustCompile(`\b(?:struct|service|enum|union|exception|message)\s+`+name+`\b`),
		regexp.MustCompile(`\b(?:const|var)\s+`+name+`\b`),
		regexp.MustCompile(`^\s*`+name+`\b`),
	)
	for i, line := range lines {
		for _, re := range cands {
			if re.MatchString(line) {
				return i + 1
			}
		}
	}
	return 0
}
