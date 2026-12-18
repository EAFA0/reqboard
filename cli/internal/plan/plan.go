// Package plan validates and imports a planner-produced DAG.
package plan

import (
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"

	"reqboard/internal/model"
	"reqboard/internal/prd"
)

// File is the plan.json input schema. `depends_on` is a convenience that
// creates hard edges; explicit edges take precedence.
type File struct {
	RequirementName string             `json:"requirement_name,omitempty"`
	Constraints     []model.Constraint `json:"constraints,omitempty"`
	Nodes           []Node             `json:"nodes"`
	Edges           []Edge             `json:"edges,omitempty"`
}

// Node is one planned DAG node.
type Node struct {
	ID          string              `json:"id,omitempty"`
	Title       string              `json:"title"`
	Description string              `json:"description,omitempty"`
	Scope       string              `json:"scope,omitempty"`
	Status      string              `json:"status,omitempty"`
	PRDRefs     []string            `json:"prd_refs,omitempty"`
	Refs        []model.ExternalRef `json:"refs,omitempty"`
	Tags        []string            `json:"tags,omitempty"`
	DependsOn   []string            `json:"depends_on,omitempty"`
	Position    *model.Position     `json:"position,omitempty"`
}

// Edge is one planned edge.
type Edge struct {
	From string `json:"from"`
	To   string `json:"to"`
	Kind string `json:"kind,omitempty"`
	Note string `json:"note,omitempty"`
}

// Options controls import behaviour.
type Options struct {
	Replace          bool
	Layout           bool
	AllowUnknownRefs bool
	Actor            string
	Bindings         *model.Bindings
}

// Result is the import report.
type Result struct {
	AddedNodes   []string `json:"added_nodes"`
	UpdatedNodes []string `json:"updated_nodes"`
	AddedEdges   []string `json:"added_edges"`
	Warnings     []string `json:"warnings"`
	Coverage     Coverage `json:"coverage"`
	Layout       bool     `json:"layout"`
}

// Coverage is the PRD coverage snapshot after import.
type Coverage struct {
	Total           int      `json:"total"`
	Covered         int      `json:"covered"`
	MineCovered     int      `json:"mine_covered"`
	ExternalCovered int      `json:"external_covered"`
	Ignored         int      `json:"ignored"`
	OutOfScope      int      `json:"out_of_scope,omitempty"`
	Unmapped        []string `json:"unmapped"`
	Percent         float64  `json:"percent"`
}

// Load reads a plan file.
func Load(path string) (*File, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var f File
	if err := json.Unmarshal(data, &f); err != nil {
		return nil, fmt.Errorf("parse plan %s: %w", path, err)
	}
	if len(f.Nodes) == 0 {
		return nil, fmt.Errorf("plan has no nodes")
	}
	return &f, nil
}

// Import validates the plan and merges it into the DAG.
func Import(dag *model.DAG, doc *prd.Document, f *File, opts Options) (*Result, error) {
	return ImportWithSources(dag, doc, nil, f, opts)
}

