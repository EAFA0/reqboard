// Package audit reconciles real multi-repo git diffs against bindings and
// produces the four buckets plus broken-binding diagnostics.
package audit

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"reqboard/internal/astx"
	"reqboard/internal/gitx"
	"reqboard/internal/model"
	"reqboard/internal/pathmatch"
	"reqboard/internal/store"
)

// Entry is one changed symbol (or file-level change).
type Entry struct {
	Repo            string   `json:"repo"`
	File            string   `json:"file"`
	Symbol          string   `json:"symbol"`
	Kind            string   `json:"kind,omitempty"`
	ChangeKind      string   `json:"change_kind,omitempty"`
	Start           int      `json:"start,omitempty"`
	End             int      `json:"end,omitempty"`
	Added           int      `json:"added"`
	Deleted         int      `json:"deleted"`
	NodeIDs         []string `json:"node_ids,omitempty"`
	BindingIDs      []string `json:"binding_ids,omitempty"`
	Roles           []string `json:"roles,omitempty"`
	LeaseNodes      []string `json:"lease_nodes,omitempty"`
	LeaseSessions   []string `json:"lease_sessions,omitempty"`
	Untracked       bool     `json:"untracked,omitempty"`
	Authors         []string `json:"authors,omitempty"`
	HintPresent     *bool    `json:"hint_present,omitempty"`
	Correction      string   `json:"correction,omitempty"`
	AddedText       []string `json:"-"`
	otherAuthorOnly bool
}

// BrokenBinding describes a binding whose target no longer exists.
type BrokenBinding struct {
	BindingID  string   `json:"binding_id"`
	NodeID     string   `json:"node_id"`
	Repo       string   `json:"repo"`
	File       string   `json:"file"`
	Symbol     string   `json:"symbol"`
	Reason     string   `json:"reason"`
	Available  []string `json:"available_symbols,omitempty"`
	Correction string   `json:"correction,omitempty"`
}

// NodeStat is the per-node +/- roll-up.
type NodeStat struct {
	Added   int `json:"added"`
	Deleted int `json:"deleted"`
	Files   int `json:"files"`
}

// RepoInfo reports per-repo collection status.
type RepoInfo struct {
	Name           string `json:"name"`
	Path           string `json:"path"`
	BaseRef        string `json:"base_ref"`
	ChangedFiles   int    `json:"changed_files"`
	CurrentAuthor  string `json:"current_author,omitempty"`
	AuthorFallback bool   `json:"author_fallback,omitempty"`
	Error          string `json:"error,omitempty"`
}

// ForbiddenHit records a changed file/symbol that violates a constraint's
// forbid_globs rule so `reqboard check` surfaces it immediately (not only on `done`).
type ForbiddenHit struct {
	ConstraintID string   `json:"constraint_id"`
	Scope        string   `json:"scope"`
	Pattern      string   `json:"pattern"`
	Rule         string   `json:"rule"`
	Avoid        string   `json:"avoid,omitempty"`
	Repo         string   `json:"repo"`
	File         string   `json:"file"`
	Symbol       string   `json:"symbol"`
	NodeIDs      []string `json:"node_ids,omitempty"`
	Correction   string   `json:"correction,omitempty"`
}

// Report is the full audit result.
type Report struct {
	Attributed   []Entry             `json:"attributed"`
	ToDelete     []Entry             `json:"to_delete"`
	Leased       []Entry             `json:"leased"`
	Orphan       []Entry             `json:"orphan"`
	OtherAuthors []Entry             `json:"other_authors,omitempty"`
	Broken       []BrokenBinding     `json:"broken_bindings"`
	Forbidden    []ForbiddenHit      `json:"forbidden,omitempty"`
	NodeStats    map[string]NodeStat `json:"node_stats"`
	Repos        []RepoInfo          `json:"repos"`
	Ignored      []string            `json:"ignored_files,omitempty"`
	ChangedFiles int                 `json:"changed_files"`
	Violations   int                 `json:"violations"`
	Scope        string              `json:"scope,omitempty"`
	Filter       Filter              `json:"filter"`

	// Root is the workspace root, echoed so gate/check callers can resolve
	// relative structured-conclusion file paths.
	Root string `json:"root,omitempty"`
}

// Filter is the effective diff filter echoed to the UI so it can render and
// round-trip the current configuration.
type Filter struct {
	ExcludeTests  bool     `json:"exclude_tests"`
	OnlyMyCommits bool     `json:"only_my_commits"`
	MyAuthors     []string `json:"my_authors,omitempty"`
	IncludeGlobs  []string `json:"include_globs"`
	IgnoreGlobs   []string `json:"ignore_globs"`
}

// EffectiveFilter resolves defaults for a config (nil slices become []).
func EffectiveFilter(cfg *model.Config) Filter {
	f := Filter{
		ExcludeTests:  cfg.ShouldExcludeTests(),
		OnlyMyCommits: cfg.ShouldOnlyMyCommits(),
		IncludeGlobs:  []string{},
		IgnoreGlobs:   []string{},
	}
	if cfg != nil {
		if len(cfg.MyAuthors) > 0 {
			f.MyAuthors = append([]string{}, cfg.MyAuthors...)
		}
		if len(cfg.IncludeGlobs) > 0 {
			f.IncludeGlobs = append([]string{}, cfg.IncludeGlobs...)
		}
		if len(cfg.IgnoreGlobs) > 0 {
			f.IgnoreGlobs = append([]string{}, cfg.IgnoreGlobs...)
		}
	}
	return f
}

// defaultMockGlobs are the generated-mock patterns that used to swallow
// hand-written mocks. An explicit binding (role mock/impl) wins over them.
var defaultMockGlobs = []string{"**/*_mock.go", "**/mock_*.go"}

