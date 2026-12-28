package induction

import (
	"crypto/sha256"
	"fmt"
	"go/ast"
	"go/token"
	"os"
	"path"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"time"

	"golang.org/x/mod/modfile"
)

// A flow certificate contains no paths, business names, or source text.
type FlowFact struct {
	State, Chain string
	Modules      int
}

type flowReader struct {
	*graphReader
	base     string
	modules  map[string]string
	packages map[string][]*ast.File
	evidence map[string]string
	used     map[string]bool
}

func (r *flowReader) nearest(dir, file string) string {
	for {
		name := path.Join(dir, file)
		if _, err := r.root.Lstat(name); err == nil {
			return name
		} else if !os.IsNotExist(err) {
			return "!"
		}
		if dir == "." {
			return ""
		}
		dir = path.Dir(dir)
	}
}
func (r *flowReader) loadModule(dir string) *modfile.File {
	name := path.Join(dir, "go.mod")
	b := r.read(name)
	if b == nil {
		return nil
	}
	m, err := modfile.Parse(name, b, nil)
	if err != nil || m.Module == nil {
		return nil
	}
	r.evidence[name] = fmt.Sprintf("%x", sha256.Sum256(b))
	return m
}

// Only workspace members and unversioned local replacements beneath the Git
// root can participate. Do not use go list, module cache or network resolution.
func (r *flowReader) resolveModules() bool {
	rootMod := r.nearest(r.base, "go.mod")
	if rootMod == "" {
		return false
	}
	base := path.Dir(rootMod)
	m := r.loadModule(base)
	if m == nil {
		return false
	}
	r.modules[m.Module.Mod.Path] = base
	r.used[m.Module.Mod.Path] = true
	if work := r.nearest(r.base, "go.work"); work != "" {
		b := r.read(work)
		w, err := modfile.ParseWork(work, b, nil)
		if err != nil || len(w.Replace) > 0 || len(w.Use) > 12 {
			return false
		}
		r.evidence[work] = fmt.Sprintf("%x", sha256.Sum256(b))
		included := false
		for _, use := range w.Use {
			if path.IsAbs(use.Path) {
				return false
			}
			dir := path.Join(path.Dir(work), use.Path)
			sub := r.loadModule(dir)
			if sub == nil || len(sub.Replace) > 0 {
				return false
			}
			if prev, ok := r.modules[sub.Module.Mod.Path]; ok && prev != dir {
				return false
			}
			included = included || dir == base
			r.modules[sub.Module.Mod.Path] = dir
		}
		return included
	}
	for _, rep := range m.Replace {
		if rep.New.Version != "" || rep.Old.Version != "" || path.IsAbs(rep.New.Path) {
			continue
		}
		required := false
		for _, req := range m.Require {
			if req.Mod.Path == rep.Old.Path {
				required = true
			}
		}
		if !required {
			continue
		}
		dir := path.Join(base, rep.New.Path)
		sub := r.loadModule(dir)
		if sub == nil || sub.Module.Mod.Path != rep.Old.Path {
			return false
		}
		if _, exists := r.modules[rep.Old.Path]; exists {
			return false
		}
		r.modules[rep.Old.Path] = dir
	}
	return true
}

func (r *flowReader) imported(file *ast.File, alias string) (string, bool) {
	var target string
	for _, imp := range file.Imports {
		p, err := strconv.Unquote(imp.Path.Value)
		if err != nil || path.Clean(p) != p || strings.HasPrefix(p, ".") || path.IsAbs(p) {
			return "", false
		}
		name := path.Base(p)
		if imp.Name != nil {
			name = imp.Name.Name
		}
		if name == "." {
			return "", false
		}
		if name != alias {
			continue
		}
		if target != "" {
			return "", false
		}
		var mod string
		for prefix := range r.modules {
			if (p == prefix || strings.HasPrefix(p, prefix+"/")) && len(prefix) > len(mod) {
				mod = prefix
			}
		}
		if mod == "" {
			return "", false
		}
		dir := path.Join(r.modules[mod], strings.TrimPrefix(p, mod))
		if r.nearest(dir, "go.mod") != path.Join(r.modules[mod], "go.mod") || dir == r.base {
			return "", false
		}
		files, ok := r.packages[dir]
		if !ok {
			files, ok = r.files(dir, "")
			if !ok || len(files) == 0 {
				return "", false
			}
			r.packages[dir] = files
		}
		if imp.Name == nil && files[0].Name.Name != alias {
			return "", false
		}
		r.used[mod] = true
		target = dir
	}
	return target, target != ""
}

