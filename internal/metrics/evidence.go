package metrics

import "database/sql"

// EvidenceSchema is additive so earlier v5 records stay readable.
const EvidenceSchema = collectionSchema + ComplianceSchema + `
CREATE TABLE IF NOT EXISTS m14_filtered(root TEXT,session TEXT,turn TEXT,created INTEGER DEFAULT(unixepoch()),PRIMARY KEY(root,session,turn));
CREATE TABLE IF NOT EXISTS m7_runs(root TEXT,turn TEXT,session TEXT,rule TEXT,version INTEGER,review INTEGER,first INTEGER,path TEXT,initial TEXT,emitted INTEGER DEFAULT 0,state TEXT DEFAULT 'pending',last INTEGER DEFAULT 0,PRIMARY KEY(root,turn,rule));
CREATE INDEX IF NOT EXISTS m7_session ON m7_runs(root,session,state);
CREATE TABLE IF NOT EXISTS m7_retry(root TEXT,turn TEXT,rule TEXT,event INTEGER,PRIMARY KEY(root,turn,rule));
CREATE TABLE IF NOT EXISTS m6_outcomes(root TEXT,turn TEXT,key TEXT,result TEXT,PRIMARY KEY(root,turn,key));
CREATE TABLE IF NOT EXISTS m53_evidence(root TEXT,turn TEXT,emitted INTEGER DEFAULT 0,sequence TEXT DEFAULT '',PRIMARY KEY(root,turn));
CREATE TABLE IF NOT EXISTS m53_alerts(root TEXT PRIMARY KEY,sent INTEGER);`

// Emitted confirms stdout delivery only, not that the model read or obeyed it.
func Emitted(db *sql.DB, root, turn string) error {
	_, err := db.Exec("INSERT INTO m53_evidence(root,turn,emitted) VALUES(?,?,1) ON CONFLICT(root,turn) DO UPDATE SET emitted=1", root, turn)
	return err
}

// verdict deliberately leaves legacy, unrelated, simultaneous and unfinished edits unverified.
func verdict(key string, r *RuleResult, t *Task) string {
	if !r.Shown {
		return ""
	}
	if !t.Emitted {
		return "output-unconfirmed"
	}
	if r.Corrected {
		return "corrected"
	}
	if t.Completed && r.Observed != "" {
		return r.Observed
	}
	if !t.Completed || t.Stops == 0 {
		return "incomplete"
	}
	switch key {
	case Consumer:
		if r.Final == "pass" && t.LastTest == "pass" {
			return "verified"
		}
		if r.Final == "missing-receipt" {
			return "missing-receipt"
		}
		if r.Final == "test-failure" {
			return "test-failed"
		}
	case Generated:
		if t.Sequence == "output-first" {
			return "output-first"
		}
		if r.Final == "pass" && t.Sequence == "source-first" {
			return "source-first"
		}
		if r.Final == "pass" {
			return "pair-only"
		}
	}
	return "unknown"
}
