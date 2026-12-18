// Package model defines the on-disk schema for a ReqBoard requirement workspace.
// Everything is plain JSON so humans, agents and external dashboards can share it.
package model

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

const SchemaVersion = 1

// Node scopes.
const (
	ScopeMine         = "mine"
	ScopeCollaborator = "collaborator"
	ScopeExternal     = "external"
	ScopeTodo         = "todo"
	ScopeOutOfScope   = "out_of_scope"
)

// Node statuses.
const (
	StatusProposed         = "proposed"
	StatusPending          = "pending"
	StatusInProgress       = "in_progress"
	StatusMocked           = "mocked"
	StatusImplemented      = "implemented"
	StatusChangesRequested = "changes_requested"
	StatusReviewed         = "reviewed"
	StatusDone             = "done"
	StatusDeprecated       = "deprecated"
)

// Edge kinds.
const (
	EdgeHard       = "hard"
	EdgeMocked     = "mocked"
	EdgeStale      = "stale"
	EdgeDiscovered = "discovered"
)

// Binding roles.
const (
	RoleImpl   = "impl"
	RoleMock   = "mock"
	RoleTest   = "test"
	RoleHelper = "helper"
)

// Binding granularities.
const (
	GranularitySymbol        = "symbol"
	GranularityPartialSymbol = "partial_symbol"
	GranularityFile          = "file"
)

// Prerequisite TODO kinds.
const (
	TodoDDL     = "ddl"
	TodoGateway = "gateway"
	TodoFlag    = "flag"
	TodoOther   = "other"
)

// Supplemental source kinds.
const (
	SourceDoc     = "doc"
	SourceMeeting = "meeting"
	SourceChat    = "chat"
	SourceSpec    = "spec"
)

// Node-level external reference kinds.
const (
	RefURL      = "url"
	RefMeeting  = "meeting"
	RefDecision = "decision"
	RefChat     = "chat"
)

// NodeHasSourceBasis reports whether a node carries an authoritative source
// anchor: at least one prd_ref (main PRD or supplemental source) or a
// human-approved decision ref carrying a verbatim quote. Plain url/chat/meeting
// links do not qualify as standalone requirement authority.
func NodeHasSourceBasis(n *Node) bool {
	return NodeHasLiveSourceBasis(n, nil)
}

// NodeHasLiveSourceBasis is NodeHasSourceBasis excluding anchors listed in
// ignored (dag.IgnoredPRDRefs), so nodes referencing only ignored/obsolete
// paragraphs never slip past creation/update/import/lint checks. A decision
// ref only counts when it carries a non-empty quote so an empty shell cannot
// satisfy the source gate.
func NodeHasLiveSourceBasis(n *Node, ignored map[string]bool) bool {
	if n == nil {
		return false
	}
	for _, r := range n.Refs {
		if r.Kind == RefDecision && strings.TrimSpace(r.Quote) != "" {
			return true
		}
	}
	for _, ref := range n.PRDRefs {
		if ref != "" && !ignored[ref] {
			return true
		}
	}
	return false
}

// ValidSourceKind reports whether s is a known supplemental source kind.
func ValidSourceKind(s string) bool {
	switch s {
	case SourceDoc, SourceMeeting, SourceChat, SourceSpec:
		return true
	}
	return false
}

// ValidRefKind reports whether s is a known external reference kind.
func ValidRefKind(s string) bool {
	switch s {
	case RefURL, RefMeeting, RefDecision, RefChat:
		return true
	}
	return false
}

// DefaultIgnoreGlobs keeps generated code out of the diff noise.
var DefaultIgnoreGlobs = []string{
	"**/*_mock.go",
	"**/mock_*.go",
	"**/*_gen.go",
	"**/gen/**",
	"go.sum",
	"**/*.pb.go",
}

// DefaultTestGlobs matches the common unit-test file layouts across the
// languages ReqBoard supports out of the box.
var DefaultTestGlobs = []string{
	"**/*_test.go",
	"**/*.test.ts",
	"**/*.test.js",
	"**/*.spec.ts",
	"**/*.spec.js",
	"**/test_*.py",
	"**/*_test.py",
}

// Now returns an RFC3339 local timestamp used everywhere in the state files.
func Now() string { return time.Now().Format(time.RFC3339) }

