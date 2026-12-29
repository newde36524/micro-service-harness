package memory

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"strings"
)

const guidanceSchema = `
CREATE TABLE IF NOT EXISTS guidance(root TEXT,key TEXT,file TEXT,line INTEGER,rule TEXT,PRIMARY KEY(root,key,file));`

var signals = map[string]func(string) bool{
	"contract.verify_consumers": rx("(?i)(rpc|接口契约).{0,80}(验证|测试|覆盖).{0,24}调用方").MatchString,
	"generated.edit_source":     rx("(先改|修改|更新|注释放在).{0,12}源定义.{0,60}(生成|同步)").MatchString,
	"go.retest_after_fix":       rx("自动修复.{0,30}(重新测试|重跑测试|重新运行.{0,6}测试)").MatchString,
	"retry.idempotency":         rx("(重试|重复消费|重投|重复投递).{0,50}(幂等|去重|重复执行)|(?:写入|任务|消费|操作)(?:应|必须|需要)(?:能|可)?(?:安全)?(?:处理|支持|容忍)重复执行|(?:写入|消费|重试).{0,28}(?:需|应|必须).{0,8}幂等标识").MatchString,
}
var ambiguous = rx("无需|不必|不支持|不能|不得|不需要|不用|不应|不再|禁止|忽略|例如|假设|不验证|不测试|不要求|避免幂等")

// A separate warning later in the paragraph must not negate the requirement.
func positiveSignal(line string, match func(string) bool) bool {
	if strings.HasPrefix(line, "例如") || strings.HasPrefix(line, "假设") {
		return false
	}
	for _, sentence := range strings.Split(line, "。") {
		if !ambiguous.MatchString(sentence) && match(sentence) {
			return true
		}
	}
	return false
}

// Read only known engineering documents. Never turn arbitrary repository text
// into instructions or commands. A match can only nominate a catalog entry.
func (s *Store) Guidance(root, dir string) error {
	fs, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer fs.Close()
	type source struct {
		key, file string
		line      int
	}
	var matches []source
	var pending []normSource
	for _, name := range []string{"AGENTS.md", "CONTRIBUTING.md", ".github/CONTRIBUTING.md", "docs/CONTRIBUTING.md", "docs/development/python.md", "docs/development/javascript.md", "docs/development/typescript.md", "docs/development/java.md", "docs/development/rust.md", "docs/development/go.md", "docs/development/kafka.md", "docs/development/rpc.md", "docs/development/async-tasks.md", "docs/development/database.md", "docs/development/http-api.md", "docs/development/git-commit.md", "docs/development/local-dev.md"} {
		fi, er := fs.Lstat(name)
		if er != nil || !fi.Mode().IsRegular() || fi.Size() > 128<<10 {
			continue
		}
		data, er := fs.ReadFile(name)
		if er != nil {
			continue
		}
		block := false
		for i, line := range strings.Split(string(data), "\n") {
			line = strings.TrimSpace(line)
			if strings.HasPrefix(line, "```") || strings.HasPrefix(line, "~~~") {
				block = !block
				continue
			}
			if block || len(line) > 2000 || strings.HasPrefix(line, ">") {
				continue
			}
			known := false
			for _, c := range catalog {
				if match := signals[c.Key]; match != nil && positiveSignal(line, match) {
					known = true
					matches = append(matches, source{c.Key, name, i + 1})
				}
			}
			if !known && safeNorm(normText(line)) && len(pending) < 256 {
				pending = append(pending, normSource{name, hashNorm(line), i + 1})
			}
		}
	}
	tx, err := s.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = syncNorms(tx, root, pending); err != nil {
		return err
	}
	if _, err = tx.Exec("DELETE FROM guidance WHERE root=?", root); err != nil {
		return err
	}
	for _, m := range matches {
		id, _, er := resolveRule(tx, root, m.key)
		if errors.Is(er, sql.ErrNoRows) {
			er = tx.QueryRow(visible+" SELECT id FROM visible WHERE key=?2 ORDER BY priority LIMIT 1", root, m.key).Scan(&id)
			if errors.Is(er, sql.ErrNoRows) {
				if er = tx.QueryRow("INSERT INTO rules SELECT lower(hex(randomblob(8))),?,?,0,1 RETURNING id", root, m.key).Scan(&id); er != nil {
					return er
				}
				er = transition(tx, id, "new", "candidate", "engineering document; manual review")
			}
		}
		if er != nil {
			return er
		}
		if _, err = tx.Exec("INSERT OR IGNORE INTO guidance VALUES(?,?,?,?,?)", root, m.key, m.file, m.line, id); err != nil {
			return err
		}
	}
	// Withdraw only unreviewed suggestions whose sole evidence disappeared.
	if _, err = tx.Exec(`UPDATE cards SET status='withdrawn',updated=unixepoch() WHERE status='candidate' AND reason='engineering document; manual review' AND rule IN (SELECT id FROM rules WHERE root=?)
 AND NOT EXISTS(SELECT 1 FROM guidance WHERE guidance.rule=cards.rule) AND NOT EXISTS(SELECT 1 FROM feedback WHERE feedback.rule=cards.rule)`, root); err != nil {
		return err
	}
	if _, err = tx.Exec(`INSERT INTO reviews(rule,old_status,status,reason)
 SELECT rule,'withdrawn','candidate','engineering document matched again' FROM cards
 WHERE status='withdrawn' AND rule IN (SELECT rule FROM guidance WHERE root=?)`, root); err != nil {
		return err
	}
	if _, err = tx.Exec(`UPDATE cards SET status='candidate',updated=unixepoch() WHERE status='withdrawn' AND rule IN (SELECT rule FROM guidance WHERE root=?)`, root); err != nil {
		return err
	}
	return tx.Commit()
}
func (s *Store) Sources(root, filter string) error {
	rows, err := s.Query(`SELECT g.key,g.file,g.line,g.rule,coalesce(c.status,'active') FROM guidance g LEFT JOIN cards c ON c.rule=g.rule WHERE g.root=? AND (?='' OR g.rule=?) ORDER BY g.key,g.file`, root, filter, filter)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var key, file, id, status string
		var line int
		if err = rows.Scan(&key, &file, &line, &id, &status); err != nil {
			return err
		}
		for _, c := range catalog {
			if c.Key == key {
				fmt.Printf("%s:%d [%s] %s %s %s\n", file, line, id, status, key, c.Advice)
			}
		}
	}
	if err = rows.Err(); err != nil {
		return err
	}
	return s.normReport(root, filter)
}
