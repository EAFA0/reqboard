// Package astx projects git diff line ranges onto top-level Go symbols (and
// coarse blocks for thrift/proto) without any external parser.
package astx

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"reqboard/internal/gitx"
)

// Symbol is a top-level declaration range. DocStart records the first line of
// an attached Go doc comment (when present) so doc-only edits attribute to the
// symbol while Start still points at the declaration line for editor jumps.
type Symbol struct {
	Name     string `json:"name"`
	Kind     string `json:"kind"` // func | method | type | const | var | block | file
	DocStart int    `json:"doc_start,omitempty"`
	Start    int    `json:"start"`
	End      int    `json:"end"`
}

// RangeStart returns the earliest line owned by the symbol, including an
// attached Go doc comment when present.
func (s Symbol) RangeStart() int {
	if s.DocStart > 0 && s.DocStart < s.Start {
		return s.DocStart
	}
	return s.Start
}

// Hit is a symbol with the portion of diff attributed to it.
type Hit struct {
	Symbol     Symbol   `json:"symbol"`
	ChangeKind string   `json:"change_kind,omitempty"` // added | modified | deleted
	Added      int      `json:"added"`
	Deleted    int      `json:"deleted"`
	AddedLines []string `json:"added_lines,omitempty"`
}

// FileSymbol is the fallback symbol for files we cannot parse.
func FileSymbol(lines int) Symbol {
	if lines < 1 {
		lines = 1
	}
	return Symbol{Name: "(file)", Kind: "file", Start: 1, End: lines}
}

// ParseGo extracts top-level declarations from Go source.
func ParseGo(path string, src []byte) ([]Symbol, error) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, path, src, parser.ParseComments|parser.SkipObjectResolution)
	if err != nil {
		return nil, err
	}
	var out []Symbol
	seen := map[string]int{}
	add := func(name, kind string, docStart, start, end int) {
		if name == "" {
			return
		}
		seen[name]++
		if seen[name] > 1 {
			name = fmt.Sprintf("%s#%d", name, seen[name])
		}
		if docStart >= start {
			docStart = 0
		}
		out = append(out, Symbol{Name: name, Kind: kind, DocStart: docStart, Start: start, End: end})
	}
	docLine := func(cg *ast.CommentGroup) int {
		if cg == nil {
			return 0
		}
		return fset.Position(cg.Pos()).Line
	}
	for _, decl := range f.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			name := d.Name.Name
			kind := "func"
			if d.Recv != nil && len(d.Recv.List) > 0 {
				kind = "method"
				name = receiverName(d.Recv.List[0].Type) + "." + name
			}
			add(name, kind, docLine(d.Doc), fset.Position(d.Pos()).Line, fset.Position(d.End()).Line)
		case *ast.GenDecl:
			declDoc := 0
			if len(d.Specs) == 1 {
				declDoc = docLine(d.Doc)
			}
			switch d.Tok {
			case token.TYPE:
				for _, spec := range d.Specs {
					ts, ok := spec.(*ast.TypeSpec)
					if !ok {
						continue
					}
					ds := docLine(ts.Doc)
					if ds == 0 {
						ds = declDoc
					}
					add(ts.Name.Name, "type", ds, fset.Position(ts.Pos()).Line, fset.Position(ts.End()).Line)
				}
			case token.CONST, token.VAR:
				kind := "const"
				if d.Tok == token.VAR {
					kind = "var"
				}
				for _, spec := range d.Specs {
					vs, ok := spec.(*ast.ValueSpec)
					if !ok {
						continue
					}
					start := fset.Position(vs.Pos()).Line
					end := fset.Position(vs.End()).Line
					if len(vs.Names) == 0 {
						continue
					}
					ds := docLine(vs.Doc)
					if ds == 0 {
						ds = declDoc
					}
					for _, n := range vs.Names {
						add(n.Name, kind, ds, start, end)
					}
				}
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Start < out[j].Start })
	return out, nil
}

func receiverName(expr ast.Expr) string {
	switch t := expr.(type) {
	case *ast.StarExpr:
		return receiverName(t.X)
	case *ast.Ident:
		return t.Name
	case *ast.IndexExpr:
		return receiverName(t.X)
	case *ast.IndexListExpr:
		return receiverName(t.X)
	}
	return "?"
}

var thriftDeclRe = regexp.MustCompile(`^\s*(struct|service|enum|union|exception|typedef)\s+([A-Za-z_][A-Za-z0-9_]*)`)
var protoDeclRe = regexp.MustCompile(`^\s*(message|service|enum)\s+([A-Za-z_][A-Za-z0-9_]*)`)

