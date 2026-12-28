package memory

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

// Keep post-edit delivery distinct from the initial rule selection and the
// pre-existing M6.3 continuation budget. Never persist free-form prompts.
const dynamicSchema = `
CREATE TABLE IF NOT EXISTS m7_inputs(root TEXT,turn TEXT,session TEXT,event INTEGER,PRIMARY KEY(root,turn));
`

var dynamicOptOut = rx("不要改|不修改|勿改|勿修|禁止修改|不做改动|不修复|保持原样|仅复制|只复制|不能修|不许修|不得改|不得修改|不要自动|无需修改|no changes|do not modify|do not repair|do not remind|do not inject|no reminders")

func allowDynamic(tx *sql.Tx, e Event, event int64) error {
	p := strings.ToLower(e.Prompt)
	// A restriction on other files does not forbid correcting the same file.
	if strings.Contains(p, "已授权") && strings.Contains(p, "同一") {
		p = rx("(不要|不得|禁止|请勿)(改|修改)(其他|其它|别的)文件").ReplaceAllString(p, "")
	}
	if skipGuard.MatchString(p) || dynamicOptOut.MatchString(p) {
		return nil
	}
	_, err := tx.Exec("INSERT OR IGNORE INTO m7_inputs SELECT ?1,?2,?3,?4 WHERE EXISTS(SELECT 1 FROM m69_eligible WHERE root=?1 AND turn=?2)", e.Root, e.Turn, e.Session, event)
	return err
}

func dynamicSignal(family string, p changePair) string {
	a, b := p.before, p.after
	if family == transactionEffect {
		if b.Effect == "" || b.Effect == a.Effect || b.Order == "guarded" {
			return ""
		}
		if b.Order == "early" {
			return "violation"
		}
		return "uncertain"
	}
	if a.Boundary != b.Boundary && (family == handlerSQL && b.Boundary == "handler-sql" || family == domainSQL && b.Boundary == "core-sql") {
		return "violation"
	}
	return ""
}

type lateCard struct {
	reverse                        bool
	graph                          bool
	id, key, family, topic, advice string
	version                        int
}

func currentApproval(tx *sql.Tx, e Event, c lateCard) (int, error) {
	if c.graph || c.reverse {
		return graphApproval(tx, e, c)
	}
	var id int
	err := tx.QueryRow(`SELECT id FROM m63_reviews WHERE root=? AND rule=? AND version=? AND spec=? AND action='approve'
 AND id=(SELECT max(id) FROM m63_reviews WHERE root=? AND rule=?)`, e.Root, c.id, c.version, compileCondition(c.topic, c.advice).spec, e.Root, c.id).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return id, err
}