// Config is .reqboard/config.json.
type Config struct {
	SchemaVersion   int      `json:"schema_version"`
	RequirementName string   `json:"requirement_name"`
	Root            string   `json:"root"`
	Repos           []Repo   `json:"repos"`
	IgnoreGlobs     []string `json:"ignore_globs"`
	IncludeGlobs    []string `json:"include_globs,omitempty"`
	ExcludeTests    *bool    `json:"exclude_tests,omitempty"`
	OnlyMyCommits   *bool    `json:"only_my_commits,omitempty"`
	MyAuthors       []string `json:"my_authors,omitempty"`
	CreatedAt       string   `json:"created_at"`
	UpdatedAt       string   `json:"updated_at,omitempty"`
}

// ShouldExcludeTests reports whether unit-test files are filtered out of the
// audit. It defaults to true so existing workspaces get the noise reduction
// without editing config.json.
func (c *Config) ShouldExcludeTests() bool {
	if c == nil || c.ExcludeTests == nil {
		return true
	}
	return *c.ExcludeTests
}

// ShouldOnlyMyCommits reports whether unbound changes authored solely by other
// contributors are separated out of Orphan Diff into the non-blocking
// other_authors bucket. Defaults to true.
func (c *Config) ShouldOnlyMyCommits() bool {
	if c == nil || c.OnlyMyCommits == nil {
		return true
	}
	return *c.OnlyMyCommits
}

// Repo is one git repository participating in the requirement.
type Repo struct {
	Name    string `json:"name"`
	Path    string `json:"path"` // relative to the requirement root (or absolute)
	BaseRef string `json:"base_ref"`
}

// Position is the node coordinate on the DAG canvas.
type Position struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
}

// ReviewNote is a review comment (from human or automated inspection). Open notes block done.
type ReviewNote struct {
	ID         string `json:"id"`
	Author     string `json:"author"`
	Status     string `json:"status"` // open | resolved
	Target     string `json:"target,omitempty"`
	PRDRef     string `json:"prd_ref,omitempty"`
	Comment    string `json:"comment"`
	CreatedAt  string `json:"created_at"`
	ResolvedAt string `json:"resolved_at,omitempty"`
}

// SelfMock records a mock debt owned by the node itself.
type SelfMock struct {
	ID         string `json:"id"`
	Desc       string `json:"desc"`
	CreatedAt  string `json:"created_at"`
	Resolved   bool   `json:"resolved"`
	ResolvedAt string `json:"resolved_at,omitempty"`
}

// Evidence stores completion evidence.
type Evidence struct {
	TraceIDs  []string `json:"trace_ids,omitempty"`
	TestCases []string `json:"test_cases,omitempty"`
	Extra     []string `json:"extra,omitempty"`
}

// Source is one supplemental requirement source (meeting notes, chat decision,
// spec). The markdown body lives at .reqboard/sources/<id>.md and its anchors
// use the <id>:... prefix.
type Source struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	Kind      string `json:"kind"` // doc | meeting | chat | spec
	File      string `json:"file"` // sources/<id>.md
	URL       string `json:"url,omitempty"`
	AddedAt   string `json:"added_at"`
	UpdatedAt string `json:"updated_at,omitempty"`
}

// ExternalRef is a node-level lightweight reference / decision excerpt. It is
// deliberately small: title + optional URL + optional verbatim quote.
type ExternalRef struct {
	ID      string `json:"id"`
	Kind    string `json:"kind"` // url | meeting | decision | chat
	Title   string `json:"title"`
	URL     string `json:"url,omitempty"`
	Quote   string `json:"quote,omitempty"`
	AddedAt string `json:"added_at"`
}

