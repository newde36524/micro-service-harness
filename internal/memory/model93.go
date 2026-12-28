package memory

import (
	_ "embed"
	"go/ast"
	"go/token"
	"reflect"
	"sort"
	"strconv"
	"strings"
)

//go:embed recovery93.gotmpl
var recovery93 string

//go:embed recovery94.gotmpl
var recovery94 string

const proof94 = "h94:instances=2 cron=1 contention=1 crash=1 takeover=1 replay=1 published=1 receipts=1 applied=17"

type schema93 struct {
	scheduled, lease              bool
	columns                       map[string]string
	payload                       map[string]string
	orm                           []string
	hasScan, hasConsume           bool
	inserts                       map[string]string
	models                        []string
	inbox                         string
	scan, consume, worker, unsafe bool
}

var id93 = rx("^[a-zA-Z_][a-zA-Z0-9_]{0,62}$")
var sql93 = rx("(?i)^\\s*INSERT\\s+INTO\\s+[`]?([a-z0-9_]+)[`]?\\s*\\(([a-z0-9_, \\t`]+)\\)")

func (s *schema93) add(table string, cols []string) {
	if !id93.MatchString(table) || len(cols) == 0 {
		s.unsafe = true
		return
	}
	for i, v := range cols {
		cols[i] = strings.Trim(strings.TrimSpace(v), "`")
		if !id93.MatchString(cols[i]) {
			s.unsafe = true
			return
		}
	}
	sort.Strings(cols)
	key := strings.Join(cols, ",")
	if s.inserts == nil {
		s.inserts = map[string]string{}
	}
	if prev := s.inserts[table]; prev != "" && prev != key {
		s.unsafe = true
	}
	s.inserts[table] = key
}

