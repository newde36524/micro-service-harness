package memory

import (
	"database/sql"
	"fmt"
	"strings"
)

const selfPrompt = "若格式允许，在最终答复末逐行复制以下自评模板。保留编号，只将判断替换为符合、偏离或未知，未修改代码填未知。"

func assessment(tx *sql.Tx, e Event) error {
	rows, err := tx.Query(`SELECT m.key,m.rule,c.topic,c.advice,m.exposed FROM m5_rules m JOIN `+checkCards+` c ON c.rule=m.rule JOIN m5_tasks t ON t.root=m.root AND t.turn=m.turn LEFT JOIN m53_evidence x ON x.root=m.root AND x.turn=m.turn WHERE m.root=? AND m.turn=? AND ((m.exposed=1 AND x.emitted=1) OR (m.exposed=0 AND t.cohort='trial' AND t.arm='off' AND c.topic LIKE 'doc:%'))`, e.Root, e.Turn)
	if err != nil {
		return err
	}
	type card struct {
		key, id, topic, advice string
		shown                  bool
	}
	var cards []card
	for rows.Next() {
		var c card
		if err = rows.Scan(&c.key, &c.id, &c.topic, &c.advice, &c.shown); err != nil {
			rows.Close()
			return err
		}
		cards = append(cards, c)
	}
	err = rows.Err()
	rows.Close()
	if err != nil || len(cards) == 0 {
		return err
	}
	changes, err := codeChanges(tx, e, e.Turn)
	if err != nil {
		return err
	}
	scores, err := ratings(tx, e, e.Turn)
	if err != nil {
		return err
	}
	for _, c := range cards {
		self := scores[c.id].value
		var proof int64
		result, reason := "unknown", "no-linked-code"
		if len(changes) > 0 {
			reason = "unsupported"
		}
		if len(changes) == 1 && c.topic == "事务" && features(c.advice)["effect"] && postCommit.MatchString(c.advice) && !reverseOrder.MatchString(c.advice) {
			for _, pair := range changes {
				if pair.before.Order == pair.after.Order {
					continue
				}
				switch pair.after.Order {
				case "guarded":
					result, reason, proof = "consistent", "commit-guard-return-notify", pair.proof
				case "early":
					result, reason, proof = "diverged", "notify-before-commit", pair.proof
				}
			}
		}
		if len(changes) == 1 && !strings.HasPrefix(c.topic, "doc:") && forbidSQL.MatchString(strings.ToLower(c.advice)) {
			layer := ""
			if c.topic == "分层" && features(c.advice)["handler"] {
				layer = "handler"
			}
			if c.topic == "架构" && rx("核心|领域").MatchString(c.advice) {
				layer = "core"
			}
			for _, pair := range changes {
				if layer == "" || pair.before.Boundary == pair.after.Boundary {
					continue
				}
				if pair.after.Boundary == layer+"-sql" {
					result, reason, proof = "diverged", "direct-database-sql", pair.proof
				}
				if pair.before.Boundary == layer+"-sql" && pair.after.Boundary == layer+"-clean" {
					result, reason, proof = "consistent", "removed-database-sql", pair.proof
				}
			}
		}
		if strings.HasPrefix(c.topic, "doc:") {
			cond := docCondition(c.topic, c.advice)
			state := "unknown"
			if cond.spec != "" && len(changes) == 1 {
				for _, pair := range changes {
					// Do not attribute an existing violation to an unrelated edit.
					if !docChanged(cond, pair.before, pair.after) {
						continue
					}
					state = docVerdict(cond, pair.before, pair.after)
					switch state {
					case "passed":
						result, reason, proof = "consistent", cond.pass, pair.proof
					case "failed":
						result, reason, proof = "diverged", cond.fail, pair.proof
						state = "skipped"
					}
				}
			}
			source := "doc"
			if !c.shown {
				source = "control"
			}
			if _, err = tx.Exec(`INSERT OR IGNORE INTO m65_checks SELECT root,turn,rule,version,?,?,?,? FROM m5_rules WHERE root=? AND turn=? AND rule=?`, source, state, proof, proof, e.Root, e.Turn, c.id); err != nil {
				return err
			}
		}
		if !c.shown {
			continue
		}
		if _, err = tx.Exec("INSERT OR REPLACE INTO m62_assess VALUES(?,?,?,?,?,?)", e.Root, e.Turn, c.id, proof, reason, self); err != nil {
			return err
		}
		if _, err = tx.Exec("INSERT OR REPLACE INTO m6_outcomes VALUES(?,?,?,?)", e.Root, e.Turn, c.key, result); err != nil {
			return err
		}
	}
	return nil
}

var forbidSQL = rx("(禁止|不得|不应|不能|避免|不要).{0,6}(依赖|引入|导入).{0,6}(数据库驱动|数据库包|数据库标准库|sql包)")
var postCommit = rx("提交成功(才|后|再|时)|提交后|成功提交后|先提交")
var reverseOrder = rx("提交前|先通知|不应在提交后|禁止|不要|不允许|不应在提交成功|失败也|无论")

func (s *Store) Assessments(root, id string) error {
	rows, err := s.Query(`SELECT a.turn,a.proof,a.reason,a.self,coalesce(o.result,'unknown') FROM m62_assess a JOIN rules r ON r.id=a.rule LEFT JOIN m6_outcomes o ON o.root=a.root AND o.turn=a.turn AND o.key=r.key WHERE a.root=? AND a.rule=? ORDER BY a.rowid DESC LIMIT 10`, root, id)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var turn, reason, self, result string
		var proof int
		if err = rows.Scan(&turn, &proof, &reason, &self, &result); err != nil {
			return err
		}
		fmt.Printf("M6.2 turn=%s verdict=%s proof=%d reason=%s self=%s\n", turn, result, proof, reason, self)
	}
	if err = rows.Err(); err != nil {
		return err
	}
	rows.Close()
	runs, err := s.Query("SELECT turn,state,first,last FROM m63_runs WHERE root=? AND rule=? ORDER BY rowid DESC LIMIT 10", root, id)
	if err != nil {
		return err
	}
	defer runs.Close()
	for runs.Next() {
		var turn, state string
		var first, last int64
		if err = runs.Scan(&turn, &state, &first, &last); err != nil {
			return err
		}
		fmt.Printf("M6.3 turn=%s state=%s first=%d last=%d\n", turn, state, first, last)
	}
	if err = runs.Err(); err != nil {
		return err
	}
	runs.Close()
	links, err := s.Query("SELECT source,target FROM m62_merge m JOIN rules r ON r.id=m.source WHERE r.root=? AND (source=? OR target=?)", root, id, id)
	if err != nil {
		return err
	}
	defer links.Close()
	for links.Next() {
		var a, b string
		if err = links.Scan(&a, &b); err != nil {
			return err
		}
		fmt.Printf("merged %s → %s\n", a, b)
	}
	return links.Err()
}