// explicitlyBound reports whether the exact repo file was explicitly bound,
// optionally restricted to the given roles.
func explicitlyBound(bindings *model.Bindings, repo, path string, roles ...string) bool {
	if bindings == nil {
		return false
	}
	for _, b := range bindings.Bindings {
		if b.Repo != repo || filepath.ToSlash(b.File) != path {
			continue
		}
		if len(roles) == 0 {
			return true
		}
		for _, role := range roles {
			if b.Role == role {
				return true
			}
		}
	}
	return false
}

func isDefaultMockGlob(glob string) bool {
	glob = strings.TrimSpace(glob)
	for _, g := range defaultMockGlobs {
		if glob == g {
			return true
		}
	}
	return false
}

// shouldIgnore reports whether a changed file is filtered out of the audit.
// exclude_tests applies globally (even to previously bound test files) so unit
// tests never pollute diff stats or review lists unless opted back in. Hand-
// written mocks explicitly bound as mock/impl still win over default mock globs.
func shouldIgnore(cfg *model.Config, bindings *model.Bindings, repo, path string) bool {
	boundMockOrImpl := explicitlyBound(bindings, repo, path, model.RoleMock, model.RoleImpl, model.RoleHelper)
	if cfg.ShouldExcludeTests() && pathmatch.MatchAny(model.DefaultTestGlobs, path) {
		return true
	}
	for _, glob := range cfg.IgnoreGlobs {
		if !pathmatch.Match(glob, path) {
			continue
		}
		if isDefaultMockGlob(glob) && boundMockOrImpl {
			continue
		}
		return true
	}
	if len(cfg.IncludeGlobs) > 0 && !matchInclude(cfg.IncludeGlobs, repo, path) {
		return true
	}
	return false
}

// shouldIgnoreBinding reports whether a stored binding is hidden by the active
// filter (so toggling exclude_tests or include/exclude never triggers false
// Broken Binding violations).
func shouldIgnoreBinding(cfg *model.Config, bindings *model.Bindings, b model.Binding) bool {
	p := filepath.ToSlash(b.File)
	if cfg.ShouldExcludeTests() && (b.Role == model.RoleTest || pathmatch.MatchAny(model.DefaultTestGlobs, p)) {
		return true
	}
	return shouldIgnore(cfg, bindings, b.Repo, p)
}

// matchInclude matches path-style globs and repo-qualified `repo:glob` entries.
func matchInclude(globs []string, repo, path string) bool {
	for _, g := range globs {
		if pathmatch.MatchRepoGlob(g, repo, path) {
			return true
		}
	}
	return false
}

// Options scopes the audit.
type Options struct {
	NodeID            string // "" means --all
	All               bool
	IncludeAllAuthors bool // one-off override of config.only_my_commits
}

// repoOutcome is the isolated result of auditing one repo. Each concurrent
// worker owns exactly one slot, so no shared mutable state is touched.
type repoOutcome struct {
	info         RepoInfo
	ignored      []string
	changedFiles int
	attributed   []Entry
	toDelete     []Entry
	leased       []Entry
	orphan       []Entry
	otherAuthors []Entry
	forbidden    []ForbiddenHit
}

// isControlPlaneFile excludes only this workspace's ledger, including when
// the workspace is nested inside a configured repository.
func isControlPlaneFile(root, repoPath, file string) bool {
	rel, err := filepath.Rel(filepath.Join(root, store.DirName), filepath.Join(repoPath, file))
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator))
}

// auditRepo collects one repo's diff, projects changed symbols and computes its
// attribution buckets into a fresh outcome. It only reads cfg/dag/bindings.
func auditRepo(cfg *model.Config, root string, dag *model.DAG, bindings *model.Bindings, node *model.Node, opts Options, repo model.Repo) repoOutcome {
	out := repoOutcome{info: RepoInfo{Name: repo.Name, BaseRef: repo.BaseRef}}
	repoPath := store.RepoPath(root, repo)
	out.info.Path = repoPath
	if _, err := os.Stat(repoPath); err != nil {
		out.info.Error = "repo path not found: " + repoPath
		return out
	}
	base := repo.BaseRef
	if base == "" {
		base = "HEAD"
		out.info.BaseRef = base
	}
	// Three-dot diff: compare against the common ancestor so a base branch that
	// advanced ahead of the feature branch never shows up as reverse deletions.
	base = gitx.ResolveBase(repoPath, base)
	files, err := gitx.CollectAt(repoPath, base)
	if err != nil {
		out.info.Error = err.Error()
		return out
	}
	curAuthor := gitx.CurrentAuthor(repoPath)
	matcher := gitx.NewAuthorMatcher(cfg.MyAuthors, curAuthor)
	out.info.CurrentAuthor = curAuthor.Label()
	onlyMine := cfg.ShouldOnlyMyCommits() && !opts.IncludeAllAuthors
	if onlyMine && matcher.Empty() {
		out.info.AuthorFallback = true
	}
	fileAuthors, dirtyFiles, _ := gitx.BranchFileAuthors(repoPath, base)

	attr := map[string]*Entry{}
	del := map[string]*Entry{}
	attrOrder := []string{}
	delOrder := []string{}
	sub := &Report{Leased: []Entry{}, Orphan: []Entry{}, OtherAuthors: []Entry{}}
	for _, fd := range files {
		p := filepath.ToSlash(fd.Path)
		if isControlPlaneFile(root, repoPath, p) {
			out.ignored = append(out.ignored, repo.Name+":"+p)
			continue
		}
		ignored := shouldIgnore(cfg, bindings, repo.Name, p)
		var entries []Entry
		loadEntries := func() []Entry {
			if entries == nil {
				entries = projectFile(repo.Name, repoPath, base, fd, "")
			}
			return entries
		}
		for _, path := range changedPaths(fd) {
			if isControlPlaneFile(root, repoPath, path) {
				continue
			}
			out.forbidden = append(out.forbidden, forbiddenOnPath(dag, bindings, node, repo.Name, p, path, loadEntries)...)
		}
		if ignored {
			out.ignored = append(out.ignored, repo.Name+":"+p)
			continue
		}
		out.info.ChangedFiles++
		out.changedFiles++
		entries = loadEntries()
		annotateEntryAuthors(repoPath, base, fd, entries, fileAuthors, dirtyFiles, matcher)
		suffixCounts := countMethodSuffixes(entries)
		for _, e := range entries {
			classify(&e, suffixCounts, dag, bindings, node, onlyMine, sub, attr, del, &attrOrder, &delOrder)
		}
	}
	out.attributed = collect(attr, attrOrder)
	out.toDelete = collect(del, delOrder)
	out.leased = sub.Leased
	out.orphan = sub.Orphan
	// Lazy trunk-drift filter: only repos that actually produced orphans pay for
	// the extra trunk probe/diff. Merging a newer trunk into a branch based on an
	// older feature/trunk commit makes `git diff base..HEAD` report trunk-only
	// edits as orphans; re-checking against the merged trunk SHA drops exactly
	// those entries while keeping real branch changes.
	if len(out.orphan) > 0 {
		if trunkBase := gitx.MergedTrunkBase(repoPath, base); trunkBase != "" {
			out.orphan = dropMergedTrunkOrphans(out.orphan, repo.Name, repoPath, base, trunkBase)
		}
	}
	out.otherAuthors = sub.OtherAuthors
	return out
}

