package memory

import (
	"database/sql"
	"errors"
	"github.com/newde36524/micro-service-harness/internal/induction"
	"strings"
)

// recordCheck records only an operation identifier. Unknown exit status
// permits an observed action to be reviewed, never a claim that tests passed.
func recordCheck(tx *sql.Tx, e Event, id int64) error {
	if e.Kind != "PostToolUse" || strings.Contains(e.Summary, "error-signal") {
		return nil
	}
	op, ok := induction.CheckEvent(e.ToolArgs)
	if !ok {
		return nil
	}
	_, err := tx.Exec("INSERT OR IGNORE INTO m6_tools(root,session,turn,event,op) VALUES(?,?,?,?,?)", e.Root, e.Session, e.Turn, id, op)
	return err
}

// workflowProposal requires a missing check after the prior edit and an actual
// matching tool call in the corrective turn. No shell arguments are retained.
func workflowProposal(tx *sql.Tx, e Event, oldTurn, op string, old, cur changePair) (induction.Proposal, int64, error) {
	var proof int64
	err := tx.QueryRow(`SELECT max(event) FROM m6_tools WHERE root=? AND session=? AND turn=? AND op=? AND event>?
 AND NOT EXISTS(SELECT 1 FROM m6_tools WHERE root=? AND session=? AND turn=? AND op=? AND event>?) HAVING count(*)>0`, e.Root, e.Session, e.Turn, op, cur.proof, e.Root, e.Session, oldTurn, op, old.proof).Scan(&proof)
	if errors.Is(err, sql.ErrNoRows) {
		return induction.Proposal{}, 0, nil
	}
	if err != nil {
		return induction.Proposal{}, 0, err
	}
	if cur.proof != 0 && cur.after.PathID != old.after.PathID {
		return induction.Proposal{}, 0, nil
	}
	p, ok := induction.Workflow(old.after.Kind, op)
	if !ok {
		return p, 0, nil
	}
	return p, proof, nil
}

func scoreChecks(tx *sql.Tx, e Event, cur changePair) error {
	_, err := tx.Exec(`INSERT OR REPLACE INTO m6_outcomes(root,turn,key,result)
 SELECT m.root,m.turn,m.key,'check-observed' FROM m5_rules m JOIN m6_cards c ON m.rule=c.rule
 WHERE m.root=? AND m.turn=? AND m.exposed=1 AND c.kind=? AND c.field='check'
 AND EXISTS(SELECT 1 FROM m6_tools t WHERE t.root=m.root AND t.session=? AND t.turn=m.turn AND t.op=c.value AND t.event>?)`, e.Root, e.Turn, cur.after.Kind, e.Session, cur.proof)
	return err
}

// scoreRetest links a test started after the most recent fix completed.
// An observed command alone cannot prove package coverage or test success.
func scoreRetest(tx *sql.Tx, e Event) error {
	_, err := tx.Exec(`WITH fix AS (
 SELECT max(id) AS done FROM events WHERE root=?1 AND session=?2 AND turn=?3
 AND kind='PostToolUse' AND summary LIKE 'lint-fix%'),
 test AS (SELECT post.summary FROM events pre JOIN events post USING(root,session,turn,ref)
 WHERE pre.root=?1 AND pre.session=?2 AND pre.turn=?3 AND pre.kind='PreToolUse' AND post.kind='PostToolUse'
 AND pre.id>(SELECT done FROM fix) AND post.id>pre.id AND pre.summary='go-test' AND post.summary LIKE 'go-test%'
 ORDER BY post.id DESC LIMIT 1)
 INSERT OR REPLACE INTO m6_outcomes(root,turn,key,result)
 SELECT root,turn,key,CASE WHEN summary='go-test exit=0' THEN 'check-observed'
 WHEN summary='go-test exit=unknown' THEN 'retest-observed' ELSE 'retest-failed' END
 FROM m5_rules CROSS JOIN test WHERE root=?1 AND turn=?3 AND key='go.retest_after_fix' AND exposed=1`, e.Root, e.Session, e.Turn)
	return err
}