func lateRecall(tx *sql.Tx, e Event, event int64) (string, error) {
	rows, err := tx.Query(`SELECT a.rule,r.key,a.version,a.family,c.topic,c.advice FROM m69_eligible a
 JOIN m7_inputs i USING(root,turn) JOIN rules r ON r.id=a.rule AND r.version=a.version
 JOIN m61_cards c ON c.rule=a.rule JOIN m5_tasks t USING(root,turn)
 WHERE a.root=? AND a.turn=? AND i.session=? AND t.finished IS NULL AND t.arm!='off'
 AND i.event=(SELECT max(id) FROM events WHERE root=i.root AND session=i.session AND kind='UserPromptSubmit')
 AND NOT EXISTS(SELECT 1 FROM m5_rules m WHERE m.root=a.root AND m.turn=a.turn AND m.rule=a.rule AND m.exposed=1)
 AND NOT EXISTS(SELECT 1 FROM m7_runs d WHERE d.root=a.root AND d.turn=a.turn AND d.rule=a.rule)
 AND EXISTS(SELECT 1 FROM m6_changes WHERE root=a.root AND session=i.session AND turn=a.turn AND proof=?) ORDER BY a.rule`, e.Root, e.Turn, e.Session, event)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	var cards []lateCard
	for rows.Next() {
		var c lateCard
		if err = rows.Scan(&c.id, &c.key, &c.version, &c.family, &c.topic, &c.advice); err != nil {
			return "", err
		}
		cards = append(cards, c)
	}
	if err = rows.Err(); err != nil || len(cards) == 0 {
		return "", err
	}
	changes, err := codeChanges(tx, e, e.Turn)
	if err != nil {
		return "", err
	}
	var notes []string
	for _, c := range cards {
		id, v, er := resolveRule(tx, e.Root, c.key)
		if errors.Is(er, sql.ErrNoRows) {
			continue
		}
		if er != nil {
			return "", er
		}
		if id != c.id || v != c.version || !textOnly.MatchString(c.advice) || unsafeText.MatchString(c.advice) || opportunityFamily(c.topic, c.advice) != c.family {
			continue
		}
		var path, signal, detail string
		count := 0
		for k, p := range changes {
			if p.proof != event {
				continue
			}
			if impact := p.after.Reverse[c.family]; newReverseImpact(p, c.family) && reverseCondition(c.topic, c.advice).spec != "" {
				c.reverse = true
				path, signal = k, "reverse"
				detail = fmt.Sprintf("reverse:%s:%d:%d", c.family, impact.Entries, impact.Depth)
				if impact.Incomplete {
					signal = "uncertain"
				}
				count++
				continue
			}
			if graphSignal(c.family, p) {
				if graphCondition(c.topic, c.advice).spec == "" {
					continue
				}
				c.graph = true
				path, signal = k, "graph"
				detail = graphEvidence(c.family, p)
				count++
				continue
			}
			if p.after.Wrapped == "guarded" && c.family == transactionEffect {
				continue
			}
			if s := dynamicSignal(c.family, p); s != "" {
				path, signal = k, s
				count++
			}
		}
		if count == 0 {
			continue
		}
		if count > 1 {
			signal = "uncertain"
			path = ""
		}
		review := 0
		if signal == "violation" || signal == "graph" || signal == "reverse" {
			review, err = currentApproval(tx, e, c)
			if err != nil {
				return "", err
			}
		}
		msg := fmt.Sprintf("[harness-m7:%s v%d] 代码变化涉及已审核经验。%s。请核对适用性，遵守用户范围。", c.id, v, c.advice)
		if detail != "" {
			label := "间接数据库依赖"
			if c.family == transactionEffect {
				label = "跨函数转发"
			} else if c.family == coreInfra {
				label = "领域到基础设施"
			}
			if c.reverse {
				label = "下游改动影响上游的" + label
			}
			msg += fmt.Sprintf(" 检测到%s，深度 %s。", label, detail[strings.LastIndex(detail, ":")+1:])
		}
		if review > 0 {
			msg += c.condition().fix + " 请立即用项目相对路径仅修正刚才的同一文件，再检查结果，Stop 将复检。若与用户要求冲突，停止并说明。"
		} else {
			msg += "仅作提醒，不据此扩大修改范围。"
		}
		if _, err = tx.Exec("INSERT INTO m7_runs(root,turn,session,rule,version,review,first,path,initial) VALUES(?,?,?,?,?,?,?,?,?)", e.Root, e.Turn, e.Session, id, v, review, event, path, signal); err != nil {
			return "", err
		}
		// Preserve the actual violating edge before a same-turn repair removes it.
		if signal == "graph" || signal == "reverse" {
			if _, err = tx.Exec("INSERT OR IGNORE INTO m69_facts VALUES(?,?,?,?,?)", e.Root, e.Turn, c.family, event, detail); err != nil {
				return "", err
			}
		}
		notes = append(notes, msg)
		if len(notes) == 3 {
			break
		}
	}
	return strings.Join(notes, "\n"), nil
}

func (s *Store) LateEmitted(e Event) error {
	_, err := s.Exec("UPDATE m7_runs SET emitted=1 WHERE root=? AND session=? AND turn=? AND first=?", e.Root, e.Session, e.Turn, e.LateID)
	return err
}

