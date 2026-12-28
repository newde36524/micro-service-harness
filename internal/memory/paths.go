package memory

import (
	"bytes"
	"database/sql"
	"fmt"
	"maps"
	"os"
	"path"
	"strings"
	"sync"
	"time"
)

const pathSchema = `
CREATE TABLE IF NOT EXISTS m89_paths(root TEXT,session TEXT,turn TEXT,entry TEXT,file TEXT,fn TEXT,line INTEGER,col INTEGER,kind TEXT,want INTEGER,hits INTEGER,method TEXT,key TEXT,selected INTEGER,code TEXT,suite TEXT,created INTEGER DEFAULT(unixepoch()),PRIMARY KEY(root,session,turn,entry,file,line,col,kind,want));
CREATE TABLE IF NOT EXISTS m89_checks(root TEXT,session TEXT,turn TEXT,position INTEGER,state TEXT,PRIMARY KEY(root,session,turn,position));
CREATE INDEX IF NOT EXISTS m89_cache ON m89_paths(root,entry,code,suite);
`

type editedSource struct{ file, code, old string }
type pathBatch struct {
	entry      editedSource
	suite, pkg string
	scopes     []pathScope
}

func relativeSource(entry, target, file string) string {
	prefix := strings.TrimSuffix(entry, target)
	if !strings.HasPrefix(file, prefix) {
		return ""
	}
	return strings.TrimPrefix(file, prefix)
}
func (s *Store) scanPaths(e Event) (string, bool, error) {
	rows, err := s.Query(`SELECT b.file,b.keys,json_extract(c.after,'$.Digest') FROM m88_before b JOIN m6_changes c USING(root,session,turn)
 WHERE b.root=? AND b.session=? AND b.turn=? AND json_extract(c.after,'$.PathID')=b.pathid AND c.proof IS NOT NULL
 ORDER BY c.proof DESC,b.file LIMIT 160`, e.Root, e.Session, e.Turn)
	if err != nil {
		return "", true, err
	}
	defer rows.Close()
	var files []editedSource
	seen := map[string]bool{}
	for rows.Next() {
		var f editedSource
		if err = rows.Scan(&f.file, &f.old, &f.code); err != nil {
			return "", true, err
		}
		if !seen[f.file] && len(files) < 8 {
			files = append(files, f)
			seen[f.file] = true
		}
	}
	if err = rows.Err(); err != nil {
		return "", true, err
	}
	if len(files) == 0 {
		return "", true, nil
	}
	if len(files) == 1 {
		f := files[0]
		b, er := readBundle(e.Dir, f.file)
		if er != nil || b.code != f.code {
			return "", true, nil
		}
		complex := false
		for _, p := range logicPoints(b.files[b.target]) {
			if !strings.Contains(f.old, p.key) {
				complex = true
				break
			}
		}
		if !complex {
			return "", false, nil
		}
	}
	batches := []pathBatch{}
	dirs := map[string]bool{}
	deadline := time.Now().Add(6500 * time.Millisecond)
	best := -1
	chosenBatch, chosenScope := -1, -1
	for _, entry := range files {
		base := path.Dir(entry.file)
		if dirs[base] {
			continue
		}
		b, er := readBundle(e.Dir, entry.file)
		if er != nil || b.code != entry.code {
			continue
		}
		dirs[base] = true
		var cached bool
		if er = s.QueryRow("SELECT EXISTS(SELECT 1 FROM m89_paths WHERE root=? AND entry=? AND code=? AND suite=? AND created>unixepoch()-604800 AND hits>=0)", e.Root, entry.file, b.code, b.suite).Scan(&cached); er != nil {
			return "", true, er
		}
		if cached {
			continue
		}
		batch := pathBatch{entry: entry, suite: b.suite}
		_, batch.pkg = branchPoints(b.files[b.target])
		if batch.pkg == "" {
			continue
		}
		for _, f := range files {
			rel := relativeSource(entry.file, b.target, f.file)
			data, ok := b.files[rel]
			if !ok || branchHash(data) != f.code {
				continue
			}
			points, _ := allPoints(data)
			for _, p := range points {
				if !strings.Contains(f.old, p.key) {
					batch.scopes = append(batch.scopes, pathScope{f.file, rel, p, -1, ""})
				}
			}
		}
		if len(batch.scopes) == 0 {
			continue
		}
		hasTests := false
		for file := range b.files {
			if strings.HasSuffix(file, "_test.go") {
				hasTests = true
				break
			}
		}
		var r traceResult
		if hasTests && time.Until(deadline) > 300*time.Millisecond {
			r = measurePaths(b, batch.scopes, "", time.Until(deadline))
		}
		if r.pass && r.ran {
			for i := range batch.scopes {
				sc := &batch.scopes[i]
				p := sc.point
				score := 1
				values := r.values
				if path.Dir(sc.relative) != b.pkg {
					if r.ambiguous {
						continue
					}
					score += 10
					if r.rpc != "" {
						sc.method = r.rpc
						values = r.remote
						score += 20
					}
				}
				sc.hits = 0
				if values[sc.token()] {
					sc.hits = 1
					continue
				}
				if p.kind == "condition" {
					score += 3
					opposite := *sc
					opposite.point.want = !p.want
					if values[opposite.token()] {
						score += 2
					}
				}
				if score > best {
					best = score
					chosenBatch = len(batches)
					chosenScope = i
				}
			}
		}
		batches = append(batches, batch)
	}
	if len(batches) == 0 {
		return "", true, nil
	}
	var reason string
	secondary := -1
	j := branchJob{state: "observed", turn: e.Turn}
	if best >= 0 {
		batch := batches[chosenBatch]
		sc := batch.scopes[chosenScope]
		p := sc.point
		j.file, j.code, j.suite = batch.entry.file, batch.entry.code, batch.suite
		j.key, j.line, j.fn = p.key, p.line, p.fn
		j.output = path.Join(path.Dir(j.file), "harnessbranch"+j.key[:12]+"_test.go")
		root, er := os.OpenRoot(e.Dir)
		if er != nil {
			return "", true, nil
		}
		_, er = root.Lstat(j.output)
		root.Close()
		if os.IsNotExist(er) {
			j.state = "requested"
			goal := "返回分支"
			if p.kind == "condition" {
				goal = fmt.Sprintf("子条件实际求值为 %t，不能靠短路跳过", p.want)
			}
			via := ""
			if sc.method != "" {
				via = "复用已有测试的本地 RPC 环境，经 " + sc.method + " 调用，禁止直接测下游。"
			}
			extra := ""
			for i, other := range batch.scopes {
				if other.hits == 0 && other.file != sc.file && other.point.kind == "return" && other.method == "" && path.Dir(other.file) == path.Dir(batch.entry.file) {
					secondary = i
					extra = fmt.Sprintf("在同一测试内另加一个独立断言覆盖 %s:%d 的 %s 返回分支。", other.file, other.point.line, other.point.fn)
					break
				}
			}
			reason = fmt.Sprintf("[harness-m89] %s:%d:%d %s 缺少覆盖：%s。%s从 %s 的业务入口补测。仅新增 %s，包名 %s，函数 %s，断言对外结果。%s不要改实现或旧测试，不自行运行测试，Stop 复检一次。用户限制优先。", sc.file, p.line, p.col, p.fn, goal, via, j.file, j.output, batch.pkg, j.name(), extra)
		}
	}
	for _, batch := range batches {
		b, er := readBundle(e.Dir, batch.entry.file)
		if er != nil || b.code != batch.entry.code || b.suite != batch.suite {
			return "", true, nil
		}
	}
	tx, er := s.Begin()
	if er != nil {
		return "", true, er
	}
	defer tx.Rollback()
	res, er := tx.Exec(`INSERT OR IGNORE INTO m88_gaps(root,session,turn,file,code,suite,branch,line,fn,output,state,first) SELECT ?,?,?,?,?,?,?,?,?,?,?,? WHERE EXISTS(SELECT 1 FROM m86_auto WHERE root=?1 AND dir=?13) AND NOT EXISTS(SELECT 1 FROM m64_stops m JOIN events v ON v.id=m.event WHERE v.root=?1 AND v.session=?2 AND v.turn=?3 AND m.decision='block')`, e.Root, e.Session, e.Turn, j.file, j.code, j.suite, j.key, j.line, j.fn, j.output, j.state, e.StopID, e.Dir)
	if er != nil {
		return "", true, er
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return "", true, nil
	}
	for i, batch := range batches {
		for k, sc := range batch.scopes {
			p := sc.point
			position := 0
			if i == chosenBatch && reason != "" {
				if k == chosenScope {
					position = 1
				} else if k == secondary {
					position = 2
				}
			}
			if _, er = tx.Exec("INSERT INTO m89_paths(root,session,turn,entry,file,fn,line,col,kind,want,hits,method,key,selected,code,suite) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)", e.Root, e.Session, e.Turn, batch.entry.file, sc.file, p.fn, p.line, p.col, p.kind, p.want, sc.hits, sc.method, p.key, position, batch.entry.code, batch.suite); er != nil {
				return "", true, er
			}
		}
	}
	if reason != "" {
		if _, er = tx.Exec("UPDATE m64_stops SET decision='block' WHERE event=?", e.StopID); er != nil {
			return "", true, er
		}
	}
	return reason, true, tx.Commit()
}

