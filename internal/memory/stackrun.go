package memory

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path"
	"strings"
	"time"
)

const stackSchema = `
CREATE TABLE IF NOT EXISTS m90_jobs(root TEXT,session TEXT,turn TEXT,first INTEGER,stop INTEGER,state TEXT,detail TEXT,updated INTEGER DEFAULT(unixepoch()),PRIMARY KEY(root,session,turn));
CREATE TABLE IF NOT EXISTS m90_sites(root TEXT,session TEXT,turn TEXT,kind TEXT,fn TEXT,line INTEGER,broken INTEGER,result TEXT DEFAULT 'pending',PRIMARY KEY(root,session,turn,kind,fn));
CREATE TABLE IF NOT EXISTS m90_notified(root TEXT,session TEXT,turn TEXT,PRIMARY KEY(root,session,turn));
CREATE TRIGGER IF NOT EXISTS m90_sync AFTER UPDATE OF state ON m90_jobs
BEGIN
 UPDATE m88_gaps SET state=NEW.state,last=NEW.stop WHERE root=NEW.root AND session=NEW.session AND turn=NEW.turn;
END;
CREATE INDEX IF NOT EXISTS m90_lookup ON m90_jobs(root,stop,state);
`

// Only newly introduced regressions or new untested framework entry points
// can cause a continuation. Do not use unrelated old violations as a reason.
func (s *Store) stackRequest(e Event) (string, bool, error) {
	rows, err := s.Query(`SELECT b.file,b.keys,json_extract(c.after,'$.Digest') FROM m88_before b JOIN m6_changes c USING(root,session,turn)
 WHERE b.root=? AND b.session=? AND b.turn=? AND json_extract(c.after,'$.PathID')=b.pathid AND c.proof IS NOT NULL ORDER BY c.proof DESC,b.file LIMIT 64`, e.Root, e.Session, e.Turn)
	if err != nil {
		return "", true, err
	}
	defer rows.Close()
	var edits []editedSource
	seen := map[string]bool{}
	for rows.Next() {
		var f editedSource
		if err = rows.Scan(&f.file, &f.old, &f.code); err != nil {
			return "", true, err
		}
		if !seen[f.file] && stackEligible(f.file) && len(edits) < 8 {
			edits = append(edits, f)
			seen[f.file] = true
		}
	}
	if err = rows.Err(); err != nil {
		return "", true, err
	}
	for _, repair := range []bool{true, false} {
		for _, f := range edits {
			b, er := readBundle(e.Dir, f.file)
			if er != nil || b.code != f.code {
				continue
			}
			sites := stackSites(b.files[b.target])
			live := livePackage(b)
			limit := 3
			if live {
				limit = 4
			}
			var pick []stackSite
			used := map[string]bool{}
			for _, p := range sites {
				if (strings.HasPrefix(p.Kind, "mysql.") && !live) || p.Broken != repair || strings.Contains(f.old, p.key()) || used[p.Kind] || len(pick) >= limit {
					continue
				}
				if !repair {
					if p.replacement == "" || strings.Contains(f.old, stackSite{Kind: p.Kind, Function: p.Function, Broken: true}.key()) {
						continue
					}
					tested := false
					fn := p.Function[strings.LastIndex(p.Function, ".")+1:]
					for file, src := range b.files {
						if strings.HasSuffix(file, "_test.go") && bytes.Contains(src, []byte(fn+"(")) {
							tested = true
							break
						}
					}
					if tested {
						continue
					}
				}
				used[p.Kind] = true
				pick = append(pick, p)
			}
			var recovery, extended, scheduled bool
			if !live && bytes.Contains(b.files[b.target], []byte("TransactCtx")) && bytes.Contains(b.files[b.target], []byte("Publish")) {
				plan := discover92(b)
				if plan.ready() && plan.broken == repair && (repair || len(pick) == 0 || !pick[0].Broken) {
					recovery = true
					extended = plan.model.inbox != ""
					kind := "outbox.replay"
					if extended {
						kind = "outbox.scan-consume"
						scheduled = plan.model.scheduled
						if scheduled {
							kind = "outbox.schedule"
						}
					}
					pick = []stackSite{{Kind: kind, Function: plan.handler + ".ProcessTask", Line: plan.line, Broken: repair}}
				}
			}
			fencing := false
			if plan := detect95(b.files[b.target]); plan.ready() && plan.broken() == repair {
				fencing = true
				recovery = true
				pick = []stackSite{{Kind: kind95, Function: "RunLeased", Line: plan.line, Broken: repair}}
			}
			if len(pick) == 0 {
				continue
			}
			key := branchHash([]byte(f.file + "@" + b.code + b.suite))
			j := branchJob{file: f.file, turn: e.Turn, key: key, code: b.code, suite: b.suite, line: pick[0].Line, fn: pick[0].Function}
			j.output = path.Join(path.Dir(f.file), "harnessbranch"+key[:12]+"_test.go")
			root, er := os.OpenRoot(e.Dir)
			if er != nil {
				continue
			}
			_, er = root.Lstat(j.output)
			root.Close()
			if !os.IsNotExist(er) {
				continue
			}
			tx, er := s.Begin()
			if er != nil {
				return "", true, er
			}
			defer tx.Rollback()
			res, er := tx.Exec(`INSERT OR IGNORE INTO m88_gaps(root,session,turn,file,code,suite,branch,line,fn,output,state,first) SELECT ?,?,?,?,?,?,?,?,?,?,'requested',? WHERE EXISTS(SELECT 1 FROM m86_auto WHERE root=?1 AND dir=?12) AND NOT EXISTS(SELECT 1 FROM m88_gaps WHERE root=?1 AND branch=?7 AND created>unixepoch()-604800) AND NOT EXISTS(SELECT 1 FROM m64_stops m JOIN events v ON v.id=m.event WHERE v.root=?1 AND v.session=?2 AND v.turn=?3 AND m.decision='block')`, e.Root, e.Session, e.Turn, j.file, j.code, j.suite, j.key, j.line, j.fn, j.output, e.StopID, e.Dir)
			if er != nil {
				return "", true, er
			}
			if n, _ := res.RowsAffected(); n != 1 {
				return "", true, nil
			}
			_, er = tx.Exec("INSERT INTO m90_jobs(root,session,turn,first,state) VALUES(?,?,?,?,'requested')", e.Root, e.Session, e.Turn, e.StopID)
			if er != nil {
				return "", true, er
			}
			if live {
				for _, p := range sites {
					if !p.Broken && strings.HasPrefix(p.Kind, "mysql.") && p.Function == j.fn && !used[p.Kind] {
						pick = append(pick, p)
						used[p.Kind] = true
					}
				}
			}
			var hints []string
			for _, p := range pick {
				_, er = tx.Exec("INSERT INTO m90_sites(root,session,turn,kind,fn,line,broken) VALUES(?,?,?,?,?,?,?)", e.Root, e.Session, e.Turn, p.Kind, p.Function, p.Line, p.Broken)
				if er != nil {
					return "", true, er
				}
				hints = append(hints, fmt.Sprintf("%s:%d %s", p.Function, p.Line, stackAdvice[p.Kind]))
			}
			if recovery {
				if !repair {
					if _, er = tx.Exec("UPDATE m90_jobs SET state='queued',stop=? WHERE root=? AND session=? AND turn=?", e.StopID, e.Root, e.Session, e.Turn); er != nil {
						return "", true, er
					}
					return queued92, true, tx.Commit()
				}
				if _, er = tx.Exec("UPDATE m64_stops SET decision='block' WHERE event=?", e.StopID); er != nil {
					return "", true, er
				}
				if fencing {
					return "[harness-m95] " + j.file + " 长任务租约和写入隔离检查。仅在该文件修复 RunLeased 的续期间隔，按 ttl/4 续期。WriteFenced 必须在数据库更新时检查 token 等于当前值且租期仍有效，拒绝旧持有者，保留原接口与所有者校验。后台生成测试并复检。", true, tx.Commit()
				}
				if scheduled {
					return "[harness-m94] " + j.file + " 补偿入口缺少共享租约保护。仅修改 RunCompensation，使用传入的 store 和 key 每次新建 go-zero redis.NewRedisLock，SetExpire(2) 后 AcquireCtx，未抢到返回 false，成功后 defer ReleaseCtx 并在持锁时调用 ScanPending，返回 true 和扫描错误。保留签名、登记规则及消费幂等逻辑。后台负责并发复检，不写测试。", true, tx.Commit()
				}
				if extended {
					return "[harness-m93] " + j.file + " 仅修改该文件。ScanPending 要扫描 ledger.Pending 并逐条调用已有 deliver，错误向上传递。Consume 要在同一个 TransactCtx 里先 ledger.Claim，重复事件直接跳过，首次再 ledger.Apply，失败都回滚。保持接口。后台自动生成测试，不写测试或运行验证。", true, tx.Commit()
				}
				return "[harness-m92] " + j.file + " 提交后发布存在丢失或重复风险。仅在此文件修复，保持接口与表结构。失败返回错误并保留待发状态，使用业务键作为稳定 asynq.TaskID，重放处理同一事件的 asynq.ErrTaskIDConflict，确认后才标记已发，已发跳过。不要写测试或运行命令验证，后台生成测试并复检。用户限制优先。", true, tx.Commit()
			}
			if _, er = tx.Exec("UPDATE m64_stops SET decision='block' WHERE event=?", e.StopID); er != nil {
				return "", true, er
			}
			goal := "保留实现，仅补测试"
			if repair {
				goal = "仅修复上述实现文件，保持接口，保留依赖及原测试"
			}
			if live {
				goal += "。调用已有集成辅助函数验证回滚、队列重试、重复消费、RPC 透传，依赖由后台隔离提供"
			}
			reason := fmt.Sprintf("[harness-m9] %s %s。%s。新增 %s，写一个 %s 测试函数，复用现有内存测试辅助函数，断言真实业务结果。禁用真实端口和外部服务，不运行测试，由 Harness 复检。用户限制优先。", j.file, strings.Join(hints, "。"), goal, j.output, j.name())
			return reason, true, tx.Commit()
		}
	}
	return "", false, nil
}

