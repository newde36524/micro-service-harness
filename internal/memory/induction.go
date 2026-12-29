package memory

import (
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/newde36524/micro-service-harness/internal/induction"
	"github.com/newde36524/micro-service-harness/internal/metrics"
)

const inductionSchema = `
CREATE TABLE IF NOT EXISTS m6_tools(root TEXT,session TEXT,turn TEXT,event INTEGER PRIMARY KEY,op TEXT,created INTEGER DEFAULT(unixepoch()));
CREATE TABLE IF NOT EXISTS m6_changes(root TEXT,session TEXT,turn TEXT,ref TEXT,before TEXT,after TEXT,proof INTEGER,created INTEGER DEFAULT(unixepoch()),PRIMARY KEY(root,session,turn,ref));
CREATE TABLE IF NOT EXISTS m6_focus(root TEXT,session TEXT,turn TEXT,event INTEGER,prior INTEGER,field TEXT,created INTEGER DEFAULT(unixepoch()),PRIMARY KEY(root,session,turn));
CREATE TABLE IF NOT EXISTS m6_cards(rule TEXT PRIMARY KEY,kind TEXT,field TEXT,value TEXT,previous TEXT);
CREATE INDEX IF NOT EXISTS m6_match ON m6_cards(kind,field);
`

func factJSON(f induction.Facts) string { b, _ := json.Marshal(f); return string(b) }

// observeChange binds a change to matching calls, never to assistant claims.
func observeChange(tx *sql.Tx, e Event, id int64) error {
	if e.Ref == "" || strings.Contains(e.Summary, "exit=") && !strings.Contains(e.Summary, "exit=unknown") && !strings.HasSuffix(e.Summary, "exit=0") {
		return nil
	}
	if err := recordCheck(tx, e, id); err != nil {
		return err
	}
	observe := induction.Observe
	var reverse bool
	if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM m69_eligible WHERE root=? AND turn=? AND family IN ('handler.sql','core.sql','core.infra'))", e.Root, e.Turn).Scan(&reverse); err != nil {
		return err
	}
	if reverse {
		observe = induction.ObserveReverse
	}
	for _, f := range observe(e.Dir, e.ToolArgs) {
		if e.Kind == "PreToolUse" && f.Kind == "go" {
			if err := branchBefore(tx, e, f); err != nil {
				return err
			}
		}
		call := e
		call.Ref += "#" + f.PathID
		if err := recordFact(tx, call, id, f); err != nil {
			return err
		}
	}
	return nil
}
func recordFact(tx *sql.Tx, e Event, id int64, f induction.Facts) error {
	if e.Kind == "PreToolUse" {
		_, err := tx.Exec("INSERT OR IGNORE INTO m6_changes(root,session,turn,ref,before) VALUES(?,?,?,?,?)", e.Root, e.Session, e.Turn, e.Ref, factJSON(f))
		return err
	}
	_, err := tx.Exec(`UPDATE m6_changes SET after=?,proof=? WHERE root=? AND session=? AND turn=? AND ref=? AND json_extract(before,'$.PathID')=? AND json_extract(before,'$.Digest')!=?`, factJSON(f), id, e.Root, e.Session, e.Turn, e.Ref, f.PathID, f.Digest)
	return err
}

// planInduction freezes the previous Stop at input time, keeping no natural language.
func planInduction(tx *sql.Tx, e Event, id int64, field string) error {
	_, err := tx.Exec(`INSERT OR IGNORE INTO m6_focus(root,session,turn,event,prior,field)
 SELECT ?,?,?,?,id,? FROM events WHERE id=(SELECT max(id) FROM events WHERE root=? AND session=? AND id<? AND kind IN ('Stop','UserPromptSubmit')) AND kind='Stop'`, e.Root, e.Session, e.Turn, id, field, e.Root, e.Session, id)
	return err
}

type changePair struct {
	before, after induction.Facts
	proof         int64
}

