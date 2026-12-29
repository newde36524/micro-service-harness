// Package metrics keeps a compact, project-local evaluation ledger independent
// of the short-lived diagnostic event log. It never stores prompt or file text.
package metrics

import (
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
)

const RuntimeSchema = `
CREATE TABLE IF NOT EXISTS m85_reviews(id INTEGER PRIMARY KEY,root TEXT,rule TEXT,version INTEGER,file TEXT,name TEXT,suite TEXT,cases TEXT,mode TEXT,created INTEGER DEFAULT(unixepoch()));
CREATE INDEX IF NOT EXISTS m85_latest ON m85_reviews(root,rule,id);
CREATE TABLE IF NOT EXISTS m85_runs(root TEXT,session TEXT,turn TEXT,rule TEXT,review INTEGER,state TEXT,first INTEGER DEFAULT 0,last INTEGER DEFAULT 0,digest TEXT DEFAULT '',created INTEGER DEFAULT(unixepoch()),PRIMARY KEY(root,session,turn,rule));
CREATE TABLE IF NOT EXISTS m85_results(event INTEGER,root TEXT,turn TEXT,rule TEXT,review INTEGER,state TEXT,proof INTEGER,failed TEXT,ms INTEGER,created INTEGER DEFAULT(unixepoch()),PRIMARY KEY(root,event,rule));`

const Schema = RuntimeSchema + EvidenceSchema + `
CREATE TABLE IF NOT EXISTS m5_tasks(root TEXT,turn TEXT,started INTEGER,repair INTEGER DEFAULT 0,cohort TEXT,model TEXT DEFAULT '',experiment TEXT DEFAULT '',arm TEXT DEFAULT '',prompt_hash TEXT DEFAULT '',baseline TEXT DEFAULT '',latency_us INTEGER,finished INTEGER,PRIMARY KEY(root,turn));
CREATE INDEX IF NOT EXISTS m5_period ON m5_tasks(root,cohort,started);
CREATE TABLE IF NOT EXISTS m5_trials(root TEXT,name TEXT,arm TEXT,PRIMARY KEY(root,name));
CREATE TABLE IF NOT EXISTS m5_rules(root TEXT,turn TEXT,key TEXT,rule TEXT DEFAULT '',version INTEGER DEFAULT 0,exposed INTEGER DEFAULT 0,corrected INTEGER DEFAULT 0,review TEXT DEFAULT '',PRIMARY KEY(root,turn,key));
CREATE TABLE IF NOT EXISTS m5_checks(id INTEGER PRIMARY KEY,root TEXT,turn TEXT,generated TEXT,consumer TEXT,retry INTEGER,at INTEGER);
CREATE INDEX IF NOT EXISTS m5_attempts ON m5_checks(root,turn,id);
CREATE TABLE IF NOT EXISTS m5_tests(id INTEGER PRIMARY KEY,root TEXT,turn TEXT,result TEXT,at INTEGER);
CREATE INDEX IF NOT EXISTS m5_verifications ON m5_tests(root,turn,id);
PRAGMA user_version=5;`

const Generated = "generated.edit_source"
const Consumer = "contract.verify_consumers"

var nameRE = regexp.MustCompile("^[a-zA-Z0-9_-]{1,48}$")
var tagRE = regexp.MustCompile("^\\[M5:([a-zA-Z0-9_-]{1,48})\\]")

// Trial affects only explicitly tagged prompts. Removing a trial never removes results.
func Trial(db *sql.DB, root, name, arm string) error {
	if !nameRE.MatchString(name) {
		return errors.New("invalid trial name")
	}
	if arm == "end" {
		_, err := db.Exec("DELETE FROM m5_trials WHERE root=? AND name=?", root, name)
		return err
	}
	if arm != "off" && arm != "on" {
		return errors.New("trial NAME on|off|end")
	}
	_, err := db.Exec("INSERT OR REPLACE INTO m5_trials VALUES(?,?,?)", root, name, arm)
	return err
}

// Begin freezes treatment at prompt time. Only opt-in experiments need a prompt fingerprint.
func Begin(tx *sql.Tx, root, turn, prompt, model string) (bool, error) {
	cohort, name, arm, hash := "live", "", "", ""
	if m := tagRE.FindStringSubmatch(strings.TrimSpace(prompt)); m != nil {
		name = m[1]
		cohort = "trial"
		err := tx.QueryRow("SELECT arm FROM m5_trials WHERE root=? AND name=?", root, name).Scan(&arm)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return false, err
		}
		hash = fmt.Sprintf("%x", sha256.Sum256([]byte(strings.TrimSpace(prompt))))
	}
	_, err := tx.Exec("INSERT OR IGNORE INTO m5_tasks(root,turn,started,cohort,model,experiment,arm,prompt_hash) VALUES(?,?,unixepoch(),?,?,?,?,?)", root, turn, cohort, model, name, arm, hash)
	return arm == "off", err
}

// Exposure records eligibility separately from the hook's selection for output.
func Exposure(tx *sql.Tx, root, turn, key, id string, version int, shown bool) error {
	_, err := tx.Exec("INSERT OR IGNORE INTO m5_rules(root,turn,key,rule,version,exposed) VALUES(?,?,?,?,?,?)", root, turn, key, id, version, shown)
	return err
}

