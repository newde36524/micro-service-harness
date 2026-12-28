package memory

import (
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

const currentTest = ` FROM m85_reviews v JOIN rules r ON r.root=v.root AND r.id=v.rule AND r.active=1 AND r.version=v.version
 JOIN m81_sources n ON n.root=v.root AND n.rule=v.rule AND n.present=1
 JOIN projects p ON p.root=v.root AND p.enabled=1
 WHERE v.id=(SELECT max(id) FROM m85_reviews WHERE root=v.root AND rule=v.rule)
 AND NOT EXISTS(SELECT 1 FROM muted WHERE root=v.root AND rule=v.rule)
 AND v.mode!='disabled' `

func (s *Store) Runtime(root, dir string, args []string) error {
	usage := errors.New("runtime [observe ID path/file.go TestName | repair ID | disable ID | audit]")
	if len(args) == 0 || len(args) == 1 && args[0] == "audit" {
		q := `SELECT v.rule||' v'||v.version||' '||v.mode||' '||v.file||' '||v.name||' suite='||substr(v.suite,1,12)||' cases='||v.cases` + currentTest + " AND v.root=?"
		if len(args) > 0 {
			q = `SELECT turn||' '||rule||' review='||review||' stop='||event||' proof='||proof||' '||state||' ms='||ms||' failed='||failed FROM m85_results WHERE root=? ORDER BY event DESC LIMIT 80`
		}
		rows, err := s.Query(q, root)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var line string
			if err = rows.Scan(&line); err != nil {
				return err
			}
			fmt.Println(line)
		}
		return rows.Err()
	}
	if len(args) < 2 {
		return usage
	}
	id := args[1]
	if args[0] == "disable" && len(args) == 2 {
		res, err := s.Exec(`INSERT INTO m85_reviews(root,rule,version,file,name,suite,cases,mode) SELECT root,rule,version,file,name,suite,cases,'disabled' FROM m85_reviews WHERE root=? AND rule=? ORDER BY id DESC LIMIT 1`, root, id)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return errors.New("no runtime mapping")
		}
		return nil
	}
	var file, name, suite, cases, baseline string
	var version, prev int
	if err := s.QueryRow(`SELECT r.version,coalesce((SELECT max(id) FROM m85_reviews WHERE root=r.root AND rule=r.id),0) FROM rules r JOIN m81_sources n ON n.rule=r.id AND n.root=r.root WHERE r.root=? AND r.id=? AND r.active=1 AND n.present=1`, root, id).Scan(&version, &prev); err != nil {
		return errors.New("active local document rule required")
	}
	switch {
	case args[0] == "observe" && len(args) == 4:
		file, name = args[2], args[3]
		b, err := readBundle(dir, file)
		if err != nil {
			return err
		}
		result := runBundle(b, name, 90*time.Second)
		if result.State != "pass" {
			return fmt.Errorf("baseline %s: require all named tests to pass, no skips, dependencies cached", result.State)
		}
		suite, cases, baseline = b.suite, result.Cases, b.code
	case args[0] == "repair" && len(args) == 2:
		if err := s.QueryRow("SELECT v.file,v.name,v.suite,v.cases"+currentTest+" AND v.root=? AND v.rule=?", root, id).Scan(&file, &name, &suite, &cases); err != nil {
			return errors.New("approve observation first")
		}
	default:
		return usage
	}
	b, err := s.reviewedBundle(root, id, dir, file, suite)
	if err != nil || b.suite != suite || baseline != "" && b.code != baseline {
		return errors.New("suite changed, review again")
	}
	res, err := s.Exec(`INSERT INTO m85_reviews(root,rule,version,file,name,suite,cases,mode) SELECT ?,?,?,?,?,?,?,? WHERE coalesce((SELECT max(id) FROM m85_reviews WHERE root=?1 AND rule=?2),0)=?`, root, id, version, file, name, suite, cases, args[0], prev)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return errors.New("concurrent review changed")
	}
	fmt.Println(args[0], id, file, name, cases)
	return nil
}

