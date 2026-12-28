package memory

import (
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"slices"
	"strings"
	"time"
)

type defect struct {
	kind        string
	start, end  int
	replacement string
}

// Change only one expression at a time in a disposable copy. Never inject
// SQL statements, extra writes, network operations or commands.
func probes(data []byte, call string) []defect {
	fs := token.NewFileSet()
	f, err := parser.ParseFile(fs, "target.go", data, 0)
	if err != nil {
		return nil
	}
	var body *ast.BlockStmt
	for _, decl := range f.Decls {
		if fn, ok := decl.(*ast.FuncDecl); ok && fn.Name.Name == call {
			if body != nil {
				return nil
			}
			body = fn.Body
		}
	}
	if body == nil {
		return nil
	}
	var count, loss, flip *defect
	pos := func(p token.Pos) int { return fs.PositionFor(p, false).Offset }
	ast.Inspect(body, func(node ast.Node) bool {
		switch x := node.(type) {
		case *ast.FuncLit:
			return false
		case *ast.IfStmt:
			if x.Init != nil && strings.Contains(string(data[pos(x.Init.Pos()):pos(x.Init.End())]), ".RowsAffected()") {
				ast.Inspect(x.Cond, func(v ast.Node) bool {
					if cmp, ok := v.(*ast.BinaryExpr); ok && cmp.Op == token.EQL {
						if lit, ok := cmp.Y.(*ast.BasicLit); ok && lit.Value == "0" {
							count = &defect{"duplicate-guard", pos(cmp.OpPos), pos(cmp.OpPos) + 2, "< "}
						}
					}
					return true
				})
			}
			if cmp, ok := x.Cond.(*ast.BinaryExpr); ok && cmp.Op == token.NEQ && len(x.Body.List) == 1 {
				id, ok := cmp.X.(*ast.Ident)
				nilID, isNil := cmp.Y.(*ast.Ident)
				if ok && isNil && nilID.Name == "nil" && id.Name == "err" {
					if r, ok := x.Body.List[0].(*ast.ReturnStmt); ok && len(r.Results) == 1 {
						if v, ok := r.Results[0].(*ast.Ident); ok && v.Name == id.Name {
							loss = &defect{"error-lost", pos(v.Pos()), pos(v.End()), "nil"}
						}
					}
				}
			}
		case *ast.ReturnStmt:
			if len(x.Results) == 1 {
				if id, ok := x.Results[0].(*ast.Ident); ok && (id.Name == "true" || id.Name == "false") {
					flip = &defect{"boolean-result", pos(id.Pos()), pos(id.End()), "!" + id.Name}
				}
				if cmp, ok := x.Results[0].(*ast.BinaryExpr); ok && (cmp.Op == token.EQL || cmp.Op == token.NEQ || cmp.Op == token.GTR || cmp.Op == token.LSS || cmp.Op == token.LEQ || cmp.Op == token.GEQ) {
					flip = &defect{"predicate", pos(cmp.Pos()), pos(cmp.End()), "!(" + string(data[pos(cmp.Pos()):pos(cmp.End())]) + ")"}
				}
			}
		}
		return true
	})
	var out []defect
	for _, d := range []*defect{count, loss, flip} {
		if d != nil {
			out = append(out, *d)
		}
		if len(out) == 2 {
			break
		}
	}
	return out
}

func probeTest(b testBundle, p testSuggestion, base runtimeResult) (string, string) {
	data := b.files[b.target]
	ds := probes(data, p.Call)
	if len(ds) == 0 {
		return "unverified", "unsupported mutation"
	}
	if slices.Contains(p.Matched, "幂等") && !slices.ContainsFunc(ds, func(d defect) bool { return d.kind == "duplicate-guard" }) {
		return "unverified", "no duplicate-guard probe"
	}
	var proof []string
	for _, d := range ds {
		copyBundle := b
		copyBundle.files = maps.Clone(b.files)
		copyBundle.files[b.target] = []byte(string(data[:d.start]) + d.replacement + string(data[d.end:]))
		r := runBundle(copyBundle, p.Test, 8*time.Second)
		cases := r.Failed
		if cases == "" {
			cases = p.Test
		}
		if r.State == "pass" && r.Cases == base.Cases {
			return "survived", d.kind + " undetected"
		}
		if r.State != "fail" || r.Cases != base.Cases || !r.asserted {
			return "unverified", d.kind + " inconclusive"
		}
		if d.kind == "duplicate-guard" && r.Failed != "" && !scenarios[1].has(strings.ToLower(r.Failed)) {
			return "unverified", "failure outside duplicate scenario"
		}
		proof = append(proof, d.kind+" detected by "+cases)
	}
	repeat := runBundle(b, p.Test, 8*time.Second)
	if repeat.State != "pass" || repeat.Cases != base.Cases {
		return "unstable", "control failed"
	}
	return "pass", strings.Join(proof, "; ")
}