func (s *Store) queueStack(e Event, j branchJob) (bool, error) {
	res, err := s.Exec("UPDATE m90_jobs SET state='queued',stop=?,updated=unixepoch() WHERE root=? AND session=? AND turn=? AND state='requested'", e.StopID, e.Root, e.Session, j.turn)
	if err != nil {
		return false, err
	}
	if n, _ := res.RowsAffected(); n == 1 {
		return true, nil
	}
	var exists bool
	err = s.QueryRow("SELECT EXISTS(SELECT 1 FROM m90_jobs WHERE root=? AND session=? AND turn=?)", e.Root, e.Session, j.turn).Scan(&exists)
	return exists, err
}

// StackWorker runs outside the Hook deadline. The stop ID is a database
// reference only. Never take test names or commands from a model response.
func (s *Store) StackWorker(root, dir string, stop int64) error {
	var j branchJob
	e := Event{Root: root, Dir: dir, StopID: stop}
	err := s.QueryRow(`SELECT g.session,g.turn,g.file,g.code,g.suite,g.branch,g.output,g.first FROM m88_gaps g JOIN m90_jobs w USING(root,session,turn) JOIN m86_auto a ON a.root=g.root JOIN projects p ON p.root=g.root WHERE g.root=? AND w.stop=? AND w.state='queued' AND a.dir=? AND p.enabled=1 AND w.updated>unixepoch()-300`, root, stop, dir).Scan(&e.Session, &j.turn, &j.file, &j.code, &j.suite, &j.key, &j.output, &j.first)
	if err != nil {
		return err
	}
	e.Turn = j.turn
	res, err := s.Exec("UPDATE m90_jobs SET state='running',updated=unixepoch() WHERE root=? AND stop=? AND state='queued'", root, stop)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return nil
	}
	state, detail, results := s.verifyStack(e, j)
	tx, err := s.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for k, v := range results {
		if _, err = tx.Exec("UPDATE m90_sites SET result=? WHERE root=? AND session=? AND turn=? AND kind=?", v, root, e.Session, j.turn, k); err != nil {
			return err
		}
	}
	res, err = tx.Exec("UPDATE m90_jobs SET state=?,detail=?,updated=unixepoch() WHERE root=? AND stop=? AND state='running'", state, detail, root, stop)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return nil
	}
	return tx.Commit()
}
func (s *Store) verifyStack(e Event, j branchJob) (string, string, map[string]string) {
	results := map[string]string{}
	b, err := readBundle(e.Dir, j.file)
	if err != nil {
		return "stale", "bundle", results
	}
	orig, err := readFilteredBundle(e.Dir, j.file, "", map[string]bool{j.output: true})
	if err != nil || orig.suite != j.suite || b.code != orig.code {
		return "stale", "suite", results
	}
	var recovery, broken bool
	if err := s.QueryRow("SELECT count(*),coalesce(max(broken),0) FROM m90_sites WHERE root=? AND session=? AND turn=? AND kind IN ('outbox.replay','outbox.scan-consume','outbox.schedule','lease.fencing')", e.Root, e.Session, j.turn).Scan(&recovery, &broken); err != nil {
		return "unknown", "recovery lookup", results
	}
	if recovery {
		return s.verify92(e, j, b, broken)
	}
	data := b.files[path.Join(b.pkg, path.Base(j.output))]
	_, pkg := branchPoints(b.files[b.target])
	if len(data) == 0 {
		return "missing", "test", results
	}
	if st := s.validateAdded(e, j, pkg, data); st != "" {
		return st, "test", results
	}
	rows, err := s.Query("SELECT kind,fn,broken,line FROM m90_sites WHERE root=? AND session=? AND turn=? ORDER BY broken DESC,kind", e.Root, e.Session, j.turn)
	if err != nil {
		return "unknown", "db", results
	}
	defer rows.Close()
	var required []stackSite
	for rows.Next() {
		var p stackSite
		if rows.Scan(&p.Kind, &p.Function, &p.Broken, &p.Line) != nil {
			return "unknown", "site", results
		}
		required = append(required, p)
	}
	if rows.Err() != nil || len(required) == 0 {
		return "unknown", "sites", results
	}
	if !required[0].Broken && b.code != j.code {
		return "stale", "supplement edited implementation", results
	}
	found := stackSites(b.files[b.target])
	var tests []stackSite
	for _, p := range required {
		var candidate stackSite
		best, ambiguous := int(^uint(0)>>1), false
		for _, q := range found {
			if q.Function != p.Function || q.Kind != p.Kind {
				continue
			}
			if q.Broken {
				return "violation", q.Kind, results
			}
			distance := q.Line - p.Line
			if distance < 0 {
				distance = -distance
			}
			if distance < best {
				candidate, best, ambiguous = q, distance, false
			} else if distance == best {
				ambiguous = true
			}
		}
		if ambiguous {
			return "unverified", "ambiguous " + p.Kind, results
		}
		if candidate.Kind == "" && p.Kind != "sqlx.rpc" {
			return "unverified", "missing " + p.Kind, results
		}
		if candidate.replacement != "" {
			tests = append(tests, candidate)
		} else {
			results[p.Kind] = "static-only"
		}
	}
	deadline := time.Now().Add(150 * time.Second)
	detail := "package passed"
	if livePackage(orig) {
		env, cleanup, err := start91()
		defer cleanup()
		if err != nil {
			return "unavailable", err.Error(), results
		}
		b.liveEnv = env
		detail = "MySQL+Redis+Asynq package passed"
	}
	var raw []byte
	if runGoTrace(b, "", time.Until(deadline), nil, &raw).State != "pass" {
		return "failed", "package", results
	}
	if len(b.liveEnv) > 0 {
		ev := evidence91(raw, j.name())
		if ev == "" {
			return "unverified", "missing live evidence", results
		}
		detail += " " + ev
	}
	base := namedEvidence(raw, j.name())
	if base.State != "pass" {
		return "unverified", "test skipped or absent", results
	}
	state := "verified"
	if len(tests) < len(required) {
		state = "partial"
	}
	for _, p := range tests {
		if time.Until(deadline) <= 0 {
			return "unknown", "deadline", results
		}
		mutant := b
		mutant.files = maps.Clone(b.files)
		src := b.files[b.target]
		mutant.files[b.target] = []byte(string(src[:p.start]) + p.replacement + string(src[p.end:]))
		r := runBundle(mutant, j.name(), time.Until(deadline))
		switch {
		case r.State == "fail" && r.asserted && r.Cases == base.Cases:
			results[p.Kind] = "detected"
		case r.State == "pass":
			results[p.Kind] = "survived"
			state = "partial"
		default:
			results[p.Kind] = "unknown"
			state = "partial"
		}
	}
	if len(tests) > 0 {
		if time.Until(deadline) <= 0 {
			return "unknown", "deadline", results
		}
		control := runBundle(b, j.name(), time.Until(deadline))
		if control.State != "pass" || control.Cases != base.Cases {
			return "unverified", "control failed", results
		}
	}
	after, err := readBundle(e.Dir, j.file)
	if err != nil || after.code != b.code || after.suite != b.suite {
		return "stale", "drift", results
	}
	return state, detail, results
}

