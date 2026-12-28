package memory

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"maps"
	"path"
	"sort"
	"strconv"
	"strings"
	"time"
)

type pathPoint struct {
	branchPoint
	kind   string
	offset int
	want   bool
}

func logicPoints(src []byte) []pathPoint {
	fs := token.NewFileSet()
	f, err := parser.ParseFile(fs, "impl.go", src, parser.SkipObjectResolution)
	if err != nil {
		return nil
	}
	var out []pathPoint
	for _, d := range f.Decls {
		fn, ok := d.(*ast.FuncDecl)
		if !ok || fn.Body == nil || fn.Name.Name == "init" || fn.Name.Name == "main" {
			continue
		}
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			var expr ast.Expr
			switch x := n.(type) {
			case *ast.FuncLit:
				return false
			case *ast.IfStmt:
				expr = x.Cond
			case *ast.ReturnStmt:
				if len(x.Results) == 1 {
					expr = x.Results[0]
				}
			}
			if expr == nil {
				return true
			}
			var leaves []ast.Expr
			var split func(ast.Expr)
			split = func(x ast.Expr) {
				switch z := x.(type) {
				case *ast.ParenExpr:
					split(z.X)
					return
				case *ast.BinaryExpr:
					if z.Op == token.LAND || z.Op == token.LOR {
						split(z.X)
						split(z.Y)
						return
					}
				case *ast.UnaryExpr:
					if z.Op == token.NOT {
						split(z.X)
						return
					}
				}
				leaves = append(leaves, x)
			}
			split(expr)
			if len(leaves) < 2 || len(leaves) > 12 || len(out)+2*len(leaves) > 64 {
				return true
			}
			var normalized bytes.Buffer
			if fn.Recv != nil {
				_ = format.Node(&normalized, fs, fn.Recv.List[0].Type)
			}
			_ = format.Node(&normalized, fs, expr)
			for i, x := range leaves {
				pos := fs.PositionFor(x.Pos(), false)
				end := fs.PositionFor(x.End(), false).Offset
				for _, want := range []bool{true, false} {
					key := branchHash([]byte(fmt.Sprintf("%s/%s/%d/%t", fn.Name.Name, normalized.String(), i, want)))
					op := " && false"
					if !want {
						op = " || true"
					}
					out = append(out, pathPoint{branchPoint{key, fn.Name.Name, "((" + string(src[pos.Offset:end]) + ")" + op + ")", pos.Line, pos.Column, pos.Offset, end}, "condition", pos.Offset, want})
				}
			}
			return true
		})
	}
	return out
}

func allPoints(src []byte) ([]pathPoint, string) {
	returns, pkg := branchPoints(src)
	if pkg == "" {
		return nil, ""
	}
	out := logicPoints(src)
	lines := []int{0}
	for i, v := range src {
		if v == '\n' {
			lines = append(lines, i+1)
		}
	}
	for _, p := range returns {
		if p.line > 0 && p.line <= len(lines) {
			out = append(out, pathPoint{p, "return", lines[p.line-1] + p.col - 1, true})
		}
	}
	return out, pkg
}

type traceEdit struct {
	at   int
	text string
}

func insertTrace(src []byte, edits []traceEdit) []byte {
	sort.SliceStable(edits, func(i, j int) bool { return edits[i].at < edits[j].at })
	var b bytes.Buffer
	last := 0
	for _, v := range edits {
		b.Write(src[last:v.at])
		b.WriteString(v.text)
		last = v.at
	}
	b.Write(src[last:])
	return b.Bytes()
}