// ParseBlocks extracts coarse blocks from thrift/proto files.
func ParseBlocks(path string, src []byte) []Symbol {
	ext := strings.ToLower(filepath.Ext(path))
	var re *regexp.Regexp
	switch ext {
	case ".thrift":
		re = thriftDeclRe
	case ".proto":
		re = protoDeclRe
	default:
		return []Symbol{FileSymbol(countLines(src))}
	}
	lines := strings.Split(string(src), "\n")
	var out []Symbol
	for i, line := range lines {
		m := re.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		start := i + 1
		end := braceEnd(lines, i)
		if end < start {
			end = start
		}
		out = append(out, Symbol{Name: m[2], Kind: m[1], Start: start, End: end})
	}
	if len(out) == 0 {
		return []Symbol{FileSymbol(len(lines))}
	}
	return out
}

func braceEnd(lines []string, startIdx int) int {
	depth := 0
	seen := false
	for i := startIdx; i < len(lines); i++ {
		for _, r := range lines[i] {
			switch r {
			case '{':
				depth++
				seen = true
			case '}':
				depth--
				if seen && depth <= 0 {
					return i + 1
				}
			}
		}
		if seen && depth == 0 {
			return i + 1
		}
	}
	return len(lines)
}

func countLines(src []byte) int {
	if len(src) == 0 {
		return 0
	}
	n := strings.Count(string(src), "\n")
	if src[len(src)-1] != '\n' {
		n++
	}
	return n
}

// Symbols parses a file by extension, falling back to a file-level symbol.
func Symbols(path string, src []byte) ([]Symbol, error) {
	if strings.EqualFold(filepath.Ext(path), ".go") {
		syms, err := ParseGo(path, src)
		if err != nil {
			return []Symbol{FileSymbol(countLines(src))}, err
		}
		if len(syms) == 0 {
			return []Symbol{FileSymbol(countLines(src))}, nil
		}
		return syms, nil
	}
	return ParseBlocks(path, src), nil
}

// SymbolAt returns the symbol containing a 1-based line (including attached Go
// doc comments when present).
func SymbolAt(syms []Symbol, line int) *Symbol {
	for i := range syms {
		if line >= syms[i].RangeStart() && line <= syms[i].End {
			return &syms[i]
		}
	}
	return nil
}

// FindSymbol resolves an exact symbol name, then a unique method suffix
// (`Foo` -> `Type.Foo`). It returns the symbol and the available names.
func FindSymbol(syms []Symbol, name string) (*Symbol, []string) {
	names := make([]string, 0, len(syms))
	for i := range syms {
		names = append(names, syms[i].Name)
		if syms[i].Name == name {
			return &syms[i], names
		}
	}
	var suffix []*Symbol
	for i := range syms {
		if strings.HasSuffix(syms[i].Name, "."+name) {
			suffix = append(suffix, &syms[i])
		}
	}
	if len(suffix) == 1 {
		return suffix[0], names
	}
	return nil, names
}

// symbolBody returns the 1-based inclusive line slice [RangeStart, end] of src.
func symbolBody(src []byte, sym Symbol) (string, bool) {
	start := sym.RangeStart()
	if len(src) == 0 || start < 1 || sym.End < start {
		return "", false
	}
	lines := strings.Split(strings.ReplaceAll(string(src), "\r\n", "\n"), "\n")
	if start > len(lines) {
		return "", false
	}
	end := sym.End
	if end > len(lines) {
		end = len(lines)
	}
	return strings.Join(lines[start-1:end], "\n"), true
}

// Project maps diff hunks onto symbols, distributing +/- counts.
func Project(syms []Symbol, hunks []gitx.Hunk) []Hit {
	return ProjectDiff(nil, nil, nil, syms, hunks)
}

