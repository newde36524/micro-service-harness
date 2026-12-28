package induction

import (
	"crypto/sha256"
	"fmt"
	"go/ast"
	"go/build/constraint"
	"go/parser"
	"go/token"
	"io"
	"os"
	"path"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// A bounded source-only traversal. Never run go list, download modules or
// follow symlinks from a hook. Incomplete evidence cannot certify a fix.
type graphReader struct {
	root      *os.Root
	remaining int
	until     time.Time
}

func (g *graphReader) safe(p string) bool {
	if !safeName.MatchString(p) || path.Clean(p) != p || strings.HasPrefix(p, "/") {
		return false
	}
	for n := p; n != "."; n = path.Dir(n) {
		if n == ".." || n == "/" || strings.HasPrefix(path.Base(n), ".") {
			return false
		}
		st, err := g.root.Lstat(n)
		if err != nil || st.Mode()&os.ModeSymlink != 0 {
			return false
		}
	}
	return true
}

var safeName = regexp.MustCompile("^[a-zA-Z0-9_./-]+$")

func (g *graphReader) read(p string) []byte {
	if g.remaining <= 0 || time.Now().After(g.until) || !g.safe(p) {
		return nil
	}
	g.remaining--
	info, err := g.root.Lstat(p)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 131072 {
		return nil
	}
	f, err := g.root.Open(p)
	if err != nil {
		return nil
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, 131073))
	if err != nil || len(b) > 131072 {
		return nil
	}
	return b
}
func (g *graphReader) files(dir, except string) ([]*ast.File, bool) {
	if time.Now().After(g.until) || dir != "." && !g.safe(dir) {
		return nil, false
	}
	d, err := g.root.Open(dir)
	if err != nil {
		return nil, false
	}
	entries, err := d.ReadDir(97)
	d.Close()
	if err != nil && err != io.EOF || len(entries) > 96 {
		return nil, false
	}
	var files []*ast.File
	pkg := ""
	for _, entry := range entries {
		n := entry.Name()
		if !strings.HasSuffix(n, ".go") || strings.HasSuffix(n, "_test.go") || strings.HasPrefix(n, ".") || strings.HasPrefix(n, "_") || n == except {
			continue
		}
		b := g.read(path.Join(dir, n))
		if b == nil || conditional(n, b) {
			return nil, false
		}
		f, err := parser.ParseFile(token.NewFileSet(), "", b, parser.SkipObjectResolution)
		if err != nil || pkg != "" && pkg != f.Name.Name {
			return nil, false
		}
		pkg = f.Name.Name
		files = append(files, f)
	}
	return files, true
}

var platformName = regexp.MustCompile("_(linux|darwin|windows|android|ios|freebsd|openbsd|netbsd|aix|plan9|solaris|js|wasip1|amd64|arm64|386|arm|riscv64|wasm)(_|[.])")

func conditional(name string, b []byte) bool {
	if platformName.MatchString(name) {
		return true
	}
	for _, line := range strings.Split(string(b), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "package ") {
			break
		}
		if constraint.IsGoBuild(line) || constraint.IsPlusBuild(line) {
			return true
		}
	}
	return false
}

func enrichGraph(root *os.Root, name string, body []byte, tree *ast.File, f *Facts) {
	if strings.HasSuffix(name, "_test.go") || conditional(path.Base(name), body) {
		return
	}
	g := graphReader{root: root, remaining: 48, until: time.Now().Add(30 * time.Millisecond)}
	{
		// A disappearing function or a changed package cannot establish a repair.
		h := sha256.New()
		fmt.Fprintln(h, tree.Name.Name)
		for _, decl := range tree.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok {
				continue
			}
			sig := *fn
			sig.Body = nil
			if err := ast.Fprint(h, nil, &sig, func(_ string, v reflect.Value) bool {
				return v.Type() != reflect.TypeOf(token.NoPos) && ast.NotNilFilter("", v)
			}); err != nil {
				return
			}
		}
		f.Flow = flowDecision(&g, name, tree)
		f.Cursor = cursorDecision(tree)
		f.Surface = fmt.Sprintf("%x", h.Sum(nil))
		if f.Boundary != "" {
			g.dependencies(path.Dir(name), tree, f)
		}
	}
	if f.Order != "unknown" {
		return
	}
	// Normalize only uniquely resolved, side-effect-free single-call wrappers.
	// This AST is no longer used for the direct checker or the syntax digest.
	var entry *ast.FuncDecl
	for _, decl := range tree.Decls {
		if fn, ok := decl.(*ast.FuncDecl); ok && callbacks(fn) {
			entry = fn
		}
	}
	if entry == nil {
		return
	}
	siblings, ok := g.files(path.Dir(name), path.Base(name))
	if !ok {
		return
	}
	funcs := map[string]*ast.FuncDecl{}
	for _, file := range append(siblings, tree) {
		if file.Name.Name != tree.Name.Name {
			return
		}
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Recv != nil || fn.Name.Name == "init" {
				continue
			}
			if funcs[fn.Name.Name] != nil {
				return
			}
			funcs[fn.Name.Name] = fn
		}
	}
	depth := 0
	ast.Inspect(entry.Body, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok || len(call.Args) != 1 {
			return true
		}
		id, ok := call.Fun.(*ast.Ident)
		if !ok {
			return true
		}
		for _, role := range []string{"commit", "notify"} {
			if !named(call.Args[0], role) {
				continue
			}
			if d := forward(funcs, id.Name, role == "commit", 1); d > 0 {
				call.Fun = ast.NewIdent(role)
				call.Args = nil
				depth = max(depth, d)
				return false
			}
		}
		return true
	})
	if depth == 0 {
		return
	}
	order := effectOrder(tree)
	if order != "early" && order != "guarded" {
		return
	}
	f.Wrapped = order
	f.WrapDepth = depth
	f.Target = fmt.Sprintf("%x", sha256.Sum256([]byte(tree.Name.Name+"."+entry.Name.Name)))
}