// changeFor declines ambiguous multi-artifact turns and interleaved edits.
func changeFor(tx *sql.Tx, root, session, turn string) (changePair, error) {
	var pair changePair
	rows, err := tx.Query("SELECT before,after,proof FROM m6_changes WHERE root=? AND session=? AND turn=? AND proof IS NOT NULL ORDER BY proof", root, session, turn)
	if err != nil {
		return pair, err
	}
	defer rows.Close()
	for rows.Next() {
		var b, a []byte
		var id int64
		var before, after induction.Facts
		if err = rows.Scan(&b, &a, &id); err != nil {
			return pair, err
		}
		if json.Unmarshal(b, &before) != nil || json.Unmarshal(a, &after) != nil {
			return changePair{}, nil
		}
		if pair.proof == 0 {
			pair.before = before
		} else if pair.after.PathID != before.PathID || pair.after.Digest != before.Digest {
			return changePair{}, nil
		}
		pair.after = after
		pair.proof = id
	}
	return pair, rows.Err()
}

// finishInduction scores an applied rule and learns only from an adjacent,
// evidenced repair. A new value never overwrites an active preference.
func finishInduction(tx *sql.Tx, e Event) error {
	cur, err := changeFor(tx, e.Root, e.Session, e.Turn)
	if err != nil {
		return err
	}
	if cur.proof != 0 {
		if err = scoreChecks(tx, e, cur); err != nil {
			return err
		}
	}
	for field, v := range cur.after.Fields {
		if _, err = tx.Exec(`INSERT OR REPLACE INTO m6_outcomes(root,turn,key,result)
 SELECT m.root,m.turn,m.key,CASE WHEN c.value=? THEN 'consistent' ELSE 'diverged' END
 FROM m5_rules m JOIN m6_cards c ON c.rule=m.rule
 WHERE m.root=? AND m.turn=? AND m.exposed=1 AND c.kind=? AND c.field=?`, v, e.Root, e.Turn, cur.after.Kind, field); err != nil {
			return err
		}
	}
	var event, prior int64
	var oldTurn, field string
	err = tx.QueryRow(`SELECT f.event,f.prior,x.turn,f.field FROM m6_focus f JOIN events x ON x.id=f.prior AND x.root=f.root AND x.session=f.session WHERE f.root=? AND f.session=? AND f.turn=?`, e.Root, e.Session, e.Turn).Scan(&event, &prior, &oldTurn, &field)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if token, ok := strings.CutPrefix(field, "semantic:"); ok {
		return finishSemantic(tx, e, event, prior, oldTurn, token)
	}
	old, err := changeFor(tx, e.Root, e.Session, oldTurn)
	if err != nil || old.proof == 0 {
		return err
	}
	var p induction.Proposal
	previous := ""
	if op, ok := strings.CutPrefix(field, "check="); ok {
		p, cur.proof, err = workflowProposal(tx, e, oldTurn, op, old, cur)
		if err != nil || cur.proof == 0 {
			return err
		}
		previous = "not-observed"
	} else {
		if cur.proof == 0 || old.after.Digest != cur.before.Digest || old.after.PathID != cur.before.PathID {
			return nil
		}
		var valid bool
		p, valid = induction.Infer(old.after, cur.after, field)
		if !valid {
			return nil
		}
		previous = old.after.Fields[p.Field]
	}
	field = p.Field
	var id, status string
	err = tx.QueryRow("SELECT r.id,c.status FROM rules r JOIN cards c ON c.rule=r.id WHERE r.root=? AND r.key=?", e.Root, p.Key()).Scan(&id, &status)
	if errors.Is(err, sql.ErrNoRows) {
		if err = tx.QueryRow("INSERT INTO rules SELECT lower(hex(randomblob(8))),?,?,0,1 RETURNING id", e.Root, p.Key()).Scan(&id); err != nil {
			return err
		}
		if _, err = tx.Exec("INSERT INTO m6_cards VALUES(?,?,?,?,?)", id, p.Kind, p.Field, p.Value, previous); err != nil {
			return err
		}
		if err = transition(tx, id, "new", "candidate", "observed correction and file change"); err != nil {
			return err
		}
	} else if err != nil {
		return err
	} else if status == "rejected" || status == "disabled" {
		return nil
	}
	if _, err = tx.Exec("INSERT OR IGNORE INTO feedback(event,rule,decision) VALUES(?,?,'induced')", event, id); err != nil {
		return err
	}
	if _, err = tx.Exec(`INSERT OR IGNORE INTO observations(event,rule,prior,evidence,repair,subject,signal,repeated)
 SELECT ?,?,?,?,?,?,'before-after',EXISTS(SELECT 1 FROM applications WHERE root=? AND turn=? AND rule=?)`, event, id, prior, old.proof, cur.proof, p.Field, e.Root, oldTurn, id); err != nil {
		return err
	}
	return metrics.Correction(tx, e.Root, prior, p.Key(), e.Turn)
}

