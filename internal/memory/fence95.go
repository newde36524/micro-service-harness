package memory

import (
	_ "embed"
	"go/ast"
	"go/parser"
	"go/token"
	"strconv"
	"strings"
)

//go:embed recovery95.gotmpl
var recovery95 string

const proof95 = "h95:long=1 blocked=1 expired=1 takeover=1 stale_rejected=1 cancelled=1 owner_safe=1 result=43 timeout=1 lost_reply=1 crash=1"
const kind95 = "lease.fencing"

type plan95 struct {
	pkg                      string
	line                     int
	run, write, renew, fence bool
	ticker, sql              [2]int
	weakSQL                  string
}

func (p plan95) ready() bool  { return p.run && p.write && p.line > 0 }
func (p plan95) broken() bool { return !p.renew || !p.fence }

var expiry95 = rx(`(?i)valid_until\s*>\s*now\(6\)`)
var guard95 = rx(`(?i)\btoken\s*=\s*\?`)

func detect95(data []byte) plan95 {
	var p plan95
	if !strings.Contains(string(data), "RunLeased") {
		return p
	}
	fs := token.NewFileSet()
	f, err := parser.ParseFile(fs, "source.go", data, parser.ParseComments|parser.SkipObjectResolution)
	if err != nil || ast.IsGenerated(f) {
		return p
	}
	p.pkg = f.Name.Name
	offset := func(x ast.Node) [2]int {
		return [2]int{fs.PositionFor(x.Pos(), false).Offset, fs.PositionFor(x.End(), false).Offset}
	}
	for _, decl := range f.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Recv != nil || fn.Body == nil || fn.Type.Results.NumFields() != 1 {
			continue
		}
		switch fn.Name.Name {
		case "RunLeased":
			p.run = fn.Type.Params.NumFields() == 6
			p.line = fs.PositionFor(fn.Pos(), false).Line
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				c, ok := n.(*ast.CallExpr)
				if !ok || len(c.Args) != 1 {
					return true
				}
				sel, ok := c.Fun.(*ast.SelectorExpr)
				if !ok || sel.Sel.Name != "NewTicker" {
					return true
				}
				p.ticker = offset(c.Args[0])
				if expr, ok := c.Args[0].(*ast.BinaryExpr); ok && expr.Op == token.QUO {
					if lit, ok := expr.Y.(*ast.BasicLit); ok {
						v, _ := strconv.Atoi(lit.Value)
						base, valid := expr.X.(*ast.Ident)
						p.renew = valid && base.Name == "ttl" && v >= 3
					}
				}
				return true
			})
		case "WriteFenced":
			if fn.Type.Params.NumFields() != 5 {
				continue
			}
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				lit, ok := n.(*ast.BasicLit)
				if !ok || lit.Kind != token.STRING {
					return true
				}
				sql, _ := strconv.Unquote(lit.Value)
				lower := strings.ToLower(sql)
				if strings.Contains(lower, "update lease_jobs set result=") {
					p.write = true
					p.sql = offset(lit)
					p.fence = guard95.MatchString(sql) && expiry95.MatchString(sql)
					p.weakSQL = strconv.Quote(guard95.ReplaceAllString(sql, "token>=?"))
				}
				return true
			})
		}
	}
	return p
}
func (p plan95) mutate(src []byte, mode string) []byte {
	span, replacement := p.sql, p.weakSQL
	if mode == "renew" {
		span = p.ticker
		replacement = "time.Hour"
	}
	return []byte(string(src[:span[0]]) + replacement + string(src[span[1]:]))
}