// ImportWithSources is Import plus supplemental source documents. Refs may
// point at the main PRD (p:...) or any registered source (<source_id>:...).
func ImportWithSources(dag *model.DAG, doc *prd.Document, sources map[string]*prd.Document, f *File, opts Options) (*Result, error) {
	if f == nil || len(f.Nodes) == 0 {
		return nil, fmt.Errorf("plan has no nodes")
	}
	res := &Result{Layout: opts.Layout}
	if opts.Replace {
		dag.Nodes = []*model.Node{}
		dag.Edges = []*model.Edge{}
	}

	used := dag.NodeIDSet()
	planNodeID := map[int]string{}

	for i, pn := range f.Nodes {
		title := strings.TrimSpace(pn.Title)
		if title == "" {
			return nil, fmt.Errorf("node #%d has empty title", i+1)
		}
		if err := model.ValidateTitle(title); err != nil {
			return nil, fmt.Errorf("node #%d (%q): %w", i+1, title, err)
		}
		if err := model.ValidateDescription(pn.Description); err != nil {
			return nil, fmt.Errorf("node %q: %w", title, err)
		}
		scope := pn.Scope
		if scope == "" {
			scope = model.ScopeMine
		}
		if !model.ValidScope(scope) {
			return nil, fmt.Errorf("node %q has invalid scope %q", title, scope)
		}
		status := pn.Status
		if status == "" {
			status = model.StatusPending
		}
		if !model.ValidStatus(status) {
			return nil, fmt.Errorf("node %q has invalid status %q", title, status)
		}
		if status == model.StatusDone && !model.IsPrerequisiteScope(scope) {
			return nil, fmt.Errorf("node %q (scope=%s) cannot be imported with status=done; use `reqboard done` for objective gates (only prerequisite scopes may be imported done)", title, scope)
		}
		id := strings.TrimSpace(pn.ID)
		if id == "" {
			id = model.NewID("rb", used, fmt.Sprintf("%s#%d", title, i))
		}
		refs, rerr := normalizeRefs(pn.Refs)
		if rerr != nil {
			return nil, fmt.Errorf("node %q: %w", title, rerr)
		}
		if used[id] {
			if existing := dag.Node(id); existing != nil {
				// Merge into the existing node. Do not allow a plan import to
				// launder a mine node with execution traces into a prerequisite
				// scope (which would bypass the objective done gates).
				if existing.Scope == model.ScopeMine && model.IsPrerequisiteScope(scope) {
					if traces := model.NodeExecutionTraces(existing, opts.Bindings); len(traces) > 0 {
						return nil, fmt.Errorf("node %q already has execution traces (%s) and cannot be switched from mine to prerequisite scope %q", id, strings.Join(traces, ", "), scope)
					}
				}
				existing.Title = title
				existing.Description = pn.Description
				existing.Scope = scope
				existing.PRDRefs = dedup(pn.PRDRefs)
				if len(refs) > 0 {
					existing.Refs = refs
				}
				existing.Tags = dedup(pn.Tags)
				existing.UpdatedAt = model.Now()
				res.UpdatedNodes = append(res.UpdatedNodes, id)
				planNodeID[i] = id
				continue
			}
			return nil, fmt.Errorf("duplicate node id %q in plan", id)
		}
		used[id] = true
		pos := model.Position{}
		if pn.Position != nil {
			pos = *pn.Position
		}
		n := &model.Node{
			ID:          id,
			Title:       title,
			Description: pn.Description,
			Scope:       scope,
			Status:      status,
			PRDRefs:     dedup(pn.PRDRefs),
			Refs:        refs,
			Tags:        dedup(pn.Tags),
			SelfMocks:   []model.SelfMock{},
			ReviewNotes: []model.ReviewNote{},
			Position:    pos,
			UpdatedAt:   model.Now(),
		}
		dag.AddNode(n)
		res.AddedNodes = append(res.AddedNodes, id)
		planNodeID[i] = id
	}

	// Build edge set.
	edgeKey := func(from, to string) string { return from + "\x00" + to }
	existingEdges := map[string]bool{}
	edgeIDs := dag.EdgeIDSet()
	for _, e := range dag.Edges {
		existingEdges[edgeKey(e.From, e.To)] = true
	}
	addEdge := func(from, to, kind, note string) error {
		if kind == "" {
			kind = model.EdgeHard
		}
		if !model.ValidEdgeKind(kind) {
			return fmt.Errorf("edge %s->%s has invalid kind %q", from, to, kind)
		}
		fromNode := dag.Node(from)
		if fromNode == nil {
			return fmt.Errorf("edge references unknown from node %q", from)
		}
		toNode := dag.Node(to)
		if toNode == nil {
			return fmt.Errorf("edge references unknown to node %q", to)
		}
		if from == to {
			return fmt.Errorf("self edge on node %q is not allowed", from)
		}
		if fromNode.Scope == model.ScopeTodo && toNode.Scope == model.ScopeTodo {
			return fmt.Errorf("禁止 TODO -> TODO 连边（%s -> %s）：TODO 应直连至少 1 个 mine 节点", from, to)
		}
		if err := model.ValidateEdgeNote(note); err != nil {
			return fmt.Errorf("edge %s -> %s: %w", from, to, err)
		}
		if existingEdges[edgeKey(from, to)] {
			return nil
		}
		id := model.NewID("ed", edgeIDs, from, to, kind)
		edgeIDs[id] = true
		existingEdges[edgeKey(from, to)] = true
		dag.AddEdge(&model.Edge{
			ID: id, From: from, To: to, Kind: kind, Note: note,
			UpdatedBy: "planner", UpdatedAt: model.Now(),
		})
		res.AddedEdges = append(res.AddedEdges, id)
		return nil
	}

	for _, pe := range f.Edges {
		if err := addEdge(pe.From, pe.To, pe.Kind, pe.Note); err != nil {
			return nil, err
		}
	}
	for i, pn := range f.Nodes {
		from := planNodeID[i]
		if from == "" {
			from = findIDByTitle(dag, pn.Title)
		}
		if from == "" {
			return nil, fmt.Errorf("cannot resolve node id for %q", pn.Title)
		}
		for _, dep := range pn.DependsOn {
			to := dep
			if dag.Node(to) == nil {
				to = findIDByTitle(dag, dep)
			}
			if to == "" {
				return nil, fmt.Errorf("node %q depends_on unknown node %q", pn.Title, dep)
			}
			// `depends_on` means the declared node depends on `to`, so the
			// dependency edge points from the prerequisite to the node.
			if err := addEdge(to, from, model.EdgeHard, ""); err != nil {
				return nil, err
			}
		}
	}

	// Validate DAG: cycles and dangling endpoints.
	if _, err := dag.TopoSort(); err != nil {
		return nil, err
	}

	// Validate anchors against the main PRD plus every registered source.
	if doc != nil || len(sources) > 0 {
		anchors := map[string]bool{}
		if doc != nil {
			for a := range doc.AnchorSet() {
				anchors[a] = true
			}
		}
		for _, sd := range sources {
			if sd == nil {
				continue
			}
			for a := range sd.AnchorSet() {
				anchors[a] = true
			}
		}
		for _, n := range dag.Nodes {
			for _, ref := range n.PRDRefs {
				if anchors[ref] {
					continue
				}
				msg := fmt.Sprintf("node %s references unknown PRD anchor %q", n.ID, ref)
				if opts.AllowUnknownRefs {
					res.Warnings = append(res.Warnings, msg)
				} else {
					return nil, fmt.Errorf("%s (pass --allow-unknown-refs to import anyway)", msg)
				}
			}
		}
	}

	if len(f.Constraints) > 0 {
		combined := append(append([]model.Constraint{}, dag.EffectiveConstraints()...), f.Constraints...)
		next, cerr := model.NormalizeConstraints(combined)
		if cerr != nil {
			return nil, fmt.Errorf("plan.constraints: %w", cerr)
		}
		for _, c := range next {
			for _, nid := range c.Nodes {
				if dag.Node(nid) == nil {
					return nil, fmt.Errorf("constraint %s references unknown node %q", c.ID, nid)
				}
			}
		}
		dag.Constraints = next
	}

	if opts.Layout {
		Layout(dag)
	}
	res.Coverage = ComputeCoverage(dag, doc)
	return res, nil
}