var skipRuntime = rx("(?i)不运行测试|不执行任何测试|无需跑测试|只改代码|不允许执行|不准运行|仅回复|只回复|不跑用例|不测试|不要测试|不做测试|禁止执行|不要执行|不要运行|不跑测试|无需测试|不执行测试|禁止测试|禁止运行|不允许测试|请勿运行|只读|只分析|不调用工具|请勿调用工具|禁止调用工具|no tests|do not (run|test)")

func armRuntime(tx *sql.Tx, e Event, id string) error {
	if skipRuntime.MatchString(e.Prompt) {
		return nil
	}
	mode := "armed"
	if skipGuard.MatchString(strings.ToLower(e.Prompt)) {
		mode = "observe"
	}
	_, err := tx.Exec(`INSERT OR IGNORE INTO m85_runs(root,session,turn,rule,review,state) SELECT v.root,?,?,v.rule,v.id,?`+currentTest+" AND v.root=? AND v.rule=?", e.Session, e.Turn, mode, e.Root, id)
	return err
}

type runtimeTask struct {
	turn, id, file, name, suite, cases, mode, state, digest string
	review, version                                         int
	first, proof                                            int64
}

func (s *Store) RuntimeStop(e Event, blocked bool) (string, string, error) {
	if blocked || e.StopID == 0 {
		return "", "", nil
	}
	q := strings.Replace(currentTest, " FROM m85_reviews v", " FROM m85_reviews v JOIN m85_runs g ON g.review=v.id AND g.root=v.root AND g.rule=v.rule", 1)
	rows, err := s.Query(`SELECT g.turn,v.rule,v.id,v.version,v.file,v.name,v.suite,v.cases,v.mode,g.state,g.digest,g.first`+q+`
 AND v.root=?1 AND g.session=?2 AND g.state IN ('armed','observe','requested') AND g.created>unixepoch()-86400
 AND (NOT EXISTS(SELECT 1 FROM m86_runs WHERE review=v.id) OR EXISTS(SELECT 1 FROM m86_auto WHERE root=v.root AND dir=?5))
 AND (g.turn=?3 OR (g.state='requested' AND ?4))
 AND g.turn=(SELECT turn FROM events WHERE root=?1 AND session=?2 AND kind='UserPromptSubmit' ORDER BY id DESC LIMIT 1)
 AND EXISTS(SELECT 1 FROM m53_evidence x WHERE x.root=v.root AND x.turn=g.turn AND x.emitted=1)
 ORDER BY g.first DESC,v.id LIMIT 3`, e.Root, e.Session, e.Turn, e.Active, e.Dir)
	if err != nil {
		return "", "", err
	}
	var tasks []runtimeTask
	for rows.Next() {
		var t runtimeTask
		if err = rows.Scan(&t.turn, &t.id, &t.review, &t.version, &t.file, &t.name, &t.suite, &t.cases, &t.mode, &t.state, &t.digest, &t.first); err != nil {
			rows.Close()
			return "", "", err
		}
		tasks = append(tasks, t)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return "", "", err
	}
	for _, t := range tasks {
		var before, after string
		err = s.QueryRow(`SELECT json_extract(before,'$.Digest'),json_extract(after,'$.Digest'),proof FROM m6_changes WHERE root=? AND session=? AND turn IN (?,?) AND proof>? AND json_extract(after,'$.PathID')=? ORDER BY proof DESC LIMIT 1`, e.Root, e.Session, t.turn, e.Turn, t.first, fmt.Sprintf("%x", sha256.Sum256([]byte(t.file)))).Scan(&before, &after, &t.proof)
		retry := t.state == "requested"
		if errors.Is(err, sql.ErrNoRows) {
			if !retry {
				continue
			}
			return s.finishRuntime(e, t, "unchanged", "", 0)
		}
		if err != nil {
			return "", "", err
		}
		b, er := s.reviewedBundle(e.Root, t.id, e.Dir, t.file, t.suite)
		if er != nil || b.code != after || b.suite != t.suite || retry && after == t.digest {
			return s.finishRuntime(e, t, "stale", "", 0)
		}
		if retry {
			// Every intermediate edit must continue from the failed artifact.
			valid, er := s.runtimeChain(e, t, after)
			if er != nil {
				return "", "", er
			}
			if !valid {
				return s.finishRuntime(e, t, "stale", "", 0)
			}
		}
		t.digest = b.code
		start := time.Now()
		result := runBundle(b, t.name, 7*time.Second)
		elapsed := time.Since(start).Milliseconds()
		end, er := s.reviewedBundle(e.Root, t.id, e.Dir, t.file, t.suite)
		state := "unknown"
		if er != nil || end.suite != b.suite || end.code != b.code {
			state = "stale"
		} else if result.Cases == t.cases {
			switch result.State {
			case "pass":
				state = "passed"
				if retry {
					state = "fixed"
				}
			case "fail":
				state = "skipped"
				if retry {
					state = "failed"
				} else if t.mode == "repair" && t.state == "armed" && !e.Active && !guardWaiting.MatchString(strings.ToLower(e.Last)) {
					state = "requested"
				}
			}
		}
		return s.finishRuntime(e, t, state, result.Failed, elapsed)
	}
	return "", "", nil
}