func (s *Store) verifyPath(e Event, j branchJob) (string, error) {
	var file, method string
	var col int
	err := s.QueryRow("SELECT file,method,col FROM m89_paths WHERE root=? AND session=? AND turn=? AND selected=1", e.Root, e.Session, j.turn).Scan(&file, &method, &col)
	if err == sql.ErrNoRows {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	b, err := readBundle(e.Dir, j.file)
	if err != nil || b.code != j.code {
		return "stale", nil
	}
	out := path.Join(b.pkg, path.Base(j.output))
	data := b.files[out]
	if len(data) == 0 {
		return "missing", nil
	}
	original, err := readFilteredBundle(e.Dir, j.file, "", map[string]bool{j.output: true})
	if err != nil || original.suite != j.suite || original.code != j.code {
		return "stale", nil
	}
	for k, v := range b.files {
		if k != out && !bytes.Equal(v, original.files[k]) {
			return "stale", nil
		}
	}
	_, pkg := branchPoints(b.files[b.target])
	if state := s.validateAdded(e, j, pkg, data); state != "" {
		return state, nil
	}
	first, ok := resolveScope(b, j.file, file, method, j.key, j.line, col)
	if !ok {
		return "stale", nil
	}
	targets := []pathScope{first}
	var key string
	var line int
	er := s.QueryRow("SELECT file,method,key,line,col FROM m89_paths WHERE root=? AND session=? AND turn=? AND selected=2", e.Root, e.Session, j.turn).Scan(&file, &method, &key, &line, &col)
	if er == nil {
		second, ok := resolveScope(b, j.file, file, method, key, line, col)
		if !ok {
			return "stale", nil
		}
		targets = append(targets, second)
	} else if er != sql.ErrNoRows {
		return "", er
	}
	deadline := time.Now().Add(8500 * time.Millisecond)
	r := measurePaths(b, targets, j.name(), time.Until(deadline))
	if !r.pass || !r.ran {
		return "baseline_failed", nil
	}
	states := make([]string, len(targets))
	var checks sync.WaitGroup
	for i, scope := range targets {
		checks.Go(func() { states[i] = checkPathTarget(b, scope, r, j.name(), deadline) })
	}
	checks.Wait()
	var raw []byte
	if runGoTrace(b, "", time.Until(deadline), nil, &raw).State != "pass" {
		return "unstable", nil
	}
	after, er := readBundle(e.Dir, j.file)
	if er != nil || after.suite != b.suite || after.code != b.code {
		return "stale", nil
	}
	state := states[0]
	tx, er := s.Begin()
	if er != nil {
		return "", er
	}
	defer tx.Rollback()
	for i, v := range states {
		if v != state {
			state = "partial"
		}
		if _, er = tx.Exec("INSERT OR REPLACE INTO m89_checks VALUES(?,?,?,?,?)", e.Root, e.Session, j.turn, i+1, v); er != nil {
			return "", er
		}
	}
	return state, tx.Commit()
}

func resolveScope(b testBundle, entry, file, method, key string, line, col int) (pathScope, bool) {
	rel := relativeSource(entry, b.target, file)
	points, _ := allPoints(b.files[rel])
	for _, p := range points {
		if p.key == key && p.line == line && p.col == col {
			return pathScope{file, rel, p, 0, method}, true
		}
	}
	return pathScope{}, false
}

func checkPathTarget(b testBundle, scope pathScope, r traceResult, name string, deadline time.Time) string {
	if !r.values[scope.token()] {
		return "missed"
	}
	if scope.method != "" && (r.rpc != scope.method || !r.remote[scope.token()]) {
		return "bypassed"
	}
	p := scope.point
	src := b.files[scope.relative]
	mutant := b
	mutant.files = maps.Clone(b.files)
	mutant.files[scope.relative] = []byte(string(src[:p.start]) + p.replacement + string(src[p.end:]))
	changed := runBundle(mutant, name, time.Until(deadline))
	if changed.State == "pass" {
		return "survived"
	}
	if changed.State != "fail" || !changed.asserted || changed.Cases != r.cases {
		return "unverified"
	}
	return "verified"
}
func (s *Store) pathReport(root string) error {
	rows, err := s.Query(`WITH results AS (
 SELECT p.*,g.first,g.last,g.state AS status,c.state AS checked,
 max(p.hits) OVER (PARTITION BY p.session,p.turn,p.entry,p.file,p.line,p.col,p.kind) AS evaluated,
 max(p.hits) OVER (PARTITION BY p.session,p.turn,p.file,p.key) AS reachable
 FROM m89_paths p JOIN m88_gaps g USING(root,session,turn)
 LEFT JOIN m89_checks c ON c.root=p.root AND c.session=p.session AND c.turn=p.turn AND c.position=p.selected
 WHERE p.root=? AND g.first IN (SELECT first FROM m88_gaps WHERE root=?1 ORDER BY first DESC LIMIT 100))
 SELECT entry,file,fn,line,col,kind,want,method,
 CASE WHEN selected THEN coalesce(checked,status) WHEN hits=1 THEN 'covered'
 WHEN hits<0 THEN 'unknown' WHEN evaluated=0 AND kind='condition' THEN 'not_evaluated' ELSE 'uncovered' END,
 first,coalesce(last,0) FROM results WHERE hits>=0 OR reachable<0
 ORDER BY first DESC,(selected>0) DESC,selected,entry,file,line,col,want LIMIT 100`, root)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var entry, file, fn, kind, method, state string
		var line, col, first, last int
		var want bool
		if err = rows.Scan(&entry, &file, &fn, &line, &col, &kind, &want, &method, &state, &first, &last); err != nil {
			return err
		}
		if kind == "condition" {
			kind += fmt.Sprintf("=%t", want)
		}
		prefix := ""
		if entry != file {
			prefix = entry + " → "
		}
		if method != "" {
			prefix += method + " → "
		}
		fmt.Printf("%s %s%s:%d:%d %s %s stop=%d/%d\n", state, prefix, file, line, col, fn, kind, first, last)
	}
	return rows.Err()
}
