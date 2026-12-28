package memory

import (
	_ "embed"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"path"
	"sort"
	"strconv"
	"strings"

	"golang.org/x/mod/modfile"
)

//go:embed recovery92.gotmpl
var recoveryTemplate string

type plan92 struct {
	model                                       schema93
	pkg, handler, db, out, producer, table, box string
	deps                                        []string
	line                                        int
	broken                                      bool
}

var insert92 = rx("(?i)^\\s*insert\\s+into\\s+([a-z][a-z0-9_]{0,62})\\s*\\(\\s*id\\s*(,\\s*sent\\s*)?\\)\\s*values")

// Collect literal schemas and API usage from the same bounded local import
// closure as the worker. Never read application configuration or credentials.
func discover92(b testBundle) plan92 {
	var p plan92
	deps := map[string]bool{}
	tables := map[string]bool{}
	boxes := map[string]bool{}
	fs := token.NewFileSet()
	// Traverse production imports, excluding dependencies introduced by tests.
	module := modfile.ModulePath(b.files["go.mod"])
	files := map[string]*ast.File{}
	byPackage := map[string][]string{}
	for file, src := range b.files {
		if !strings.HasSuffix(file, ".go") || strings.HasSuffix(file, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fs, file, src, parser.SkipObjectResolution)
		if err != nil {
			continue
		}
		files[file] = f
		ip := path.Join(module, path.Dir(file))
		byPackage[ip] = append(byPackage[ip], file)
	}
	queue := append([]string{}, byPackage[path.Join(module, path.Dir(b.target))]...)
	seen := map[string]bool{}
	for len(queue) > 0 {
		file := queue[0]
		queue = queue[1:]
		f := files[file]
		if seen[file] || f == nil {
			continue
		}
		seen[file] = true
		names := map[string]string{}
		for _, im := range f.Imports {
			ip, _ := strconv.Unquote(im.Path.Value)
			queue = append(queue, byPackage[ip]...)
			name := path.Base(ip)
			if im.Name != nil {
				name = im.Name.Name
			}
			names[name] = ip
			switch ip {
			case "gorm.io/gorm":
				deps["gorm"] = true
			case "github.com/Masterminds/squirrel":
				deps["squirrel"] = true
			case "github.com/hibiken/asynq":
				deps["asynq"] = true
				deps["redis"] = true
			case "github.com/zeromicro/go-zero/core/stores/sqlx":
				deps["sqlx"] = true
			case "github.com/go-sql-driver/mysql":
				deps["mysql"] = true
			case "github.com/redis/go-redis/v9", "github.com/zeromicro/go-zero/core/stores/redis":
				deps["redis"] = true
			case "google.golang.org/grpc", "github.com/zeromicro/go-zero/zrpc":
				deps["grpc"] = true
			}
		}
		p.model.read(f, names, deps, byPackage[path.Join(module, path.Dir(file))], files)
		ast.Inspect(f, func(n ast.Node) bool {
			if lit, ok := n.(*ast.BasicLit); ok && lit.Kind == token.STRING {
				v, _ := strconv.Unquote(lit.Value)
				if m := insert92.FindStringSubmatch(v); m != nil {
					if strings.Contains(strings.ToUpper(v), "ON DUPLICATE KEY UPDATE") {
						deps["mysql"] = true
					}
					if m[2] == "" {
						tables[m[1]] = true
					} else if strings.HasSuffix(strings.ToLower(m[1]), "outbox") {
						boxes[m[1]] = true
					}
				}
			}
			return true
		})
		if file != b.target || ast.IsGenerated(f) {
			continue
		}
		p.pkg = f.Name.Name
		for _, d := range f.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok || fn.Recv == nil || fn.Name.Name != "ProcessTask" || fn.Body == nil {
				continue
			}
			ptr, ok := fn.Recv.List[0].Type.(*ast.StarExpr)
			if !ok {
				continue
			}
			typ, ok := ptr.X.(*ast.Ident)
			if !ok {
				continue
			}
			if fn.Type.Params.NumFields() != 2 || fn.Type.Results.NumFields() != 1 {
				continue
			}
			var tx, pub, payload, stable, conflict bool
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				switch x := n.(type) {
				case *ast.CallExpr:
					sel, ok := x.Fun.(*ast.SelectorExpr)
					if !ok {
						return true
					}
					switch sel.Sel.Name {
					case "TransactCtx":
						tx = true
					case "Publish":
						pub = true
						p.line = fs.Position(x.Pos()).Line
					case "Payload":
						payload = true
					case "TaskID":
						if alias, ok := sel.X.(*ast.Ident); ok && names[alias.Name] == "github.com/hibiken/asynq" {
							stable = true
						}
					}
				case *ast.SelectorExpr:
					if alias, ok := x.X.(*ast.Ident); ok && names[alias.Name] == "github.com/hibiken/asynq" && x.Sel.Name == "ErrTaskIDConflict" {
						conflict = true
					}
				}
				return true
			})
			if !tx || !payload {
				continue
			}
			p.model.methods(f, typ.Name)
			if !pub && !p.model.worker {
				continue
			}
			if p.handler != "" {
				return plan92{}
			}
			if !pub {
				p.line = fs.Position(fn.Pos()).Line
			}
			p.handler = typ.Name
			p.broken = !stable || !conflict
			for _, decl := range f.Decls {
				g, ok := decl.(*ast.GenDecl)
				if !ok {
					continue
				}
				for _, spec := range g.Specs {
					t, ok := spec.(*ast.TypeSpec)
					if !ok || t.Name.Name != p.handler {
						continue
					}
					st, ok := t.Type.(*ast.StructType)
					if !ok || len(st.Fields.List) != 2 {
						continue
					}
					for _, field := range st.Fields.List {
						sel, ok := field.Type.(*ast.SelectorExpr)
						if !ok || len(field.Names) != 1 {
							continue
						}
						alias, ok := sel.X.(*ast.Ident)
						if !ok {
							continue
						}
						ip := names[alias.Name]
						if sel.Sel.Name == "SqlConn" && ip == "github.com/zeromicro/go-zero/core/stores/sqlx" {
							p.db = field.Names[0].Name
						}
						if sel.Sel.Name == "Producer" && strings.HasSuffix(ip, "/common/producer") {
							p.out = field.Names[0].Name
							p.producer = ip
						}
					}
				}
			}
		}
	}
	if deps["mysql"] && deps["asynq"] && p.model.bind(&p) {
		p.broken = !p.model.scan || !p.model.consume || (p.model.scheduled && !p.model.lease)
	} else if len(tables) == 1 && len(boxes) == 1 && deps["mysql"] && deps["asynq"] {
		for k := range tables {
			p.table = k
		}
		for k := range boxes {
			p.box = k
		}
	}
	for k := range deps {
		p.deps = append(p.deps, k)
	}
	sort.Strings(p.deps)
	return p
}
func (p plan92) ready() bool {
	return p.db != "" && p.out != "" && p.table != "" && p.box != "" && p.table != p.box
}
func (p plan92) render(name string) []byte {
	src := recoveryTemplate
	if p.model.inbox != "" {
		src = p.model.template()
	}
	return p.expand(src, name)
}
func (p plan92) expand(src, name string) []byte {
	return []byte(strings.NewReplacer("@INBOX@", p.model.inbox, "@PKG@", p.pkg, "@HANDLER@", p.handler, "@DB@", p.db, "@OUT@", p.out, "@PRODUCER@", strconv.Quote(p.producer), "@TABLE@", p.table, "@BOX@", p.box, "@TEST@", name).Replace(src))
}
func Plan92(dir, file string) error {
	b, err := readBundle(dir, file)
	if err != nil {
		return err
	}
	if fp := detect95(b.files[b.target]); fp.ready() {
		fmt.Printf("dependencies=mysql,redis recovery=true handler=RunLeased renewal=%t fencing=%t\n", fp.renew, fp.fence)
		return nil
	}
	p := discover92(b)
	fmt.Printf("dependencies=%s recovery=%t handler=%s business=%s outbox=%s\n", strings.Join(p.deps, ","), p.ready(), p.handler, p.table, p.box)
	sort.Strings(p.model.models)
	fmt.Printf("models=%v inbox=%s scanner=%t consumer=%t unresolved=%t\n", p.model.models, p.model.inbox, p.model.scan, p.model.consume, p.model.unsafe)
	if p.model.scheduled {
		fmt.Printf("schedule=true lease_calls=%t\n", p.model.lease)
	}
	sort.Strings(p.model.orm)
	fmt.Printf("orm_tables=%v\n", p.model.orm)
	if !p.ready() {
		fmt.Println("requires ProcessTask with sqlx.SqlConn + producer.Producer, TransactCtx, Payload, Publish and supported MySQL business/outbox or tenant-scoped business/outbox/inbox model")
	}
	return nil
}