// Compare orphans with the merged baseline and trunk. Keep findings for any
// unresolved paths, since their expected contents are unknown.
func dropMergedTrunkOrphans(orphans []Entry, repo, repoPath, base, trunk string) []Entry {
	tree, objects := trunk, ""
	var conflicts []string
	if !gitx.IsAncestor(repoPath, base, trunk) {
		var err error
		objects, err = os.MkdirTemp("", "reqboard-audit-objects-")
		if err != nil {
			return orphans
		}
		defer os.RemoveAll(objects)
		tree, conflicts, err = gitx.MergedAuditTree(repoPath, base, trunk, objects)
		if err != nil {
			return orphans
		}
	}
	files, err := gitx.CollectAtWithObjects(repoPath, tree, objects)
	if err != nil {
		return orphans
	}
	changedFiles := map[string]bool{}
	changedSymbols := map[string]bool{}
	uncertainPaths := make(map[string]bool, len(conflicts))
	for _, path := range conflicts {
		uncertainPaths[path] = true
	}
	for _, fd := range files {
		if uncertainPaths[fd.Path] || uncertainPaths[fd.OldPath] {
			uncertainPaths[fd.Path] = true
			uncertainPaths[fd.OldPath] = true
			continue
		}
		changedFiles[fd.Path] = true
		if fd.OldPath != "" {
			changedFiles[fd.OldPath] = true
		}
		for _, e := range projectFile(repo, repoPath, tree, fd, objects) {
			changedSymbols[e.File+"|"+e.Symbol] = true
		}
	}
	kept := make([]Entry, 0, len(orphans))
	for _, e := range orphans {
		if uncertainPaths[e.File] || changedSymbols[e.File+"|"+e.Symbol] ||
			((e.Symbol == "(file)" || e.Symbol == "(binary)") && changedFiles[e.File]) {
			kept = append(kept, e)
		}
	}
	return kept
}

// Run audits all configured repos.
func Run(cfg *model.Config, root string, dag *model.DAG, bindings *model.Bindings, opts Options) *Report {
	rep := &Report{
		Attributed:   []Entry{},
		ToDelete:     []Entry{},
		Leased:       []Entry{},
		Orphan:       []Entry{},
		OtherAuthors: []Entry{},
		Broken:       []BrokenBinding{},
		Forbidden:    []ForbiddenHit{},
		NodeStats:    map[string]NodeStat{},
		Repos:        []RepoInfo{},
		Ignored:      []string{},
		Filter:       EffectiveFilter(cfg),
		Root:         root,
	}
	if opts.NodeID != "" {
		rep.Scope = opts.NodeID
	} else {
		rep.Scope = "all"
	}

	var node *model.Node
	if opts.NodeID != "" {
		node = dag.Node(opts.NodeID)
	}

	// Collect every repo into its own preallocated outcome slot. With more than
	// one repo the git diff + AST projection run concurrently, but each goroutine
	// only writes repoOutcomes[idx] (no shared map/slice writes). Results are
	// merged afterwards in SortedRepos order so output stays byte-for-byte
	// deterministic.
	sorted := store.SortedRepos(cfg.Repos)
	outcomes := make([]repoOutcome, len(sorted))
	if len(sorted) <= 1 {
		for i, repo := range sorted {
			outcomes[i] = auditRepo(cfg, root, dag, bindings, node, opts, repo)
		}
	} else {
		var wg sync.WaitGroup
		wg.Add(len(sorted))
		for i := range sorted {
			go func(idx int) {
				defer wg.Done()
				outcomes[idx] = auditRepo(cfg, root, dag, bindings, node, opts, sorted[idx])
			}(i)
		}
		wg.Wait()
	}
	for _, oc := range outcomes {
		rep.Repos = append(rep.Repos, oc.info)
		rep.Ignored = append(rep.Ignored, oc.ignored...)
		rep.ChangedFiles += oc.changedFiles
		rep.Attributed = append(rep.Attributed, oc.attributed...)
		rep.ToDelete = append(rep.ToDelete, oc.toDelete...)
		rep.Leased = append(rep.Leased, oc.leased...)
		rep.Orphan = append(rep.Orphan, oc.orphan...)
		rep.OtherAuthors = append(rep.OtherAuthors, oc.otherAuthors...)
		rep.Forbidden = append(rep.Forbidden, oc.forbidden...)
	}

	sortEntries(rep.Attributed)
	sortEntries(rep.ToDelete)
	sortEntries(rep.Leased)
	sortEntries(rep.Orphan)
	sortEntries(rep.OtherAuthors)

	nodeFileSeen := map[string]map[string]bool{}
	recordNodeStat := func(id string, e Entry) {
		st := rep.NodeStats[id]
		st.Added += e.Added
		st.Deleted += e.Deleted
		if nodeFileSeen[id] == nil {
			nodeFileSeen[id] = map[string]bool{}
		}
		fk := e.Repo + "|" + e.File
		if !nodeFileSeen[id][fk] {
			nodeFileSeen[id][fk] = true
			st.Files++
		}
		rep.NodeStats[id] = st
	}
	for _, e := range rep.Attributed {
		for _, id := range e.NodeIDs {
			recordNodeStat(id, e)
		}
	}
	// Deprecated nodes still show their residual diff so the board can render
	// the To-Delete debt on the node card.
	for _, e := range rep.ToDelete {
		for _, id := range e.NodeIDs {
			recordNodeStat(id, e)
		}
	}

	// Broken bindings are evaluated against the current tree, skipping bindings
	// hidden by the active diff filter (e.g. exclude_tests=true).
	for _, b := range bindings.Bindings {
		if opts.NodeID != "" && b.NodeID != opts.NodeID {
			continue
		}
		if shouldIgnoreBinding(cfg, bindings, b) {
			continue
		}
		if bb := checkBinding(cfg, root, b, dag); bb != nil {
			rep.Broken = append(rep.Broken, *bb)
		}
	}
	sort.SliceStable(rep.Broken, func(i, j int) bool {
		if rep.Broken[i].Repo != rep.Broken[j].Repo {
			return rep.Broken[i].Repo < rep.Broken[j].Repo
		}
		if rep.Broken[i].File != rep.Broken[j].File {
			return rep.Broken[i].File < rep.Broken[j].File
		}
		return rep.Broken[i].Symbol < rep.Broken[j].Symbol
	})

	repoErrors := 0
	for _, r := range rep.Repos {
		if r.Error != "" {
			repoErrors++
		}
	}
	rep.Violations = len(rep.Orphan) + len(rep.ToDelete) + len(rep.Broken) + len(rep.Forbidden) + repoErrors
	return rep
}