// status normalizes the M3 report vocabulary. A missing mandatory receipt is a
// delivery failure, not a failed Go test. Unknown dominates a partial pass.
func status(report string) (string, string) {
	gen, consumer := "", ""
	for _, part := range strings.Split(report, " / ") {
		switch {
		case strings.HasPrefix(part, "generated_source_pair unknown:"):
			gen = "unknown"
		case strings.HasPrefix(part, "generated_source_pair pass:") && gen == "":
			gen = "pass"
		case strings.HasPrefix(part, "consumer_test_evidence pass:"):
			consumer = "pass"
		case strings.HasPrefix(part, "consumer_test_evidence fail:"):
			consumer = "test-failure"
		case strings.HasPrefix(part, "consumer_test_evidence unknown; required"):
			consumer = "missing-receipt"
		case strings.HasPrefix(part, "consumer_test_evidence unknown"):
			consumer = "unknown"
		}
	}
	if strings.Contains(report, "unknown: ") && (consumer == "pass" || consumer == "") {
		for _, part := range strings.Split(report, " / ") {
			if strings.HasPrefix(part, "unknown: ") {
				consumer = "unknown"
				break
			}
		}
	}
	return gen, consumer
}

func Stop(tx *sql.Tx, root, turn, report string, retry bool) error {
	gen, consumer := status(report)
	_, err := tx.Exec("INSERT INTO m5_checks(root,turn,generated,consumer,retry,at) VALUES(?,?,?,?,?,unixepoch())", root, turn, gen, consumer, retry)
	return err
}

// Correction references the previous turn; the corrective prompt is not itself an error.
func Correction(tx *sql.Tx, root string, prior int64, key, fixTurn string) error {
	if _, err := tx.Exec("UPDATE m5_tasks SET repair=1 WHERE root=? AND turn=?", root, fixTurn); err != nil {
		return err
	}
	_, err := tx.Exec(`INSERT INTO m5_rules(root,turn,key,corrected)
 SELECT e.root,e.turn,?,1 FROM events e WHERE e.root=? AND e.id=? AND e.kind='Stop'
 AND NOT EXISTS(SELECT 1 FROM m5_tasks old JOIN m5_tasks fix ON fix.root=old.root AND fix.turn=? WHERE old.root=e.root AND old.turn=e.turn AND old.cohort!=fix.cohort)
 ON CONFLICT(root,turn,key) DO UPDATE SET corrected=1`, key, root, prior, fixTurn)
	return err
}

// Migrate reconstructs only observable historical data. Pre-M5 verification
// receipts are last-write-wins, so they cannot establish the first test outcome.
func Migrate(tx *sql.Tx) error {
	_, err := tx.Exec(`
 INSERT OR IGNORE INTO m5_tasks(root,turn,started,cohort,finished)
 SELECT t.root,t.turn,t.created,'legacy',(SELECT max(e.created) FROM events e WHERE e.root=t.root AND e.turn=t.turn AND e.kind='Stop') FROM turns t;
 UPDATE m5_tasks SET repair=1 WHERE EXISTS(SELECT 1 FROM observations o JOIN events e ON e.id=o.event WHERE e.root=m5_tasks.root AND e.turn=m5_tasks.turn);
 INSERT OR IGNORE INTO m5_rules(root,turn,key,rule,version,exposed)
 SELECT a.root,a.turn,r.key,a.rule,a.version,1 FROM applications a JOIN rules r ON r.id=a.rule;
 INSERT INTO m5_rules(root,turn,key,corrected)
 SELECT e.root,e.turn,r.key,1 FROM observations o JOIN events e ON e.id=o.prior JOIN rules r ON r.id=o.rule WHERE e.kind='Stop'
 ON CONFLICT(root,turn,key) DO UPDATE SET corrected=1;`)
	if err != nil {
		return err
	}
	rows, err := tx.Query("SELECT root,turn,report,retry,created FROM reports ORDER BY id")
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var root, turn, report string
		var retry bool
		var at int64
		if err = rows.Scan(&root, &turn, &report, &retry, &at); err != nil {
			return err
		}
		g, c := status(report)
		if _, err = tx.Exec("INSERT INTO m5_checks(root,turn,generated,consumer,retry,at) VALUES(?,?,?,?,?,?)", root, turn, g, c, retry, at); err != nil {
			return err
		}
	}
	return rows.Err()
}

// Timing samples hook processing before writing stdout. Telemetry failure must not block a response.
func Timing(db *sql.DB, root, turn string, start time.Time) {
	_, _ = db.Exec("UPDATE m5_tasks SET latency_us=? WHERE root=? AND turn=? AND latency_us IS NULL", time.Since(start).Microseconds(), root, turn)
}

// Rate requires an actual exposure for a user judgement. Silence is never counted as approval.
func Rate(db *sql.DB, root, turn, key, rating string) error {
	if rating == "clear" {
		rating = ""
	} else if rating != "useful" && rating != "false-positive" {
		return errors.New("rate TURN KEY useful|false-positive|clear")
	}
	r, err := db.Exec("UPDATE m5_rules SET review=? WHERE root=? AND turn=? AND key=? AND exposed=1", rating, root, turn, key)
	if err != nil {
		return err
	}
	if n, _ := r.RowsAffected(); n != 1 {
		return errors.New("no matching exposure in this project")
	}
	return nil
}