// Only bracket synchronous calls with a literal service method and a
// net/rpc import. A namespace match alone is never execution evidence.
func rpcEdits(src []byte, tag string) []traceEdit {
	fs := token.NewFileSet()
	f, err := parser.ParseFile(fs, "caller.go", src, parser.SkipObjectResolution)
	if err != nil {
		return nil
	}
	imported := false
	for _, imp := range f.Imports {
		if imp.Path.Value == `"net/rpc"` {
			imported = true
		}
	}
	if !imported {
		return nil
	}
	var edits []traceEdit
	ast.Inspect(f, func(n ast.Node) bool {
		c, ok := n.(*ast.CallExpr)
		if !ok || len(c.Args) != 3 {
			return true
		}
		sel, ok := c.Fun.(*ast.SelectorExpr)
		if !ok || sel.Sel.Name != "Call" {
			return true
		}
		lit, ok := c.Args[0].(*ast.BasicLit)
		if !ok {
			return true
		}
		method, err := strconv.Unquote(lit.Value)
		if err != nil || !rpcName.MatchString(method) {
			return true
		}
		a, z := fs.PositionFor(c.Pos(), false).Offset, fs.PositionFor(c.End(), false).Offset
		edits = append(edits, traceEdit{a, fmt.Sprintf(`func()error{println("%s begin %s");defer println("%s end %s");return `, tag, method, tag, method)}, traceEdit{z, "}()"})
		return false
	})
	return edits
}

var rpcName = rx(`^[A-Za-z][A-Za-z0-9_]{0,63}\.[A-Za-z][A-Za-z0-9_]{0,63}$`)

type pathScope struct {
	file, relative string
	point          pathPoint
	hits           int
	method         string
}
type traceResult struct {
	pass, ran bool
	rpc       string
	ambiguous bool
	cases     string
	values    map[string]bool
	remote    map[string]bool
}

func decodeTrace(raw []byte, tag string) traceResult {
	r := traceResult{values: map[string]bool{}, remote: map[string]bool{}}
	open := ""
	ambiguous := false
	for _, line := range bytes.Split(raw, []byte("\n")) {
		if len(line) == 0 {
			continue
		}
		var event struct{ Action, Test, Output string }
		if json.Unmarshal(line, &event) != nil {
			return traceResult{}
		}
		if event.Test == "" && event.Action == "pass" {
			r.pass = true
		}
		if event.Test != "" && event.Action == "run" {
			r.ran = true
		}
		if event.Action != "output" || !strings.HasPrefix(event.Output, tag+" ") {
			continue
		}
		f := strings.Fields(event.Output)
		if len(f) != 3 {
			continue
		}
		switch f[1] {
		case "begin":
			if open != "" || r.rpc != "" && r.rpc != f[2] {
				ambiguous = true
			}
			open = f[2]
			r.rpc = open
		case "end":
			if open != f[2] {
				ambiguous = true
			}
			open = ""
		default:
			key := f[1] + ":" + f[2]
			r.values[key] = true
			if open != "" {
				r.remote[key] = true
			}
		}
	}
	if ambiguous || open != "" {
		r.ambiguous = true
		r.rpc = ""
		r.remote = nil
	}
	return r
}

func measurePaths(b testBundle, scopes []pathScope, name string, timeout time.Duration) traceResult {
	var nonce [10]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return traceResult{}
	}
	tag := fmt.Sprintf("h89%x", nonce)
	execBundle := b
	execBundle.files = maps.Clone(b.files)
	edits := map[string][]traceEdit{}
	inserted := map[string]bool{}
	for _, s := range scopes {
		p := s.point

		key := s.relative
		id := fmt.Sprintf("%s@%d", key, p.offset)
		if inserted[id] {
			continue
		}
		inserted[id] = true
		if p.kind == "return" {
			edits[key] = append(edits[key], traceEdit{p.offset, fmt.Sprintf(`println("%s %s true");`, tag, id)})
		} else {
			edits[key] = append(edits[key], traceEdit{p.start, fmt.Sprintf(`func(v bool)bool{println("%s %s",v);return v}(`, tag, id)}, traceEdit{p.end, ")"})
		}
	}
	for file, data := range b.files {
		if path.Dir(file) == b.pkg && strings.HasSuffix(file, ".go") && !strings.HasSuffix(file, "_test.go") {
			edits[file] = append(edits[file], rpcEdits(data, tag)...)
		}
		if len(edits[file]) > 0 {
			execBundle.files[file] = insertTrace(data, edits[file])
		}
	}
	var raw []byte
	result := runGoTrace(execBundle, name, timeout, nil, &raw)
	if result.State != "pass" {
		return traceResult{}
	}
	r := decodeTrace(raw, tag)
	r.cases = result.Cases
	return r
}
func (s pathScope) token() string {
	return fmt.Sprintf("%s@%d:%t", s.relative, s.point.offset, s.point.want)
}