// Re-evaluate the same file through the digest chain. A still-present
// approved violation may request one continuation, never a second one.
func lateStop(tx *sql.Tx, e Event) ([]string, []string, error) {
	rows, err := tx.Query(`SELECT d.rule,r.key,d.version,c.topic,c.advice,d.turn,d.review,d.first,d.path,d.initial,d.state
 FROM m7_runs d JOIN rules r ON r.id=d.rule JOIN m61_cards c ON c.rule=r.id
 JOIN m7_inputs i ON i.root=d.root AND i.turn=d.turn
 JOIN projects p ON p.root=d.root AND p.enabled=1
 WHERE d.root=? AND d.session=? AND d.emitted=1 AND d.state IN ('pending','requested')
 AND (d.turn=? OR (d.state='requested' AND ?))
 AND i.event=(SELECT max(id) FROM events WHERE root=d.root AND session=d.session AND kind='UserPromptSubmit') ORDER BY d.rule`, e.Root, e.Session, e.Turn, e.Active)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	type run struct {
		lateCard
		turn, path, initial, state string
		review                     int
		first                      int64
	}
	var runs []run
	for rows.Next() {
		var r run
		if err = rows.Scan(&r.id, &r.key, &r.version, &r.topic, &r.advice, &r.turn, &r.review, &r.first, &r.path, &r.initial, &r.state); err != nil {
			return nil, nil, err
		}
		runs = append(runs, r)
	}
	if err = rows.Err(); err != nil {
		return nil, nil, err
	}
	var blocks, notes []string
	for _, r := range runs {
		id, v, er := resolveRule(tx, e.Root, r.key)
		if er != nil && !errors.Is(er, sql.ErrNoRows) {
			return nil, nil, er
		}
		state := "revoked"
		var last int64
		if id == r.id && v == r.version {
			r.graph = r.initial == "graph"
			r.reverse = r.initial == "reverse"
			cond := r.condition()
			state = "unknown"
			if (r.initial == "violation" || r.graph || r.reverse) && cond.spec != "" {
				state, last, err = recheck(tx, e, gateRun{turn: r.turn, first: r.first, spec: cond.spec, path: r.path})
				if err != nil {
					return nil, nil, err
				}
				approval, er := currentApproval(tx, e, r.lateCard)
				if er != nil {
					return nil, nil, er
				}
				if (state == "unchanged" || state == "failed") && r.state == "pending" && r.review > 0 && approval == r.review && !e.Active && !guardWaiting.MatchString(strings.ToLower(e.Last)) {
					state = "requested"
					if _, err = tx.Exec("INSERT OR IGNORE INTO m7_retry VALUES(?,?,?,?)", e.Root, r.turn, r.id, e.StopID); err != nil {
						return nil, nil, err
					}
					blocks = append(blocks, "[harness-m7:"+id+"] "+cond.fix+" 仅限本轮刚修改的同一文件，使用项目相对路径。复检后汇报。若与用户要求冲突或无法安全修复，停止并说明。")
				}
			}
		}
		if _, err = tx.Exec("UPDATE m7_runs SET state=?,last=? WHERE root=? AND turn=? AND rule=?", state, last, e.Root, r.turn, r.id); err != nil {
			return nil, nil, err
		}
		if _, err = tx.Exec("INSERT INTO m64_audit(event,task,rule,version,review,state,proof,reason,self,source) VALUES(?,?,?,?,?,?,?,?,?,?)", e.StopID, r.turn, r.id, r.version, r.review, state, max(last, r.first), "late-"+r.initial, "unknown", "post-tool"); err != nil {
			return nil, nil, err
		}
		notes = append(notes, fmt.Sprintf("[harness-m7:%s] 复检 %s 证据 %d → %d", r.id, state, r.first, last))
	}
	return blocks, notes, nil
}

// Preserve retry attribution from the original M7 audit before events expire.
func backfillRetry(db *sql.DB) error {
	var done bool
	if err := db.QueryRow("SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE name='m7_retry_ready')").Scan(&done); err != nil || done {
		return err
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.Exec(`INSERT OR IGNORE INTO m7_retry SELECT d.root,d.turn,d.rule,a.event FROM m7_runs d
 JOIN m64_audit a ON a.task=d.turn AND a.rule=d.rule AND a.source='post-tool' AND a.state='requested'
 JOIN events e ON e.id=a.event AND e.session=d.session AND e.root=d.root;
 CREATE TABLE IF NOT EXISTS m7_retry_ready(id INTEGER PRIMARY KEY);`); err != nil {
		return err
	}
	return tx.Commit()
}