// Node is one business function / rule in the DAG.
type Node struct {
	ID           string        `json:"id"`
	Title        string        `json:"title"`
	Description  string        `json:"description,omitempty"`
	Summary      string        `json:"summary,omitempty"`
	Scope        string        `json:"scope"`
	Status       string        `json:"status"`
	Stale        bool          `json:"stale"`
	StaleReason  string        `json:"stale_reason,omitempty"`
	PRDRefs      []string      `json:"prd_refs"`
	Refs         []ExternalRef `json:"refs,omitempty"`
	Tags         []string      `json:"tags,omitempty"`
	SelfMocks    []SelfMock    `json:"self_mocks"`
	ReviewNotes  []ReviewNote  `json:"review_notes"`
	Evidence     Evidence      `json:"evidence"`
	SessionID    string        `json:"session_id,omitempty"`
	Hold         bool          `json:"hold"`
	Attempts     int           `json:"attempts"`
	LastError    string        `json:"last_error,omitempty"`
	HumanVersion int           `json:"human_version"`
	Position     Position      `json:"position"`
	UpdatedAt    string        `json:"updated_at"`
}

// Edge is a dependency / contract between nodes.
type Edge struct {
	ID        string `json:"id"`
	From      string `json:"from"`
	To        string `json:"to"`
	Kind      string `json:"kind"`
	Note      string `json:"note,omitempty"`
	UpdatedBy string `json:"updated_by"`
	UpdatedAt string `json:"updated_at"`
}

// Orchestrator is the long-running /goal coordinator state.
type Orchestrator struct {
	SessionID      string `json:"session_id,omitempty"`
	State          string `json:"state"` // running | quiescent
	MaxParallel    int    `json:"max_parallel"`
	LastDispatchAt string `json:"last_dispatch_at,omitempty"`
}

// Constraint scopes.
const (
	ConstraintGlobal  = "global"
	ConstraintPartial = "partial"
)

// Constraint prunes multi-path implementation ambiguity at either the
// requirement-wide (global) or node/tag-scoped (partial) level.
type Constraint struct {
	ID          string   `json:"id"`
	Scope       string   `json:"scope"`                  // global | partial
	Nodes       []string `json:"nodes,omitempty"`        // applies to these node IDs when scope=partial
	Tags        []string `json:"tags,omitempty"`         // applies to nodes carrying any of these tags when scope=partial
	Rule        string   `json:"rule"`                   // chosen path / invariant to follow
	Avoid       string   `json:"avoid,omitempty"`        // pruned alternative / anti-pattern to skip
	ForbidGlobs []string `json:"forbid_globs,omitempty"` // optional machine-checked forbidden paths (repo:glob or glob)
	UpdatedAt   string   `json:"updated_at,omitempty"`
}

// DAG is .reqboard/dag.json.
type DAG struct {
	SchemaVersion   int          `json:"schema_version"`
	Revision        int          `json:"revision"`
	RequirementName string       `json:"requirement_name"`
	Constraints     []Constraint `json:"constraints,omitempty"`
	Nodes           []*Node      `json:"nodes"`
	Edges           []*Edge      `json:"edges"`
	Sources         []Source     `json:"sources,omitempty"`
	IgnoredPRDRefs  []string     `json:"ignored_prd_refs"`
	Orchestrator    Orchestrator `json:"orchestrator"`
}

// Lease is a soft, path-scoped claim used to avoid concurrent workers stepping on
// the same package.
type Lease struct {
	NodeID    string   `json:"node_id"`
	SessionID string   `json:"session_id"`
	Patterns  []string `json:"patterns"`
	ClaimedAt string   `json:"claimed_at"`
}

// Binding attributes a repo file/symbol to a node.
type Binding struct {
	ID          string `json:"id"`
	NodeID      string `json:"node_id"`
	Repo        string `json:"repo"`
	File        string `json:"file"`
	Granularity string `json:"granularity"`
	Symbol      string `json:"symbol"`
	AnchorHint  string `json:"anchor_hint,omitempty"`
	Role        string `json:"role"`
	Why         string `json:"why"`
	SessionID   string `json:"session_id,omitempty"`
	BoundAt     string `json:"bound_at"`
}

// Bindings is .reqboard/bindings.json.
type Bindings struct {
	SchemaVersion int       `json:"schema_version"`
	Leases        []Lease   `json:"leases"`
	Bindings      []Binding `json:"bindings"`
}

// NewID builds a deterministic short id (rb-xxxx / ed-xxxx / bd-xxxx).
// It extends the hash length when the short form collides.
func NewID(prefix string, used map[string]bool, seeds ...string) string {
	h := sha256.Sum256([]byte(strings.Join(seeds, "\x00")))
	full := hex.EncodeToString(h[:])
	for n := 4; n <= 12; n++ {
		id := prefix + "-" + full[:n]
		if used == nil || !used[id] {
			return id
		}
	}
	return prefix + "-" + full
}

