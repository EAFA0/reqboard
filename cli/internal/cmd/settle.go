package cmd

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"

	"reqboard/internal/audit"
	"reqboard/internal/gate"
	"reqboard/internal/model"
)

type settleSpec struct {
	UnbindBroken     bool               `json:"unbind_broken,omitempty"`
	UnbindBrokenNode string             `json:"unbind_broken_node,omitempty"`
	Unbind           []string           `json:"unbind,omitempty"`
	Bind             []batchBindItem    `json:"bind,omitempty"`
	Complete         []settleComplete   `json:"complete,omitempty"`
	Review           []settleReviewItem `json:"review,omitempty"`
	Fail             []settleFailItem   `json:"fail,omitempty"`
}

type settleComplete struct {
	NodeID          string   `json:"node_id"`
	Evidence        []string `json:"evidence,omitempty"`
	ReplaceEvidence bool     `json:"replace_evidence,omitempty"`
	FallbackStatus  string   `json:"fallback_status,omitempty"` // implemented (default) | mocked
	Summary         string   `json:"summary,omitempty"`
}

type settleReviewItem struct {
	NodeID          string   `json:"node_id"`
	Pass            bool     `json:"pass,omitempty"`
	AutoDone        bool     `json:"auto_done,omitempty"`
	RequestChanges  bool     `json:"request_changes,omitempty"`
	PRDRef          string   `json:"prd_ref,omitempty"`
	Target          string   `json:"target,omitempty"`
	Notes           []string `json:"notes,omitempty"`
	Evidence        []string `json:"evidence,omitempty"`
	ReplaceEvidence bool     `json:"replace_evidence,omitempty"`
	Summary         string   `json:"summary,omitempty"`
}

type settleFailItem struct {
	NodeID string `json:"node_id"`
	Error  string `json:"error"`
}

type settleReplacementAudit struct {
	nodeID string
	detail string
}

type settleNodeOutcome struct {
	NodeID        string           `json:"node_id"`
	Action        string           `json:"action"` // done | implemented | mocked | reviewed | changes_requested | failed
	Violations    []gate.Violation `json:"violations,omitempty"`
	CascadedStale []string         `json:"cascaded_stale,omitempty"`
	Detail        string           `json:"detail,omitempty"`
}