// learnedHits reconstructs display text from typed values, not stored prompts.
func learnedHits(tx *sql.Tx, root, prompt string) ([]Rule, error) {
	rows, err := tx.Query(visible+`SELECT v.key,c.kind,c.field,c.value FROM visible v JOIN m6_cards c ON c.rule=v.id WHERE active=1 AND NOT muted ORDER BY priority,v.key`, root)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Rule
	seen := map[string]bool{}
	for rows.Next() {
		var p induction.Proposal
		var key string
		if err = rows.Scan(&key, &p.Kind, &p.Field, &p.Value); err != nil {
			return nil, err
		}
		group := p.Kind + "." + p.Field
		if !seen[group] && key == p.Key() && p.Matches(prompt) {
			out = append(out, Rule{Key: key, Advice: p.Advice()})
			seen[group] = true
		}
	}
	return out, rows.Err()
}

// LearnedAdvice describes a visible rule without exposing another project's events.
func (s *Store) LearnedAdvice(id string) (string, error) {
	var p induction.Proposal
	var topic, delta, a string
	er := s.QueryRow("SELECT topic,delta,advice FROM m61_cards WHERE rule=?", id).Scan(&topic, &delta, &a)
	if er == nil {
		return fmt.Sprintf("M6.1 · %s · Codex 概括的变化：%s\n待核对的建议：%s", topic, delta, a), nil
	}
	if !errors.Is(er, sql.ErrNoRows) {
		return "", er
	}
	var prior string
	err := s.QueryRow("SELECT kind,field,value,previous FROM m6_cards WHERE rule=?", id).Scan(&p.Kind, &p.Field, &p.Value, &prior)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("M6 · %s · %s → %s · %s", p.Field, prior, p.Value, p.Advice()), nil
}

// ReplayTrial retries only a previously unlinked, completed trial correction.
// The caller supplies the original prompt via stdin. The prompt must match
// the pre-existing trial fingerprint. No Hook event or new proof is forged.
func (s *Store) ReplayTrial(root, turn, prompt string) error {
	field := induction.Focus(prompt)
	if field == "" {
		return errors.New("no supported correction")
	}
	tx, err := s.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	e := Event{Root: root, Turn: turn}
	var id int64
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte(strings.TrimSpace(prompt))))
	if err = tx.QueryRow(`SELECT e.id,e.session FROM events e JOIN m5_tasks t USING(root,turn)
 WHERE e.root=? AND e.turn=? AND e.kind='UserPromptSubmit' AND t.cohort='trial'
 AND t.finished IS NOT NULL AND t.prompt_hash=? AND t.repair=0
 AND NOT EXISTS(SELECT 1 FROM feedback f WHERE f.event=e.id)`, root, turn, digest).Scan(&id, &e.Session); err != nil {
		return fmt.Errorf("no unlinked trial with matching fingerprint: %w", err)
	}
	if _, err = tx.Exec("DELETE FROM m6_focus WHERE root=? AND event=?", root, id); err != nil {
		return err
	}
	if err = planInduction(tx, e, id, field); err != nil {
		return err
	}
	if err = finishInduction(tx, e); err != nil {
		return err
	}
	res, err := tx.Exec("UPDATE feedback SET decision='induced-replay' WHERE event=? AND decision='induced'", id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return errors.New("no supporting repair evidence")
	}
	return tx.Commit()
}