// Resolve only bounded constant expressions. Do not execute builders or configuration.
func (s *schema93) read(f *ast.File, names map[string]string, deps map[string]bool, siblings []string, files map[string]*ast.File) {
	constants := map[string]ast.Expr{}
	for _, name := range siblings {
		for _, decl := range files[name].Decls {
			if g, ok := decl.(*ast.GenDecl); ok && g.Tok == token.CONST {
				for _, sp := range g.Specs {
					v := sp.(*ast.ValueSpec)
					for i, n := range v.Names {
						if i < len(v.Values) {
							constants[n.Name] = v.Values[i]
						}
					}
				}
			}
		}
	}
	// Only follow single-assignment SQL expressions within their declaring function.
	locals := map[*ast.Ident]ast.Expr{}
	for _, decl := range f.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Body == nil {
			continue
		}
		assigned := map[string]ast.Expr{}
		counts := map[string]int{}
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			if a, ok := n.(*ast.AssignStmt); ok {
				for i, lhs := range a.Lhs {
					if id, ok := lhs.(*ast.Ident); ok {
						counts[id.Name]++
						if len(a.Lhs) == len(a.Rhs) && a.Tok == token.DEFINE {
							assigned[id.Name] = a.Rhs[i]
						}
					}
				}
			}
			return true
		})
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			if id, ok := n.(*ast.Ident); ok && counts[id.Name] > 0 {
				locals[id] = nil
				if v := assigned[id.Name]; counts[id.Name] == 1 && v != nil && v.End() < id.Pos() {
					locals[id] = v
				}
			}
			return true
		})
	}
	budget := 4096
	var value func(ast.Expr, int) string
	value = func(expr ast.Expr, d int) string {
		budget--
		if d > 12 || budget < 0 {
			return ""
		}
		switch x := expr.(type) {
		case *ast.Ident:
			if v, ok := locals[x]; ok {
				return value(v, d+1)
			}
			return value(constants[x.Name], d+1)
		case *ast.BasicLit:
			if x.Kind == token.STRING && len(x.Value) < 4096 {
				v, _ := strconv.Unquote(x.Value)
				return v
			}
		case *ast.BinaryExpr:
			if x.Op == token.ADD {
				a, b := value(x.X, d+1), value(x.Y, d+1)
				if a != "" && b != "" && len(a)+len(b) < 4096 {
					return a + b
				}
			}
		case *ast.CallExpr:
			sel, ok := x.Fun.(*ast.SelectorExpr)
			if !ok || sel.Sel.Name != "Sprintf" || len(x.Args) < 2 {
				return ""
			}
			a, ok := sel.X.(*ast.Ident)
			if !ok || names[a.Name] != "fmt" {
				return ""
			}
			format := value(x.Args[0], d+1)
			if strings.Count(format, "%s") != len(x.Args)-1 {
				return ""
			}
			for _, arg := range x.Args[1:] {
				v := value(arg, d+1)
				if !id93.MatchString(v) {
					return ""
				}
				format = strings.Replace(format, "%s", v, 1)
			}
			return format
		}
		return ""
	}
	ast.Inspect(f, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.KeyValueExpr:
			if key, ok := x.Key.(*ast.Ident); ok && key.Name == "table" {
				if v := strings.Trim(value(x.Value, 0), "`"); id93.MatchString(v) {
					s.orm = append(s.orm, v)
				}
			}
		case *ast.StructType:
			var cols []string
			jsonNames := map[string]string{}
			for _, field := range x.Fields.List {
				if field.Tag == nil {
					continue
				}
				tag, _ := strconv.Unquote(field.Tag.Value)
				col := strings.Split(reflect.StructTag(tag).Get("db"), ",")[0]
				if col == "" {
					for _, v := range strings.Split(reflect.StructTag(tag).Get("gorm"), ";") {
						if strings.HasPrefix(v, "column:") {
							col = strings.TrimPrefix(v, "column:")
						}
					}
				}
				if id93.MatchString(col) {
					cols = append(cols, col)
					if len(field.Names) == 1 {
						name := strings.Split(reflect.StructTag(tag).Get("json"), ",")[0]
						if name == "" {
							name = field.Names[0].Name
						}
						if id93.MatchString(name) {
							jsonNames[col] = name
						}
					}
				}
			}
			if len(cols) > 0 {
				sort.Strings(cols)
				s.models = append(s.models, strings.Join(cols, ","))
				if len(cols) == 4 && (jsonNames["sent"] != "" || jsonNames["published"] != "") && (jsonNames["amount"] != "" || jsonNames["amount_cents"] != "") {
					if s.payload != nil {
						s.unsafe = true
					}
					s.payload = jsonNames
				}
			}
		case *ast.CallExpr:
			sel, ok := x.Fun.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			if sel.Sel.Name == "Table" && len(x.Args) > 0 && deps["gorm"] {
				if v := value(x.Args[0], 0); id93.MatchString(v) {
					s.orm = append(s.orm, v)
				}
			}
			if sel.Sel.Name == "Suffix" && len(x.Args) > 0 && strings.Contains(strings.ToUpper(value(x.Args[0], 0)), "ON DUPLICATE KEY UPDATE") {
				deps["mysql"] = true
			}
			if sel.Sel.Name == "Columns" {
				call, ok := sel.X.(*ast.CallExpr)
				if !ok || len(call.Args) != 1 {
					return true
				}
				ins, ok := call.Fun.(*ast.SelectorExpr)
				if !ok || ins.Sel.Name != "Insert" {
					return true
				}
				a, ok := ins.X.(*ast.Ident)
				if !ok || names[a.Name] != "github.com/Masterminds/squirrel" {
					return true
				}
				var cols []string
				for _, arg := range x.Args {
					cols = append(cols, value(arg, 0))
				}
				s.add(value(call.Args[0], 0), cols)
			}
			if sel.Sel.Name == "ExecCtx" && len(x.Args) > 1 {
				v := value(x.Args[1], 0)
				if m := sql93.FindStringSubmatch(v); m != nil {
					s.add(m[1], strings.Split(m[2], ","))
				}
				if strings.Contains(strings.ToUpper(v), "ON DUPLICATE KEY UPDATE") {
					deps["mysql"] = true
				}
			}
		}
		return true
	})
}
func (s *schema93) bind(p *plan92) bool {
	if !s.hasScan || !s.hasConsume || s.unsafe || len(s.inserts) != 3 || !s.worker {
		return false
	}
	var order, box, inbox string
	s.columns = map[string]string{}
	aliases := map[string]string{"org_id": "tenant_id", "event_id": "id", "amount_cents": "amount", "applied_cents": "applied", "published": "sent"}
	for t, k := range s.inserts {
		cols := strings.Split(k, ",")
		for i, v := range cols {
			role := aliases[v]
			if role == "" {
				role = v
			}
			if prev := s.columns[role]; prev != "" && prev != v {
				return false
			}
			s.columns[role] = v
			cols[i] = role
		}
		sort.Strings(cols)
		k = strings.Join(cols, ",")
		switch k {
		case "amount,applied,id,tenant_id":
			order = t
		case "amount,id,sent,tenant_id":
			box = t
		case "id,tenant_id":
			inbox = t
		}
	}
	if order == "" || box == "" || inbox == "" {
		return false
	}
	for _, role := range []string{"tenant_id", "id", "amount"} {
		if s.payload[s.columns[role]] == "" {
			return false
		}
	}
	p.table = order
	p.box = box
	s.inbox = inbox
	return true
}
func (s *schema93) methods(f *ast.File, receiver string) {
	hasRunner := false
	for _, d := range f.Decls {
		fn, ok := d.(*ast.FuncDecl)
		if ok && fn.Recv == nil && fn.Name.Name == "RegisterCompensation" && fn.Type.Params.NumFields() == 3 && fn.Type.Results.NumFields() == 2 {
			s.scheduled = true
		}
		if !ok || fn.Recv == nil || fn.Body == nil {
			continue
		}
		ptr, ok := fn.Recv.List[0].Type.(*ast.StarExpr)
		if !ok {
			continue
		}
		t, ok := ptr.X.(*ast.Ident)
		if !ok || t.Name != receiver {
			continue
		}
		calls := map[string]bool{}
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			if c, ok := n.(*ast.CallExpr); ok {
				if sel, ok := c.Fun.(*ast.SelectorExpr); ok {
					calls[sel.Sel.Name] = true
				}
			}
			return true
		})
		switch fn.Name.Name {
		case "RunCompensation":
			hasRunner = fn.Type.Params.NumFields() == 3 && fn.Type.Results.NumFields() == 2
			s.lease = calls["NewRedisLock"] && calls["SetExpire"] && calls["AcquireCtx"] && calls["ReleaseCtx"] && calls["ScanPending"]
		case "ScanPending":
			s.hasScan = fn.Type.Params.NumFields() == 1 && fn.Type.Results.NumFields() == 1
			s.scan = calls["Pending"] && (calls["deliver"] || calls["Publish"])
		case "Consume":
			s.hasConsume = fn.Type.Params.NumFields() == 2 && fn.Type.Results.NumFields() == 1
			s.consume = calls["Claim"] && calls["Apply"] && calls["TransactCtx"]
		case "deliver":
			s.worker = calls["Publish"] && calls["TaskID"]
		}
	}
	s.scheduled = s.scheduled && hasRunner
}

func (s schema93) template() string {
	src := recovery93
	if s.scheduled {
		src = strings.Replace(src, "func @TEST@(t *testing.T) {", `func @TEST@(t *testing.T) {
 if role:=os.Getenv("H94_ROLE");role!=""{child94(t,role,os.Getenv("H94_QUEUE"));return}
 `, 1)
		before, rest, _ := strings.Cut(src, "// local scan start")
		_, after, _ := strings.Cut(rest, "// local scan end")
		src = before + `schedule94(t,out)
 if number("SELECT COUNT(*) FROM @BOX@ WHERE @sent@=1")!=1{t.Fatal("h94:unconfirmed")}
 ` + after
		src = strings.Replace(src, "h93:archived=1 retries=1 ticks=2 published=1 deliveries=3 receipts=1 applied=17 rollback=1", proof94, 1)
	}
	for role, col := range s.columns {
		src = strings.ReplaceAll(src, "@"+role+"@", col)
	}
	for key, role := range map[string]string{"tenant": "tenant_id", "id": "id", "amount": "amount"} {
		tag := "`json:" + strconv.Quote(s.payload[s.columns[role]]) + "`"
		src = strings.ReplaceAll(src, "@"+key+"JSON@", tag)
	}
	return src
}
