package memory

import (
	"go/ast"
	"go/token"
	"go/types"
	"path"
	"sort"
	"strconv"
	"strings"
)

type moduleInfo struct{ dir, name string }
type testGraph struct {
	fs      *token.FileSet
	modules map[string]moduleInfo
	groups  map[string][]*ast.File
	loaded  map[string]*types.Package
	info    types.Info
	nodes   map[*types.Func]*testNode
}
type testNode struct {
	file       string
	fn         *ast.FuncDecl
	calls      []*types.Func
	assertions []string
	signals    string
	skip       bool
}

func newTestGraph() *testGraph {
	return &testGraph{token.NewFileSet(), map[string]moduleInfo{}, map[string][]*ast.File{}, map[string]*types.Package{}, types.Info{Defs: map[*ast.Ident]types.Object{}, Uses: map[*ast.Ident]types.Object{}, Selections: map[*ast.SelectorExpr]*types.Selection{}}, map[*types.Func]*testNode{}}
}
func (g *testGraph) add(m moduleInfo, p string, a *ast.File) {
	pkg := path.Dir(p)
	if m.name != "" {
		sub := strings.TrimPrefix(pkg, m.dir+"/")
		if pkg == m.dir {
			sub = ""
		}
		pkg = path.Join(m.name, sub)
	}
	if strings.HasSuffix(a.Name.Name, "_test") {
		pkg += "_test"
	}
	g.groups[pkg] = append(g.groups[pkg], a)
}

// Resolve only local source. No go list, external packages or init code.
func (g *testGraph) Import(pkg string) (*types.Package, error) {
	if p := g.loaded[pkg]; p != nil {
		return p, nil
	}
	files := g.groups[pkg]
	name := path.Base(pkg)
	if len(files) > 0 {
		name = files[0].Name.Name
	}
	p := types.NewPackage(pkg, name)
	g.loaded[pkg] = p
	if len(files) == 0 {
		p.MarkComplete()
		return p, nil
	}
	cfg := types.Config{Importer: g, Error: func(error) {}}
	_ = types.NewChecker(&cfg, g.fs, p, &g.info).Files(files)
	return p, nil
}
func (g *testGraph) find() ([]testLink, bool) {
	var tests []*testNode
	methods := map[string][]*types.Func{}
	var pkgs []string
	for p := range g.groups {
		pkgs = append(pkgs, p)
	}
	sort.Strings(pkgs)
	for _, p := range pkgs {
		g.Import(p)
		for _, a := range g.groups[p] {
			file := g.fs.PositionFor(a.Pos(), false).Filename
			for _, d := range a.Decls {
				fn, ok := d.(*ast.FuncDecl)
				if !ok || fn.Body == nil {
					continue
				}
				obj, ok := g.info.Defs[fn.Name].(*types.Func)
				if !ok {
					continue
				}
				n := &testNode{file: file, fn: fn, signals: fn.Name.Name}
				g.nodes[obj] = n
				if fn.Recv != nil {
					methods[obj.Name()] = append(methods[obj.Name()], obj)
					continue
				}
				if !strings.HasSuffix(file, "_test.go") || !testName.MatchString(fn.Name.Name) || fn.Type.Results != nil || fn.Type.TypeParams != nil || fn.Type.Params.NumFields() != 1 {
					continue
				}
				star, ok := fn.Type.Params.List[0].Type.(*ast.StarExpr)
				if !ok {
					continue
				}
				sel, ok := star.X.(*ast.SelectorExpr)
				if !ok || sel.Sel.Name != "T" {
					continue
				}
				id, ok := sel.X.(*ast.Ident)
				if !ok {
					continue
				}
				imp, ok := g.info.Uses[id].(*types.PkgName)
				if !ok || imp.Imported().Path() != "testing" {
					continue
				}
				tests = append(tests, n)
			}
		}
	}
	for _, n := range g.nodes {
		ast.Inspect(n.fn.Body, func(node ast.Node) bool {
			switch c := node.(type) {
			case *ast.GoStmt:
				n.signals += " concurrent"
			case *ast.CallExpr:
				var obj types.Object
				switch f := c.Fun.(type) {
				case *ast.Ident:
					obj = g.info.Uses[f]
				case *ast.SelectorExpr:
					obj = g.info.Uses[f.Sel]
					if strings.HasSuffix(n.file, "_test.go") {
						n.assertion(c, f, &g.info)
					}
					if sel := g.info.Selections[f]; sel != nil {
						if it, ok := sel.Recv().Underlying().(*types.Interface); ok && sel.Obj().Pkg() != nil && len(g.groups[sel.Obj().Pkg().Path()]) > 0 {
							for _, m := range methods[f.Sel.Name] {
								r := m.Signature().Recv().Type()
								if types.Implements(r, it) || types.Implements(types.NewPointer(r), it) {
									n.calls = append(n.calls, m)
								}
							}
						}
					}
				}
				if fn, ok := obj.(*types.Func); ok && g.nodes[fn.Origin()] != nil {
					n.calls = append(n.calls, fn.Origin())
				}
			}
			return true
		})
	}
	var links []testLink
	for _, test := range tests {
		seen := map[*testNode]bool{}
		var group []testLink
		signals := ""
		asserts := map[string]bool{}
		skip := false
		var walk func(*testNode, []string)
		walk = func(n *testNode, chain []string) {
			if seen[n] || len(chain) > 7 || len(seen) >= 128 {
				return
			}
			seen[n] = true
			chain = append(append([]string{}, chain...), n.fn.Name.Name)
			if strings.HasSuffix(n.file, "_test.go") {
				signals += " " + n.signals
				skip = skip || n.skip
				for _, a := range n.assertions {
					asserts[a] = true
				}
			} else {
				domain := path.Base(path.Dir(n.file)) + " " + path.Base(n.file) + " " + n.fn.Name.Name
				if len(chain) == 2 {
					domain += " " + test.fn.Name.Name
				}
				group = append(group, testLink{file: n.file, testFile: test.file, name: test.fn.Name.Name, call: n.fn.Name.Name, domain: strings.ToLower(domain), chain: chain})
			}
			for _, f := range n.calls {
				if next := g.nodes[f]; next != nil {
					walk(next, chain)
				}
			}
		}
		walk(test, nil)
		if len(seen) >= 128 {
			return links, true
		}
		if skip || len(asserts) == 0 {
			continue
		}
		var a []string
		for k := range asserts {
			a = append(a, k)
		}
		sort.Strings(a)
		for _, l := range group {
			l.assertions = a
			l.signals = strings.ToLower(signals)
			links = append(links, l)
			if len(links) >= 4096 {
				return links, true
			}
		}
	}
	return links, false
}