func collect(m map[string]*Entry, order []string) []Entry {
	out := make([]Entry, 0, len(order))
	for _, k := range order {
		if e, ok := m[k]; ok {
			out = append(out, *e)
		}
	}
	return out
}

func projectFile(repo, repoPath, base string, fd gitx.FileDiff, objects string) []Entry {
	path := filepath.ToSlash(fd.Path)
	abs := filepath.Join(repoPath, filepath.FromSlash(path))
	if fd.Binary {
		return []Entry{{
			Repo: repo, File: path, Symbol: "(binary)", Kind: "file",
			Untracked: fd.Untracked,
		}}
	}

	var oldSrc, newSrc []byte
	var oldSyms, newSyms []astx.Symbol
	var err error
	if fd.Status == "deleted" {
		oldPath := path
		if fd.OldPath != "" {
			oldPath = filepath.ToSlash(fd.OldPath)
		}
		oldSrc, err = gitx.ShowFileWithObjects(repoPath, base, oldPath, objects)
		if err != nil {
			return []Entry{{
				Repo: repo, File: path, Symbol: "(file)", Kind: "file",
				Added: fd.Added, Deleted: fd.Deleted, Untracked: fd.Untracked,
				Correction: "无法读取文件内容，请确认仓库路径与 base_ref",
			}}
		}
		oldSyms, _ = astx.Symbols(oldPath, oldSrc)
	} else {
		newSrc, err = os.ReadFile(abs)
		if err != nil {
			return []Entry{{
				Repo: repo, File: path, Symbol: "(file)", Kind: "file",
				Added: fd.Added, Deleted: fd.Deleted, Untracked: fd.Untracked,
				Correction: "无法读取文件内容，请确认仓库路径与 base_ref",
			}}
		}
		newSyms, _ = astx.Symbols(path, newSrc)
		if !fd.Untracked && fd.Status != "added" {
			oldPath := path
			if fd.OldPath != "" {
				oldPath = filepath.ToSlash(fd.OldPath)
			}
			if bsrc, berr := gitx.ShowFileWithObjects(repoPath, base, oldPath, objects); berr == nil {
				oldSrc = bsrc
				oldSyms, _ = astx.Symbols(oldPath, oldSrc)
			}
		}
	}

	hunks := fd.Hunks
	if fd.Untracked {
		lines := strings.Split(strings.TrimSuffix(string(newSrc), "\n"), "\n")
		if len(newSrc) == 0 {
			lines = nil
		}
		h := gitx.Hunk{NewStart: 1, NewCount: len(lines), Lines: make([]string, 0, len(lines))}
		for _, l := range lines {
			h.Lines = append(h.Lines, "+"+l)
		}
		hunks = []gitx.Hunk{h}
	}
	fileChangeKind := "modified"
	if fd.Status == "deleted" {
		fileChangeKind = "deleted"
	} else if fd.Untracked || fd.Status == "added" {
		fileChangeKind = "added"
	}
	if len(hunks) == 0 {
		return []Entry{{
			Repo: repo, File: path, Symbol: "(file)", Kind: "file", ChangeKind: fileChangeKind,
			Added: fd.Added, Deleted: fd.Deleted, Untracked: fd.Untracked,
		}}
	}
	hits := astx.ProjectDiff(oldSrc, newSrc, oldSyms, newSyms, hunks)
	out := make([]Entry, 0, len(hits))
	for _, h := range hits {
		ck := h.ChangeKind
		if ck == "" {
			ck = fileChangeKind
		}
		out = append(out, Entry{
			Repo: repo, File: path, Symbol: h.Symbol.Name, Kind: h.Symbol.Kind, ChangeKind: ck,
			Start: h.Symbol.Start, End: h.Symbol.End,
			Added: h.Added, Deleted: h.Deleted,
			Untracked: fd.Untracked,
			AddedText: h.AddedLines,
		})
	}
	return out
}

