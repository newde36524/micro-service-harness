package memory

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"maps"
	"os"
	"path"
	"strings"
	"time"

	"github.com/newde36524/micro-service-harness/internal/induction"
)

const branchSchema = stackSchema + pathSchema + `
CREATE TABLE IF NOT EXISTS m88_turns(root TEXT,session TEXT,turn TEXT,created INTEGER,PRIMARY KEY(root,session,turn));
CREATE TABLE IF NOT EXISTS m88_before(root TEXT,session TEXT,turn TEXT,file TEXT,pathid TEXT,keys TEXT,PRIMARY KEY(root,session,turn,file),FOREIGN KEY(root,session,turn) REFERENCES m88_turns ON DELETE CASCADE);
CREATE TABLE IF NOT EXISTS m88_gaps(root TEXT,session TEXT,turn TEXT,file TEXT,code TEXT,suite TEXT,branch TEXT,line INTEGER,fn TEXT,output TEXT,state TEXT,first INTEGER,last INTEGER,created INTEGER DEFAULT(unixepoch()),PRIMARY KEY(root,session,turn));
CREATE TABLE IF NOT EXISTS m88_blocks(root TEXT,session TEXT,turn TEXT,fn TEXT,line INTEGER,col INTEGER,hits INTEGER,selected INTEGER,PRIMARY KEY(root,session,turn,line,col));
CREATE INDEX IF NOT EXISTS m88_cache ON m88_gaps(root,file,code,suite);
`

var avoidBranches = rx("(?i)仅修改|仅改|仅允许|只改|只修改|只写|只能|仅写|仅在|只允许|不要写测试|不得新增|不添加|不要添加|无需新增|不新增|不要新增|不要创建|不增加|不创建|禁止新增|不允许新增|不改其他|不要改其他|不写测试|不补测试|不用测试|无需测试|不要补|禁止补|不写文件|不改文件|请勿修改|不要改动|只读|评审|审查代码|no tests?|without tests?|do not|don.t|only (edit|change|modify|write)|edit only|no additional|no new files")

func wantsBranches(prompt string) bool {
	return !skipRuntime.MatchString(prompt) && !skipGuard.MatchString(strings.ToLower(prompt)) && !avoidBranches.MatchString(prompt)
}

type branchPoint struct {
	key, fn, replacement  string
	line, col, start, end int
}

func branchHash(b []byte) string { return fmt.Sprintf("%x", sha256.Sum256(b)) }
func branchPoints(data []byte) ([]branchPoint, string) {
	fs := token.NewFileSet()
	f, err := parser.ParseFile(fs, "impl.go", data, parser.SkipObjectResolution)
	if err != nil || ast.IsGenerated(f) || bytes.Contains(data, []byte("Code generated")) || bytes.Contains(data, []byte("//line ")) {
		return nil, ""
	}
	var points []branchPoint
	for _, d := range f.Decls {
		fn, ok := d.(*ast.FuncDecl)
		if !ok || fn.Body == nil || fn.Name.Name == "init" || fn.Name.Name == "main" {
			continue
		}
		pos := func(p token.Pos) token.Position { return fs.PositionFor(p, false) }
		add := func(kind string, cond ast.Node, stmts []ast.Stmt) {
			if len(stmts) == 0 || len(points) >= 64 {
				return
			}
			r, ok := stmts[len(stmts)-1].(*ast.ReturnStmt)
			if !ok || len(r.Results) == 0 {
				return
			}
			for _, value := range r.Results {
				replacement := ""
				switch v := value.(type) {
				case *ast.Ident:
					switch v.Name {
					case "false", "true":
						replacement = "!" + v.Name
					case "err":
						replacement = "nil"
					}
				case *ast.UnaryExpr:
					if lit, ok := v.X.(*ast.BasicLit); ok && lit.Kind == token.INT && v.Op == token.SUB && lit.Value != "0" {
						replacement = "0"
					}
				case *ast.BasicLit:
					switch v.Kind {
					case token.INT:
						replacement = "0"
						if v.Value == "0" {
							replacement = "1"
						}
					case token.STRING:
						replacement = `""`
						if v.Value == `""` || v.Value == "``" {
							replacement = `"x"`
						}
					}
				}
				if replacement == "" {
					continue
				}
				var buf bytes.Buffer
				fmt.Fprintf(&buf, "%s/%s/", fn.Name.Name, kind)
				if fn.Recv != nil {
					_ = format.Node(&buf, fs, fn.Recv.List[0].Type)
				}
				if cond != nil {
					_ = format.Node(&buf, fs, cond)
				}
				_ = format.Node(&buf, fs, r)
				p := pos(r.Pos())
				points = append(points, branchPoint{branchHash(buf.Bytes()), fn.Name.Name, replacement, p.Line, p.Column, pos(value.Pos()).Offset, pos(value.End()).Offset})
				break
			}
		}
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			switch v := n.(type) {
			case *ast.FuncLit:
				return false
			case *ast.IfStmt:
				add("if", v.Cond, v.Body.List)
				if b, ok := v.Else.(*ast.BlockStmt); ok {
					add("else", v.Cond, b.List)
				}
			case *ast.CaseClause:
				add("case", v, v.Body)
			}
			return true
		})
	}
	return points, f.Name.Name
}

