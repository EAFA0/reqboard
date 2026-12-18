package cmd

import (
	"testing"
)

func TestStatusJSONContractFields(t *testing.T) {
	f := setupCLI(t)
	snap := jsonMap(t, mustCLI(t, f.root, "status", "--json"))
	for _, key := range []string{
		"requirement_name", "root", "config", "dag", "bindings", "leases",
		"prd", "check", "status_counts", "constraints", "sources",
	} {
		if _, ok := snap[key]; !ok {
			t.Fatalf("status --json missing contract field %q: %v", key, snap)
		}
	}
	prdPayload, ok := snap["prd"].(map[string]interface{})
	if !ok {
		t.Fatalf("status prd payload is not an object: %v", snap["prd"])
	}
	for _, key := range []string{"coverage", "blocks", "ignored"} {
		if _, ok := prdPayload[key]; !ok {
			t.Fatalf("status prd payload missing %q: %v", key, prdPayload)
		}
	}
	if _, ok := snap["prompts"]; ok {
		t.Fatalf("status --json should not expose deleted IDE-panel prompts field: %v", snap["prompts"])
	}
	if _, ok := snap["human_actions"]; !ok {
		t.Fatalf("status --json missing human_actions field: %v", snap)
	}

	compact := jsonMap(t, mustCLI(t, f.root, "status", "--compact", "--json"))
	if _, ok := compact["dag"]; ok {
		t.Fatalf("compact status should stay compact, got dag field")
	}
	if _, ok := compact["human_actions"]; !ok {
		t.Fatalf("compact status missing human_actions field")
	}
}