func countMethodSuffixes(entries []Entry) map[string]int {
	counts := map[string]int{}
	for _, e := range entries {
		if dot := strings.LastIndex(e.Symbol, "."); dot >= 0 && dot+1 < len(e.Symbol) {
			counts[e.Symbol[dot+1:]]++
		}
	}
	return counts
}

func bindingMatches(b model.Binding, e Entry, addedLines []string, suffixCounts map[string]int) (bool, bool) {
	if b.Repo != e.Repo || filepath.ToSlash(b.File) != e.File {
		return false, false
	}
	if b.Granularity == model.GranularityFile || b.Symbol == "" || e.Symbol == "(file)" || e.Symbol == "(binary)" {
		return true, false
	}
	if b.Symbol == e.Symbol {
		return true, hintPresent(b, addedLines)
	}
	// Only match a short method name suffix (`Foo` -> `Type.Foo`) when it is
	// unambiguous within this file's changed symbols, matching astx.FindSymbol.
	if strings.HasSuffix(e.Symbol, "."+b.Symbol) && suffixCounts[b.Symbol] == 1 {
		return true, hintPresent(b, addedLines)
	}
	return false, false
}

func hintPresent(b model.Binding, addedLines []string) bool {
	if b.AnchorHint == "" {
		return false
	}
	for _, l := range addedLines {
		if strings.Contains(l, b.AnchorHint) {
			return true
		}
	}
	return false
}

func annotateEntryAuthors(
	repoPath, base string,
	fd gitx.FileDiff,
	entries []Entry,
	fileAuthors map[string][]gitx.AuthorInfo,
	dirtyFiles map[string]bool,
	matcher *gitx.AuthorMatcher,
) {
	if len(entries) == 0 {
		return
	}
	p := filepath.ToSlash(fd.Path)
	fAuthors := append([]gitx.AuthorInfo{}, fileAuthors[p]...)
	if fd.OldPath != "" {
		if oldP := filepath.ToSlash(fd.OldPath); oldP != p {
			fAuthors = append(fAuthors, fileAuthors[oldP]...)
		}
	}
	fileLabels := gitx.AuthorLabels(fAuthors)
	if matcher.Empty() {
		for i := range entries {
			entries[i].Authors = fileLabels
		}
		return
	}

	isDirty := fd.Untracked || dirtyFiles[p]
	hasMine := isDirty
	hasOther := false
	for _, a := range fAuthors {
		if matcher.Matches(a) {
			hasMine = true
		} else {
			hasOther = true
		}
	}

	// Layer 1: pure own-author or pure other-author file (zero blame overhead).
	if !hasOther {
		for i := range entries {
			entries[i].Authors = fileLabels
		}
		return
	}
	if !hasMine {
		for i := range entries {
			entries[i].Authors = fileLabels
			entries[i].otherAuthorOnly = true
		}
		return
	}

	// Layer 2: mixed-author file (both current user and colleagues touched it).
	if fd.Status == "deleted" {
		if isDirty {
			for i := range entries {
				entries[i].Authors = fileLabels
			}
			return
		}
		if last, ok := gitx.LastCommitAuthor(repoPath, base, p); ok && !matcher.Matches(last) {
			lbl := gitx.AuthorLabels([]gitx.AuthorInfo{last})
			for i := range entries {
				entries[i].Authors = lbl
				entries[i].otherAuthorOnly = true
			}
			return
		}
		for i := range entries {
			entries[i].Authors = fileLabels
		}
		return
	}

	blame, err := gitx.BlameLines(repoPath, p)
	if err != nil {
		for i := range entries {
			entries[i].Authors = fileLabels
		}
		return
	}
	addedLines := gitx.AddedLineNumbers(fd.Hunks)
	for i := range entries {
		e := &entries[i]
		var symAuthors []gitx.AuthorInfo
		touchedByMe := false
		matchedAdded := 0
		for _, ln := range addedLines {
			if e.Start > 0 && e.End >= e.Start && (ln < e.Start || ln > e.End) {
				continue
			}
			matchedAdded++
			bl, ok := blame[ln]
			if !ok {
				continue
			}
			if bl.Uncommitted {
				touchedByMe = true
				continue
			}
			symAuthors = append(symAuthors, bl.Author)
			if matcher.Matches(bl.Author) {
				touchedByMe = true
			}
		}
		// Conservative safeguard: a pure-deletion symbol inside a mixed-author
		// file cannot be blamed on surviving lines, so keep it visible to avoid
		// hiding a deletion made by the current user.
		if e.Deleted > 0 && matchedAdded == 0 {
			touchedByMe = true
		}
		if len(symAuthors) > 0 {
			e.Authors = gitx.AuthorLabels(symAuthors)
			e.otherAuthorOnly = !touchedByMe
		} else if touchedByMe {
			e.otherAuthorOnly = false
		} else {
			e.Authors = fileLabels
			e.otherAuthorOnly = false
		}
	}
}

