package store

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"reqboard/internal/model"
)

func TestInitAndLoad(t *testing.T) {
	root := t.TempDir()
	s, err := Init(root, "req", []model.Repo{{Name: "api", Path: "api", BaseRef: "master"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"config.json", "prd.md", "dag.json", "bindings.json", "events.jsonl"} {
		if _, err := os.Stat(filepath.Join(root, DirName, f)); err != nil {
			t.Fatalf("%s missing: %v", f, err)
		}
	}
	cfg, err := s.LoadConfig()
	if err != nil || cfg.RequirementName != "req" || len(cfg.IgnoreGlobs) == 0 {
		t.Fatalf("config = %+v err=%v", cfg, err)
	}
	if _, err := Init(root, "req", nil); err == nil {
		t.Fatal("second init should fail")
	}
	_ = os.MkdirAll(filepath.Join(root, "api", "deep"), 0o755)
	found, err := Find(filepath.Join(root, "api", "deep"))
	if err != nil || found != root {
		t.Fatalf("Find = %s, %v", found, err)
	}
}

func TestAtomicWriteAndEvents(t *testing.T) {
	root := t.TempDir()
	s, err := Init(root, "req", nil)
	if err != nil {
		t.Fatal(err)
	}
	d := model.NewDAG("req")
	d.Revision = 7
	if err := s.SaveDAG(d); err != nil {
		t.Fatal(err)
	}
	got, err := s.LoadDAG()
	if err != nil || got.Revision != 7 {
		t.Fatalf("dag = %+v err=%v", got, err)
	}
	// No temp files left behind (runtime dotfiles .lock / .gitignore / .undo are expected).
	entries, _ := os.ReadDir(s.Dir())
	for _, e := range entries {
		name := e.Name()
		if filepath.Ext(name) == ".tmp" {
			t.Fatalf("temp file leaked: %s", name)
		}
		if len(name) > 0 && name[0] == '.' && name != ".lock" && name != ".gitignore" && name != ".undo" {
			t.Fatalf("temp file leaked: %s", name)
		}
	}
	for i := 0; i < 5; i++ {
		if err := s.AppendEvent(Event{Actor: "agent", Action: "test", Detail: fmt.Sprintf("e%d", i)}); err != nil {
			t.Fatal(err)
		}
	}
	evs, err := s.Events(3)
	if err != nil || len(evs) != 3 || evs[2].Detail != "e4" {
		t.Fatalf("events = %+v err=%v", evs, err)
	}
}

func TestWithLockSerializesWriters(t *testing.T) {
	root := t.TempDir()
	if _, err := Init(root, "req", nil); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	errs := make(chan error, 20)
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s, err := Open(root)
			if err != nil {
				errs <- err
				return
			}
			err = s.WithLock(func() error {
				d, err := s.LoadDAG()
				if err != nil {
					return err
				}
				d.Revision++
				return s.SaveDAG(d)
			})
			if err != nil {
				errs <- err
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	s, _ := Open(root)
	d, _ := s.LoadDAG()
	if d.Revision != 21 { // initial 1 + 20 increments
		t.Fatalf("revision = %d, want 21 (flock failed)", d.Revision)
	}
}

func TestSavePRDAndDAGShareOneUndoStep(t *testing.T) {
	root := t.TempDir()
	s, err := Init(root, "req", nil)
	if err != nil {
		t.Fatal(err)
	}
	const oldPRD = "# 工单需求\n\n- 旧条款。\n"
	const newPRD = "# 工单需求\n\n- 新条款。\n"
	if err := s.SavePRD([]byte(oldPRD)); err != nil {
		t.Fatal(err)
	}
	d, err := s.LoadDAG()
	if err != nil {
		t.Fatal(err)
	}
	d.Revision = 10
	if err := s.SaveDAG(d); err != nil {
		t.Fatal(err)
	}

	// A fresh logical write: prd.md + dag.json must collapse into one snapshot.
	s.ResetSnapshotTxn()
	if err := s.SavePRD([]byte(newPRD)); err != nil {
		t.Fatal(err)
	}
	d, err = s.LoadDAG()
	if err != nil {
		t.Fatal(err)
	}
	d.Revision = 11
	if err := s.SaveDAG(d); err != nil {
		t.Fatal(err)
	}

	if _, _, _, err := s.Undo(); err != nil {
		t.Fatal(err)
	}
	prd, err := s.ReadFile("prd.md")
	if err != nil || string(prd) != oldPRD {
		t.Fatalf("undo prd.md = %q err=%v, want %q", string(prd), err, oldPRD)
	}
	d, err = s.LoadDAG()
	if err != nil || d.Revision != 10 {
		t.Fatalf("undo dag revision = %+v err=%v, want 10", d, err)
	}

	if _, _, _, err := s.Redo(); err != nil {
		t.Fatal(err)
	}
	prd, err = s.ReadFile("prd.md")
	if err != nil || string(prd) != newPRD {
		t.Fatalf("redo prd.md = %q err=%v, want %q", string(prd), err, newPRD)
	}
	d, err = s.LoadDAG()
	if err != nil || d.Revision != 11 {
		t.Fatalf("redo dag revision = %+v err=%v, want 11", d, err)
	}
}

func TestUndoLegacySnapshotWithoutPRDKeyKeepsExistingPRD(t *testing.T) {
	root := t.TempDir()
	s, err := Init(root, "req", nil)
	if err != nil {
		t.Fatal(err)
	}
	const currentPRD = "# 现有 PRD\n\n- 不应被老快照删除。\n"
	if err := s.SavePRD([]byte(currentPRD)); err != nil {
		t.Fatal(err)
	}

	// Build a legacy snapshot whose Files map has no "prd.md" key, then make it
	// the newest undo entry. Restoring it must leave the current prd.md intact.
	str := func(name string) *string {
		raw, err := s.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		body := string(raw)
		return &body
	}
	legacy := &Snapshot{
		ID:    "99999999999999999999-999999",
		TS:    "2026-01-01T00:00:00Z",
		Label: "legacy",
		Files: map[string]*string{
			"dag.json":      str("dag.json"),
			"bindings.json": str("bindings.json"),
			"config.json":   str("config.json"),
		},
	}
	if err := s.pushSnapshot(s.undoStackDir(), legacy); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := s.Undo(); err != nil {
		t.Fatal(err)
	}
	prd, err := s.ReadFile("prd.md")
	if err != nil || string(prd) != currentPRD {
		t.Fatalf("legacy undo prd.md = %q err=%v, want %q (must not delete)", string(prd), err, currentPRD)
	}
}
