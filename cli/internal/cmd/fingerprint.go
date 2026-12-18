package cmd

import (
	"fmt"
	"strings"

	"reqboard/internal/audit"
)

// runFingerprint prints the deterministic code fingerprint for a node's bound
// files (its own non-mock bindings plus its direct hard dependencies' non-mock
// bindings). The value can be copied verbatim into a verification conclusion as
// {"verdict":"PASS","code_fingerprint":"<value>"}.
func runFingerprint(a *Args, rest []string) *Error {
	pos := a.Pos()
	if len(pos) == 0 {
		return fail("usage: reqboard fingerprint <node-id> [--json]")
	}
	id := strings.TrimSpace(pos[0])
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
	if dag.Node(id) == nil {
		return fail("node not found: %s", id)
	}
	rep := audit.Run(cfg, ctx.Root, dag, bindings, audit.Options{NodeID: id})
	fp, bound, ferr := audit.NodeFingerprint(rep, bindings, dag, id)
	if ferr != nil {
		return fail("%v", ferr)
	}
	if bound == 0 || fp == "" {
		return fail("node %s has no bound code; bind implementation files or its direct hard dependencies first", id)
	}
	ctx.Emit(fmt.Sprintf("[REQBOARD FINGERPRINT] %s  %s  (files=%d)\n", id, fp, bound), map[string]interface{}{
		"ok": true, "node_id": id, "fingerprint": fp, "bound_files": bound,
	})
	return nil
}