func classify(e *Entry, suffixCounts map[string]int, dag *model.DAG, bindings *model.Bindings, scopeNode *model.Node, onlyMine bool, rep *Report, attr, del map[string]*Entry, attrOrder, delOrder *[]string) {
	matchedAny := false
	for _, b := range bindings.Bindings {
		ok, hint := bindingMatches(b, *e, e.AddedText, suffixCounts)
		if !ok {
			continue
		}
		n := dag.Node(b.NodeID)
		if n == nil {
			continue
		}
		matchedAny = true
		if n.Status == model.StatusDeprecated {
			if scopeNode != nil && n.ID != scopeNode.ID {
				continue
			}
			key := e.Repo + "|" + e.File + "|" + e.Symbol
			if _, exists := del[key]; !exists {
				cp := *e
				cp.Correction = fmt.Sprintf("删除 %s:%s::%s 的残留代码后运行 `reqboard unbind %s`（或改绑到有效节点）", e.Repo, e.File, e.Symbol, b.ID)
				del[key] = &cp
				*delOrder = append(*delOrder, key)
			}
			d := del[key]
			d.BindingIDs = appendUnique(d.BindingIDs, b.ID)
			d.NodeIDs = appendUnique(d.NodeIDs, b.NodeID)
			d.Roles = appendUnique(d.Roles, b.Role)
			continue
		}
		if scopeNode != nil && n.ID != scopeNode.ID {
			continue
		}
		key := e.Repo + "|" + e.File + "|" + e.Symbol
		if _, exists := attr[key]; !exists {
			cp := *e
			if b.Granularity == model.GranularityPartialSymbol {
				hp := hint
				cp.HintPresent = &hp
			}
			attr[key] = &cp
			*attrOrder = append(*attrOrder, key)
		}
		a := attr[key]
		a.BindingIDs = appendUnique(a.BindingIDs, b.ID)
		a.NodeIDs = appendUnique(a.NodeIDs, b.NodeID)
		a.Roles = appendUnique(a.Roles, b.Role)
	}

	if matchedAny {
		return
	}
	// No binding matched: check whether another worker holds a lease here.
	leasedNode, leasedSession := "", ""
	for _, l := range bindings.Leases {
		if scopeNode != nil && l.NodeID == scopeNode.ID {
			continue // own lease + unbound diff = orphan for this node
		}
		if ln := dag.Node(l.NodeID); ln == nil || !ln.HasActiveWorker() {
			continue // only active in_progress workers hold valid leases
		}
		for _, p := range l.Patterns {
			if leaseMatches(p, e.Repo, e.File) {
				leasedNode, leasedSession = l.NodeID, l.SessionID
				break
			}
		}
		if leasedNode != "" {
			break
		}
	}
	if leasedNode != "" {
		cp := *e
		cp.LeaseNodes = []string{leasedNode}
		cp.LeaseSessions = []string{leasedSession}
		rep.Leased = append(rep.Leased, cp)
		return
	}

	if onlyMine && e.otherAuthorOnly {
		rep.OtherAuthors = append(rep.OtherAuthors, *e)
		return
	}

	if scopeNode != nil && !InNodeScope(*e, scopeNode, bindings) {
		// When other workers are concurrently active, stay scoped to avoid
		// false-positive blocking on their still-unattributed edits. Otherwise
		// (solo/final node, even when this node holds its own lease), surface
		// unattributed workspace edits so cross-file scope creep cannot slip
		// past `done <id>`.
		if hasOtherActiveWorkers(dag, scopeNode) {
			return
		}
	}
	cp := *e
	cp.Correction = orphanCorrection(*e, scopeNode)
	rep.Orphan = append(rep.Orphan, cp)
}

func hasOtherActiveWorkers(dag *model.DAG, self *model.Node) bool {
	if dag == nil {
		return false
	}
	for _, n := range dag.Nodes {
		if n == nil || (self != nil && n.ID == self.ID) {
			continue
		}
		if n.HasActiveWorker() {
			return true
		}
	}
	return false
}

func orphanCorrection(e Entry, n *model.Node) string {
	from := "<node>"
	if n != nil {
		from = n.ID
	}
	return fmt.Sprintf("若属越界改动：`git -C <repo> checkout -- %s`；若确属本需求遗漏：`reqboard propose --from %s --prd-ref <p:x> --title \"%s\" --reason \"...\"`", e.File, from, e.Symbol)
}

func InNodeScope(e Entry, n *model.Node, bindings *model.Bindings) bool {
	for _, b := range bindings.Bindings {
		if b.NodeID != n.ID {
			continue
		}
		if b.Repo == e.Repo && filepath.ToSlash(b.File) == e.File {
			return true
		}
	}
	if l := bindings.LeaseFor(n.ID); l != nil {
		for _, p := range l.Patterns {
			if leaseMatches(p, e.Repo, e.File) {
				return true
			}
		}
	}
	return false
}

func leaseMatches(pattern, repo, file string) bool {
	return pathmatch.MatchRepoGlob(pattern, repo, file)
}

func changedPaths(fd gitx.FileDiff) []string {
	path := filepath.ToSlash(fd.Path)
	if old := filepath.ToSlash(fd.OldPath); old != "" && old != path {
		return []string{path, old}
	}
	return []string{path}
}

// Evaluate forbidden paths independently of the presentation and attribution
// filters. A partial rule follows the owners of the actual change.
func forbiddenOnPath(dag *model.DAG, bindings *model.Bindings, scopeNode *model.Node, repo, currentPath, path string, loadEntries func() []Entry) []ForbiddenHit {
	var hits []ForbiddenHit
	var owners []string
	ownersComputed := false
	for _, c := range dag.Constraints {
		for _, glob := range c.ForbidGlobs {
			if !pathmatch.MatchRepoGlob(glob, repo, path) {
				continue
			}
			scope := c.Scope
			if scope == "" {
				scope = model.ConstraintGlobal
			}
			var nodes []string
			if scope == model.ConstraintPartial {
				if !ownersComputed {
					owners = changedPathOwners(dag, bindings, repo, currentPath, path, loadEntries())
					if len(owners) == 0 && scopeNode != nil && !hasOtherActiveWorkers(dag, scopeNode) {
						owners = []string{scopeNode.ID}
					}
					ownersComputed = true
				}
				for _, id := range owners {
					if (scopeNode == nil || scopeNode.ID == id) && c.AppliesTo(dag.Node(id)) {
						nodes = append(nodes, id)
					}
				}
				if len(nodes) == 0 {
					break
				}
			}
			hits = append(hits, ForbiddenHit{
				ConstraintID: c.ID, Scope: scope, Pattern: glob, Rule: c.Rule, Avoid: c.Avoid,
				Repo: repo, File: path, NodeIDs: nodes,
				Correction: fmt.Sprintf("按约束 %s 撤销或迁移禁改路径上的本次改动", c.ID),
			})
			break
		}
	}
	return hits
}