func branchBefore(tx *sql.Tx, e Event, f induction.Facts) error {
	file := f.LocalPath
	if strings.HasPrefix(file, "apps/") && strings.Contains(file, "/internal/handler/") {
		return nil
	}
	if !runtimePath.MatchString(file) || strings.HasSuffix(file, "_test.go") || strings.Contains("/"+file, "/vendor/") || strings.Contains("/"+file, "/testdata/") {
		return nil
	}
	var armed bool
	if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM m88_turns WHERE root=? AND session=? AND turn=?)", e.Root, e.Session, e.Turn).Scan(&armed); err != nil || !armed {
		return err
	}
	keys := ""
	if f.Digest != "missing" {
		root, err := os.OpenRoot(e.Dir)
		if err != nil {
			return nil
		}
		defer root.Close()
		data, err := root.ReadFile(file)
		if err != nil || branchHash(data) != f.Digest {
			return nil
		}
		points, pkg := branchPoints(data)
		if pkg == "" {
			return nil
		}
		if stackEligible(file) {
			for _, p := range stackSites(data) {
				keys += p.key() + ","
			}
		}
		for _, p := range logicPoints(data) {
			keys += p.key + ","
		}
		for _, p := range points {
			keys += p.key + ","
		}
	}
	_, err := tx.Exec("INSERT OR IGNORE INTO m88_before VALUES(?,?,?,?,?,?)", e.Root, e.Session, e.Turn, file, f.PathID, keys)
	return err
}

// Cover profiles report basic blocks, not full decision coverage. Only use
// a counter that actually contains the return statement's byte position.
func branchHits(profile []byte, target string, p branchPoint) int {
	hits := -1
	for _, raw := range bytes.Split(profile, []byte("\n")) {
		file, rest, ok := strings.Cut(string(raw), ":")
		if !ok || path.Base(file) != path.Base(target) {
			continue
		}
		var a, b, c, d, n, count int
		if got, _ := fmt.Sscanf(rest, "%d.%d,%d.%d %d %d", &a, &b, &c, &d, &n, &count); got != 6 || n < 1 || count < 0 {
			continue
		}
		if (p.line > a || p.line == a && p.col >= b) && (p.line < c || p.line == c && p.col < d) {
			if hits >= 0 {
				return -1
			}
			hits = count
		}
	}
	return hits
}

type branchJob struct {
	file, code, suite, key, fn, output, turn, state string
	line                                            int
	first                                           int64
}

func (j branchJob) name() string { return "TestBranch" + j.key[:12] }