// NewSequentialID builds bd-01 style ids used by the reference schema.
func NewSequentialID(prefix string, used map[string]bool) string {
	for i := 1; i < 10000; i++ {
		id := fmt.Sprintf("%s-%02d", prefix, i)
		if used == nil || !used[id] {
			return id
		}
	}
	return NewID(prefix, used, fmt.Sprintf("%d", time.Now().UnixNano()))
}

// ValidScope reports whether s is a known scope.
func ValidScope(s string) bool {
	switch s {
	case ScopeMine, ScopeCollaborator, ScopeExternal, ScopeTodo, ScopeOutOfScope:
		return true
	}
	return false
}

// IsPrerequisiteScope reports whether the scope is a first-class prerequisite
// that lives outside the business implementation tree: external parties,
// collaborators and engineering TODOs (DDL / gateway config / feature flag).
// Prerequisite nodes never carry our code bindings; they only block downstream
// completion (and optionally startup via the `block-start` tag).
func IsPrerequisiteScope(scope string) bool {
	switch scope {
	case ScopeExternal, ScopeCollaborator, ScopeTodo:
		return true
	}
	return false
}

// IsVerification identifies nodes whose deliverable is verification evidence.
func (n *Node) IsVerification() bool {
	return n.HasTag("scope") || n.HasTag("e2e") || n.HasTag("milestone")
}

// HasActiveWorker reports a claimed implementation or review.
func (n *Node) HasActiveWorker() bool {
	return n.Status == StatusInProgress ||
		(n.SessionID != "" && (n.Status == StatusMocked || n.Status == StatusImplemented))
}

// NodeExecutionTraces returns labels for execution artifacts that make a mine
// node non-pristine (bindings, leases, evidence, review notes, or an execution/
// post-planning status). Such nodes must not be laundered into prerequisite
// scopes to bypass objective completion gates.
func NodeExecutionTraces(n *Node, bindings *Bindings) []string {
	if n == nil {
		return nil
	}
	var traces []string
	if bindings != nil {
		if owned := bindings.BindingsForNode(n.ID); len(owned) > 0 {
			traces = append(traces, fmt.Sprintf("bindings=%d", len(owned)))
		}
		if bindings.LeaseFor(n.ID) != nil {
			traces = append(traces, "lease")
		}
	}
	if len(n.Evidence.TraceIDs)+len(n.Evidence.TestCases)+len(n.Evidence.Extra) > 0 {
		traces = append(traces, "evidence")
	}
	if len(n.ReviewNotes) > 0 {
		traces = append(traces, "review_notes")
	}
	switch n.Status {
	case StatusInProgress, StatusImplemented, StatusReviewed, StatusChangesRequested, StatusDone:
		traces = append(traces, "status="+n.Status)
	}
	return traces
}

// HasTag reports whether the node carries the tag (case-insensitive, trimmed).
func (n *Node) HasTag(tag string) bool {
	if n == nil {
		return false
	}
	want := strings.ToLower(strings.TrimSpace(tag))
	for _, t := range n.Tags {
		if strings.ToLower(strings.TrimSpace(t)) == want {
			return true
		}
	}
	return false
}

// TodoKind returns the TODO kind tag (ddl|gateway|flag|other), defaulting to
// "other" when the node carries none of the known kind tags.
func (n *Node) TodoKind() string {
	if n == nil {
		return TodoOther
	}
	for _, kind := range []string{TodoDDL, TodoGateway, TodoFlag} {
		if n.HasTag(kind) {
			return kind
		}
	}
	return TodoOther
}

// ValidStatus reports whether s is a known node status.
func ValidStatus(s string) bool {
	switch s {
	case StatusProposed, StatusPending, StatusInProgress, StatusMocked,
		StatusImplemented, StatusChangesRequested, StatusReviewed,
		StatusDone, StatusDeprecated:
		return true
	}
	return false
}

// ValidEdgeKind reports whether s is a known edge kind.
func ValidEdgeKind(s string) bool {
	switch s {
	case EdgeHard, EdgeMocked, EdgeStale, EdgeDiscovered:
		return true
	}
	return false
}