func changedPathOwners(dag *model.DAG, bindings *model.Bindings, repo, currentPath, path string, entries []Entry) []string {
	var owners []string
	suffixCounts := countMethodSuffixes(entries)
	hasUnbound := len(entries) == 0
	for _, e := range entries {
		matched := false
		for _, b := range bindings.Bindings {
			if ok, _ := bindingMatches(b, e, e.AddedText, suffixCounts); ok && dag.Node(b.NodeID) != nil {
				owners = appendUnique(owners, b.NodeID)
				matched = true
			}
		}
		hasUnbound = hasUnbound || !matched
	}

	if hasUnbound {
		for _, lease := range bindings.Leases {
			if n := dag.Node(lease.NodeID); n == nil || !n.HasActiveWorker() {
				continue
			}
			for _, pattern := range lease.Patterns {
				if leaseMatches(pattern, repo, path) || leaseMatches(pattern, repo, currentPath) {
					owners = appendUnique(owners, lease.NodeID)
					break
				}
			}
		}
	}
	return owners
}

func checkBinding(cfg *model.Config, root string, b model.Binding, dag *model.DAG) *BrokenBinding {
	if dag.Node(b.NodeID) == nil {
		return &BrokenBinding{
			BindingID: b.ID, NodeID: b.NodeID, Repo: b.Repo, File: b.File, Symbol: b.Symbol,
			Reason:     "node no longer exists",
			Correction: fmt.Sprintf("`reqboard unbind %s` 或重新绑定到有效节点", b.ID),
		}
	}
	var repo *model.Repo
	for i := range cfg.Repos {
		if cfg.Repos[i].Name == b.Repo {
			repo = &cfg.Repos[i]
			break
		}
	}
	if repo == nil {
		return &BrokenBinding{
			BindingID: b.ID, NodeID: b.NodeID, Repo: b.Repo, File: b.File, Symbol: b.Symbol,
			Reason:     "repo not configured in config.json",
			Correction: "检查 config.json 的 repos 或 `reqboard unbind " + b.ID + "`",
		}
	}
	repoPath := store.RepoPath(root, *repo)
	relFile := filepath.ToSlash(filepath.Clean(filepath.FromSlash(b.File)))
	abs := b.File
	if !filepath.IsAbs(abs) {
		abs = filepath.Join(repoPath, filepath.FromSlash(relFile))
	} else if rel, err := filepath.Rel(repoPath, b.File); err == nil && !strings.HasPrefix(rel, "..") {
		relFile = filepath.ToSlash(rel)
	}
	baseHasSymbol := func() bool {
		base := gitx.ResolveBase(repoPath, repo.BaseRef)
		baseSrc, err := gitx.ShowFile(repoPath, base, relFile)
		if err != nil {
			return false
		}
		if !strings.EqualFold(filepath.Ext(relFile), ".go") || b.Symbol == "" {
			return true
		}
		baseSyms, perr := astx.ParseGo(relFile, baseSrc)
		if perr != nil {
			return false
		}
		sym, _ := astx.FindSymbol(baseSyms, b.Symbol)
		return sym != nil
	}
	if _, err := os.Stat(abs); err != nil {
		if baseHasSymbol() {
			return nil
		}
		return &BrokenBinding{
			BindingID: b.ID, NodeID: b.NodeID, Repo: b.Repo, File: b.File, Symbol: b.Symbol,
			Reason:     "file not found: " + abs,
			Correction: fmt.Sprintf("`reqboard unbind %s` 或修正 --file", b.ID),
		}
	}
	if !strings.EqualFold(filepath.Ext(b.File), ".go") || b.Symbol == "" {
		return nil
	}
	src, err := os.ReadFile(abs)
	if err != nil {
		return &BrokenBinding{BindingID: b.ID, NodeID: b.NodeID, Repo: b.Repo, File: b.File, Symbol: b.Symbol, Reason: err.Error()}
	}
	syms, perr := astx.ParseGo(b.File, src)
	if perr != nil {
		return &BrokenBinding{
			BindingID: b.ID, NodeID: b.NodeID, Repo: b.Repo, File: b.File, Symbol: b.Symbol,
			Reason:     "cannot parse Go file: " + perr.Error(),
			Correction: fmt.Sprintf("修复语法错误或 `reqboard unbind %s`", b.ID),
		}
	}
	if sym, names := astx.FindSymbol(syms, b.Symbol); sym == nil {
		if baseHasSymbol() {
			return nil
		}
		return &BrokenBinding{
			BindingID: b.ID, NodeID: b.NodeID, Repo: b.Repo, File: b.File, Symbol: b.Symbol,
			Reason:     "symbol not found in file",
			Available:  names,
			Correction: fmt.Sprintf("`reqboard bind %s --repo %s --file %s --symbol <真实符号> --role %s --why \"...\"` 或 `reqboard unbind %s`", b.NodeID, b.Repo, b.File, b.Role, b.ID),
		}
	}
	return nil
}

func appendUnique(in []string, s string) []string {
	if s == "" {
		return in
	}
	for _, x := range in {
		if x == s {
			return in
		}
	}
	return append(in, s)
}

func sortEntries(es []Entry) {
	sort.SliceStable(es, func(i, j int) bool {
		if es[i].Repo != es[j].Repo {
			return es[i].Repo < es[j].Repo
		}
		if es[i].File != es[j].File {
			return es[i].File < es[j].File
		}
		if es[i].Start != es[j].Start {
			return es[i].Start < es[j].Start
		}
		return es[i].Symbol < es[j].Symbol
	})
}

// verificationBindings returns the code ownership used to prove a verification
// node's conclusion: always the node's own non-mock bindings plus the non-mock
// bindings of its direct hard upstream dependencies, deduplicated by
// repo|file|symbol|role. Including upstream implementation files even when the
// verification node binds its own test/helper files ensures upstream code drift
// invalidates an old PASS.
func verificationBindings(dag *model.DAG, bindings *model.Bindings, nodeID string) []model.Binding {
	if bindings == nil {
		return nil
	}
	var out []model.Binding
	seen := map[string]bool{}
	add := func(bs []model.Binding) {
		for _, b := range nonMockBindings(bs) {
			key := b.Repo + "|" + b.File + "|" + b.Symbol + "|" + b.Role
			if seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, b)
		}
	}
	add(bindings.BindingsForNode(nodeID))
	if dag != nil {
		for _, e := range dag.InEdges(nodeID) {
			if e.Kind != model.EdgeHard {
				continue
			}
			add(bindings.BindingsForNode(e.From))
		}
	}
	return out
}