func findIDByTitle(dag *model.DAG, title string) string {
	for _, n := range dag.Nodes {
		if n.Title == title {
			return n.ID
		}
	}
	return ""
}

func normalizeRefs(in []model.ExternalRef) ([]model.ExternalRef, error) {
	if len(in) == 0 {
		return nil, nil
	}
	used := map[string]bool{}
	for _, r := range in {
		id := strings.TrimSpace(r.ID)
		if id == "" {
			continue
		}
		if used[id] {
			return nil, fmt.Errorf("duplicate ref id %q", id)
		}
		used[id] = true
	}
	out := make([]model.ExternalRef, 0, len(in))
	for _, r := range in {
		title := strings.TrimSpace(r.Title)
		if title == "" {
			return nil, fmt.Errorf("ref has empty title")
		}
		kind := r.Kind
		if kind == "" {
			kind = model.RefURL
		}
		if !model.ValidRefKind(kind) {
			return nil, fmt.Errorf("ref %q has invalid kind %q (url|meeting|decision|chat)", title, kind)
		}
		quote := strings.TrimSpace(r.Quote)
		if kind == model.RefDecision && quote == "" {
			return nil, fmt.Errorf("ref %q: decision ref requires a non-empty quote (verbatim source words)", title)
		}
		url := strings.TrimSpace(r.URL)
		if url != "" {
			lower := strings.ToLower(url)
			if !strings.HasPrefix(lower, "http://") && !strings.HasPrefix(lower, "https://") {
				return nil, fmt.Errorf("ref %q has non-http(s) url %q", title, url)
			}
		}
		id := strings.TrimSpace(r.ID)
		if id == "" {
			id = model.NewSequentialID("rf", used)
		}
		used[id] = true
		added := r.AddedAt
		if added == "" {
			added = model.Now()
		}
		out = append(out, model.ExternalRef{ID: id, Kind: kind, Title: title, URL: url, Quote: quote, AddedAt: added})
	}
	return out, nil
}

