package cmd

import (
	"fmt"
	"path/filepath"
	"strings"

	"reqboard/internal/audit"
	"reqboard/internal/model"
	"reqboard/internal/sched"
)

func runDispatch(a *Args, preview bool) *Error {
	ctx, e := NewCtx(a)
	if e != nil {
		return e
	}
	maxParallel := a.Int("max-parallel", 0)
	session := a.Str("session")
	prepareDir := strings.TrimSpace(a.Str("prepare-dir"))
	if preview && a.Has("prepare-dir") {
		return fail("dispatch-preview 不接受 --prepare-dir，预览必须保持只读")
	}
	if a.Has("prepare-dir") && (prepareDir == "" || prepareDir == "true") {
		return fail("--prepare-dir 需要指定简报输出目录，例如 --prepare-dir /tmp/rb")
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
		if session == "" {
			session = dag.Orchestrator.SessionID
		}
		if session == "" && prepareDir != "" {
			session = model.NewID("goal", nil, model.Now())
		}
		doc := loadPRDDoc(ctx)
		sources := loadSourceDocs(ctx, dag)
		ignored := ignoredAnchorSet(dag)
		rep := audit.Run(cfg, ctx.Root, dag, bindings, audit.Options{All: true})
		plan := sched.Compute(dag, bindings, rep, sched.Options{
			MaxParallel: maxParallel, SessionID: session,
			HasSource: func(n *model.Node) bool { return hasLiveSourceBasis(n, doc, sources, ignored) },
		})

		claimedAny := false
		if prepareDir != "" && len(plan.Items) > 0 {
			for i := range plan.Items {
				it := &plan.Items[i]
				n := dag.Node(it.NodeID)
				if n == nil {
					continue
				}
				switch it.Kind {
				case "implement", "verify", "fix_review", "refresh_stale", "resolve_mocks":
					outPath := filepath.Join(prepareDir, "rb-"+n.ID+".md")
					briefAbs, perr := prepareClaimBriefLocked(cfg, dag, bindings, doc, sources, n, session, outPath)
					if perr != nil {
						return perr
					}
					it.BriefFile = briefAbs
					claimedAny = true
				case "fast_review":
					outPath := filepath.Join(prepareDir, "rv-"+n.ID+".md")
					briefAbs, perr := writeReviewPackBrief(ctx, cfg, dag, bindings, doc, sources, n, outPath)
					if perr != nil {
						return perr
					}
					it.BriefFile = briefAbs
					claimWorker(bindings, n, session, collectClaimContext(dag, bindings, n.ID).patterns)
					claimedAny = true
				case "sync_bindings":
					// 维护类任务由协调器直接按 Command/Instruction 操作 .reqboard/，
					// 不生成纯业务简报，也不领取节点租约。
				case "cleanup_debris":
					var brief strings.Builder
					fmt.Fprintf(&brief, "# 清理废弃需求 · %s\n", n.Title)
					brief.WriteString("核对以下残留并只撤销废弃功能的增量。保留有效功能与他人改动，验证受影响的行为，回报改动、证据和应解绑的 ID。\n")
					owned := map[string]bool{}
					for _, b := range bindings.BindingsForNode(n.ID) {
						owned[b.ID] = true
					}
					for _, entry := range rep.ToDelete {
						for _, id := range entry.BindingIDs {
							if owned[id] {
								fmt.Fprintf(&brief, "- %s:%s::%s (%s)\n", entry.Repo, entry.File, entry.Symbol, id)
							}
						}
					}
					briefAbs, err := writeBriefFile(filepath.Join(prepareDir, "rb-"+n.ID+".md"), brief.String())
					if err != nil {
						return fail("write cleanup brief: %v", err)
					}
					it.BriefFile = briefAbs
				}
				if it.BriefFile != "" {
					it.Command = ""
					it.Instruction = ""
				}
			}
			if claimedAny {
				if err := ctx.SaveBindings(bindings, "dispatch.prepare", "", fmt.Sprintf("session=%s dir=%s", session, prepareDir)); err != nil {
					return err
				}
			}
		}

		if prepareDir != "" {
			dag.Orchestrator.SessionID = session
			dag.Orchestrator.MaxParallel = plan.MaxParallel
			dag.Orchestrator.LastDispatchAt = model.Now()
			dag.Orchestrator.State = "running"
			if plan.Status == "QUIESCENT" {
				dag.Orchestrator.State = "quiescent"
			}
			dag.Touch()
			var err error
			if claimedAny {
				err = ctx.Store.SaveDAG(dag)
			} else {
				err = ctx.Store.SaveDAGNoUndo(dag)
			}
			if err != nil {
				return fail("save dag.json: %v", err)
			}
			_ = ctx.Store.AppendEvent(ctx.event("dispatch", "", fmt.Sprintf("status=%s items=%d deferred=%d", plan.Status, len(plan.Items), len(plan.Deferred))))
		}

		var sb strings.Builder
		sb.WriteString(fmt.Sprintf("[REQBOARD DISPATCH] status=%s  max_parallel=%d  session=%s\n", plan.Status, plan.MaxParallel, plan.SessionID))
		if len(plan.Items) == 0 {
			sb.WriteString("  本波无可派发项。\n")
		}
		for _, it := range plan.Items {
			sb.WriteString(fmt.Sprintf("\n  P%d [%s] %s  %s\n", it.Priority, dispatchKindLabel(it.Kind), it.NodeID, it.Title))
			sb.WriteString("     reason: " + it.Reason + "\n")
			if it.BriefFile != "" {
				sb.WriteString("     brief:  " + it.BriefFile + "（子代理简报）\n")
			} else {
				sb.WriteString("     run:    " + it.Command + "\n")
			}
			if it.Instruction != "" {
				sb.WriteString("     note:   " + it.Instruction + "\n")
			}
			if len(it.LeaseKeys) > 0 {
				sb.WriteString("     lease:  " + strings.Join(it.LeaseKeys, ", ") + "\n")
			}
		}
		if a.Bool("compact") && len(plan.Deferred) > 0 {
			fmt.Fprintf(&sb, "\n  已延后 %d 个节点。\n", len(plan.Deferred))
		} else if len(plan.Deferred) > 0 {
			sb.WriteString("\n  延后到下一波:\n")
			for _, it := range plan.Deferred {
				sb.WriteString(fmt.Sprintf("    - P%d [%s] %s: %s\n", it.Priority, dispatchKindLabel(it.Kind), it.NodeID, it.DeferReason))
			}
		}
		if len(plan.Active) > 0 {
			sb.WriteString("\n  进行中 Worker:\n")
			for _, w := range plan.Active {
				sb.WriteString(fmt.Sprintf("    - %s (%s, session=%s)\n", w.NodeID, w.Status, w.SessionID))
			}
		}
		if plan.Status == "QUIESCENT" {
			sb.WriteString("\n  [QUIESCENT] 无合法可推进项，Orchestrator 应停机汇报，不要空转烧 token。\n")
			writeBlocked(&sb, "范围提案待确认", plan.Blocked.WaitingApproval)
			writeBlocked(&sb, "待修复", plan.Blocked.WaitingReview)
			writeBlocked(&sb, "waiting_upstream（等待上游功能节点完结）", plan.Blocked.WaitingUpstream)
			writeBlocked(&sb, "waiting_external（外部/协作者/Mock 阻塞）", plan.Blocked.WaitingExternal)
			writeBlocked(&sb, "waiting_todo（DDL / 网关配置 / Feature Flag 前置）", plan.Blocked.WaitingTodo)
			writeBlocked(&sb, "失败熔断", plan.Blocked.CircuitBroken)
			writeBlocked(&sb, "out_of_scope（PRD 红线，本期不做）", plan.Blocked.OutOfScope)
		}
		data := map[string]interface{}{
			"ok": true, "status": plan.Status, "max_parallel": plan.MaxParallel,
			"session_id": plan.SessionID, "items": plan.Items, "deferred": plan.Deferred,
			"active": plan.Active, "blocked": plan.Blocked,
			"changed_files": rep.ChangedFiles, "audit_violations": rep.Violations,
		}
		if a.Bool("compact") {
			delete(data, "deferred")
			data["deferred_count"] = len(plan.Deferred)
			if plan.Status != "QUIESCENT" {
				delete(data, "blocked")
			}
		}
		if rep.Violations > 0 && plan.Status == "QUIESCENT" {
			fmt.Fprintf(&sb, "\n  尚有 %d 处审计问题，运行 reqboard check --all 查看。\n", rep.Violations)
		}
		ctx.Emit(sb.String(), data)
		return nil
	})
}

func dispatchKindLabel(kind string) string {
	label := map[string]string{
		"sync_bindings":  "同步绑定归属",
		"cleanup_debris": "清理废弃残留",
		"fix_review":     "修复审查批注",
		"refresh_stale":  "复核过期节点",
		"implement":      "实现节点",
		"verify":         "执行验收",
		"resolve_mocks":  "销 Mock",
		"fast_review":    "快速审查",
		"auto_done":      "自动完结",
	}[kind]
	if label == "" {
		return kind
	}
	return label + " " + kind
}

func writeBlocked(sb *strings.Builder, title string, bs []sched.Blocker) {
	if len(bs) == 0 {
		return
	}
	sb.WriteString("\n  " + title + ":\n")
	for _, b := range bs {
		sb.WriteString(fmt.Sprintf("    - 「%s」（%s）: %s\n", b.Title, b.NodeID, b.Reason))
	}
}