func (s *Store) finishRuntime(e Event, t runtimeTask, state, failed string, ms int64) (string, string, error) {
	tx, err := s.Begin()
	if err != nil {
		return "", "", err
	}
	defer tx.Rollback()
	if t.first == 0 {
		t.first = t.proof
	}
	res, err := tx.Exec(`UPDATE m85_runs SET state=?,first=?,last=?,digest=? WHERE root=? AND session=? AND turn=? AND review=? AND state=? AND review IN (SELECT v.id`+currentTest+`)`, state, t.first, t.proof, t.digest, e.Root, e.Session, t.turn, t.review, t.state)
	if err != nil {
		return "", "", err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return "", "", nil
	}
	if _, err = tx.Exec(`INSERT INTO m85_results(event,root,turn,rule,review,state,proof,failed,ms) VALUES(?,?,?,?,?,?,?,?,?)`, e.StopID, e.Root, t.turn, t.id, t.review, state, t.proof, failed, ms); err != nil {
		return "", "", err
	}
	var reason, note string
	if state == "requested" {
		if _, err = tx.Exec("UPDATE m64_stops SET decision='block' WHERE event=?", e.StopID); err != nil {
			return "", "", err
		}
		if len(failed) > 160 {
			failed = failed[:160]
		}
		reason = fmt.Sprintf("[harness-m85:%s] 已绑定业务测试 %s 失败 %s。仅修复本轮修改的 %s，使用项目根目录相对路径，保留接口和业务约束。不修改测试与依赖，不自行重跑，Stop 自动复检一次。若与用户要求冲突请停止。", t.id, t.name, failed, t.file)
	} else if state != "passed" {
		note = fmt.Sprintf("[harness-m85:%s] %s %s proof=%d", t.id, t.name, state, t.proof)
	}
	return reason, note, tx.Commit()
}

func (s *Store) runtimeChain(e Event, t runtimeTask, after string) (bool, error) {
	rows, err := s.Query(`SELECT json_extract(after,'$.PathID'),json_extract(before,'$.Digest'),json_extract(after,'$.Digest') FROM m6_changes WHERE root=? AND session=? AND proof>? ORDER BY proof`, e.Root, e.Session, t.first)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	current := t.digest
	expected := fmt.Sprintf("%x", sha256.Sum256([]byte(t.file)))
	for rows.Next() {
		var pathID, b, a string
		if err = rows.Scan(&pathID, &b, &a); err != nil {
			return false, err
		}
		if pathID != expected || b != current || a == "missing" {
			return false, nil
		}
		current = a
	}
	return current == after, rows.Err()
}
