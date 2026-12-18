package astx

import (
	"testing"

	"reqboard/internal/gitx"
)

const goSrc = `package demo

import "fmt"

type Issue struct {
	ID string
}

type Repo interface {
	Get() string
}

func (o *Issue) Create() string {
	return fmt.Sprintf("%s", o.ID)
}

func Cancel() {
	println("cancel")
}

func init() {}

func init() {}

const (
	A = 1
	B = 2
)

var Global = 1
`

func TestParseGoSymbols(t *testing.T) {
	syms, err := ParseGo("demo.go", []byte(goSrc))
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]string{}
	for _, s := range syms {
		names[s.Name] = s.Kind
	}
	for name, kind := range map[string]string{
		"Issue": "type", "Repo": "type", "Issue.Create": "method", "Cancel": "func",
		"init": "func", "init#2": "func", "A": "const", "B": "const", "Global": "var",
	} {
		if names[name] != kind {
			t.Fatalf("symbol %s = %q, want %q (all=%v)", name, names[name], kind, names)
		}
	}
	sym, _ := FindSymbol(syms, "Create")
	if sym == nil || sym.Name != "Issue.Create" {
		t.Fatalf("method suffix lookup failed: %+v", sym)
	}
}

func TestProject(t *testing.T) {
	syms, err := ParseGo("demo.go", []byte(goSrc))
	if err != nil {
		t.Fatal(err)
	}
	// Change line 11 (inside Issue.Create) and line 15 (Cancel).
	hunks := []gitx.Hunk{
		{NewStart: 14, NewCount: 1, OldStart: 14, OldCount: 1, Lines: []string{"-\treturn \"old\"", "+\treturn \"new\""}},
		{NewStart: 18, NewCount: 2, OldStart: 18, OldCount: 1, Lines: []string{"-\tprintln(\"cancel\")", "+\tprintln(\"cancel-v2\")", "+\tprintln(\"extra\")"}},
	}
	hits := Project(syms, hunks)
	byName := map[string]Hit{}
	for _, h := range hits {
		byName[h.Symbol.Name] = h
	}
	if h, ok := byName["Issue.Create"]; !ok || h.Added != 1 || h.Deleted != 1 {
		t.Fatalf("Issue.Create hit = %+v (all=%+v)", h, hits)
	}
	if h, ok := byName["Cancel"]; !ok || h.Added != 2 || h.Deleted != 1 {
		t.Fatalf("Cancel hit = %+v", h)
	}
}

func TestProjectPackageLineFoldsIntoFirstSymbol(t *testing.T) {
	src := "package demo\n\nimport \"fmt\"\n\nfunc A() { fmt.Println(1) }\n"
	syms, _ := ParseGo("a.go", []byte(src))
	hunks := []gitx.Hunk{{NewStart: 1, NewCount: 5, Lines: []string{
		"+package demo", "+", "+import \"fmt\"", "+", "+func A() { fmt.Println(1) }",
	}}}
	hits := Project(syms, hunks)
	if len(hits) != 1 || hits[0].Symbol.Name != "A" {
		t.Fatalf("package lines should fold into first symbol, got %+v", hits)
	}
}

func TestParseThriftBlocks(t *testing.T) {
	src := "namespace go demo\n\nstruct Issue {\n  1: string id\n}\n\nservice Svc {\n  string Get(1: string id)\n}\n"
	syms := ParseBlocks("demo.thrift", []byte(src))
	if len(syms) != 2 || syms[0].Name != "Issue" || syms[1].Name != "Svc" {
		t.Fatalf("thrift symbols = %+v", syms)
	}
	if syms[0].End < 3 || syms[1].End < 7 {
		t.Fatalf("block ranges = %+v", syms)
	}
}

func TestSymbolsFallbackOnParseError(t *testing.T) {
	syms, err := Symbols("bad.go", []byte("package x\nfunc ("))
	if err == nil {
		t.Fatal("expected parse error")
	}
	if len(syms) != 1 || syms[0].Name != "(file)" {
		t.Fatalf("fallback = %+v", syms)
	}
}