func (s *Store) BranchStop(e Event) (string, string, error) {
	if e.StopID == 0 {
		return "", "", nil
	}
	var j branchJob
	err := s.QueryRow(`SELECT t.turn,coalesce(g.state,''),coalesce(g.file,''),coalesce(g.code,''),coalesce(g.suite,''),coalesce(g.branch,''),coalesce(g.fn,''),coalesce(g.output,''),coalesce(g.line,0),coalesce(g.first,0)
 FROM m88_turns t JOIN m86_auto x ON x.root=t.root LEFT JOIN m88_gaps g USING(root,session,turn)
 WHERE t.root=?1 AND t.session=?2 AND x.dir=?3 AND t.created>unixepoch()-3600 AND t.turn=(SELECT turn FROM events WHERE root=?1 AND session=?2 AND kind='UserPromptSubmit' ORDER BY id DESC LIMIT 1)
 AND (t.turn=?4 OR (g.state='requested' AND ?5))`, e.Root, e.Session, e.Dir, e.Turn, e.Active).Scan(&j.turn, &j.state, &j.file, &j.code, &j.suite, &j.key, &j.fn, &j.output, &j.line, &j.first)
	if err == sql.ErrNoRows {
		return "", "", nil
	}
	if err != nil {
		return "", "", err
	}
	if j.state == "requested" {
		if ok, er := s.queueStack(e, j); ok || er != nil {
			return "", "[harness-m9] 已提交本地复检，可用 harness runtime stack 查看。", er
		}
		state, er := s.verifyPath(e, j)
		version := "m89"
		if er != nil {
			return "", "", er
		}
		if state == "" {
			version = "m88"
			state = s.checkSupplement(e, j)
		}
		res, er := s.Exec("UPDATE m88_gaps SET state=?,last=? WHERE root=? AND session=? AND turn=? AND state='requested'", state, e.StopID, e.Root, e.Session, j.turn)
		if er != nil {
			return "", "", er
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return "", "", nil
		}
		if version == "m89" {
			_ = s.QueryRow("SELECT file FROM m89_paths WHERE root=? AND session=? AND turn=? AND selected=1", e.Root, e.Session, j.turn).Scan(&j.file)
		}
		return "", fmt.Sprintf("[harness-%s] %s %s:%d %s", version, state, j.file, j.line, j.output), nil
	}
	if j.state != "" || e.Active {
		return "", "", nil
	}
	if reason, handled, er := s.stackRequest(e); handled || er != nil {
		if reason == queued92 {
			return "", reason, er
		}
		return reason, "", er
	}
	if reason, handled, er := s.scanPaths(e); handled || er != nil {
		return reason, "", er
	}
	var old string
	err = s.QueryRow(`SELECT b.file,b.keys,json_extract(c.after,'$.Digest') FROM m88_before b JOIN m6_changes c USING(root,session,turn)
 WHERE b.root=? AND b.session=? AND b.turn=? AND json_extract(c.after,'$.PathID')=b.pathid AND c.proof IS NOT NULL
 ORDER BY c.proof DESC LIMIT 1`, e.Root, e.Session, e.Turn).Scan(&j.file, &old, &j.code)
	if err == sql.ErrNoRows {
		return "", "", nil
	}
	if err != nil {
		return "", "", err
	}
	b, er := readBundle(e.Dir, j.file)
	if er != nil || b.code != j.code {
		return "", "", nil
	}
	j.suite = b.suite
	points, pkg := branchPoints(b.files[b.target])
	var candidates []branchPoint
	for _, p := range points {
		if !strings.Contains(old, p.key) {
			candidates = append(candidates, p)
		}
	}
	if len(candidates) == 0 {
		return "", "", nil
	}
	var cached bool
	if er = s.QueryRow("SELECT EXISTS(SELECT 1 FROM m88_gaps WHERE root=? AND file=? AND code=? AND suite=? AND created>unixepoch()-604800)", e.Root, j.file, j.code, j.suite).Scan(&cached); er != nil || cached {
		return "", "", er
	}
	var profile []byte
	result := runGoBundle(b, "", 6*time.Second, &profile)
	j.state = "unknown"
	chosen := -1
	counts := make([]int, len(candidates))
	if result.State == "pass" {
		covered := 0
		for i, p := range candidates {
			count := branchHits(profile, b.target, p)
			counts[i] = count
			if count > 0 {
				covered++
				continue
			}
			if count < 0 || j.state == "requested" {
				continue
			}
			j.key, j.line, j.fn = p.key, p.line, p.fn
			j.output = path.Join(path.Dir(j.file), "harnessbranch"+p.key[:12]+"_test.go")
			if _, exists := b.files[path.Join(b.pkg, path.Base(j.output))]; exists {
				continue
			}
			root, openErr := os.OpenRoot(e.Dir)
			if openErr != nil {
				return "", "", nil
			}
			_, statErr := root.Lstat(j.output)
			root.Close()
			if !os.IsNotExist(statErr) {
				continue
			}
			chosen = i
			j.state = "requested"
		}
		if j.state != "requested" {
			j.line = 0
			j.fn = ""
			j.key = ""
			j.output = ""
		}
		if covered == len(candidates) {
			j.state = "covered"
		}
	}
	current, er := readBundle(e.Dir, j.file)
	if er != nil || current.suite != b.suite || current.code != b.code {
		return "", "", nil
	}
	tx, er := s.Begin()
	if er != nil {
		return "", "", er
	}
	defer tx.Rollback()
	res, er := tx.Exec(`INSERT OR IGNORE INTO m88_gaps(root,session,turn,file,code,suite,branch,line,fn,output,state,first) SELECT ?,?,?,?,?,?,?,?,?,?,?,? WHERE EXISTS(SELECT 1 FROM m86_auto WHERE root=?1 AND dir=?13) AND NOT EXISTS(SELECT 1 FROM m64_stops m JOIN events v ON v.id=m.event WHERE v.root=?1 AND v.session=?2 AND v.turn=?3 AND m.decision='block')`, e.Root, e.Session, j.turn, j.file, j.code, j.suite, j.key, j.line, j.fn, j.output, j.state, e.StopID, e.Dir)
	if er != nil {
		return "", "", er
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return "", "", nil
	}
	if result.State == "pass" {
		for i, p := range candidates {
			if _, er = tx.Exec("INSERT INTO m88_blocks VALUES(?,?,?,?,?,?,?,?)", e.Root, e.Session, j.turn, p.fn, p.line, p.col, counts[i], i == chosen); er != nil {
				return "", "", er
			}
		}
	}
	if j.state != "requested" {
		return "", "", tx.Commit()
	}
	if _, er = tx.Exec("UPDATE m64_stops SET decision='block' WHERE event=?", e.StopID); er != nil {
		return "", "", er
	}
	reason := fmt.Sprintf("[harness-m88] 包测试未执行 %s:%d 的 %s 返回分支。请在当前会话仅新增 %s，包名 %s，写一个名为 %s 的 Go 测试，构造触发该分支的输入并断言实际返回值。不得修改实现和已有测试，不运行命令验证，由 Stop 自动复检。与用户限制冲突则跳过。", j.file, j.line, j.fn, j.output, pkg, j.name())
	return reason, "", tx.Commit()
}

