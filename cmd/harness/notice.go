package main

import (
	"database/sql"
	"fmt"
	"github.com/newde36524/micro-service-harness/internal/metrics"
	"strings"
	"time"
)

// notices returns only local status messages, never review text in model instructions.
func notices(db *sql.DB, root string, now time.Time) (string, error) {
	var enabled bool
	if err := db.QueryRow("SELECT coalesce((SELECT enabled FROM projects WHERE root=?),0)", root).Scan(&enabled); err != nil || !enabled {
		return "", err
	}
	var notes []string
	_, err := metrics.Weekly(db, root, now)
	if err != nil {
		return "", err
	}
	tx, err := db.Begin()
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	// A killed worker must never count as a successful verification.
	if _, err = tx.Exec("UPDATE m90_jobs SET state='interrupted',detail='worker timeout',updated=? WHERE root=? AND state IN ('queued','running') AND updated<=?", now.Unix(), root, now.Unix()-300); err != nil {
		return "", err
	}
	var total, verified int
	if err = tx.QueryRow(`SELECT count(*),count(*) FILTER(WHERE state='verified') FROM m90_jobs w WHERE root=? AND state NOT IN ('requested','queued','running')
    AND NOT EXISTS(SELECT 1 FROM m90_notified n WHERE n.root=w.root AND n.session=w.session AND n.turn=w.turn)`, root).Scan(&total, &verified); err != nil {
		return "", err
	}
	if total > 0 {
		if _, err = tx.Exec("INSERT OR IGNORE INTO m90_notified SELECT root,session,turn FROM m90_jobs WHERE root=? AND state NOT IN ('requested','queued','running')", root); err != nil {
			return "", err
		}
		notes = append(notes, fmt.Sprintf("Harness M9 复检通过 %d/%d，详情见 harness runtime stack。", verified, total))
	}
	// Scheduled snapshots remain available for the next interactive prompt.
	var n int
	if err = tx.QueryRow("SELECT count(*) FROM weekly WHERE root=? AND until>coalesce((SELECT until FROM delivered WHERE root=?),0)", root, root).Scan(&n); err != nil {
		return "", err
	}
	if n > 0 {
		if _, err = tx.Exec("INSERT OR REPLACE INTO delivered(root,until) SELECT root,max(until) FROM weekly WHERE root=? GROUP BY root", root); err != nil {
			return "", err
		}
		notes = append(notes, fmt.Sprintf("已生成 %d 份 Harness 周报，可请 Codex 在项目目录用 harness weekly 查看。", n))
	}
	if res, er := tx.Exec("UPDATE m67_snapshot SET sent=? WHERE root=? AND pending>0 AND checked>=? AND sent<=?", now.Unix(), root, now.Unix()-7200, now.Unix()-86400); er == nil {
		if changed, _ := res.RowsAffected(); changed > 0 {
			notes = append(notes, "Harness 经验优化建议待人工审核，请运行 harness lifecycle 查看。")
		}
	}
	var id, key string
	err = tx.QueryRow(`SELECT r.id,r.key FROM rules r JOIN cards c ON c.rule=r.id
 LEFT JOIN reminders m ON m.rule=r.id
 WHERE r.root=? AND c.status IN ('candidate','conflict')
 AND NOT EXISTS(SELECT 1 FROM m81_sources n WHERE n.rule=r.id AND n.present=0)
 AND (m.sent IS NULL OR m.sent<=? OR m.sent<c.updated)
 ORDER BY m.sent,c.updated,r.id LIMIT 1`, root, now.Add(-24*time.Hour).Unix()).Scan(&id, &key)
	if err == nil {
		if _, err = tx.Exec("INSERT OR REPLACE INTO reminders(rule,sent) VALUES(?,?)", id, now.Unix()); err != nil {
			return "", err
		}
		notes = append(notes, fmt.Sprintf("Harness 经验待人工审核 · %s [%s]，运行 harness memory explain %s 查看证据。", key, id, id))
	} else if err != sql.ErrNoRows {
		return "", err
	}
	return strings.Join(notes, "\n"), tx.Commit()
}

// weekly prints a local snapshot without mutating any experience.
func weekly(db *sql.DB, root string, args []string) error {
	if len(args) == 1 && args[0] == "--current" {
		body, err := metrics.CurrentWeek(db, root, time.Now())
		if err == nil {
			fmt.Print(body)
		}
		return err
	}
	if len(args) > 1 || len(args) == 1 && args[0] != "--all" {
		return fmt.Errorf("weekly [--all|--current]")
	}
	if _, err := metrics.Weekly(db, root, time.Now()); err != nil {
		return err
	}
	q := "SELECT body FROM weekly WHERE root=? ORDER BY until DESC"
	if len(args) == 0 {
		q += " LIMIT 1"
	}
	rows, err := db.Query(q, root)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var body string
		if err = rows.Scan(&body); err != nil {
			return err
		}
		fmt.Print(body)
	}
	return rows.Err()
}
