package memory

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

func SkipRuntime(prompt string) bool { return skipRuntime.MatchString(prompt) }

const autoTestSchema = `
CREATE TABLE IF NOT EXISTS m87_queue(root TEXT PRIMARY KEY,dir TEXT,state TEXT,updated INTEGER);
CREATE TABLE IF NOT EXISTS m87_proofs(root TEXT,rule TEXT,suite TEXT,code TEXT,testfile TEXT,chain TEXT,assertions TEXT,proof TEXT,created INTEGER DEFAULT(unixepoch()),PRIMARY KEY(root,rule,suite,code,testfile));
CREATE INDEX IF NOT EXISTS m87_suite ON m87_proofs(suite);
CREATE TABLE IF NOT EXISTS m86_auto(root TEXT PRIMARY KEY,dir TEXT);
CREATE TABLE IF NOT EXISTS m86_runs(root TEXT,rule TEXT,suite TEXT,code TEXT,name TEXT,file TEXT,state TEXT,review INTEGER,created INTEGER DEFAULT(unixepoch()),PRIMARY KEY(root,rule,suite,code,name,file));
`

// Background work only. A path-specific opt-in must never follow a clone.
func (s *Store) AutoTests(root, dir, action string) error {
	switch action {
	case "on":
		_, err := s.Exec("INSERT OR REPLACE INTO m86_auto VALUES(?,?)", root, dir)
		return err
	case "off":
		tx, err := s.Begin()
		if err != nil {
			return err
		}
		defer tx.Rollback()
		if _, err = tx.Exec("DELETE FROM m87_queue WHERE root=?", root); err != nil {
			return err
		}
		if _, err = tx.Exec("DELETE FROM m86_auto WHERE root=?", root); err != nil {
			return err
		}
		if _, err = tx.Exec(`INSERT INTO m85_reviews(root,rule,version,file,name,suite,cases,mode) SELECT root,rule,version,file,name,suite,cases,'disabled' FROM m85_reviews v WHERE root=? AND id IN (SELECT review FROM m86_runs WHERE root=?1) AND id=(SELECT max(id) FROM m85_reviews WHERE root=v.root AND rule=v.rule)`, root); err != nil {
			return err
		}
		return tx.Commit()
	case "run", "status":
	default:
		return errors.New("runtime auto on|off|run|status")
	}
	var enabled bool
	if err := s.QueryRow("SELECT EXISTS(SELECT 1 FROM m86_auto JOIN projects USING(root) WHERE root=? AND dir=? AND enabled=1)", root, dir).Scan(&enabled); err != nil {
		return err
	}
	if action == "status" {
		fmt.Println("auto", enabled)
		var queue string
		if s.QueryRow("SELECT state FROM m87_queue WHERE root=? AND dir=?", root, dir).Scan(&queue) == nil {
			fmt.Println("scan", queue)
		}
		rows, err := s.Query("SELECT r.rule,r.file,r.name,r.state||coalesce(' · '||p.testfile||' '||p.chain||' '||p.assertions||' '||p.proof,'') FROM m86_runs r LEFT JOIN m87_proofs p USING(root,rule,suite,code) WHERE r.root=? ORDER BY r.created DESC LIMIT 20", root)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id, file, name, state string
			if err = rows.Scan(&id, &file, &name, &state); err != nil {
				return err
			}
			fmt.Println(id, file, name, state)
		}
		return rows.Err()
	}
	if !enabled {
		return nil
	}
	if err := s.Guidance(root, dir); err != nil {
		return err
	}
	rows, err := s.Query(`SELECT r.id,n.subject,n.advice,coalesce(a.alias,''),n.file,n.line,n.digest,c.status,r.version FROM rules r JOIN m81_sources n ON n.rule=r.id AND n.root=r.root JOIN cards c ON c.rule=r.id LEFT JOIN m82_alias a ON a.rule=r.id WHERE r.root=? AND n.present=1 AND c.status IN ('candidate','active') AND NOT EXISTS(SELECT 1 FROM muted WHERE root=r.root AND rule=r.id) AND NOT EXISTS(SELECT 1 FROM m85_reviews WHERE root=r.root AND rule=r.id) ORDER BY r.id`, root)
	if err != nil {
		return err
	}
	defer rows.Close()
	type pending struct {
		id, subject, advice, alias, status string
		src                                normSource
		version                            int
	}
	var todo []pending
	for rows.Next() {
		var p pending
		if err = rows.Scan(&p.id, &p.subject, &p.advice, &p.alias, &p.src.file, &p.src.line, &p.src.digest, &p.status, &p.version); err != nil {
			return err
		}
		todo = append(todo, p)
	}
	if err = rows.Err(); err != nil || len(todo) == 0 {
		return err
	}
	links, partial, err := discoverLinks(dir)
	if err != nil || partial {
		return err
	}
	for _, p := range todo {
		src := loadNorm(dir, p.src)
		if src == "" {
			continue
		}
		picks := rankLinks(links, p.subject, p.alias, p.advice+" "+src)
		if !uniqueTest(picks) {
			continue
		}
		pick := picks[0]
		b, er := readTestBundle(dir, pick.File, pick.TestFile)
		if er != nil {
			continue
		}
		key := []any{root, p.id, b.suite, b.code, pick.Test, pick.File}
		res, er := s.Exec(`INSERT OR IGNORE INTO m86_runs(root,rule,suite,code,name,file,state) VALUES(?,?,?,?,?,?,'started')`, key...)
		if er != nil {
			return er
		}
		if n, _ := res.RowsAffected(); n == 0 {
			continue
		}
		const where = ` WHERE root=? AND rule=? AND suite=? AND code=? AND name=? AND file=?`
		result := runBundle(b, pick.Test, 30*time.Second)
		if result.State == "pass" {
			state, details := probeTest(b, pick, result)
			_, er = s.Exec("INSERT OR REPLACE INTO m87_proofs(root,rule,suite,code,testfile,chain,assertions,proof) VALUES(?,?,?,?,?,?,?,?)", root, p.id, b.suite, b.code, pick.TestFile, strings.Join(pick.Chain, " → "), strings.Join(pick.Assertions, ","), details)
			if er != nil {
				return er
			}
			result.State = state
		}
		after, er := readTestBundle(dir, pick.File, pick.TestFile)
		if er != nil || after.suite != b.suite || after.code != b.code || src != loadNorm(dir, p.src) {
			result.State = "stale"
		}
		if result.State != "pass" {
			_, err = s.Exec("UPDATE m86_runs SET state=?"+where, append([]any{result.State}, key...)...)
			return err
		}
		tx, er := s.Begin()
		if er != nil {
			return er
		}
		defer tx.Rollback()
		var status string
		er = tx.QueryRow(`SELECT c.status FROM cards c JOIN rules r ON c.rule=r.id JOIN m81_sources n ON n.rule=r.id AND n.root=r.root JOIN m86_auto x ON x.root=r.root JOIN projects y ON y.root=r.root WHERE r.root=? AND r.id=? AND r.version=? AND n.present=1 AND n.digest=? AND x.dir=? AND y.enabled=1 AND NOT EXISTS(SELECT 1 FROM m85_reviews WHERE root=r.root AND rule=r.id) AND NOT EXISTS(SELECT 1 FROM muted WHERE root=r.root AND rule=r.id)`, root, p.id, p.version, p.src.digest, dir).Scan(&status)
		if er == sql.ErrNoRows {
			if _, er = tx.Exec("UPDATE m86_runs SET state='superseded'"+where, key...); er != nil {
				return er
			}
			return tx.Commit()
		}
		if er != nil {
			return er
		}
		conflict, er := normConflict(tx, root, p.id)
		if er != nil {
			return er
		}
		if conflict != "" || status != p.status {
			if _, er = tx.Exec("UPDATE m86_runs SET state='conflict'"+where, key...); er != nil {
				return er
			}
			return tx.Commit()
		}
		if status == "candidate" {
			if er = transition(tx, p.id, status, "active", "M8.6 automatic test baseline"); er != nil {
				return er
			}
		}
		res, er = tx.Exec(`INSERT INTO m85_reviews(root,rule,version,file,name,suite,cases,mode) VALUES(?,?,?,?,?,?,?,'repair')`, root, p.id, p.version, pick.File, pick.Test, b.suite, result.Cases)
		if er != nil {
			return er
		}
		id, er := res.LastInsertId()
		if er != nil {
			return er
		}
		if _, er = tx.Exec("UPDATE m86_runs SET state='enabled',review=?"+where, append([]any{id}, key...)...); er != nil {
			return er
		}
		return tx.Commit()
	}
	return nil
}

func uniqueTest(p []testSuggestion) bool {
	return len(p) > 0 && p[0].Score >= 6 && len(p[0].Missing) == 0 && (len(p) == 1 || p[0].Score > p[1].Score)
}
