package cmd

import (
	"fmt"
	"strings"

	"reqboard/internal/model"
)

// nodeDisplayLabel formats a node for human-facing CLI messages with its
// readable Chinese/business title first and ID in parentheses.
func nodeDisplayLabel(n *model.Node, fallbackID string) string {
	if n == nil {
		return fallbackID
	}
	if t := strings.TrimSpace(n.Title); t != "" {
		return fmt.Sprintf("「%s」（%s）", t, n.ID)
	}
	return n.ID
}

// Objective structural guards (no pseudo --actor permission walls):
//   - Active mine nodes must carry a live source basis (prd_refs or decision ref)
//     at completion time so every change remains traceable to a requirement.
//   - Prerequisite TODO nodes cannot chain todo -> todo.
//   - Switching a mocked edge back to hard marks the downstream node stale so
//     the scheduler automatically re-verifies it.

// nodeHoldError blocks completion of a node that is paused by human hold.
func nodeHoldError(n *model.Node, action string) *Error {
	if n == nil || !n.Hold {
		return nil
	}
	return &Error{
		Code: 1,
		Msg:  fmt.Sprintf("node %s is on hold", n.ID),
		Text: fmt.Sprintf("[REQBOARD BLOCKED] 节点 %s (%s) 处于 hold 状态，已暂停自动推进，无法%s。\n  -> 请先解除 hold：`reqboard node update %s --hold false`。\n", n.ID, n.Title, action, n.ID),
	}
}

// validateNodeUpdateGuards centralizes the write-path invariants shared by
// `node update` and `plan patch` node_update so there is no split logic:
//   - a mine node cannot be switched to prerequisite scope and done in one write;
//   - a mine node with execution traces cannot be laundered into a prerequisite scope;
//   - non-prerequisite nodes cannot be marked done directly (must use `done`);
//   - prerequisite nodes marked done must not be on hold.
func validateNodeUpdateGuards(n *model.Node, bindings *model.Bindings, newScope string, scopeSet bool, newStatus string, statusSet bool, effectiveHold bool, label string) *Error {
	if n == nil {
		return nil
	}
	if !scopeSet {
		newScope = n.Scope
	}
	if !statusSet {
		newStatus = n.Status
	}
	prefix := ""
	if label != "" {
		prefix = label + ": "
	}
	if n.Scope == model.ScopeMine && model.IsPrerequisiteScope(newScope) {
		if statusSet && newStatus == model.StatusDone {
			return &Error{
				Code: 1,
				Msg:  "cannot switch mine node to prerequisite scope and mark done in one update",
				Text: fmt.Sprintf("[REQBOARD BLOCKED] %s不能在同一次更新中把 mine 节点 %s 改为前置 scope（%s）并直接置 done；请走 `reqboard done %s` 客观门禁。\n", prefix, n.ID, newScope, n.ID),
			}
		}
		if traces := model.NodeExecutionTraces(n, bindings); len(traces) > 0 {
			return &Error{
				Code: 1,
				Msg:  "cannot change mine node with execution traces to prerequisite scope",
				Text: fmt.Sprintf("[REQBOARD BLOCKED] %s节点 %s 已有执行痕迹（%s），禁止改为前置 scope（%s）洗白绕过门禁；请先清理或废弃相关产物，或保留 mine scope 走 `reqboard done %s`。\n", prefix, n.ID, strings.Join(traces, ", "), newScope, n.ID),
			}
		}
	}
	if statusSet && newStatus == model.StatusDone {
		if !model.IsPrerequisiteScope(newScope) {
			return &Error{
				Code: 1,
				Msg:  "cannot set status=done directly",
				Text: fmt.Sprintf("[REQBOARD BLOCKED] %s不能直接改 status=done；请用 `reqboard done %s`（强制跳过客观门禁加 `--force`）。\n", prefix, n.ID),
			}
		}
		if effectiveHold {
			return nodeHoldError(n, "标记 done")
		}
	}
	return nil
}

// checkEdgeWriteAllowed enforces structural edge invariants (no todo -> todo
// chain and concise edge notes).
func checkEdgeWriteAllowed(actor string, fromNode, toNode *model.Node, note string) *Error {
	if fromNode != nil && toNode != nil && fromNode.Scope == model.ScopeTodo && toNode.Scope == model.ScopeTodo {
		return &Error{
			Code: 1,
			Msg:  "todo -> todo edge is not allowed",
			Text: fmt.Sprintf("[REQBOARD BLOCKED] 禁止 TODO -> TODO 连边（%s -> %s）：TODO 节点须直连至少 1 个 mine 节点。\n", fromNode.ID, toNode.ID),
		}
	}
	return checkNonHumanText(actor, model.ValidateEdgeNote(note))
}

// markMockEdgeTransitionStale marks the downstream node stale whenever a mocked
// edge leaves `mocked`, so the scheduler automatically triggers a P0 refresh.
func markMockEdgeTransitionStale(dag *model.DAG, edge *model.Edge, reason string) []string {
	if dag == nil || edge == nil {
		return nil
	}
	target := dag.Node(edge.To)
	if target == nil || target.Status == model.StatusDeprecated {
		return nil
	}
	target.SetStale(reason)
	target.UpdatedAt = model.Now()
	return []string{target.ID}
}
