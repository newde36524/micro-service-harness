package memory

import (
	"bytes"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"path"
	"strconv"
	"strings"
)

// stackSite describes one framework invariant. Source and replacement text
// are transient, never persisted in the event database.
type stackSite struct {
	Kind, Function string
	Line           int
	Broken         bool
	start, end     int
	replacement    string
}

func (p stackSite) key() string {
	return branchHash([]byte("m90/" + p.Kind + "/" + p.Function + "/" + strconv.FormatBool(p.Broken)))
}

var stackAdvice = map[string]string{
	"mysql.once":     "重复业务键不得再次投递，验证 RowsAffected 新增行判断",
	"mysql.rollback": "业务拒绝后返回错误，验证已执行的写入被回滚",
	"grpc.context":   "ServiceContext 的 RPC 必须传递当前请求或任务上下文。验证取消或元数据透传",
	"asynq.retry":    "ProcessTask 的失败分支须返回错误以便重试，验证失败不会被吞掉",
	"sqlx.session":   "TransactCtx 回调内使用传入的 sqlx.Session 读写，验证失败回滚",
	"sqlx.publish":   "只在事务提交成功后投递，回滚或提交失败时不得投递。验证成功一次、失败零次和重复请求",
	"sqlx.rpc":       "事务内不得调用 RPC。将依赖读取移到事务前，结果通知放到提交成功后",
}

func stackEligible(file string) bool {
	return !strings.HasSuffix(file, "_test.go") && !strings.HasSuffix(file, "_gen.go") &&
		((strings.HasPrefix(file, "apps/") && strings.Contains(file, "/internal/logic/")) || strings.HasPrefix(file, "internal/model/"))
}
func stackSites(data []byte) []stackSite {
	fs := token.NewFileSet()
	f, err := parser.ParseFile(fs, "target.go", data, parser.ParseComments|parser.SkipObjectResolution)
	if err != nil || ast.IsGenerated(f) {
		return nil
	}
	imports := map[string]string{}
	for _, im := range f.Imports {
		ip, _ := strconv.Unquote(im.Path.Value)
		name := path.Base(ip)
		if im.Name != nil {
			name = im.Name.Name
		}
		imports[ip] = name
	}
	render := func(n ast.Node) string { var b bytes.Buffer; _ = format.Node(&b, fs, n); return b.String() }
	off := func(pos token.Pos) int { return fs.PositionFor(pos, false).Offset }
	var sites []stackSite
	for _, d := range f.Decls {
		fn, ok := d.(*ast.FuncDecl)
		if !ok || fn.Body == nil {
			continue
		}
		name := fn.Name.Name
		if fn.Recv != nil {
			name = render(fn.Recv.List[0].Type) + "." + name
		}
		add := func(kind string, node ast.Node, bad bool, repl string) {
			sites = append(sites, stackSite{kind, name, fs.PositionFor(node.Pos(), false).Line, bad, off(node.Pos()), off(node.End()), repl})
		}
		ctx := imports["context"]
		queue := imports["github.com/hibiken/asynq"]
		sqlx := imports["github.com/zeromicro/go-zero/core/stores/sqlx"]
		task := fn.Name.Name == "ProcessTask" && queue != "" && strings.Contains(render(fn.Type), queue+".Task")
		type transaction struct {
			body          *ast.BlockStmt
			conn, session string
			end           token.Pos
		}
		var txs []transaction
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			c, ok := n.(*ast.CallExpr)
			if !ok || sqlx == "" || len(c.Args) != 2 {
				return true
			}
			sel, ok := c.Fun.(*ast.SelectorExpr)
			if !ok || sel.Sel.Name != "TransactCtx" {
				return true
			}
			cb, ok := c.Args[1].(*ast.FuncLit)
			if !ok {
				return true
			}
			for _, p := range cb.Type.Params.List {
				if render(p.Type) == sqlx+".Session" && len(p.Names) == 1 {
					txs = append(txs, transaction{cb.Body, render(sel.X), p.Names[0].Name, c.End()})
				}
			}
			return true
		})
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			c, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			sel, ok := c.Fun.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			recv, method := render(sel.X), sel.Sel.Name
			rpc := strings.HasSuffix(recv, "RPC") && strings.Contains(recv, "svcCtx.")
			if rpc && ctx != "" && len(c.Args) > 0 {
				arg := render(c.Args[0])
				add("grpc.context", c.Args[0], arg == ctx+".Background()" || arg == ctx+".TODO()", ctx+".Background()")
			}
			publish := method == "Publish" || method == "DelayedPublish" || method == "Enqueue" || method == "EnqueueContext"
			for _, tx := range txs {
				inside := tx.body.Pos() < c.Pos() && c.End() < tx.body.End()
				if inside && rpc {
					add("sqlx.rpc", c, true, "")
				}
				if publish && (inside || c.Pos() > tx.end) {
					repl := ""
					if method == "Publish" && len(c.Args) > 0 {
						// Suppress the publish in a disposable variant, leaving arguments evaluated.
						repl = "func(...any)error{return nil}" + string(data[off(c.Lparen):off(c.End())])
					}
					add("sqlx.publish", c, inside, repl)
				}
				if inside && (strings.HasPrefix(method, "Exec") || strings.HasPrefix(method, "Query")) && (recv == tx.conn || recv == tx.session) {
					// Never redirect a write to a real connection to test rollback.
					add("sqlx.session", sel.X, recv != tx.session, "")
				}
			}
			return true
		})
		if task {
			for _, tx := range txs {
				affected := map[string]bool{}
				upsert := strings.Contains(strings.ToUpper(render(tx.body)), "ON DUPLICATE KEY UPDATE")
				ast.Inspect(tx.body, func(n ast.Node) bool {
					switch x := n.(type) {
					case *ast.FuncLit:
						return false
					case *ast.AssignStmt:
						if len(x.Lhs) == 2 && len(x.Rhs) == 1 && strings.HasSuffix(render(x.Rhs[0]), ".RowsAffected()") {
							affected[render(x.Lhs[0])] = true
						}
					case *ast.BinaryExpr:
						if affected[render(x.X)] && x.Op == token.EQL && render(x.Y) == "1" {
							add("mysql.once", x, false, render(x.X)+" >= 0")
						} else if upsert && affected[render(x.X)] && x.Op == token.GEQ && render(x.Y) == "0" {
							add("mysql.once", x, true, "")
						}
					case *ast.ReturnStmt:
						if len(x.Results) == 1 && strings.HasPrefix(render(x.Results[0]), "errors.New(") {
							add("mysql.rollback", x.Results[0], false, "func(error)error{return nil}("+render(x.Results[0])+")")
						}
					}
					return true
				})
			}
		}
		if task {
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				if _, nested := n.(*ast.FuncLit); nested {
					return false
				}
				cond, ok := n.(*ast.IfStmt)
				if !ok || len(cond.Body.List) != 1 {
					return true
				}
				cmp, ok := cond.Cond.(*ast.BinaryExpr)
				if !ok || cmp.Op != token.NEQ || render(cmp.Y) != "nil" {
					return true
				}
				id, ok := cmp.X.(*ast.Ident)
				if !ok || !strings.HasSuffix(strings.ToLower(id.Name), "err") {
					return true
				}
				ret, ok := cond.Body.List[0].(*ast.ReturnStmt)
				if !ok || len(ret.Results) != 1 {
					return true
				}
				v := render(ret.Results[0])
				if v == "nil" || v == id.Name {
					add("asynq.retry", ret.Results[0], v == "nil", "nil")
				}
				return true
			})
		}
	}
	return sites
}
