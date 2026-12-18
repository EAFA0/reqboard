package gitx

import (
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// AuthorInfo identifies a Git commit author (never committer, so rebasing a
// shared branch preserves original authorship).
type AuthorInfo struct {
	Name  string
	Email string
}

// Label returns a concise human-readable author display string.
func (a AuthorInfo) Label() string {
	if n := strings.TrimSpace(a.Name); n != "" {
		return n
	}
	return strings.TrimSpace(a.Email)
}

func (a AuthorInfo) key() string {
	e := strings.ToLower(strings.TrimSpace(a.Email))
	if e != "" {
		return "e:" + e
	}
	return "n:" + strings.ToLower(strings.TrimSpace(a.Name))
}

// CurrentAuthor reads the repository's configured git user identity.
func CurrentAuthor(repoPath string) AuthorInfo {
	email, _ := run(repoPath, "config", "user.email")
	name, _ := run(repoPath, "config", "user.name")
	return AuthorInfo{
		Name:  strings.TrimSpace(name),
		Email: strings.TrimSpace(email),
	}
}

// AuthorMatcher determines whether a commit author belongs to the current user.
type AuthorMatcher struct {
	emails map[string]bool
	names  map[string]bool
}

// NewAuthorMatcher builds a matcher from optional explicit identifiers (emails
// or names) falling back to the repo's git config user.email / user.name.
func NewAuthorMatcher(explicit []string, fallback AuthorInfo) *AuthorMatcher {
	m := &AuthorMatcher{emails: map[string]bool{}, names: map[string]bool{}}
	add := func(raw string) {
		v := strings.ToLower(strings.TrimSpace(raw))
		v = strings.Trim(v, "<>")
		if v == "" {
			return
		}
		if strings.Contains(v, "@") {
			m.emails[v] = true
		} else {
			m.names[v] = true
		}
	}
	for _, s := range explicit {
		add(s)
	}
	if len(m.emails) == 0 && len(m.names) == 0 {
		if e := strings.ToLower(strings.TrimSpace(fallback.Email)); e != "" {
			m.emails[e] = true
		} else if n := strings.ToLower(strings.TrimSpace(fallback.Name)); n != "" {
			m.names[n] = true
		}
	}
	return m
}

// Empty reports whether no local or configured author identity is known.
func (m *AuthorMatcher) Empty() bool {
	return m == nil || (len(m.emails) == 0 && len(m.names) == 0)
}

// Matches reports whether a belongs to the current user.
func (m *AuthorMatcher) Matches(a AuthorInfo) bool {
	if m.Empty() {
		return false
	}
	email := strings.ToLower(strings.TrimSpace(strings.Trim(a.Email, "<>")))
	if email != "" && m.emails[email] {
		return true
	}
	name := strings.ToLower(strings.TrimSpace(a.Name))
	if name != "" && m.names[name] {
		return true
	}
	if email != "" {
		if local, _, ok := strings.Cut(email, "@"); ok && local != "" && m.names[local] {
			return true
		}
	}
	return false
}

// BranchFileAuthors returns (1) per-file commit authors in base..HEAD (ignoring
// merge commits so original authors are preserved) and (2) the set of files
// currently dirty in the working tree or index relative to HEAD.
func BranchFileAuthors(repoPath, base string) (map[string][]AuthorInfo, map[string]bool, error) {
	fileAuthors := map[string][]AuthorInfo{}
	seen := map[string]map[string]bool{}
	addAuthor := func(path string, a AuthorInfo) {
		p := filepath.ToSlash(strings.TrimSpace(path))
		if p == "" {
			return
		}
		k := a.key()
		if k == "n:" {
			return
		}
		if seen[p] == nil {
			seen[p] = map[string]bool{}
		}
		if seen[p][k] {
			return
		}
		seen[p][k] = true
		fileAuthors[p] = append(fileAuthors[p], a)
	}

	if base != "" && base != "HEAD" {
		out, err := run(repoPath, "-c", "core.quotepath=false", "log", "--no-merges", "--format=__RB_COMMIT__\x1f%an\x1f%ae", "--name-status", base+"..HEAD")
		if err == nil && strings.TrimSpace(out) != "" {
			var cur AuthorInfo
			hasCur := false
			for _, rawLine := range strings.Split(out, "\n") {
				line := strings.TrimRight(rawLine, "\r")
				if line == "" {
					continue
				}
				if strings.HasPrefix(line, "__RB_COMMIT__\x1f") {
					parts := strings.SplitN(strings.TrimPrefix(line, "__RB_COMMIT__\x1f"), "\x1f", 2)
					cur = AuthorInfo{Name: strings.TrimSpace(parts[0])}
					if len(parts) == 2 {
						cur.Email = strings.TrimSpace(parts[1])
					}
					hasCur = true
					continue
				}
				if !hasCur {
					continue
				}
				fields := strings.Split(line, "\t")
				if len(fields) < 2 {
					continue
				}
				status := fields[0]
				if (strings.HasPrefix(status, "R") || strings.HasPrefix(status, "C")) && len(fields) >= 3 {
					addAuthor(fields[1], cur)
					addAuthor(fields[2], cur)
				} else {
					addAuthor(fields[1], cur)
				}
			}
		}
	}

	dirty := map[string]bool{}
	if dOut, err := run(repoPath, "-c", "core.quotepath=false", "diff", "--name-only", "HEAD", "--"); err == nil {
		for _, rawLine := range strings.Split(dOut, "\n") {
			if p := filepath.ToSlash(strings.TrimSpace(rawLine)); p != "" {
				dirty[p] = true
			}
		}
	}
	return fileAuthors, dirty, nil
}

// BlameLine records the author of one working-tree line.
type BlameLine struct {
	Author      AuthorInfo
	Uncommitted bool
}

const zeroCommitSHA = "0000000000000000000000000000000000000000"

// BlameLines runs git blame on the current working-tree file and returns
// 1-based line authorship. Uncommitted working-tree lines are marked with
// Uncommitted=true. Only invoked for mixed-author files.
func BlameLines(repoPath, relPath string) (map[int]BlameLine, error) {
	out, err := run(repoPath, "-c", "core.quotepath=false", "blame", "--line-porcelain", "--", relPath)
	if err != nil {
		return nil, err
	}
	res := map[int]BlameLine{}
	lines := strings.Split(out, "\n")
	var curLine int
	var curSHA, curAuthor, curMail string
	for _, raw := range lines {
		line := strings.TrimRight(raw, "\r")
		if strings.HasPrefix(line, "\t") {
			if curLine > 0 {
				res[curLine] = BlameLine{
					Author: AuthorInfo{
						Name:  strings.TrimSpace(curAuthor),
						Email: strings.Trim(strings.TrimSpace(curMail), "<>"),
					},
					Uncommitted: curSHA == zeroCommitSHA,
				}
			}
			curLine = 0
			curSHA, curAuthor, curMail = "", "", ""
			continue
		}
		if curLine == 0 {
			fields := strings.Fields(line)
			if len(fields) >= 3 && len(fields[0]) == 40 {
				if n, nerr := strconv.Atoi(fields[2]); nerr == nil && n > 0 {
					curSHA = fields[0]
					curLine = n
				}
			}
			continue
		}
		if strings.HasPrefix(line, "author ") {
			curAuthor = strings.TrimPrefix(line, "author ")
		} else if strings.HasPrefix(line, "author-mail ") {
			curMail = strings.TrimPrefix(line, "author-mail ")
		}
	}
	return res, nil
}

// LastCommitAuthor returns the author of the most recent non-merge commit
// touching relPath in base..HEAD (used for deleted files in mixed history).
func LastCommitAuthor(repoPath, base, relPath string) (AuthorInfo, bool) {
	if base == "" || base == "HEAD" {
		return AuthorInfo{}, false
	}
	out, err := run(repoPath, "-c", "core.quotepath=false", "log", "-n", "1", "--no-merges", "--format=%an\x1f%ae", base+"..HEAD", "--", relPath)
	if err != nil {
		return AuthorInfo{}, false
	}
	line := strings.TrimSpace(out)
	if line == "" {
		return AuthorInfo{}, false
	}
	parts := strings.SplitN(line, "\x1f", 2)
	a := AuthorInfo{Name: strings.TrimSpace(parts[0])}
	if len(parts) == 2 {
		a.Email = strings.TrimSpace(parts[1])
	}
	return a, a.Label() != ""
}

// AddedLineNumbers extracts the 1-based new-file line numbers for every '+'
// line across hunks.
func AddedLineNumbers(hunks []Hunk) []int {
	var out []int
	for _, h := range hunks {
		newLine := h.NewStart
		for _, l := range h.Lines {
			if strings.HasPrefix(l, "+") {
				out = append(out, newLine)
				newLine++
			} else if strings.HasPrefix(l, " ") {
				newLine++
			}
		}
	}
	return out
}

// AuthorLabels deduplicates and sorts non-empty display labels for authors.
func AuthorLabels(authors []AuthorInfo) []string {
	if len(authors) == 0 {
		return nil
	}
	seen := map[string]bool{}
	out := make([]string, 0, len(authors))
	for _, a := range authors {
		lbl := a.Label()
		if lbl == "" || seen[lbl] {
			continue
		}
		seen[lbl] = true
		out = append(out, lbl)
	}
	sort.Strings(out)
	return out
}