// ProjectDiff maps diff hunks onto top-level symbols using both base (old) and
// working-tree (new) ASTs when available:
//   - Blank lines outside any symbol are ignored rather than blaming neighbors.
//   - Top-level package/import edits never drag untouched neighboring symbols
//     into the hit list; they fold into modified symbols (or fall back to
//     `(file)` when no symbol in the file changed).
//   - Deletions resolve against oldSyms (falling back to newSyms by newLine
//     only in single-sided mode) so line shifts never misattribute deletions to
//     unrelated symbols, and deleted symbols keep their original name.
//   - Symbols whose full source slice is byte-identical between oldSrc and
//     newSrc are pruned (eliminating Myers brace-shift false positives).
func ProjectDiff(oldSrc, newSrc []byte, oldSyms, newSyms []Symbol, hunks []gitx.Hunk) []Hit {
	if len(oldSyms) == 0 && len(newSyms) == 0 {
		return nil
	}
	newByName := map[string]Symbol{}
	for _, s := range newSyms {
		newByName[s.Name] = s
	}
	oldByName := map[string]Symbol{}
	for _, s := range oldSyms {
		oldByName[s.Name] = s
	}
	maxLine := 0
	for _, s := range newSyms {
		if s.End > maxLine {
			maxLine = s.End
		}
	}
	for _, s := range oldSyms {
		if s.End > maxLine {
			maxLine = s.End
		}
	}

	agg := map[string]*Hit{}
	ensure := func(s Symbol) *Hit {
		if h, ok := agg[s.Name]; ok {
			return h
		}
		h := &Hit{Symbol: s}
		agg[s.Name] = h
		return h
	}

	nonSymAdded := 0
	nonSymDeleted := 0
	nonSymNonBlankAdded := 0
	nonSymNonBlankDeleted := 0
	var nonSymAddedLines []string

	for _, h := range hunks {
		newLine := h.NewStart
		oldLine := h.OldStart
		for _, line := range h.Lines {
			switch {
			case strings.HasPrefix(line, "+"):
				text := strings.TrimPrefix(line, "+")
				isBlank := strings.TrimSpace(text) == ""
				if s := SymbolAt(newSyms, newLine); s != nil {
					hh := ensure(*s)
					hh.Added++
					if len(hh.AddedLines) < 200 {
						hh.AddedLines = append(hh.AddedLines, text)
					}
				} else {
					nonSymAdded++
					if !isBlank {
						nonSymNonBlankAdded++
					}
					if len(nonSymAddedLines) < 200 {
						nonSymAddedLines = append(nonSymAddedLines, text)
					}
				}
				newLine++
			case strings.HasPrefix(line, "-"):
				text := strings.TrimPrefix(line, "-")
				isBlank := strings.TrimSpace(text) == ""
				var target *Symbol
				if len(oldSyms) > 0 {
					if osym := SymbolAt(oldSyms, oldLine); osym != nil {
						if nsym, ok := newByName[osym.Name]; ok {
							cp := nsym
							target = &cp
						} else {
							cp := *osym
							target = &cp
						}
					}
				} else if s := SymbolAt(newSyms, newLine); s != nil {
					target = s
				} else if !isBlank && newLine > 1 {
					// Single-sided deletion right at the closing line of a symbol.
					if s := SymbolAt(newSyms, newLine-1); s != nil && s.End == newLine-1 {
						target = s
					}
				}
				if target != nil {
					ensure(*target).Deleted++
				} else {
					nonSymDeleted++
					if !isBlank {
						nonSymNonBlankDeleted++
					}
				}
				oldLine++
			default:
				newLine++
				oldLine++
			}
		}
	}

	// Prune unchanged symbols whose source slice is byte-identical between
	// base and working tree (e.g. git diff Myers brace-shift onto an adjacent
	// untouched function).
	if len(oldSrc) > 0 && len(newSrc) > 0 {
		for name := range agg {
			osym, okOld := oldByName[name]
			nsym, okNew := newByName[name]
			if !okOld || !okNew {
				continue
			}
			ob, ok1 := symbolBody(oldSrc, osym)
			nb, ok2 := symbolBody(newSrc, nsym)
			if ok1 && ok2 && ob == nb {
				delete(agg, name)
			}
		}
	}

	out := make([]Hit, 0, len(agg))
	for _, h := range agg {
		_, okOld := oldByName[h.Symbol.Name]
		_, okNew := newByName[h.Symbol.Name]
		switch {
		case len(oldSyms) == 0:
			if h.Deleted > 0 && h.Added == 0 {
				h.ChangeKind = "deleted"
			} else if h.Deleted == 0 && h.Added > 0 {
				h.ChangeKind = "added"
			} else {
				h.ChangeKind = "modified"
			}
		case !okOld && okNew:
			h.ChangeKind = "added"
		case okOld && !okNew:
			h.ChangeKind = "deleted"
		default:
			h.ChangeKind = "modified"
		}
		out = append(out, *h)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Symbol.Start != out[j].Symbol.Start {
			return out[i].Symbol.Start < out[j].Symbol.Start
		}
		return out[i].Symbol.Name < out[j].Symbol.Name
	})

	if len(out) > 0 {
		// For brand-new files (no base symbols), fold package/import lines into
		// the first real symbol so line stats match total added lines without
		// emitting a separate `(file)` orphan.
		if len(oldSyms) == 0 && nonSymAdded > 0 {
			out[0].Added += nonSymAdded
			for _, l := range nonSymAddedLines {
				if len(out[0].AddedLines) >= 200 {
					break
				}
				out[0].AddedLines = append(out[0].AddedLines, l)
			}
		}
		return out
	}

	// No symbol changed: emit a file-level hit only when there are non-blank
	// top-level changes (e.g. imports-only or package-comment edits).
	if nonSymNonBlankAdded > 0 || nonSymNonBlankDeleted > 0 {
		ck := "modified"
		if len(oldSyms) == 0 && nonSymDeleted == 0 {
			ck = "added"
		} else if len(newSyms) == 0 && nonSymAdded == 0 {
			ck = "deleted"
		}
		return []Hit{{
			Symbol:     FileSymbol(maxLine),
			ChangeKind: ck,
			Added:      nonSymAdded,
			Deleted:    nonSymDeleted,
			AddedLines: nonSymAddedLines,
		}}
	}
	return nil
}
