package memory

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"github.com/newde36524/micro-service-harness/internal/metrics"
	"strings"
	"time"
)

const classifierVersion = "local-v1"

// Job payloads contain controlled labels and immutable event references, never raw prompts.
const learningSchema = `
CREATE TABLE IF NOT EXISTS jobs(event INTEGER PRIMARY KEY,root TEXT,session TEXT,turn TEXT,prior INTEGER,key TEXT,signal TEXT,state TEXT DEFAULT 'pending',created INTEGER DEFAULT(unixepoch()));
CREATE INDEX IF NOT EXISTS queue ON jobs(root,state,event);
CREATE TABLE IF NOT EXISTS cards(rule TEXT PRIMARY KEY,status TEXT,reason TEXT,updated INTEGER DEFAULT(unixepoch()));
CREATE TABLE IF NOT EXISTS observations(event INTEGER PRIMARY KEY,rule TEXT,prior INTEGER,evidence INTEGER,repair INTEGER,subject TEXT,signal TEXT,repeated INTEGER,created INTEGER DEFAULT(unixepoch()));
CREATE INDEX IF NOT EXISTS by_rule ON observations(rule,created);
CREATE TABLE IF NOT EXISTS reviews(id INTEGER PRIMARY KEY,rule TEXT,old_status TEXT,status TEXT,reason TEXT,created INTEGER DEFAULT(unixepoch()));
CREATE TABLE IF NOT EXISTS evaluations(root TEXT,version TEXT,passed INTEGER,created INTEGER DEFAULT(unixepoch()),PRIMARY KEY(root,version));
PRAGMA user_version=3;`

// enqueue freezes the previous completed turn at ingestion. Never borrow another session's evidence.
func enqueue(tx *sql.Tx, e Event, id int64, i Intent) error {
	if i.Key == "" {
		return nil
	}
	var prior int64
	err := tx.QueryRow(`SELECT id FROM events WHERE root=? AND session=? AND kind IN ('Stop','UserPromptSubmit') AND id<? ORDER BY id DESC LIMIT 1`, e.Root, e.Session, id).Scan(&prior)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	_, err = tx.Exec(`INSERT INTO jobs(event,root,session,turn,prior,key,signal) VALUES(?,?,?,?,?,?,?)`, id, e.Root, e.Session, e.Turn, prior, i.Key, i.Signal)
	return err
}

type job struct {
	event, prior                     int64
	root, session, turn, key, signal string
}