// ValidRole reports whether s is a known binding role.
func ValidRole(s string) bool {
	switch s {
	case RoleImpl, RoleMock, RoleTest, RoleHelper:
		return true
	}
	return false
}

// ValidTodoKind reports whether s is a known prerequisite TODO kind.
func ValidTodoKind(s string) bool {
	switch s {
	case TodoDDL, TodoGateway, TodoFlag, TodoOther:
		return true
	}
	return false
}

// BlockingEdge reports whether the edge participates in done gating.
func BlockingEdge(kind string) bool {
	return kind == EdgeHard || kind == EdgeMocked || kind == EdgeStale
}

// Active reports whether the node still owns live code (deprecated nodes keep
// historical bindings for debris detection but are not "active").
func (n *Node) Active() bool { return n.Status != StatusDeprecated }

// OpenNotes returns unresolved review notes.
func (n *Node) OpenNotes() []ReviewNote {
	var out []ReviewNote
	for _, r := range n.ReviewNotes {
		if r.Status == "open" {
			out = append(out, r)
		}
	}
	return out
}

// PendingMocks returns unresolved self mocks.
func (n *Node) PendingMocks() []SelfMock {
	var out []SelfMock
	for _, m := range n.SelfMocks {
		if !m.Resolved {
			out = append(out, m)
		}
	}
	return out
}

// MockDebt counts unresolved self mocks.
func (n *Node) MockDebt() int { return len(n.PendingMocks()) }

// SetStale marks the node stale so the scheduler refreshes/verifies it in P0.
// It returns true when the state changed.
func (n *Node) SetStale(reason string) bool {
	changed := !n.Stale || (reason != "" && n.StaleReason != reason)
	n.Stale = true
	if reason != "" {
		n.StaleReason = reason
	}
	return changed
}

// ClearStale removes the stale marker and its reason.
func (n *Node) ClearStale() {
	n.Stale = false
	n.StaleReason = ""
}

// Node returns a node by id or nil.
func (d *DAG) Node(id string) *Node {
	for _, n := range d.Nodes {
		if n.ID == id {
			return n
		}
	}
	return nil
}

// Source returns a supplemental source by id or nil.
func (d *DAG) Source(id string) *Source {
	for i := range d.Sources {
		if d.Sources[i].ID == id {
			return &d.Sources[i]
		}
	}
	return nil
}

// SourceIDSet returns the set of registered supplemental source ids.
func (d *DAG) SourceIDSet() map[string]bool {
	m := make(map[string]bool, len(d.Sources))
	for _, s := range d.Sources {
		m[s.ID] = true
	}
	return m
}

// Ref returns a node-level external reference by id or nil.
func (n *Node) Ref(id string) *ExternalRef {
	if n == nil {
		return nil
	}
	for i := range n.Refs {
		if n.Refs[i].ID == id {
			return &n.Refs[i]
		}
	}
	return nil
}

// Edge returns an edge by id or nil.
func (d *DAG) Edge(id string) *Edge {
	for _, e := range d.Edges {
		if e.ID == id {
			return e
		}
	}
	return nil
}

// Constraint returns a constraint by id or nil.
func (d *DAG) Constraint(id string) *Constraint {
	for i := range d.Constraints {
		if d.Constraints[i].ID == id {
			return &d.Constraints[i]
		}
	}
	return nil
}

// EffectiveConstraints returns a copy of the DAG's pruning constraints.
func (d *DAG) EffectiveConstraints() []Constraint {
	if d == nil || len(d.Constraints) == 0 {
		return nil
	}
	return append([]Constraint{}, d.Constraints...)
}

// AppliesTo reports whether the constraint applies to node n.
func (c Constraint) AppliesTo(n *Node) bool {
	if c.Scope == "" || c.Scope == ConstraintGlobal {
		return true
	}
	if n == nil {
		return false
	}
	for _, id := range c.Nodes {
		if id == n.ID {
			return true
		}
	}
	for _, tag := range c.Tags {
		if n.HasTag(tag) {
			return true
		}
	}
	return false
}

