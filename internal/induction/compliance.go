package induction

import (
	"crypto/sha256"
	"fmt"
	"go/ast"
	"go/token"
	"reflect"
	"strconv"
)

func named(x ast.Expr, name string) bool { id, ok := x.(*ast.Ident); return ok && id.Name == name }
func called(x ast.Expr, name string) bool {
	c, ok := x.(*ast.CallExpr)
	return ok && named(c.Fun, name) && len(c.Args) == 0
}
func notify(s ast.Stmt) bool { x, ok := s.(*ast.ExprStmt); return ok && called(x.X, "notify") }
func returned(s ast.Stmt, name string) bool {
	x, ok := s.(*ast.ReturnStmt)
	return ok && len(x.Results) == 1 && named(x.Results[0], name)
}
func singleError(list *ast.FieldList) bool {
	return list != nil && len(list.List) == 1 && len(list.List[0].Names) == 0 && named(list.List[0].Type, "error")
}

func callbacks(fn *ast.FuncDecl) bool {
	if fn.Body == nil || fn.Type.TypeParams != nil || fn.Recv != nil || !singleError(fn.Type.Results) || len(fn.Type.Params.List) != 2 {
		return false
	}
	for i, name := range []string{"commit", "notify"} {
		f := fn.Type.Params.List[i]
		if len(f.Names) != 1 || f.Names[0].Name != name {
			return false
		}
		ft, ok := f.Type.(*ast.FuncType)
		if !ok || len(ft.Params.List) != 0 || i == 0 && !singleError(ft.Results) || i == 1 && ft.Results != nil {
			return false
		}
	}
	return true
}

// Only classify a complete direct callback body. Extra branches, aliases,
// closures and multiple matching functions require independent review.
func effectOrder(f *ast.File) string {
	result := ""
	for _, d := range f.Decls {
		fn, ok := d.(*ast.FuncDecl)
		if !ok || !callbacks(fn) {
			continue
		}
		if result != "" {
			return "ambiguous"
		}
		result = "unknown"
		s := fn.Body.List
		if len(s) == 2 && notify(s[0]) {
			if ret, ok := s[1].(*ast.ReturnStmt); ok && len(ret.Results) == 1 && called(ret.Results[0], "commit") {
				result = "early"
			}
			continue
		}
		if len(s) != 3 && len(s) != 4 {
			continue
		}
		guard, ok := s[len(s)-3].(*ast.IfStmt)
		if !ok || guard.Else != nil || len(guard.Body.List) != 1 || !notify(s[len(s)-2]) || !returned(s[len(s)-1], "nil") {
			continue
		}
		init := guard.Init
		if len(s) == 4 {
			if init != nil {
				continue
			}
			init = s[0]
		}
		bind, ok := init.(*ast.AssignStmt)
		if !ok || bind.Tok != token.DEFINE || len(bind.Lhs) != 1 || len(bind.Rhs) != 1 || !called(bind.Rhs[0], "commit") {
			continue
		}
		id, ok := bind.Lhs[0].(*ast.Ident)
		if !ok || id.Name == "nil" || id.Name == "_" || id.Name == "notify" || id.Name == "commit" {
			continue
		}
		cond, ok := guard.Cond.(*ast.BinaryExpr)
		if ok && cond.Op == token.NEQ && named(cond.X, id.Name) && named(cond.Y, "nil") && returned(guard.Body.List[0], id.Name) {
			result = "guarded"
		}
	}
	return result
}

// SQLBoundary describes only the file's direct database/sql import. It cannot
// prove the absence of indirect persistence calls through other packages.
func sqlBoundary(f *ast.File) string {
	layer := ""
	switch f.Name.Name {
	case "handler", "handlers", "controller":
		layer = "handler"
	case "domain", "core":
		layer = "core"
	default:
		return ""
	}
	for _, imp := range f.Imports {
		path, err := strconv.Unquote(imp.Path.Value)
		if err != nil {
			return ""
		}
		if path == "database/sql" {
			return layer + "-sql"
		}
	}
	return layer + "-clean"
}

// effectDigest scopes recall evidence to the changed function. A digest of
// the entire file would count unrelated edits alongside unchanged callbacks.
func effectDigest(f *ast.File) string {
	var only *ast.FuncDecl
	for _, d := range f.Decls {
		fn, ok := d.(*ast.FuncDecl)
		if !ok || fn.Body == nil {
			continue
		}
		commit, side := false, false
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.FuncLit:
				return false
			case *ast.CallExpr:
				switch callee := x.Fun.(type) {
				case *ast.Ident:
					commit = commit || callee.Name == "commit"
					side = side || callee.Name == "notify" || callee.Name == "publish"
				case *ast.SelectorExpr:
					commit = commit || callee.Sel.Name == "Commit"
					side = side || callee.Sel.Name == "Notify" || callee.Sel.Name == "Publish"
				}
			}
			return true
		})
		if commit && side {
			if only != nil {
				return ""
			}
			only = fn
		}
	}
	if only == nil {
		return ""
	}
	h := sha256.New()
	if ast.Fprint(h, nil, only, func(_ string, v reflect.Value) bool {
		return v.Type() != reflect.TypeOf(token.NoPos) && ast.NotNilFilter("", v)
	}) != nil {
		return ""
	}
	return fmt.Sprintf("%x", h.Sum(nil))
}
