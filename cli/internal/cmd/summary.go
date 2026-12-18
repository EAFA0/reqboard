package cmd

import (
	"fmt"
	"sort"
	"strings"

	"reqboard/internal/audit"
	"reqboard/internal/model"
)

type summaryNodeItem struct {
	ID             string   `json:"id"`
	Title          string   `json:"title"`
	Status         string   `json:"status"`
	Stale          bool     `json:"stale,omitempty"`
	Summary        string   `json:"summary,omitempty"`
	Highlights     []string `json:"highlights,omitempty"`
	Repos          []string `json:"repos,omitempty"`
	Files          int      `json:"files"`
	ChangedSymbols int      `json:"changed_symbols"`
	Added          int      `json:"added"`
	Deleted        int      `json:"deleted"`
	OpenNotes      int      `json:"open_notes,omitempty"`
	MockDebt       int      `json:"mock_debt,omitempty"`
}

func runSummary(a *Args, rest []string) *Error {
	ctx, e := NewCtx(a)
	if e != nil {
		return e
	}
	cfg, cerr := ctx.Store.LoadConfig()
	if cerr != nil {
		return fail("%v", cerr)
	}
	dag, derr := ctx.Store.LoadDAG()
	if derr != nil {
		return fail("%v", derr)
	}
	bindings, berr := ctx.Store.LoadBindings()
	if berr != nil {
		return fail("%v", berr)
	}
	rep := audit.Run(cfg, ctx.Root, dag, bindings, audit.Options{All: true})

	// Index actual diff entries by binding ID and repo:file::symbol so unchanged
	// historical bindings never pollute the change summary.
	attrByBID := map[string]*audit.Entry{}
	attrByKey := map[string]*audit.Entry{}
	for i := range rep.Attributed {
		en := &rep.Attributed[i]
		k := fmt.Sprintf("%s:%s::%s", en.Repo, en.File, en.Symbol)
		if _, ok := attrByKey[k]; !ok {
			attrByKey[k] = en
		}
		for _, bid := range en.BindingIDs {
			if _, ok := attrByBID[bid]; !ok {
				attrByBID[bid] = en
			}
		}
	}

	items := make([]summaryNodeItem, 0)
	totalAdd, totalDel := 0, 0
	doneCount, mineCount, staleCount, mockCount := 0, 0, 0, 0

	for _, n := range dag.Nodes {
		if n.Scope != model.ScopeMine || n.Status == model.StatusDeprecated {
			continue
		}
		mineCount++
		if n.Status == model.StatusDone {
			doneCount++
		}
		if n.Stale {
			staleCount++
		}
		md := n.MockDebt()
		mockCount += md

		st := rep.NodeStats[n.ID]
		totalAdd += st.Added
		totalDel += st.Deleted

		repoSet := map[string]bool{}
		whySet := map[string]bool{}
		highlights := []string{}
		changedSyms := 0
		for _, b := range bindings.BindingsForNode(n.ID) {
			hit := attrByBID[b.ID]
			if hit == nil {
				hit = attrByKey[fmt.Sprintf("%s:%s::%s", b.Repo, b.File, b.Symbol)]
			}
			if hit == nil {
				continue
			}
			changedSyms++
			if b.Repo != "" {
				repoSet[b.Repo] = true
			}
			w := strings.TrimSpace(b.Why)
			if w != "" && !whySet[w] {
				whySet[w] = true
				highlights = append(highlights, w)
			}
		}
		repos := make([]string, 0, len(repoSet))
		for r := range repoSet {
			repos = append(repos, r)
		}
		sort.Strings(repos)
		if len(highlights) > 4 {
			highlights = highlights[:4]
		}
		items = append(items, summaryNodeItem{
			ID:             n.ID,
			Title:          n.Title,
			Status:         n.Status,
			Stale:          n.Stale,
			Summary:        strings.TrimSpace(n.Summary),
			Highlights:     highlights,
			Repos:          repos,
			Files:          st.Files,
			ChangedSymbols: changedSyms,
			Added:          st.Added,
			Deleted:        st.Deleted,
			OpenNotes:      len(n.OpenNotes()),
			MockDebt:       md,
		})
	}

	statusRank := func(s string) int {
		switch s {
		case model.StatusChangesRequested:
			return 0
		case model.StatusImplemented:
			return 1
		case model.StatusInProgress, model.StatusMocked:
			return 2
		case model.StatusReviewed:
			return 3
		case model.StatusDone:
			return 4
		default:
			return 5
		}
	}
	sort.SliceStable(items, func(i, j int) bool {
		ri, rj := statusRank(items[i].Status), statusRank(items[j].Status)
		if ri != rj {
			return ri < rj
		}
		if (items[i].Added+items[i].Deleted > 0) != (items[j].Added+items[j].Deleted > 0) {
			return items[i].Added+items[i].Deleted > 0
		}
		return items[i].Title < items[j].Title
	})

	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("[REQBOARD SUMMARY] %s\n", dag.RequirementName))
	sb.WriteString(fmt.Sprintf("  进度: %d/%d 已完结 | 代码增量: +%d -%d | 需重核: %d | 未归属: %d | 残骸: %d | Mock债: %d\n",
		doneCount, mineCount, totalAdd, totalDel, staleCount, len(rep.Orphan), len(rep.ToDelete), mockCount))
	for _, it := range items {
		tags := []string{it.Status}
		if it.Stale {
			tags = append(tags, "待复核")
		}
		if it.OpenNotes > 0 {
			tags = append(tags, fmt.Sprintf("批注:%d", it.OpenNotes))
		}
		if it.MockDebt > 0 {
			tags = append(tags, fmt.Sprintf("mock:%d", it.MockDebt))
		}
		diffStr := "无代码改动"
		if it.Added > 0 || it.Deleted > 0 || it.Files > 0 {
			diffStr = fmt.Sprintf("+%d -%d (%d 文件 / %d 符号)", it.Added, it.Deleted, it.Files, it.ChangedSymbols)
		}
		sb.WriteString(fmt.Sprintf("\n• %s (%s) [%s] — %s\n", it.Title, it.ID, strings.Join(tags, " · "), diffStr))
		if it.Summary != "" {
			for _, line := range strings.Split(it.Summary, "\n") {
				if l := strings.TrimSpace(line); l != "" {
					sb.WriteString("    " + l + "\n")
				}
			}
		} else if len(it.Highlights) > 0 {
			for _, h := range it.Highlights {
				sb.WriteString("    - " + h + "\n")
			}
		}
	}

	ctx.Emit(sb.String(), map[string]interface{}{
		"ok":               true,
		"requirement_name": dag.RequirementName,
		"done":             doneCount,
		"total_mine":       mineCount,
		"added":            totalAdd,
		"deleted":          totalDel,
		"stale":            staleCount,
		"orphan":           len(rep.Orphan),
		"to_delete":        len(rep.ToDelete),
		"mock_debt":        mockCount,
		"nodes":            items,
	})
	return nil
}
