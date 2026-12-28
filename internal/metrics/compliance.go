package metrics

import (
	"database/sql"
	"fmt"
	"io"
	"strings"
)

// One rule exposure per original task, regardless of Stop count or turn changes.
type Compliance struct {
	FirstCompliance, RepairSuccess, RepeatViolation                      RateValue
	Exposures, Unknown, Violations, Pending, Failed, Unverified, Skipped int
}
type AuditResult struct {
	Source, Initial, Repair string
	FirstProof, LastProof   int64
}

// Keep compact evidence beyond the diagnostic event retention period. No text,
// self-ratings, user inputs or file paths participate in the KPI calculation.
const ComplianceSchema = `
CREATE TABLE IF NOT EXISTS m65_checks(root TEXT,turn TEXT,rule TEXT,version INTEGER,source TEXT,state TEXT,first INTEGER,last INTEGER,PRIMARY KEY(root,turn,rule,version));`

// Backfill reads retained M6.3 receipts first and prefers the independent
// first and final M6.4 audit records when present.
func Backfill(db *sql.DB) error {
	var ready int
	if err := db.QueryRow("SELECT count(*) FROM sqlite_master WHERE name='m65_ready'").Scan(&ready); err != nil || ready != 0 {
		return err
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.Exec(`INSERT OR IGNORE INTO m65_checks
 SELECT g.root,g.turn,g.rule,v.version,'guard',g.state,g.first,g.last
 FROM m63_runs g JOIN m63_reviews v ON v.id=g.review WHERE g.state!='armed';
 CREATE TABLE IF NOT EXISTS m65_ready(id INTEGER PRIMARY KEY);`); err != nil {
		return err
	}
	if err = Capture(tx, 0); err != nil {
		return err
	}
	return tx.Commit()
}

// Capture snapshots the current guard outcome in the same transaction as
// the audit. A final verdict alone must never overwrite a failed first check.
func Capture(tx *sql.Tx, event int64) error {
	_, err := tx.Exec(`INSERT INTO m65_checks
 SELECT e.root,a.task,a.rule,a.version,'audit',a.state,g.first,a.proof
 FROM m64_audit a JOIN events e ON e.id=a.event JOIN m63_runs g
 ON g.root=e.root AND g.session=e.session AND g.turn=a.task AND g.rule=a.rule AND g.review=a.review
 WHERE (?1=0 OR a.event=?1) AND a.state!='observed' ORDER BY a.event
 ON CONFLICT(root,turn,rule,version) DO UPDATE SET source='audit',state=excluded.state,last=excluded.last,first=excluded.first`, event)
	return err
}

func auditResult(source, state string, first, last int64) *AuditResult {
	a := &AuditResult{Source: source, Initial: "unknown", FirstProof: first, LastProof: last}
	if first <= 0 {
		return a
	}
	switch state {
	case "passed":
		a.Initial = "consistent"
	case "skipped", "requested", "fixed", "failed", "unchanged", "unknown":
		a.Initial = "diverged"
		a.Repair = state
		if state == "unknown" && last == first {
			return &AuditResult{Source: source, Initial: "unknown", FirstProof: first, LastProof: last}
		}
		if (state == "fixed" || state == "failed") && last <= first {
			a.Repair = "unknown"
		}
	}
	return a
}

func (c *Compliance) add(a *AuditResult, prior bool) {
	c.Exposures++
	if a == nil || a.Initial != "consistent" && a.Initial != "diverged" {
		c.Unknown++
		return
	}
	bad := a.Initial == "diverged"
	c.FirstCompliance.add(!bad)
	if prior {
		c.RepeatViolation.add(bad)
	}
	if !bad {
		return
	}
	c.Violations++
	if a.Repair == "" || a.Repair == "skipped" {
		c.Skipped++
		return
	}
	c.RepairSuccess.add(a.Repair == "fixed")
	switch a.Repair {
	case "requested":
		c.Pending++
	case "failed":
		c.Failed++
	case "fixed":
	default:
		c.Unverified++
	}
}

func (s *Summary) compliance(t *Task, key string, v *RuleResult, prior map[string]bool, include bool) {
	if !v.Shown || !t.Emitted || !strings.HasPrefix(key, "learned.") || v.Rule == "" {
		return
	}
	group := fmt.Sprintf("%s|%s|%s|%s|%d", t.Cohort, t.Experiment, t.Arm, v.Rule, v.Version)
	if include {
		s.Compliance.add(v.Audit, prior[group])
		s.Effects[key].Compliance.add(v.Audit, prior[group])
	}
	if v.Audit != nil && v.Audit.Initial == "diverged" {
		prior[group] = true
	}
}

func complianceLine(w io.Writer, label string, c Compliance) {
	fmt.Fprintf(w, "%s 经验首次遵循率 %s，自动修复成功率 %s，重复违规率 %s\n", label, c.FirstCompliance, c.RepairSuccess, c.RepeatViolation)
	fmt.Fprintf(w, "  已输出 %d，首检未知 %d，首次违规 %d，未请求修复 %d，复检仍违规 %d，待复检 %d，复检证据不足 %d\n", c.Exposures, c.Unknown, c.Violations, c.Skipped, c.Failed, c.Pending, c.Unverified)
}

func comparison(w io.Writer, cur, prev Summary) {
	delta := func(a, b RateValue) string {
		if a.Total == 0 || b.Total == 0 {
			return "样本不足"
		}
		return fmt.Sprintf("%+.1f 个百分点", 100*(float64(a.Count)/float64(a.Total)-float64(b.Count)/float64(b.Total)))
	}
	a, b := cur.Compliance, prev.Compliance
	fmt.Fprintf(w, "较上期 · 首次遵循 %s，自动修复 %s，重复违规 %s（越低越好）\n", delta(a.FirstCompliance, b.FirstCompliance), delta(a.RepairSuccess, b.RepairSuccess), delta(a.RepeatViolation, b.RepeatViolation))
	if n := cur.Prompts - cur.Completed; n > 0 {
		fmt.Fprintf(w, "采集提示 · %d 条输入没有完成记录，请核对 health。仅凭输入无法判断经验是否生效。\n", n)
	}
}