func (n *testNode) assertion(c *ast.CallExpr, f *ast.SelectorExpr, info *types.Info) {
	id, ok := f.X.(*ast.Ident)
	if !ok {
		return
	}
	if imp, ok := info.Uses[id].(*types.PkgName); ok {
		if strings.HasPrefix(imp.Imported().Path(), "github.com/stretchr/testify/") {
			switch f.Sel.Name {
			case "Equal", "EqualValues", "True", "False", "NotEqual", "ErrorIs", "Error", "NoError", "Nil", "NotNil":
				n.assertions = append(n.assertions, f.Sel.Name)
			}
		}
		return
	}
	// A renamed *testing.T is valid too. With unavailable external
	// type information retain the conventional parameter names.
	if id.Name != "t" && id.Name != "tb" {
		found := false
		for _, param := range n.fn.Type.Params.List {
			for _, name := range param.Names {
				if info.Defs[name] != nil && info.Defs[name] == info.Uses[id] {
					if ptr, ok := param.Type.(*ast.StarExpr); ok {
						if sel, ok := ptr.X.(*ast.SelectorExpr); ok && sel.Sel.Name == "T" {
							found = true
						}
					}
				}
			}
		}
		if !found {
			return
		}
	}
	switch f.Sel.Name {
	case "Run":
		if len(c.Args) > 0 {
			if lit, ok := c.Args[0].(*ast.BasicLit); ok && lit.Kind == token.STRING && len(lit.Value) < 160 {
				s, _ := strconv.Unquote(lit.Value)
				n.signals += " " + s
			}
		}
	case "Skip", "Skipf", "SkipNow":
		n.skip = true
	case "Error", "Errorf", "Fatal", "Fatalf", "Fail", "FailNow":
		kind := "failure"
		ast.Inspect(n.fn.Body, func(x ast.Node) bool {
			if x == nil || x.Pos() > c.Pos() || x.End() < c.End() {
				return false
			}
			if cond, ok := x.(*ast.IfStmt); ok {
				ast.Inspect(cond.Cond, func(v ast.Node) bool {
					switch b := v.(type) {
					case *ast.BinaryExpr:
						if b.Op == token.EQL || b.Op == token.NEQ || b.Op == token.LSS || b.Op == token.GTR || b.Op == token.LEQ || b.Op == token.GEQ {
							kind = "comparison"
							if id, ok := b.Y.(*ast.Ident); ok && id.Name == "nil" {
								kind = "nil-check"
							}
						}
					case *ast.SelectorExpr:
						if b.Sel.Name == "Is" {
							kind = "error-identity"
						}
					}
					return true
				})
			}
			return true
		})
		n.assertions = append(n.assertions, kind)
	}
}