// ConstraintsForNode splits effective constraints applicable to node n into
// global and partial (node/tag-scoped) lists.
func (d *DAG) ConstraintsForNode(n *Node) (global []Constraint, partial []Constraint) {
	for _, c := range d.EffectiveConstraints() {
		if c.Scope == "" || c.Scope == ConstraintGlobal {
			global = append(global, c)
		} else if c.AppliesTo(n) {
			partial = append(partial, c)
		}
	}
	return global, partial
}

// NodeIDSet returns the set of node ids.
func (d *DAG) NodeIDSet() map[string]bool {
	m := make(map[string]bool, len(d.Nodes))
	for _, n := range d.Nodes {
		m[n.ID] = true
	}
	return m
}

// EdgeIDSet returns the set of edge ids.
func (d *DAG) EdgeIDSet() map[string]bool {
	m := make(map[string]bool, len(d.Edges))
	for _, e := range d.Edges {
		m[e.ID] = true
	}
	return m
}

// InEdges returns all incoming edges of a node in declaration order.
func (d *DAG) InEdges(id string) []*Edge {
	var out []*Edge
	for _, e := range d.Edges {
		if e.To == id {
			out = append(out, e)
		}
	}
	return out
}

// OutEdges returns all outgoing edges of a node in declaration order.
func (d *DAG) OutEdges(id string) []*Edge {
	var out []*Edge
	for _, e := range d.Edges {
		if e.From == id {
			out = append(out, e)
		}
	}
	return out
}

// Indegree counts blocking in-edges (discovered edges are provenance only).
func (d *DAG) Indegree(id string) int {
	n := 0
	for _, e := range d.InEdges(id) {
		if BlockingEdge(e.Kind) {
			n++
		}
	}
	return n
}

// Outdegree counts blocking out-edges.
func (d *DAG) Outdegree(id string) int {
	n := 0
	for _, e := range d.OutEdges(id) {
		if BlockingEdge(e.Kind) {
			n++
		}
	}
	return n
}

// Downstream returns every transitive downstream node id (excluding start),
// in deterministic BFS order.
func (d *DAG) Downstream(start string) []string {
	seen := map[string]bool{start: true}
	queue := []string{start}
	var out []string
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for _, e := range d.Edges {
			if e.From != cur || seen[e.To] {
				continue
			}
			seen[e.To] = true
			out = append(out, e.To)
			queue = append(queue, e.To)
		}
	}
	return out
}

// TopoSort returns a deterministic Kahn topological order.
func (d *DAG) TopoSort() ([]string, error) {
	indeg := map[string]int{}
	ids := make([]string, 0, len(d.Nodes))
	for _, n := range d.Nodes {
		indeg[n.ID] = 0
		ids = append(ids, n.ID)
	}
	for _, e := range d.Edges {
		if _, ok := indeg[e.From]; !ok {
			return nil, fmt.Errorf("edge %s references unknown from node %q", e.ID, e.From)
		}
		if _, ok := indeg[e.To]; !ok {
			return nil, fmt.Errorf("edge %s references unknown to node %q", e.ID, e.To)
		}
		indeg[e.To]++
	}
	sort.Strings(ids)
	var ready []string
	for _, id := range ids {
		if indeg[id] == 0 {
			ready = append(ready, id)
		}
	}
	var out []string
	for len(ready) > 0 {
		sort.Strings(ready)
		cur := ready[0]
		ready = ready[1:]
		out = append(out, cur)
		for _, e := range d.Edges {
			if e.From != cur {
				continue
			}
			indeg[e.To]--
			if indeg[e.To] == 0 {
				ready = append(ready, e.To)
			}
		}
	}
	if len(out) != len(d.Nodes) {
		var left []string
		for _, id := range ids {
			if indeg[id] > 0 {
				left = append(left, id)
			}
		}
		return out, fmt.Errorf("cycle detected among nodes: %s", strings.Join(left, ", "))
	}
	return out, nil
}

// AddNode appends a node.
func (d *DAG) AddNode(n *Node) { d.Nodes = append(d.Nodes, n) }

// AddEdge appends an edge.
func (d *DAG) AddEdge(e *Edge) { d.Edges = append(d.Edges, e) }

// RemoveEdge removes an edge by id and reports whether it existed.
func (d *DAG) RemoveEdge(id string) bool {
	for i, e := range d.Edges {
		if e.ID == id {
			d.Edges = append(d.Edges[:i], d.Edges[i+1:]...)
			return true
		}
	}
	return false
}