func (s *Store) checkSupplement(e Event, j branchJob) string {
	b, err := readBundle(e.Dir, j.file)
	if err != nil || b.code != j.code {
		return "stale"
	}
	out := path.Join(b.pkg, path.Base(j.output))
	data := b.files[out]
	if len(data) == 0 {
		return "missing"
	}
	original, err := readFilteredBundle(e.Dir, j.file, "", map[string]bool{j.output: true})
	if err != nil || original.suite != j.suite || original.code != j.code {
		return "stale"
	}
	for k, v := range b.files {
		if k != out && !bytes.Equal(v, original.files[k]) {
			return "stale"
		}
	}
	points, pkg := branchPoints(b.files[b.target])
	if state := s.validateAdded(e, j, pkg, data); state != "" {
		return state
	}
	deadline := time.Now().Add(8 * time.Second)
	for _, p := range points {
		if p.key != j.key || p.line != j.line {
			continue
		}
		var profile []byte
		base := runGoBundle(b, j.name(), time.Until(deadline), &profile)
		if base.State != "pass" {
			return "baseline_failed"
		}
		if branchHits(profile, b.target, p) <= 0 {
			return "missed"
		}
		mutant := b
		mutant.files = maps.Clone(b.files)
		src := b.files[b.target]
		mutant.files[b.target] = []byte(string(src[:p.start]) + p.replacement + string(src[p.end:]))
		changed := runBundle(mutant, j.name(), time.Until(deadline))
		if changed.State == "pass" {
			return "survived"
		}
		if changed.State != "fail" || !changed.asserted || changed.Cases != base.Cases {
			return "unverified"
		}
		var control []byte
		if runGoBundle(b, "", time.Until(deadline), &control).State != "pass" || branchHits(control, b.target, p) <= 0 {
			return "unstable"
		}
		after, er := readBundle(e.Dir, j.file)
		if er != nil || after.suite != b.suite || after.code != b.code {
			return "stale"
		}
		return "verified"
	}
	return "stale"
}

