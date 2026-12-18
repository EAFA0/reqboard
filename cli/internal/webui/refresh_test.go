package webui_test

import (
	"errors"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"reqboard/internal/cmd"
	"reqboard/internal/webui"
)

// raceSnapshotBackend simulates a CLI write landing after the snapshot read but
// before the response is returned.
type raceSnapshotBackend struct {
	inner webui.Backend
	done  bool
}

func (b *raceSnapshotBackend) Snapshot(root string) (map[string]interface{}, error) {
	snap, err := b.inner.Snapshot(root)
	if err != nil || b.done {
		return snap, err
	}
	b.done = true
	prdPath := filepath.Join(root, ".reqboard", "prd.md")
	data, rerr := os.ReadFile(prdPath)
	if rerr == nil {
		_ = os.WriteFile(prdPath, append(data, []byte("\n- concurrent update\n")...), 0o644)
	}
	return snap, nil
}

func (b *raceSnapshotBackend) Action(root string, msg map[string]interface{}) (map[string]interface{}, error) {
	return b.inner.Action(root, msg)
}

func (b *raceSnapshotBackend) Diff(root, repo, file, symbol string, line, contextLines int) (map[string]interface{}, error) {
	return b.inner.Diff(root, repo, file, symbol, line, contextLines)
}

func TestSnapshotSamplesVersionBeforeRead(t *testing.T) {
	root := filepath.Join(t.TempDir(), "workspace")
	initWorkspace(t, root)
	srv := webui.NewServer(webui.Options{
		Backend:    &raceSnapshotBackend{inner: cmd.NewWebUIBackend()},
		SingleRoot: root,
	})

	rec, before := doJSON(t, srv, http.MethodGet, "/api/version", nil)
	if rec.Code != http.StatusOK || before["version"] == "" {
		t.Fatalf("GET version = %d %v", rec.Code, before)
	}

	rec, snap := doJSON(t, srv, http.MethodGet, "/api/snapshot", nil)
	if rec.Code != http.StatusOK || snap["ok"] != true {
		t.Fatalf("GET snapshot = %d %v", rec.Code, snap)
	}
	if snap["version"] != before["version"] {
		t.Fatalf("snapshot version = %v, want pre-read %v", snap["version"], before["version"])
	}

	rec, after := doJSON(t, srv, http.MethodGet, "/api/version", nil)
	if rec.Code != http.StatusOK || after["version"] == snap["version"] {
		t.Fatalf("concurrent write did not change version: %d %v", rec.Code, after)
	}
}

func TestActionResponseCarriesSnapshotVersion(t *testing.T) {
	root := filepath.Join(t.TempDir(), "workspace")
	initWorkspace(t, root)
	srv := webui.NewServer(webui.Options{Backend: cmd.NewWebUIBackend(), SingleRoot: root})

	rec, created := doJSON(t, srv, http.MethodPost, "/api/action", map[string]interface{}{
		"type": "node.create", "title": "versioned node", "scope": "mine",
	})
	if rec.Code != http.StatusOK || created["ok"] != true {
		t.Fatalf("node.create = %d %v", rec.Code, created)
	}
	if _, dup := created["version"]; dup {
		t.Fatalf("action response must carry version only inside snapshot: %v", created)
	}
	snap, _ := created["snapshot"].(map[string]interface{})
	if snap == nil || snap["version"] == "" {
		t.Fatalf("action snapshot missing version: %v", created)
	}
	rec, current := doJSON(t, srv, http.MethodGet, "/api/version", nil)
	if rec.Code != http.StatusOK || current["version"] != snap["version"] {
		t.Fatalf("current version = %d %v, want %v", rec.Code, current, snap["version"])
	}
}

type failingSnapshotBackend struct {
	actionCalls int
}

func (b *failingSnapshotBackend) Snapshot(root string) (map[string]interface{}, error) {
	return nil, errors.New("snapshot unavailable")
}

func (b *failingSnapshotBackend) Action(root string, msg map[string]interface{}) (map[string]interface{}, error) {
	b.actionCalls++
	return map[string]interface{}{"toast": "saved"}, nil
}

func (b *failingSnapshotBackend) Diff(root, repo, file, symbol string, line, contextLines int) (map[string]interface{}, error) {
	return nil, errors.New("diff unavailable")
}

func TestActionSucceedsWhenPostMutationSnapshotFails(t *testing.T) {
	root := filepath.Join(t.TempDir(), "workspace")
	initWorkspace(t, root)
	backend := &failingSnapshotBackend{}
	srv := webui.NewServer(webui.Options{Backend: backend, SingleRoot: root})

	rec, body := doJSON(t, srv, http.MethodPost, "/api/action", map[string]interface{}{
		"type": "node.create", "title": "kept node", "scope": "mine",
	})
	if rec.Code != http.StatusOK || body["ok"] != true {
		t.Fatalf("action with snapshot failure = %d %v", rec.Code, body)
	}
	if body["type"] != "node.create" || body["toast"] != "saved" {
		t.Fatalf("action response lost success metadata: %v", body)
	}
	if _, hasSnap := body["snapshot"]; hasSnap {
		t.Fatalf("unexpected snapshot on failure: %v", body)
	}
	detail, _ := body["snapshot_error"].(string)
	if !strings.Contains(detail, "snapshot unavailable") || backend.actionCalls != 1 {
		t.Fatalf("snapshot_error = %q, action calls = %d", detail, backend.actionCalls)
	}
}

func TestBoardCoreRefreshIsolation(t *testing.T) {
	nodePath, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not available for isolated board-core behavior test")
	}
	out, err := exec.Command(nodePath, filepath.Join("testdata", "refresh_harness.js"), filepath.Join("assets", "board-core.js")).CombinedOutput()
	if err != nil {
		t.Fatalf("isolated board-core refresh harness failed: %v\n%s", err, out)
	}
}