func isCallback(t ast.Expr, returns bool) bool {
	ft, ok := t.(*ast.FuncType)
	return ok && len(ft.Params.List) == 0 && ((returns && singleError(ft.Results)) || (!returns && ft.Results == nil))
}

// Resolve one pure wrapper per hop, including renamed imports and local helpers.
func (r *flowReader) trace(file *ast.File, dir string, x ast.Expr, param, role string, depth int) bool {
	if depth > 5 || time.Now().After(r.until) {
		return false
	}
	if called(x, param) {
		return true
	}
	call, ok := x.(*ast.CallExpr)
	if !ok || len(call.Args) != 1 || !named(call.Args[0], param) || call.Ellipsis.IsValid() {
		return false
	}
	name := ""
	switch fun := call.Fun.(type) {
	case *ast.Ident:
		if fun.Name == param {
			return false
		}
		name = fun.Name
	case *ast.SelectorExpr:
		id, ok := fun.X.(*ast.Ident)
		if !ok || id.Name == param || !fun.Sel.IsExported() {
			return false
		}
		dir, ok = r.imported(file, id.Name)
		if !ok {
			return false
		}
		name = fun.Sel.Name
	default:
		return false
	}
	var fn *ast.FuncDecl
	var source *ast.File
	for _, f := range r.packages[dir] {
		for _, d := range f.Decls {
			v, ok := d.(*ast.FuncDecl)
			if ok && v.Recv == nil && v.Name.Name == name {
				if fn != nil {
					return false
				}
				fn = v
				source = f
			}
		}
	}
	returns := role != "notify"
	if fn == nil || fn.Body == nil || fn.Type.TypeParams != nil || len(fn.Body.List) != 1 || len(fn.Type.Params.List) != 1 {
		return false
	}
	arg := fn.Type.Params.List[0]
	if len(arg.Names) != 1 || !isCallback(arg.Type, returns) {
		return false
	}
	h := sha256.New()
	if ast.Fprint(h, nil, fn, func(_ string, v reflect.Value) bool {
		return v.Type() != reflect.TypeOf(token.NoPos) && ast.NotNilFilter("", v)
	}) != nil {
		return false
	}
	r.evidence[fmt.Sprintf("%s/%d", role, depth)] = fmt.Sprintf("%s:%x", dir, h.Sum(nil))
	var next ast.Expr
	if returns {
		ret, ok := fn.Body.List[0].(*ast.ReturnStmt)
		if !ok || !singleError(fn.Type.Results) || len(ret.Results) != 1 {
			return false
		}
		next = ret.Results[0]
	} else {
		stmt, ok := fn.Body.List[0].(*ast.ExprStmt)
		if !ok || fn.Type.Results != nil {
			return false
		}
		next = stmt.X
	}
	return r.trace(source, dir, next, arg.Names[0].Name, role, depth+1)
}

func flowEntry(f *ast.FuncDecl) bool {
	if f.Body == nil || f.Recv != nil || f.Type.TypeParams != nil || !singleError(f.Type.Results) {
		return false
	}
	names := []string{"validate", "commit", "notify"}
	i := 0
	for _, arg := range f.Type.Params.List {
		for _, n := range arg.Names {
			if i >= len(names) || n.Name != names[i] || !isCallback(arg.Type, i < 2) {
				return false
			}
			i++
		}
	}
	return i == 3
}

