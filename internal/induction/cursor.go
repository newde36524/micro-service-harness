package induction

import (
	"go/ast"
	"go/token"
	"strings"
)

// cursorDecision proves only a single pure predicate on two digest strings.
// Arbitrary calls, extra statements or multiple targets are not evidence.
func cursorDecision(file *ast.File) string {
	var target *ast.FuncDecl
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok {
			continue
		}
		name := strings.ToLower(fn.Name.Name)
		if !strings.Contains(name, "cursor") && !strings.Contains(name, "pagetoken") {
			continue
		}
		if target != nil {
			return ""
		}
		target = fn
	}
	f := target
	if f == nil || f.Recv != nil || f.Type.TypeParams != nil || f.Body == nil || len(f.Body.List) != 1 || f.Type.Results == nil || len(f.Type.Results.List) != 1 {
		return ""
	}
	name := strings.ToLower(f.Name.Name)
	switch name {
	case "validcursor", "validatecursor", "isvalidcursor", "cursorvalid", "cursormatches", "matchcursor", "acceptcursor", "validpagetoken", "validatepagetoken", "pagetokenmatches", "matchpagetoken", "isvalidpagetoken":
	default:
		return ""
	}
	ident := func(e ast.Expr) string {
		if v, ok := ast.Unparen(e).(*ast.Ident); ok {
			return v.Name
		}
		return ""
	}
	res := f.Type.Results.List[0]
	if ident(res.Type) != "bool" || len(res.Names) > 0 {
		return ""
	}
	var args []string
	for _, p := range f.Type.Params.List {
		if ident(p.Type) != "string" {
			return ""
		}
		for _, id := range p.Names {
			n := strings.ToLower(id.Name)
			if !strings.Contains(n, "digest") && !strings.Contains(n, "hash") {
				return ""
			}
			args = append(args, id.Name)
		}
	}
	if len(args) != 2 || args[0] == args[1] {
		return ""
	}
	ret, ok := f.Body.List[0].(*ast.ReturnStmt)
	if !ok || len(ret.Results) != 1 {
		return ""
	}
	val := ast.Unparen(ret.Results[0])
	if ident(val) == "true" {
		return "unconditional"
	}
	// Additional non-empty checks are allowed, but never replace equality.
	nonempty := func(x ast.Expr) bool {
		b, ok := ast.Unparen(x).(*ast.BinaryExpr)
		if !ok || b.Op != token.NEQ {
			return false
		}
		lit, ok := ast.Unparen(b.Y).(*ast.BasicLit)
		return ok && lit.Kind == token.STRING && lit.Value == "\"\"" && (ident(b.X) == args[0] || ident(b.X) == args[1])
	}
	for {
		b, ok := val.(*ast.BinaryExpr)
		if !ok || b.Op != token.LAND {
			break
		}
		if nonempty(b.X) {
			val = ast.Unparen(b.Y)
		} else if nonempty(b.Y) {
			val = ast.Unparen(b.X)
		} else {
			return ""
		}
	}
	if expr, ok := val.(*ast.BinaryExpr); ok {
		x, y := ident(expr.X), ident(expr.Y)
		if (x == args[0] && y == args[1]) || (x == args[1] && y == args[0]) {
			if expr.Op == token.EQL {
				return "equal"
			}
			if expr.Op == token.NEQ {
				return "inverted"
			}
		}
	}
	return ""
}