func nonMockBindings(in []model.Binding) []model.Binding {
	out := make([]model.Binding, 0, len(in))
	for _, b := range in {
		if b.Role == model.RoleMock {
			continue
		}
		out = append(out, b)
	}
	return out
}

// NodeFingerprint hashes the current working-tree content of every file owned by
// nodeID (its own non-mock bindings plus its direct hard dependencies' non-mock
// bindings), sorted by repo:file for determinism. It is computed lazily
// (only when a structured conclusion declares a code_fingerprint) so ordinary
// audits pay nothing. It fails closed: a bound file that cannot be read is an
// error, never treated as empty. bound==0 means no code ownership was found.
func NodeFingerprint(rep *Report, bindings *model.Bindings, dag *model.DAG, nodeID string) (fp string, bound int, err error) {
	if rep == nil || bindings == nil {
		return "", 0, nil
	}
	paths := reportRepoPaths(rep)
	type fileData struct {
		key  string
		data []byte
	}
	var files []fileData
	seen := map[string]bool{}
	for _, b := range verificationBindings(dag, bindings, nodeID) {
		if b.Repo == "" || b.File == "" {
			continue
		}
		repoPath, ok := paths[b.Repo]
		if !ok || repoPath == "" {
			return "", bound, fmt.Errorf("仓库 %s 未在 config 中配置", b.Repo)
		}
		rel := filepath.ToSlash(filepath.Clean(filepath.FromSlash(b.File)))
		key := b.Repo + ":" + rel
		if seen[key] {
			continue
		}
		seen[key] = true
		data, rerr := os.ReadFile(filepath.Join(repoPath, filepath.FromSlash(rel)))
		if rerr != nil {
			return "", bound, fmt.Errorf("读取绑定文件 %s: %w", key, rerr)
		}
		files = append(files, fileData{key: key, data: data})
		bound++
	}
	if bound == 0 {
		return "", 0, nil
	}
	sort.Slice(files, func(i, j int) bool { return files[i].key < files[j].key })
	h := sha256.New()
	for _, f := range files {
		h.Write([]byte(f.key + "\n"))
		h.Write(f.data)
		h.Write([]byte("\n"))
	}
	return hex.EncodeToString(h.Sum(nil)), bound, nil
}

func reportRepoPaths(rep *Report) map[string]string {
	paths := map[string]string{}
	if rep != nil {
		for _, r := range rep.Repos {
			paths[r.Name] = r.Path
		}
	}
	return paths
}

// BoundFileMatchesRefs checks, for every file owned by nodeID (own non-mock
// bindings plus direct hard dependencies' non-mock bindings), whether at least one of refs contains exactly the
// current working-tree content of that file. It returns the number of files
// checked and the first mismatching "repo:file" ("" when all match). A read
// failure is returned as an error (fail closed), not as an empty file.
func BoundFileMatchesRefs(rep *Report, bindings *model.Bindings, dag *model.DAG, nodeID string, refs []string) (bound int, mismatch string, err error) {
	if rep == nil || bindings == nil || len(refs) == 0 {
		return 0, "", nil
	}
	paths := reportRepoPaths(rep)
	for _, b := range verificationBindings(dag, bindings, nodeID) {
		if b.Repo == "" || b.File == "" {
			continue
		}
		repoPath, ok := paths[b.Repo]
		if !ok || repoPath == "" {
			return bound, "", fmt.Errorf("仓库 %s 未在 config 中配置", b.Repo)
		}
		rel := filepath.ToSlash(filepath.Clean(filepath.FromSlash(b.File)))
		key := b.Repo + ":" + rel
		cur, rerr := os.ReadFile(filepath.Join(repoPath, filepath.FromSlash(rel)))
		if rerr != nil {
			return bound, "", fmt.Errorf("读取绑定文件 %s: %w", key, rerr)
		}
		bound++
		matched := false
		for _, ref := range refs {
			base, serr := gitx.ShowFile(repoPath, ref, rel)
			if serr == nil && bytes.Equal(base, cur) {
				matched = true
				break
			}
		}
		if !matched {
			return bound, key, nil
		}
	}
	return bound, "", nil
}

// RepoCommitMatches proves that repo is still checked out at one of refs with no
// tracked changes, i.e. the captured commit is still the actual code. It is the
// fallback for an acceptance node with no bindings at all when the report names
// an explicit repo+commit.
func RepoCommitMatches(rep *Report, repo string, refs []string) (matched bool, detail string, err error) {
	if rep == nil {
		return false, "", fmt.Errorf("audit report missing")
	}
	repoPath, ok := reportRepoPaths(rep)[repo]
	if !ok || repoPath == "" {
		return false, "", fmt.Errorf("仓库 %s 未在 config 中配置", repo)
	}
	head, err := gitx.HeadCommit(repoPath)
	if err != nil {
		return false, "", err
	}
	for _, ref := range refs {
		sha, rerr := gitx.ResolveCommit(repoPath, ref)
		if rerr != nil {
			continue
		}
		if !strings.EqualFold(sha, head) {
			continue
		}
		clean, cerr := gitx.TrackedTreeClean(repoPath)
		if cerr != nil {
			return false, "", cerr
		}
		if !clean {
			return false, fmt.Sprintf("仓库 %s 在 %s 之后仍有未提交改动", repo, ref), nil
		}
		return true, "", nil
	}
	return false, fmt.Sprintf("仓库 %s 当前 HEAD 与结论声明的 commit 不一致", repo), nil
}