func dedup(in []string) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, s := range in {
		s = strings.TrimSpace(s)
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	return out
}

// Layout assigns compact left-to-right layered coordinates to the main canvas
// (mine or proposed nodes). External / collaborator / out-of-scope nodes are
// parked in a separate compact shelf above the main grid: they must never add
// phantom columns that stretch the main DAG.
func Layout(dag *model.DAG) { LayoutWith(dag, false) }

// LayoutWith is Layout plus an optional full-graph mode. When includeExternal
// is true, external / collaborator nodes are placed in the leftmost source
// column (Column 0) and flow naturally into the left-to-right topology instead
// of sitting in a long shelf above the canvas.
func LayoutWith(dag *model.DAG, includeExternal bool) {
	if len(dag.Nodes) == 0 {
		return
	}
	order, err := dag.TopoSort()
	if err != nil {
		return
	}
	if includeExternal {
		layoutFull(dag, order)
		return
	}
	isMain := func(n *model.Node) bool {
		return n.Scope == model.ScopeMine || n.Status == model.StatusProposed
	}
	mainSet := map[string]bool{}
	var main, parked []*model.Node
	for _, n := range dag.Nodes {
		if isMain(n) {
			mainSet[n.ID] = true
			main = append(main, n)
		} else {
			parked = append(parked, n)
		}
	}

	// Natural left-to-right topology depth: every main node sits one column
	// right of its deepest blocking upstream. Chain length is preserved instead
	// of pulling short sinks to the right edge.
	depth := map[string]int{}
	for _, id := range order {
		if !mainSet[id] {
			continue
		}
		for _, e := range dag.Edges {
			if e.From != id || !mainSet[e.To] || !model.BlockingEdge(e.Kind) {
				continue
			}
			if depth[id]+1 > depth[e.To] {
				depth[e.To] = depth[id] + 1
			}
		}
	}
	// Only terminal business scenario nodes tagged milestone/e2e are pinned to
	// the far-right final column.
	pinMilestoneDepths(dag, mainSet, depth)
	byDepth := map[int][]*model.Node{}
	maxDepth := 0
	for _, n := range main {
		d := depth[n.ID]
		byDepth[d] = append(byDepth[d], n)
		if d > maxDepth {
			maxDepth = d
		}
	}
	maxCount := 1
	for _, group := range byDepth {
		if len(group) > maxCount {
			maxCount = len(group)
		}
	}

	// Park non-main nodes in a compact shelf above the main grid. Eight per row
	// keeps the shelf shallow even for real PRDs with dozens of external nodes.
	const parkedCols = 8
	const parkedGapX = 280.0
	const parkedGapY = 150.0
	parkedRows := 0
	if len(parked) > 0 {
		sort.SliceStable(parked, func(i, j int) bool {
			if parked[i].Scope != parked[j].Scope {
				return parked[i].Scope < parked[j].Scope
			}
			return parked[i].Title < parked[j].Title
		})
		parkedRows = (len(parked) + parkedCols - 1) / parkedCols
		for i, n := range parked {
			n.Position = model.Position{
				X: 80.0 + float64(i%parkedCols)*parkedGapX,
				Y: 60.0 + float64(i/parkedCols)*parkedGapY,
			}
		}
	}
	mainTop := 60.0
	if parkedRows > 0 {
		mainTop = 60.0 + float64(parkedRows)*parkedGapY + 80.0
	}

	for d := 0; d <= maxDepth; d++ {
		nodes := byDepth[d]
		sort.Slice(nodes, func(i, j int) bool {
			di, dj := dag.Indegree(nodes[i].ID), dag.Indegree(nodes[j].ID)
			if di != dj {
				return di < dj
			}
			return nodes[i].Title < nodes[j].Title
		})
		// Node cards render up to three title lines plus badges/proposed actions.
		// Keep enough vertical room so long Chinese titles never overlap.
		startY := mainTop + float64(maxCount-len(nodes))*90.0
		for i, n := range nodes {
			n.Position = model.Position{
				X: 80.0 + float64(d)*320.0,
				Y: startY + float64(i)*180.0,
			}
		}
	}
}