// Touch bumps the DAG revision.
func (d *DAG) Touch() { d.Revision++ }

// NewDAG builds an empty DAG for a requirement.
func NewDAG(name string) *DAG {
	return &DAG{
		SchemaVersion:   SchemaVersion,
		Revision:        1,
		RequirementName: name,
		Nodes:           []*Node{},
		Edges:           []*Edge{},
		IgnoredPRDRefs:  []string{},
		Orchestrator:    Orchestrator{State: "quiescent", MaxParallel: 4},
	}
}

// NewBindings builds an empty bindings document.
func NewBindings() *Bindings {
	return &Bindings{SchemaVersion: SchemaVersion, Leases: []Lease{}, Bindings: []Binding{}}
}

// FindBinding returns a binding by id or nil.
func (b *Bindings) FindBinding(id string) *Binding {
	for i := range b.Bindings {
		if b.Bindings[i].ID == id {
			return &b.Bindings[i]
		}
	}
	return nil
}

// BindingsForNode returns bindings belonging to a node.
func (b *Bindings) BindingsForNode(nodeID string) []Binding {
	var out []Binding
	for _, x := range b.Bindings {
		if x.NodeID == nodeID {
			out = append(out, x)
		}
	}
	return out
}

// LeaseFor returns the lease of a node, if any.
func (b *Bindings) LeaseFor(nodeID string) *Lease {
	for i := range b.Leases {
		if b.Leases[i].NodeID == nodeID {
			return &b.Leases[i]
		}
	}
	return nil
}

// RemoveLeases drops all leases for a node.
func (b *Bindings) RemoveLeases(nodeID string) {
	var out []Lease
	for _, l := range b.Leases {
		if l.NodeID != nodeID {
			out = append(out, l)
		}
	}
	b.Leases = out
}

// Non-human CLI write length limits (counted in UTF-8 runes).
const (
	MaxTitleRunes         = 60
	MaxDescRunes          = 220
	MaxSummaryRunes       = 300
	MaxEdgeNoteRunes      = 40
	MaxReviewCommentRunes = 240
	MaxGlobalConstraints  = 8
	MaxConstraints        = 24
	MaxConstraintRunes    = 160
)

func validateMaxRunes(field, s string, max int, hint string) error {
	if n := utf8.RuneCountInString(strings.TrimSpace(s)); n > max {
		return fmt.Errorf("%s 过长（%d 字 > 上限 %d 字）；%s", field, n, max, hint)
	}
	return nil
}

// ValidateTitle checks non-human node title constraints (single-line, <= MaxTitleRunes).
func ValidateTitle(s string) error {
	t := strings.TrimSpace(s)
	if strings.ContainsAny(t, "\r\n") {
		return fmt.Errorf("标题禁止换行；请精简为单行短标题（<= %d 字）", MaxTitleRunes)
	}
	return validateMaxRunes("标题", t, MaxTitleRunes, "请用精准的功能短语概括")
}

// ValidateDescription checks non-human node description length. Description is
// the pure business summary of the linked PRD/source function: keep it to 1~2
// sentences of business capability, rules and boundaries, never technical
// design details, interface/field lists, test methods or a progress log.
func ValidateDescription(s string) error {
	return validateMaxRunes("节点描述 description", s, MaxDescRunes, "请只写 1~2 句关联 PRD/来源的纯业务功能总结（<= 220 字），勿写技术方案、接口/字段清单、测试手段或进展流水账；进展/阻塞写 --summary，实测写 evidence")
}

// ValidateSummary checks non-human node summary length. Summary is the
// short-lived progress / blocker digest, not a full work log.
func ValidateSummary(s string) error {
	return validateMaxRunes("节点摘要 summary", s, MaxSummaryRunes, "summary 只写当前进展/阻塞摘要（<= 300 字）；实测证据请写 evidence，稳定功能定义请写 description")
}

// ValidateEdgeNote checks non-human edge note length.
func ValidateEdgeNote(s string) error {
	return validateMaxRunes("边备注 note", s, MaxEdgeNoteRunes, "仅 mocked 边或同源多因需写短语说明，其余请留空")
}