// Recognize only explicit failure propagation or a provable dropped error.
func (r *flowReader) step(file *ast.File, s ast.Stmt, role string) string {
	var x ast.Expr
	verdict := "discarded"
	switch v := s.(type) {
	case *ast.ExprStmt:
		x = v.X
	case *ast.AssignStmt:
		if v.Tok != token.ASSIGN || len(v.Lhs) != 1 || len(v.Rhs) != 1 || !named(v.Lhs[0], "_") {
			return ""
		}
		x = v.Rhs[0]
	case *ast.IfStmt:
		if v.Else != nil || len(v.Body.List) != 1 {
			return ""
		}
		bind, ok := v.Init.(*ast.AssignStmt)
		if !ok || bind.Tok != token.DEFINE || len(bind.Lhs) != 1 || len(bind.Rhs) != 1 {
			return ""
		}
		id, ok := bind.Lhs[0].(*ast.Ident)
		if !ok || id.Name == "_" || id.Name == "nil" || id.Name == "validate" || id.Name == "commit" || id.Name == "notify" {
			return ""
		}
		cond, ok := v.Cond.(*ast.BinaryExpr)
		if !ok || cond.Op != token.NEQ || !named(cond.X, id.Name) || !named(cond.Y, "nil") {
			return ""
		}
		if returned(v.Body.List[0], id.Name) {
			verdict = "guarded"
		} else if !returned(v.Body.List[0], "nil") {
			return ""
		}
		x = bind.Rhs[0]
	default:
		return ""
	}
	if !r.trace(file, r.base, x, role, role, 0) {
		return ""
	}
	return verdict
}

func flowDecision(g *graphReader, name string, tree *ast.File) *FlowFact {
	var entry *ast.FuncDecl
	for _, d := range tree.Decls {
		if fn, ok := d.(*ast.FuncDecl); ok && flowEntry(fn) {
			if entry != nil {
				return nil
			}
			entry = fn
		}
	}
	if entry == nil {
		return nil
	}
	r := flowReader{graphReader: g, base: path.Dir(name), modules: map[string]string{}, packages: map[string][]*ast.File{}, evidence: map[string]string{}, used: map[string]bool{}}
	if !r.resolveModules() {
		return nil
	}
	siblings, ok := g.files(r.base, path.Base(name))
	if !ok {
		return nil
	}
	for _, f := range siblings {
		if f.Name.Name != tree.Name.Name {
			return nil
		}
	}
	r.packages[r.base] = append(siblings, tree)

	body := entry.Body.List
	notify := func(s ast.Stmt) bool {
		exp, ok := s.(*ast.ExprStmt)
		return ok && r.trace(tree, r.base, exp.X, "notify", "notify", 0)
	}
	state := ""
	switch {
	case len(body) == 4 && notify(body[2]) && returned(body[3], "nil"):
		validation := r.step(tree, body[0], "validate")
		if validation != "" {
			commit := r.step(tree, body[1], "commit")
			if commit != "" {
				state = "ordered"
				if validation == "discarded" {
					state = "lost-validation-error"
				} else if commit == "discarded" {
					state = "lost-commit-error"
				}
			}
		} else if r.step(tree, body[0], "commit") == "guarded" && r.step(tree, body[1], "validate") == "guarded" {
			state = "late-validation"
		}
	case len(body) == 3 && r.step(tree, body[0], "validate") == "guarded" && notify(body[1]):
		ret, ok := body[2].(*ast.ReturnStmt)
		if ok && len(ret.Results) == 1 && r.trace(tree, r.base, ret.Results[0], "commit", "commit", 0) {
			state = "early"
		}
	}
	if state == "" || time.Now().After(r.until) {
		return nil
	}
	var lines []string
	for k, v := range r.evidence {
		lines = append(lines, k+"="+v)
	}
	sort.Strings(lines)
	return &FlowFact{State: state, Modules: len(r.used), Chain: fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join(lines, "\n"))))}
}