// layoutFull lays out the complete graph strictly left-to-right. Zero-indegree
// prerequisites (external / collaborator / todo) naturally sit in Column 0,
// while downstream external/collaborator consumers sit to the right of the mine
// nodes they depend on (eliminating visual U-turn back-edges). out_of_scope
// nodes stay in a compact shelf below the flow so they never add phantom columns.
func layoutFull(dag *model.DAG, order []string) {
	isSource := func(n *model.Node) bool {
		return model.IsPrerequisiteScope(n.Scope)
	}
	isRedline := func(n *model.Node) bool { return n.Scope == model.ScopeOutOfScope }

	depth := map[string]int{}
	inFlow := map[string]bool{}
	var redlines []*model.Node
	for _, n := range dag.Nodes {
		if isRedline(n) {
			redlines = append(redlines, n)
			continue
		}
		inFlow[n.ID] = true
	}
	for _, id := range order {
		n := dag.Node(id)
		if n == nil || !inFlow[id] {
			continue
		}
		for _, e := range dag.InEdges(id) {
			if !model.BlockingEdge(e.Kind) || !inFlow[e.From] {
				continue
			}
			if depth[e.From]+1 > depth[id] {
				depth[id] = depth[e.From] + 1
			}
		}
	}
	pinMilestoneDepths(dag, inFlow, depth)
	byDepth := map[int][]*model.Node{}
	maxDepth, maxCount := 0, 1
	for _, n := range dag.Nodes {
		if !inFlow[n.ID] {
			continue
		}
		d := depth[n.ID]
		byDepth[d] = append(byDepth[d], n)
		if d > maxDepth {
			maxDepth = d
		}
		if len(byDepth[d]) > maxCount {
			maxCount = len(byDepth[d])
		}
	}
	scopeRank := func(n *model.Node) int {
		switch {
		case isSource(n):
			return 0
		case n.Status == model.StatusProposed:
			return 1
		default:
			return 2
		}
	}
	mainBottom := 0.0
	for d := 0; d <= maxDepth; d++ {
		nodes := byDepth[d]
		sort.Slice(nodes, func(i, j int) bool {
			ri, rj := scopeRank(nodes[i]), scopeRank(nodes[j])
			if ri != rj {
				return ri < rj
			}
			di, dj := dag.Indegree(nodes[i].ID), dag.Indegree(nodes[j].ID)
			if di != dj {
				return di < dj
			}
			return nodes[i].Title < nodes[j].Title
		})
		startY := 60.0 + float64(maxCount-len(nodes))*90.0
		for i, n := range nodes {
			n.Position = model.Position{
				X: 80.0 + float64(d)*320.0,
				Y: startY + float64(i)*180.0,
			}
			if n.Position.Y+180.0 > mainBottom {
				mainBottom = n.Position.Y + 180.0
			}
		}
	}
	if len(redlines) > 0 {
		sort.SliceStable(redlines, func(i, j int) bool { return redlines[i].Title < redlines[j].Title })
		const cols = 8
		const gapX = 280.0
		const gapY = 150.0
		for i, n := range redlines {
			n.Position = model.Position{
				X: 80.0 + float64(i%cols)*gapX,
				Y: mainBottom + 80.0 + float64(i/cols)*gapY,
			}
		}
	}
}

// BlockCoverage classifies one main-PRD block and returns its active referencing
// node IDs (deprecated nodes are excluded so stale/cancelled nodes never mask
// unmapped requirements).
func BlockCoverage(dag *model.DAG, b *prd.Block) (status string, nodeIDs []string) {
	ignored := map[string]bool{}
	for _, r := range dag.IgnoredPRDRefs {
		ignored[r] = true
	}
	return classifyBlockWithMaps(dag, b, buildActivePRDRefMap(dag), ignored)
}