// evidence binds a prior Stop to the latest finalized M3 check before this prompt.
func (j job) evidence(tx *sql.Tx) (int64, string, bool, error) {
	var turn string
	err := tx.QueryRow("SELECT turn FROM events WHERE id=? AND root=? AND session=? AND kind='Stop' AND id<?", j.prior, j.root, j.session, j.event).Scan(&turn)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, "", false, nil
	}
	if err != nil {
		return 0, "", false, err
	}
	var repeated bool
	if err = tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM applications a JOIN rules r ON r.id=a.rule WHERE a.root=? AND a.session=? AND a.turn=? AND r.key=?)`, j.root, j.session, turn, j.key).Scan(&repeated); err != nil {
		return 0, "", false, err
	}
	var id int64
	var report string
	if j.key == "go.retest_after_fix" || j.key == "retry.idempotency" {
		// These lightweight signals warrant review only. No proven code defect is inferred.
		kind := "lint-fix"
		if j.key == "retry.idempotency" {
			kind = "patch"
		}
		err = tx.QueryRow("SELECT id FROM events WHERE root=? AND session=? AND turn=? AND kind='PostToolUse' AND id<? AND summary LIKE ? ORDER BY id DESC LIMIT 1", j.root, j.session, turn, j.prior, kind+"%").Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			return 0, "", false, nil
		}
		if err != nil {
			return 0, "", false, err
		}
		if j.key == "go.retest_after_fix" {
			var tested bool
			if err = tx.QueryRow("SELECT EXISTS(SELECT 1 FROM events WHERE root=? AND session=? AND turn=? AND id>? AND id<? AND kind='PostToolUse' AND summary LIKE 'go-test%')", j.root, j.session, turn, id, j.prior).Scan(&tested); err != nil || tested {
				return 0, "", false, err
			}
		}
		return id, "tool:" + kind, repeated, nil
	}
	err = tx.QueryRow(`SELECT id,report FROM reports WHERE root=? AND session=? AND turn=? ORDER BY id DESC LIMIT 1`, j.root, j.session, turn).Scan(&id, &report)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, "", false, nil
	}
	if err != nil {
		return 0, "", false, err
	}
	for _, part := range strings.Split(report, " / ") {
		if j.key == "generated.edit_source" && strings.HasPrefix(part, "generated_source_pair unknown: ") {
			gen, rest, ok := strings.Cut(strings.TrimPrefix(part, "generated_source_pair unknown: "), " changed without ")
			if ok {
				return id, gen + " + " + strings.Split(rest, ";")[0], repeated, nil
			}
		}
		if j.key == "contract.verify_consumers" && strings.HasPrefix(part, "consumer_test_evidence ") && !strings.Contains(part, " pass: ") {
			_, pkgs, ok := strings.Cut(part, ": ")
			if ok {
				return id, pkgs, repeated, nil
			}
		}
	}
	return 0, "", false, nil
}

// transition changes the recall flag and the audit trail in the same transaction.
func transition(tx *sql.Tx, id, from, to, reason string) error {
	if _, err := tx.Exec("UPDATE rules SET active=? WHERE id=?", to == "active", id); err != nil {
		return err
	}
	if _, err := tx.Exec("INSERT OR REPLACE INTO cards(rule,status,reason) VALUES(?,?,?)", id, to, reason); err != nil {
		return err
	}
	_, err := tx.Exec("INSERT INTO reviews(rule,old_status,status,reason) VALUES(?,?,?,?)", id, from, to, reason)
	return err
}

func (j job) process(tx *sql.Tx) (string, error) {
	evidence, subject, repeat, err := j.evidence(tx)
	if err != nil {
		return "", err
	}
	var id, status string
	err = tx.QueryRow(`SELECT r.id,COALESCE(c.status,CASE r.active WHEN 1 THEN 'active' ELSE 'disabled' END) FROM rules r LEFT JOIN cards c ON c.rule=r.id WHERE root=? AND key=?`, j.root, j.key).Scan(&id, &status)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	if status == "disabled" || status == "rejected" {
		return "suppressed", nil
	}
	if j.signal == "counterexample" {
		if id == "" {
			return "conflict", nil
		}
		if status == "candidate" {
			return "conflict", transition(tx, id, status, "conflict", "contradictory user signal")
		}
		return "conflict", nil
	}
	if evidence == 0 {
		return "unverified", nil
	}
	if id == "" {
		if err = tx.QueryRow("INSERT INTO rules SELECT lower(hex(randomblob(8))),?,?,0,1 RETURNING id", j.root, j.key).Scan(&id); err != nil {
			return "", err
		}
		if err = transition(tx, id, "new", "candidate", "implicit correction + observed action"); err != nil {
			return "", err
		}
	}
	if _, err = tx.Exec("INSERT INTO feedback(event,rule,decision) VALUES(?,?,'implicit')", j.event, id); err != nil {
		return "", err
	}
	if _, err = tx.Exec("INSERT INTO observations(event,rule,prior,evidence,subject,signal,repeated) VALUES(?,?,?,?,?,?,?)", j.event, id, j.prior, evidence, subject, j.signal, repeat); err != nil {
		return "", err
	}
	return "linked", metrics.Correction(tx, j.root, j.prior, j.key, j.turn)
}

// ProcessOne takes a single bounded job inside BEGIN IMMEDIATE. A crash rolls back
// the claim, so the next worker can retry without a stale lease or duplicate votes.
func (s *Store) ProcessOne(ctx context.Context, root string) (bool, error) {
	tx, err := s.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	var j job
	err = tx.QueryRow(`SELECT event,root,session,turn,prior,key,signal FROM jobs JOIN projects USING(root) WHERE root=? AND state='pending' AND enabled=1 ORDER BY event LIMIT 1`, root).Scan(&j.event, &j.root, &j.session, &j.turn, &j.prior, &j.key, &j.signal)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	state, err := j.process(tx)
	if err != nil {
		return false, err
	}
	if _, err = tx.Exec("UPDATE jobs SET state=? WHERE event=?", state, j.event); err != nil {
		return false, err
	}
	if err = promote(tx, root); err != nil {
		return false, err
	}
	return true, tx.Commit()
}

// Repair attaches only a matching pass on the correction turn, never on an unrelated later task.
func (s *Store) Repair(ctx context.Context, e Event) error {
	tx, err := s.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	_, err = tx.Exec(`UPDATE observations AS o SET repair=(SELECT p.id FROM reports p JOIN rules r ON r.id=o.rule
 WHERE p.root=? AND p.session=? AND p.turn=? AND
 ((r.key='generated.edit_source' AND instr(' / '||p.report||' / ',' / generated_source_pair pass: '||o.subject||' / ')>0)
 OR (r.key='contract.verify_consumers' AND instr(' / '||p.report||' / ',' / consumer_test_evidence pass: '||o.subject||' / ')>0))
 ORDER BY p.id DESC LIMIT 1) WHERE event IN(SELECT event FROM jobs WHERE root=? AND session=? AND turn=? AND state='linked')`, e.Root, e.Session, e.Turn, e.Root, e.Session, e.Turn)
	if err != nil {
		return err
	}
	if err = promote(tx, e.Root); err != nil {
		return err
	}
	return tx.Commit()
}

// promote applies a project-specific evaluation gate in addition to independent evidence.
func promote(tx *sql.Tx, root string) error {
	rows, err := tx.Query(`SELECT r.id FROM rules r JOIN cards c ON c.rule=r.id JOIN observations o ON o.rule=r.id JOIN jobs j ON j.event=o.event
 JOIN m5_tasks live ON live.root=j.root AND live.turn=j.turn AND live.cohort='live'
 JOIN evaluations v ON v.root=r.root AND v.passed=1 AND v.version=?
 WHERE r.root=? AND c.status='candidate' AND coalesce(c.reason,'')!='engineering document; manual review' AND r.key IN ('generated.edit_source','contract.verify_consumers')
 AND NOT EXISTS(SELECT 1 FROM jobs x JOIN m5_tasks t ON t.root=x.root AND t.turn=x.turn AND t.cohort='live' WHERE x.root=r.root AND x.key=r.key AND x.signal='counterexample')
 GROUP BY r.id HAVING count(DISTINCT j.session)>=2 AND count(o.repair)>0`, classifierVersion, root)
	if err != nil {
		return err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return err
	}
	for _, id := range ids {
		if err = transition(tx, id, "candidate", "active", "evaluation + two sessions + verified repair"); err != nil {
			return err
		}
	}
	return nil
}

// Work supports a resident consumer and bounded draining for tests and hook fallback.
func (s *Store) Work(ctx context.Context, root string, once bool) error {
	for {
		ok, err := s.ProcessOne(ctx, root)
		if err != nil {
			return err
		}
		if !ok {
			if once {
				return nil
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Second):
			}
		}
	}
}

func (s *Store) Review(root, id, action string) error {
	tx, err := s.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var status string
	if err = tx.QueryRow("SELECT coalesce(c.status,CASE active WHEN 1 THEN 'active' ELSE 'disabled' END) FROM rules r LEFT JOIN cards c ON c.rule=r.id WHERE root=? AND id=?", root, id).Scan(&status); err != nil {
		return err
	}
	next := map[string]string{"approve": "active", "reject": "rejected", "disable": "disabled", "rollback": "disabled"}[action]
	if status == "merged" || next == "" || action == "approve" && status != "candidate" && status != "conflict" || action == "rollback" && status != "active" {
		return fmt.Errorf("invalid transition: %s %s", status, action)
	}
	if action == "approve" {
		var present int
		er0 := tx.QueryRow("SELECT present FROM m81_sources WHERE root=? AND rule=?", root, id).Scan(&present)
		if er0 == nil {
			if present != 1 {
				return errors.New("source no longer current")
			}
			if other, er := normConflict(tx, root, id); er != nil {
				return er
			} else if other != "" {
				return fmt.Errorf("review and disable conflicting rule %s first", other)
			}
		} else if !errors.Is(er0, sql.ErrNoRows) {
			return er0
		}
		var conflict string
		er := tx.QueryRow(`SELECT r.id FROM m6_cards a JOIN m6_cards b ON a.kind=b.kind AND a.field=b.field AND a.rule<>b.rule JOIN rules r ON r.id=b.rule WHERE a.rule=? AND r.root=? AND r.active=1 LIMIT 1`, id, root).Scan(&conflict)
		if er == nil {
			return fmt.Errorf("conflicting active preference %s; review and disable it first", conflict)
		}
		if !errors.Is(er, sql.ErrNoRows) {
			return er
		}
	}
	if err = transition(tx, id, status, next, "manual "+action); err != nil {
		return err
	}
	return tx.Commit()
}