func TestProjectDiffIgnoresImportBlankAndMyersBraceShift(t *testing.T) {
	oldSrc := `package demo

import "fmt"

type UntouchedType struct {
	ID string
}

func UntouchedA() int {
	return 1
}

func UntouchedB() int {
	return 2
}

const DeadConst = 42

func ChangedFunc() string {
	return fmt.Sprint(1)
}
`
	newSrc := `package demo

import (
	"fmt"
	"strings"
)

type UntouchedType struct {
	ID string
}

func UntouchedA() int {
	return 1
}

func NewNeighbor() int {
	return 3
}

func UntouchedB() int {
	return 2
}

func ChangedFunc() string {
	return strings.TrimSpace(fmt.Sprint(1))
}
`
	oldSyms, err := ParseGo("demo.go", []byte(oldSrc))
	if err != nil {
		t.Fatal(err)
	}
	newSyms, err := ParseGo("demo.go", []byte(newSrc))
	if err != nil {
		t.Fatal(err)
	}
	// Simulate:
	// 1) import block expansion (lines above UntouchedType)
	// 2) Myers brace-shift adding "}" at the end of UntouchedA + NewNeighbor
	// 3) deleting a blank line near UntouchedB + deleting DeadConst
	// 4) real edit inside ChangedFunc
	hunks := []gitx.Hunk{
		{OldStart: 3, OldCount: 1, NewStart: 3, NewCount: 4, Lines: []string{
			"-import \"fmt\"",
			"+import (",
			"+\t\"fmt\"",
			"+\t\"strings\"",
			"+)",
		}},
		{OldStart: 10, OldCount: 0, NewStart: 14, NewCount: 5, Lines: []string{
			"+}",
			"+",
			"+func NewNeighbor() int {",
			"+\treturn 3",
			"+}",
		}},
		{OldStart: 16, OldCount: 2, NewStart: 23, NewCount: 0, Lines: []string{
			"-",
			"-const DeadConst = 42",
		}},
		{OldStart: 20, OldCount: 1, NewStart: 25, NewCount: 1, Lines: []string{
			"-\treturn fmt.Sprint(1)",
			"+\treturn strings.TrimSpace(fmt.Sprint(1))",
		}},
	}

	hits := ProjectDiff([]byte(oldSrc), []byte(newSrc), oldSyms, newSyms, hunks)
	byName := map[string]Hit{}
	for _, h := range hits {
		byName[h.Symbol.Name] = h
	}
	for _, untouched := range []string{"UntouchedType", "UntouchedA", "UntouchedB"} {
		if h, bad := byName[untouched]; bad {
			t.Fatalf("untouched symbol %s misattributed: %+v", untouched, h)
		}
	}
	if h, ok := byName["NewNeighbor"]; !ok || h.ChangeKind != "added" {
		t.Fatalf("missing/wrong NewNeighbor hit: %+v (all=%+v)", h, hits)
	}
	if h, ok := byName["DeadConst"]; !ok || h.Deleted != 1 || h.ChangeKind != "deleted" {
		t.Fatalf("deleted const not attributed cleanly: %+v (all=%+v)", h, hits)
	}
	if h, ok := byName["ChangedFunc"]; !ok || h.Added != 1 || h.Deleted != 1 || h.ChangeKind != "modified" {
		t.Fatalf("ChangedFunc hit = %+v (all=%+v)", h, hits)
	}
}

func TestProjectDiffBlankOnlyReturnsNil(t *testing.T) {
	oldSrc := "package demo\n\nfunc A() {}\n\n\nfunc B() {}\n"
	newSrc := "package demo\n\nfunc A() {}\n\nfunc B() {}\n"
	oldSyms, _ := ParseGo("demo.go", []byte(oldSrc))
	newSyms, _ := ParseGo("demo.go", []byte(newSrc))
	hunks := []gitx.Hunk{{OldStart: 5, OldCount: 1, NewStart: 5, NewCount: 0, Lines: []string{"-"}}}
	if hits := ProjectDiff([]byte(oldSrc), []byte(newSrc), oldSyms, newSyms, hunks); len(hits) != 0 {
		t.Fatalf("blank-only diff should produce no hits, got %+v", hits)
	}
}