func (s *Store) validateAdded(e Event, j branchJob, pkg string, data []byte) string {
	out := j.output
	var altered bool
	if er := s.QueryRow(`SELECT EXISTS(SELECT 1 FROM m6_changes WHERE root=? AND session=? AND proof>? AND json_extract(after,'$.PathID') NOT IN (?,?))`, e.Root, e.Session, j.first, branchHash([]byte(j.output)), branchHash([]byte(j.file))).Scan(&altered); er != nil || altered {
		return "stale"
	}
	tree, err := parser.ParseFile(token.NewFileSet(), out, data, 0)
	if err != nil || tree.Name.Name != pkg || len(data) > 16384 || bytes.Contains(data, []byte("//go:")) {
		return "invalid"
	}
	tests := 0
	for _, decl := range tree.Decls {
		if imp, ok := decl.(*ast.GenDecl); ok && imp.Tok == token.IMPORT {
			continue
		}
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Recv != nil || fn.Name.Name != j.name() {
			return "invalid"
		}
		tests++
	}
	if tests != 1 {
		return "invalid"
	}
	return ""
}
func (s *Store) BranchReport(root string) error {
	if err := s.pathReport(root); err != nil {
		return err
	}
	rows, err := s.Query("SELECT g.file,coalesce(b.line,g.line),coalesce(b.fn,g.fn),CASE WHEN b.selected=1 THEN g.output ELSE '' END,CASE WHEN b.selected=1 OR b.line IS NULL THEN g.state WHEN b.hits=0 THEN 'uncovered' WHEN b.hits>0 THEN 'covered' ELSE 'unknown' END,g.first,coalesce(g.last,0) FROM m88_gaps g LEFT JOIN m88_blocks b USING(root,session,turn) WHERE g.root=? AND NOT EXISTS(SELECT 1 FROM m89_paths p WHERE p.root=g.root AND p.session=g.session AND p.turn=g.turn) ORDER BY g.first DESC,b.line,b.col LIMIT 60", root)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var file, fn, out, state string
		var line, first, last int
		if err = rows.Scan(&file, &line, &fn, &out, &state, &first, &last); err != nil {
			return err
		}
		fmt.Printf("%s %s:%d %s %s stop=%d/%d\n", state, file, line, fn, out, first, last)
	}
	return rows.Err()
}