func forward(funcs map[string]*ast.FuncDecl, name string, commit bool, depth int) int {
	fn := funcs[name]
	if depth > 5 || fn == nil || fn.Body == nil || len(fn.Body.List) != 1 || len(fn.Type.Params.List) != 1 || fn.Type.TypeParams != nil {
		return 0
	}
	arg := fn.Type.Params.List[0]
	ft, ok := arg.Type.(*ast.FuncType)
	if !ok || len(arg.Names) != 1 || len(ft.Params.List) != 0 {
		return 0
	}
	var expr ast.Expr
	if commit {
		ret, ok := fn.Body.List[0].(*ast.ReturnStmt)
		if !ok || len(ret.Results) != 1 || !singleError(fn.Type.Results) || !singleError(ft.Results) {
			return 0
		}
		expr = ret.Results[0]
	} else {
		stmt, ok := fn.Body.List[0].(*ast.ExprStmt)
		if !ok || fn.Type.Results != nil || ft.Results != nil {
			return 0
		}
		expr = stmt.X
	}
	param := arg.Names[0].Name
	if called(expr, param) {
		return depth
	}
	call, ok := expr.(*ast.CallExpr)
	if !ok || len(call.Args) != 1 || !named(call.Args[0], param) {
		return 0
	}
	id, ok := call.Fun.(*ast.Ident)
	if !ok || id.Name == param {
		return 0
	}
	return forward(funcs, id.Name, commit, depth+1)
}

var moduleLine = regexp.MustCompile("(?m)^module[ \\t]+([^ \\t\\r\\n]+)")

func (g *graphReader) dependencies(dir string, tree *ast.File, f *Facts) {
	base := dir
	for {
		_, err := g.root.Lstat(path.Join(base, "go.mod"))
		if err == nil {
			break
		}
		if !os.IsNotExist(err) || base == "." {
			return
		}
		base = path.Dir(base)
	}
	mod := moduleLine.FindSubmatch(g.read(path.Join(base, "go.mod")))
	if mod == nil {
		return
	}
	prefix := string(mod[1]) + "/"
	type node struct {
		file  *ast.File
		depth int
	}
	queue := []node{{tree, 0}}
	seen := map[string]bool{dir: true}
	complete := true
	for len(queue) > 0 {
		item := queue[0]
		queue = queue[1:]
		for _, imp := range item.file.Imports {
			pkg, err := strconv.Unquote(imp.Path.Value)
			if err != nil {
				return
			}
			if pkg == strings.TrimSuffix(prefix, "/") {
				complete = false
				continue
			}
			if pkg == "database/sql" {
				if item.depth > 0 {
					f.SQLDepth = item.depth + 1
				}
				continue
			}
			if !strings.HasPrefix(pkg, prefix) {
				if pkg == "C" || strings.Contains(strings.Split(pkg, "/")[0], ".") {
					complete = false
				}
				continue
			}
			rel := strings.TrimPrefix(pkg, prefix)
			if !safeName.MatchString(rel) || path.Clean(rel) != rel || strings.HasPrefix(rel, ".") || strings.HasPrefix(rel, "/") {
				return
			}
			sub := path.Join(base, rel)
			if item.depth >= 5 || sub == dir {
				return
			}
			if seen[sub] {
				continue
			}
			seen[sub] = true
			if !g.safe(sub) {
				return
			}
			for at := sub; at != base && at != "."; at = path.Dir(at) {
				if _, er := g.root.Lstat(path.Join(at, "go.mod")); !os.IsNotExist(er) {
					return
				}
			}
			list, ok := g.files(sub, "")
			if !ok || len(list) == 0 {
				return
			}
			for _, part := range strings.Split(rel, "/") {
				if part == "infra" || part == "infrastructure" {
					f.InfraDepth = item.depth + 1
				}
			}
			for _, file := range list {
				queue = append(queue, node{file, item.depth + 1})
			}
		}
	}
	f.GraphComplete = complete
}