func runSettle(a *Args, rest []string) *Error {
	src := strings.TrimSpace(a.Str("batch"))
	if src == "" {
		pos := a.Pos()
		if len(pos) > 0 {
			src = pos[0]
		}
	}
	if src == "" || src == "true" {
		return fail("usage: reqboard settle --batch <spec.json|-> [--json]")
	}
	ctx, e := NewCtx(a)
	if e != nil {
		return e
	}
	var raw []byte
	var rerr error
	if src == "-" {
		raw, rerr = io.ReadAll(os.Stdin)
	} else {
		raw, rerr = os.ReadFile(src)
	}
	if rerr != nil {
		return fail("read settle spec %s: %v", src, rerr)
	}
	var spec settleSpec
	if err := json.Unmarshal(raw, &spec); err != nil {
		return fail("parse settle spec: %v", err)
	}
	if !spec.UnbindBroken && len(spec.Unbind) == 0 && len(spec.Bind) == 0 &&
		len(spec.Complete) == 0 && len(spec.Review) == 0 && len(spec.Fail) == 0 {
		return fail("settle spec is empty")
	}

	return ctx.WithLock(func() *Error {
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

		bindingsDirty := false
		dagDirty := false
		var removedCount, boundAdded, boundUpdated int

		// 1. Unbind broken / explicit bindings.
		if spec.UnbindBroken || len(spec.Unbind) > 0 {
			removed, _, uerr := removeBindings(cfg, ctx.Root, dag, bindings, spec.Unbind, spec.UnbindBroken, spec.UnbindBrokenNode)
			if uerr != nil {
				return uerr
			}
			if len(removed) > 0 {
				removedCount = len(removed)
				bindingsDirty = true
			}
		}

		// 2. Batch bind (shared schema & validation with `bind --batch`).
		if len(spec.Bind) > 0 {
			ops, berr := buildBindOps(spec.Bind, false, false, a.Bool("force"), a.Str("session"), "settle bind")
			if berr != nil {
				return berr
			}
			res, applyErr := applyBindOps(cfg, ctx.Root, dag, bindings, ops, newDiffCache())
			if applyErr != nil {
				return applyErr
			}
			boundAdded = res.created
			boundUpdated = res.updated
			if res.created > 0 || res.updated > 0 {
				bindingsDirty = true
			}
			if res.statusChanged || res.staleChanged {
				dagDirty = true
			}
		}

		outcomes := []settleNodeOutcome{}
		var replacementAudits []settleReplacementAudit
		doc := loadPRDDoc(ctx)
		sources := loadSourceDocs(ctx, dag)

		// Run a single workspace-wide audit once when any node needs gate checks
		// (complete or review.auto_done) so settling N nodes never runs git diff
		// + AST + blame N times and remains order-independent across the batch.
		needAudit := false
		for _, item := range spec.Complete {
			if n := dag.Node(strings.TrimSpace(item.NodeID)); n != nil && !model.IsPrerequisiteScope(n.Scope) {
				needAudit = true
				break
			}
		}
		if !needAudit {
			for _, item := range spec.Review {
				if item.Pass && item.AutoDone {
					needAudit = true
					break
				}
			}
		}
		var sharedRep *audit.Report
		if needAudit {
			sharedRep = audit.Run(cfg, ctx.Root, dag, bindings, audit.Options{All: true})
		}

		// Workers settled in this batch are no longer writing. If this is the
		// final wave, surface remaining unclaimed workspace edits as well.
		finishing := map[string]bool{}
		for _, item := range spec.Complete {
			finishing[strings.TrimSpace(item.NodeID)] = true
		}
		for _, item := range spec.Review {
			finishing[strings.TrimSpace(item.NodeID)] = true
		}
		for _, item := range spec.Fail {
			finishing[strings.TrimSpace(item.NodeID)] = true
		}
		otherActive := false
		for _, n := range dag.Nodes {
			if n.HasActiveWorker() && !finishing[n.ID] {
				otherActive = true
				break
			}
		}
		ignored := ignoredAnchorSet(dag)
		evalNodeGates := func(n *model.Node) []gate.Violation {
			nodeRep := sharedRep
			if sharedRep != nil && !otherActive {
				cp := *sharedRep
				cp.Scope = n.ID
				nodeRep = &cp
			}
			vs := gate.Evaluate(dag, bindings, nodeRep, n.ID)
			return append(vs, sourceViolations(n, doc, sources, ignored)...)
		}

		// 3. Complete nodes: evaluate 4 gates; pass -> done, blocked -> release lease to implemented/mocked.
		for _, item := range spec.Complete {
			n, ne := findNodeOrFail(dag, strings.TrimSpace(item.NodeID))
			if ne != nil {
				return ne
			}
			if err := checkCompletionScope(n); err != nil {
				return err
			}
			if herr := nodeHoldError(n, "通过 settle 完成"); herr != nil {
				return herr
			}
			if s := strings.TrimSpace(item.Summary); s != "" {
				if err := checkNonHumanText(ctx.Actor, model.ValidateSummary(s)); err != nil {
					return err
				}
				n.Summary = s
			}
			if item.ReplaceEvidence {
				removed := collectConclusions(&n.Evidence, ctx.Root)
				if len(removed) > 0 && !hasStructuredConclusion(item.Evidence, ctx.Root) {
					return fail("settle complete[%s]: replace_evidence would delete %d existing structured conclusion(s) but the replacement has no new structured conclusion", n.ID, len(removed))
				}
				dropConclusions(&n.Evidence, ctx.Root)
				if len(removed) > 0 {
					replacementAudits = append(replacementAudits, settleReplacementAudit{nodeID: n.ID, detail: evidenceAudit(removed)})
				}
			}
			applyEvidence(&n.Evidence, item.Evidence)
			if model.IsPrerequisiteScope(n.Scope) {
				n.Status = model.StatusDone
				n.ClearStale()
				n.SessionID = ""
				n.UpdatedAt = model.Now()
				bindings.RemoveLeases(n.ID)
				dagDirty, bindingsDirty = true, true
				outcomes = append(outcomes, settleNodeOutcome{NodeID: n.ID, Action: "done"})
				continue
			}

			vs := evalNodeGates(n)
			n.ClearStale()
			bindings.RemoveLeases(n.ID)
			bindingsDirty = true
			n.SessionID = ""
			n.UpdatedAt = model.Now()
			dagDirty = true

			if len(vs) == 0 {
				n.Status = model.StatusDone
				outcomes = append(outcomes, settleNodeOutcome{NodeID: n.ID, Action: "done"})
			} else {
				fb := strings.TrimSpace(item.FallbackStatus)
				if fb != model.StatusMocked {
					fb = model.StatusImplemented
				}
				n.Status = fb
				outcomes = append(outcomes, settleNodeOutcome{
					NodeID:     n.ID,
					Action:     fb,
					Violations: vs,
					Detail:     fmt.Sprintf("%d 条门禁未通过，已释放租约置为 %s", len(vs), fb),
				})
			}
		}

		// 4. Review decisions (shared domain logic with `node review`).
		for _, item := range spec.Review {
			n, ne := findNodeOrFail(dag, strings.TrimSpace(item.NodeID))
			if ne != nil {
				return ne
			}
			if err := checkCompletionScope(n); err != nil {
				return err
			}
			if item.Pass == item.RequestChanges {
				return fail("settle review[%s]: must set exactly one of pass or request_changes", n.ID)
			}
			if item.Pass && item.AutoDone {
				if herr := nodeHoldError(n, "通过 settle review.auto_done 标记 done"); herr != nil {
					return herr
				}
			}
			if item.RequestChanges {
				added, _, cascaded, rerr := applyReviewRequestChanges(ctx, dag, n, item.Notes, item.PRDRef, item.Target, a.Bool("allow-unknown-refs"))
				if rerr != nil {
					return rerr
				}
				n.SessionID = ""
				bindings.RemoveLeases(n.ID)
				dagDirty, bindingsDirty = true, true
				detail := fmt.Sprintf("新增 %d 条批注", len(added))
				if len(cascaded) > 0 {
					detail += fmt.Sprintf("，级联标 stale: %s", strings.Join(cascaded, ","))
				}
				outcomes = append(outcomes, settleNodeOutcome{
					NodeID:        n.ID,
					Action:        "changes_requested",
					CascadedStale: cascaded,
					Detail:        detail,
				})
			} else {
				if summary := strings.TrimSpace(item.Summary); summary != "" {
					if err := checkNonHumanText(ctx.Actor, model.ValidateSummary(summary)); err != nil {
						return err
					}
					n.Summary = summary
				}
				if item.ReplaceEvidence {
					removed := collectConclusions(&n.Evidence, ctx.Root)
					if len(removed) > 0 && !hasStructuredConclusion(item.Evidence, ctx.Root) {
						return fail("settle review[%s]: replace_evidence would delete %d existing structured conclusion(s) but the replacement has no new structured conclusion", n.ID, len(removed))
					}
					dropConclusions(&n.Evidence, ctx.Root)
					if len(removed) > 0 {
						replacementAudits = append(replacementAudits, settleReplacementAudit{nodeID: n.ID, detail: evidenceAudit(removed)})
					}
				}
				applyEvidence(&n.Evidence, item.Evidence)
				if perr := applyReviewPass(ctx, n); perr != nil {
					return perr
				}
				var vs []gate.Violation
				if item.AutoDone {
					vs = evalNodeGates(n)
				}
				n.SessionID = ""
				bindings.RemoveLeases(n.ID)
				dagDirty, bindingsDirty = true, true
				if item.AutoDone {
					if len(vs) == 0 {
						n.Status = model.StatusDone
						n.ClearStale()
						outcomes = append(outcomes, settleNodeOutcome{NodeID: n.ID, Action: "done", Detail: "review pass 且 4 门禁全过，直达 done"})
						continue
					}
					outcomes = append(outcomes, settleNodeOutcome{
						NodeID:     n.ID,
						Action:     "reviewed",
						Violations: vs,
						Detail:     fmt.Sprintf("已通过 Review，仍有 %d 条门禁待解", len(vs)),
					})
					continue
				}
				outcomes = append(outcomes, settleNodeOutcome{NodeID: n.ID, Action: "reviewed"})
			}
		}

		// 5. Fail nodes (increment circuit-breaker attempts & release lease).
		for _, item := range spec.Fail {
			n, ne := findNodeOrFail(dag, strings.TrimSpace(item.NodeID))
			if ne != nil {
				return ne
			}
			n.Attempts++
			n.LastError = strings.TrimSpace(item.Error)
			n.SessionID = ""
			if n.Status == model.StatusInProgress {
				n.Status = model.StatusPending
			}
			n.UpdatedAt = model.Now()
			bindings.RemoveLeases(n.ID)
			dagDirty, bindingsDirty = true, true
			outcomes = append(outcomes, settleNodeOutcome{
				NodeID: n.ID,
				Action: "failed",
				Detail: fmt.Sprintf("attempts=%d %s", n.Attempts, n.LastError),
			})
		}

		// Persist atomically (WithLock resets the snapshot txn so SaveBindings + SaveDAG share 1 undo step).
		if dagDirty || bindingsDirty {
			if bindingsDirty {
				if err := ctx.Store.SaveBindings(bindings); err != nil {
					return fail("save bindings.json: %v", err)
				}
			}
			if dagDirty {
				dag.Touch()
				if err := ctx.Store.SaveDAG(dag); err != nil {
					return fail("save dag.json: %v", err)
				}
			}
			_ = ctx.Store.AppendEvent(ctx.event("settle.batch", "",
				fmt.Sprintf("unbound=%d bound=+%d/~%d outcomes=%d", removedCount, boundAdded, boundUpdated, len(outcomes))))
			for _, ra := range replacementAudits {
				_ = ctx.Store.AppendEvent(ctx.event("evidence.replace", ra.nodeID, ra.detail))
			}
		}

		var sb strings.Builder
		sb.WriteString(fmt.Sprintf("[REQBOARD SETTLE] unbind=%d | bind=+%d/~%d | nodes=%d\n", removedCount, boundAdded, boundUpdated, len(outcomes)))
		for _, o := range outcomes {
			line := fmt.Sprintf("  - %s -> %s", o.NodeID, o.Action)
			if o.Detail != "" {
				line += "（" + o.Detail + "）"
			}
			sb.WriteString(line + "\n")
			for _, v := range o.Violations {
				sb.WriteString(fmt.Sprintf("      [G%d %s] %s\n", v.Gate, v.Code, v.Message))
			}
		}
		ctx.Emit(sb.String(), map[string]interface{}{
			"ok":            true,
			"unbound":       removedCount,
			"bound_added":   boundAdded,
			"bound_updated": boundUpdated,
			"outcomes":      outcomes,
		})
		return nil
	})
}