func namedEvidence(raw []byte, name string) runtimeResult {
	var filtered bytes.Buffer
	scan := bufio.NewScanner(bytes.NewReader(raw))
	for scan.Scan() {
		var v struct{ Test string }
		if json.Unmarshal(scan.Bytes(), &v) != nil {
			return runtimeResult{State: "unknown"}
		}
		if v.Test == "" || v.Test == name || strings.HasPrefix(v.Test, name+"/") {
			filtered.Write(scan.Bytes())
			filtered.WriteByte('\n')
		}
	}
	if scan.Err() != nil {
		return runtimeResult{State: "unknown"}
	}
	return testEvidence(filtered.Bytes(), name, true)
}
func (s *Store) StackReport(root string) error {
	rows, err := s.Query(`SELECT g.file,s.kind,s.line,s.broken,s.result,w.state,coalesce(w.detail,''),w.first,coalesce(w.stop,0) FROM m90_jobs w JOIN m88_gaps g USING(root,session,turn) JOIN m90_sites s USING(root,session,turn) WHERE w.root=? ORDER BY w.first DESC,s.kind LIMIT 60`, root)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var file, kind, result, state, detail string
		var line, first, last int
		var bad bool
		if err = rows.Scan(&file, &kind, &line, &bad, &result, &state, &detail, &first, &last); err != nil {
			return err
		}
		fmt.Printf("%s %s:%d %s broken=%t probe=%s stop=%d/%d %s\n", state, file, line, kind, bad, result, first, last, detail)
	}
	return rows.Err()
}