func buildActivePRDRefMap(dag *model.DAG) map[string][]*model.Node {
	refs := map[string][]*model.Node{}
	if dag == nil {
		return refs
	}
	for _, n := range dag.Nodes {
		if n.Status == model.StatusDeprecated {
			continue
		}
		for _, r := range n.PRDRefs {
			refs[r] = append(refs[r], n)
		}
	}
	return refs
}

func classifyBlockWithMaps(dag *model.DAG, b *prd.Block, refs map[string][]*model.Node, ignored map[string]bool) (string, []string) {
	linked := refs[b.Anchor]
	ids := make([]string, 0, len(linked))
	hasLiveNonOut := false
	hasOutOfScope := false
	for _, n := range linked {
		ids = append(ids, n.ID)
		if n.Scope == model.ScopeOutOfScope {
			hasOutOfScope = true
		} else {
			hasLiveNonOut = true
		}
	}
	sort.Strings(ids)
	switch {
	case b.Kind == prd.KindHeading:
		if ignored[b.Anchor] {
			return "ignored", ids
		}
		return "heading", ids
	case ignored[b.Anchor]:
		return "ignored", ids
	case hasLiveNonOut:
		return "covered", ids
	case hasOutOfScope:
		return "out_of_scope", ids
	default:
		return "unmapped", ids
	}
}

// ComputeCoverage calculates PRD coverage for non-heading blocks using the
// single canonical classification shared with `reqboard status`.
func ComputeCoverage(dag *model.DAG, doc *prd.Document) Coverage {
	c := Coverage{Unmapped: []string{}}
	if doc == nil {
		return c
	}
	refs := buildActivePRDRefMap(dag)
	ignored := map[string]bool{}
	for _, r := range dag.IgnoredPRDRefs {
		ignored[r] = true
	}
	for _, b := range doc.Blocks {
		if b.Kind == prd.KindHeading {
			continue
		}
		c.Total++
		state, _ := classifyBlockWithMaps(dag, b, refs, ignored)
		switch state {
		case "covered":
			c.Covered++
			// Split covered paragraphs by who owns them: a paragraph referenced by
			// at least one active mine node counts as mine_covered (mine wins even
			// when an external node also references it, so the two never overlap).
			if blockReferencedByScope(refs[b.Anchor], model.ScopeMine) {
				c.MineCovered++
			} else {
				c.ExternalCovered++
			}
		case "ignored":
			c.Ignored++
		case "out_of_scope":
			c.OutOfScope++
		default:
			c.Unmapped = append(c.Unmapped, b.Anchor)
		}
	}
	if c.Total > 0 {
		c.Percent = float64(c.Covered+c.Ignored+c.OutOfScope) / float64(c.Total) * 100
	}
	return c
}

// blockReferencedByScope reports whether any active node referencing the block
// has the given scope.
func blockReferencedByScope(nodes []*model.Node, scope string) bool {
	for _, n := range nodes {
		if n != nil && n.Scope == scope {
			return true
		}
	}
	return false
}

func isMilestoneNode(n *model.Node) bool {
	if n == nil {
		return false
	}
	for _, t := range n.Tags {
		switch strings.ToLower(strings.TrimSpace(t)) {
		case "milestone", "e2e":
			return true
		}
	}
	return false
}

// pinMilestoneDepths pins terminal milestone/e2e scenario nodes to the
// rightmost feature column. Ordinary nodes keep their natural topology depth.
func pinMilestoneDepths(dag *model.DAG, active map[string]bool, depth map[string]int) {
	maxFeature := -1
	for id := range active {
		if isMilestoneNode(dag.Node(id)) {
			continue
		}
		if depth[id] > maxFeature {
			maxFeature = depth[id]
		}
	}
	if maxFeature < 0 {
		return
	}
	for id := range active {
		n := dag.Node(id)
		if !isMilestoneNode(n) || dag.Outdegree(id) > 0 {
			continue
		}
		if target := maxFeature + 1; depth[id] < target {
			depth[id] = target
		}
	}
}