// ValidateReviewComment checks non-human review comment length.
func ValidateReviewComment(s string) error {
	return validateMaxRunes("Review 批注", s, MaxReviewCommentRunes, "请直指具体缺陷与期望改法，不要输出长段分析")
}

// NormalizeConstraints trims, validates, assigns IDs and deduplicates
// requirement-level global and partial pruning constraints.
func NormalizeConstraints(items []Constraint) ([]Constraint, error) {
	used := map[string]bool{}
	for _, c := range items {
		if id := strings.TrimSpace(c.ID); id != "" {
			used[id] = true
		}
	}
	out := make([]Constraint, 0, len(items))
	for _, raw := range items {
		rule := strings.TrimSpace(raw.Rule)
		if rule == "" {
			continue
		}
		if strings.ContainsAny(rule, "\r\n") {
			return nil, fmt.Errorf("约束 rule 禁止换行；请精简为单行规则（<= %d 字）", MaxConstraintRunes)
		}
		if err := validateMaxRunes("约束 rule", rule, MaxConstraintRunes, "请写清选定路径或架构红线"); err != nil {
			return nil, err
		}
		avoid := strings.TrimSpace(raw.Avoid)
		if strings.ContainsAny(avoid, "\r\n") {
			return nil, fmt.Errorf("约束 avoid 禁止换行；请精简为单行剪枝说明（<= %d 字）", MaxConstraintRunes)
		}
		if err := validateMaxRunes("约束 avoid", avoid, MaxConstraintRunes, "请简明写出要剪枝的备选路径或反模式"); err != nil {
			return nil, err
		}
		nodes := cleanUniqueStrings(raw.Nodes)
		tags := cleanUniqueStrings(raw.Tags)
		forbids := cleanUniqueStrings(raw.ForbidGlobs)
		if avoid == "" && len(forbids) == 0 {
			return nil, fmt.Errorf("约束须明确剪枝目标（至少填写 --avoid 剪枝路径或 --forbid 禁改路径之一）；业务拍板请改用 `reqboard ref add <id> --kind decision`，节点细则/暂停请写入节点 description 或 hold")
		}

		scope := strings.TrimSpace(raw.Scope)
		if scope == "" {
			if len(nodes) > 0 || len(tags) > 0 {
				scope = ConstraintPartial
			} else {
				scope = ConstraintGlobal
			}
		}
		switch scope {
		case ConstraintGlobal:
			nodes, tags = nil, nil
		case ConstraintPartial:
			if len(nodes) == 0 && len(tags) == 0 {
				return nil, fmt.Errorf("局部约束（scope=partial）必须至少指定一个 --node 或 --tag")
			}
		default:
			return nil, fmt.Errorf("invalid constraint scope %q (want global|partial)", scope)
		}
		id := strings.TrimSpace(raw.ID)
		if id == "" {
			id = NewSequentialID("cs", used)
			used[id] = true
		}
		updatedAt := raw.UpdatedAt
		if updatedAt == "" {
			updatedAt = Now()
		}
		out = append(out, Constraint{
			ID:          id,
			Scope:       scope,
			Nodes:       nodes,
			Tags:        tags,
			Rule:        rule,
			Avoid:       avoid,
			ForbidGlobs: forbids,
			UpdatedAt:   updatedAt,
		})
	}
	globalCount := 0
	for _, c := range out {
		if c.Scope == ConstraintGlobal {
			globalCount++
		}
	}
	if globalCount > MaxGlobalConstraints {
		return nil, fmt.Errorf("全局约束最多保留 %d 条（当前 %d 条，每条都会注入全图每个节点的 claim/review-pack）；请合并冗余规则，或将仅作用于特定节点的规则转为局部约束（--node/--tag）", MaxGlobalConstraints, globalCount)
	}
	if len(out) > MaxConstraints {
		return nil, fmt.Errorf("约束最多保留 %d 条（当前 %d 条）；请合并或精简核心剪枝规则", MaxConstraints, len(out))
	}
	return out, nil
}

func cleanUniqueStrings(in []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range in {
		t := strings.TrimSpace(s)
		if t == "" || seen[t] {
			continue
		}
		seen[t] = true
		out = append(out, t)
	}
	return out
}
