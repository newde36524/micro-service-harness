package metrics

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"time"
)

const collectionSchema = `
CREATE TABLE IF NOT EXISTS m66_turns(root TEXT,turn TEXT,session TEXT,started INTEGER,origin TEXT,state TEXT,abort_seconds INTEGER,PRIMARY KEY(root,turn));
CREATE TABLE IF NOT EXISTS m66_monitor(root TEXT PRIMARY KEY,heartbeat INTEGER);
CREATE TABLE IF NOT EXISTS m66_meta(root TEXT PRIMARY KEY,checked INTEGER,history INTEGER,logs INTEGER);`

type Collection struct {
	Session, Origin, State string
	AbortSeconds           int
}

type observation struct {
	Collection
	start, last, end                                                  int64
	status                                                            string
	desktop, helper, command, prompt, stop, tool, model, broken, near bool
}

func (x *observation) classify(now int64, history bool) {
	x.Origin = "unattributed"
	switch {
	case x.helper:
		x.Origin = "auxiliary"
	case x.desktop && x.status != "":
		x.Origin = "desktop"
		if x.command {
			x.Origin = "desktop_command"
		}
	case history && !x.desktop && x.near && x.AbortSeconds >= 0 && x.AbortSeconds <= 30 && !x.stop && !x.tool && !x.model && x.prompt:
		x.Origin = "likely_auxiliary"
	}
	switch {
	case x.AbortSeconds >= 0 && !x.stop:
		x.State = "shutdown"
	case x.status == "failed" || x.status == "interrupted" || x.status == "cancelled":
		x.State = "interrupted"
	case !x.prompt && x.status == "completed" && x.end > 0 && now-x.end >= 120:
		x.State = "missing_input"
	case x.stop && x.broken:
		x.State = "unpaired_tool"
	case x.stop && x.command && !x.tool:
		x.State = "missing_tool"
	case x.stop:
		x.State = "complete"
	case x.status == "completed" && x.end > 0 && now-x.end >= 120:
		x.State = "missing_stop"
	case now-x.last >= 3600 && x.status != "inProgress":
		x.State = "stalled"
	default:
		x.State = "pending"
	}
}

func localDB(name string) (*sql.DB, error) {
	home := os.Getenv("CODEX_HOME")
	if home == "" {
		h, err := os.UserHomeDir()
		if err != nil {
			return nil, err
		}
		home = filepath.Join(h, ".codex")
	}
	u := url.URL{Scheme: "file", Path: filepath.Join(home, name), RawQuery: "mode=ro&_pragma=query_only(1)"}
	return sql.Open("sqlite", u.String())
}

// Read only project-bound identifiers, turn status and event types, never
// message bodies or command output. A missing local index is not a gap.
func historyTurns(ctx context.Context, dir string, since int64, items map[string]*observation) error {
	db, err := localDB("state_5.sqlite")
	if err != nil {
		return err
	}
	defer db.Close()
	h, err := localDB("thread_history_1.sqlite")
	if err != nil {
		return err
	}
	defer h.Close()
	rows, err := db.QueryContext(ctx, `SELECT id,coalesce(thread_source,'') FROM threads WHERE cwd=? AND originator='Codex Desktop' AND (source='vscode' OR thread_source='guardian_review') AND recency_at>=?`, dir, since)
	if err != nil {
		return err
	}
	defer rows.Close()
	stmt, err := h.PrepareContext(ctx, `SELECT t.turn_id,t.status,t.started_at,coalesce(t.completed_at,0),
 EXISTS(SELECT 1 FROM thread_items i WHERE i.thread_id=t.thread_id AND i.turn_id=t.turn_id AND i.item_type='commandExecution')
 FROM thread_turns t WHERE t.thread_id=? AND t.started_at>=? AND t.first_user_item_id IS NOT NULL`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for rows.Next() {
		var session, source string
		if err = rows.Scan(&session, &source); err != nil {
			return err
		}
		for _, v := range items {
			if v.Session == session {
				v.desktop = true
				v.helper = source == "guardian_review"
			}
		}
		if source != "user" {
			continue
		}
		turns, er := stmt.QueryContext(ctx, session, since)
		if er != nil {
			return er
		}
		for turns.Next() {
			var id, status string
			var start, end int64
			var command bool
			if er = turns.Scan(&id, &status, &start, &end, &command); er != nil {
				turns.Close()
				return er
			}
			x := items[id]
			if x == nil {
				if status != "completed" {
					continue
				}
				x = &observation{Collection: Collection{Session: session, AbortSeconds: -1}, start: start, last: start}
				items[id] = x
			}
			if x.Session == session {
				x.status = status
				x.end = end
				x.desktop = true
				x.command = command
			}
		}
		er = turns.Err()
		turns.Close()
		if er != nil {
			return er
		}
	}
	return rows.Err()
}

// Refresh reconciles the retained Hook window and persists only the diagnosis.
// No synthetic input, task or Stop is inserted into the original ledger.
func Refresh(ctx context.Context, db *sql.DB, root, dir string, now int64) error {
	var first int64
	if err := db.QueryRowContext(ctx, "SELECT coalesce(min(started),0) FROM m5_tasks WHERE root=?", root).Scan(&first); err != nil || first == 0 {
		return err
	}
	since := max(first, now-14*86400)
	rows, err := db.QueryContext(ctx, `SELECT e.turn,e.session,min(e.created),max(e.created),max(e.kind='UserPromptSubmit'),max(e.kind='Stop'),
 max(e.kind IN ('PreToolUse','PostToolUse')),max(e.kind='PostModelRequest'),
 max(e.kind IN ('PreToolUse','PostToolUse') AND NOT EXISTS(SELECT 1 FROM events p WHERE p.root=e.root AND p.session=e.session AND p.turn=e.turn AND p.ref=e.ref AND p.kind=CASE e.kind WHEN 'PostToolUse' THEN 'PreToolUse' ELSE 'PostToolUse' END)),
 max(e.kind='UserPromptSubmit' AND EXISTS(SELECT 1 FROM events z WHERE z.root=e.root AND z.kind='Stop' AND z.session<>e.session AND z.created BETWEEN e.created-15 AND e.created))
 FROM events e WHERE e.root=? AND e.created>=? AND e.turn!='' GROUP BY e.session,e.turn HAVING max(e.kind='UserPromptSubmit')=1`, root, since-2)
	if err != nil {
		return err
	}
	items := map[string]*observation{}
	for rows.Next() {
		var id string
		x := &observation{}
		x.AbortSeconds = -1
		if err = rows.Scan(&id, &x.Session, &x.start, &x.last, &x.prompt, &x.stop, &x.tool, &x.model, &x.broken, &x.near); err != nil {
			rows.Close()
			return err
		}
		items[id] = x
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	history := historyTurns(ctx, dir, since, items) == nil
	logs, err := localDB("logs_2.sqlite")
	logOK := err == nil
	if logOK {
		defer logs.Close()
		var schema int
		logOK = logs.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_master WHERE name='logs'").Scan(&schema) == nil && schema == 1
		for id, x := range items {
			if !logOK {
				break
			}
			if !x.prompt || x.stop {
				continue
			}
			var ts sql.NullInt64
			er := logs.QueryRowContext(ctx, `SELECT min(ts) FROM logs WHERE thread_id=? AND ts BETWEEN ? AND ? AND target='codex_core::tasks' AND instr(feedback_log_body,'op.dispatch.shutdown')>0 AND instr(feedback_log_body,'aborting running task')>0 AND instr(feedback_log_body,'sub_id="'||?||'"')>0`, x.Session, x.start, now, id).Scan(&ts)
			if er != nil {
				logOK = false
				break
			}
			if ts.Valid {
				x.AbortSeconds = int(ts.Int64 - x.start)
			}
		}
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for id, x := range items {
		x.classify(now, history)
		if !x.prompt && (!history || x.State != "missing_input") {
			continue
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO m66_turns VALUES(?,?,?,?,?,?,?) ON CONFLICT(root,turn) DO UPDATE SET
 session=excluded.session,started=excluded.started,origin=excluded.origin,state=excluded.state,abort_seconds=excluded.abort_seconds
 WHERE excluded.origin IN ('desktop','desktop_command') OR (m66_turns.origin NOT IN ('desktop','desktop_command') AND (excluded.state='complete' OR m66_turns.state!='shutdown'))`, root, id, x.Session, x.start, x.Origin, x.State, x.AbortSeconds); err != nil {
			return err
		}
	}
	if _, err = tx.ExecContext(ctx, "INSERT OR REPLACE INTO m66_meta VALUES(?,?,?,?)", root, now, history, logOK); err != nil {
		return err
	}
	return tx.Commit()
}

func CollectionDetails(db *sql.DB, root string, w io.Writer) error {
	rows, err := db.Query(`SELECT c.session,c.turn,c.origin,c.state,c.abort_seconds,coalesce(t.cohort,'untracked') FROM m66_turns c LEFT JOIN m5_tasks t USING(root,turn) WHERE c.root=? ORDER BY c.started DESC LIMIT 200`, root)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var session, id, origin, state, cohort string
		var delay int
		if err = rows.Scan(&session, &id, &origin, &state, &delay, &cohort); err != nil {
			return err
		}
		fmt.Fprintf(w, "%s %s %s %s session=%s", id, cohort, origin, state, session)
		if delay >= 0 {
			fmt.Fprintf(w, " shutdown_delay=%ds", delay)
		}
		fmt.Fprintln(w)
	}
	return rows.Err()
}

func RefreshLocal(db *sql.DB, root, dir string, timeout time.Duration) error {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	return Refresh(ctx, db, root, dir, time.Now().Unix())
}

// Coverage concerns observable desktop rounds only. A captured CLI turn
// without a desktop identity is neither a confirmed desktop turn nor a gap.
type Quality struct {
	CommandCoverage                                                                                RateValue
	DesktopCoverage, Evaluable                                                                     RateValue
	Auxiliary, Unattributed, Interrupted, Pending, MissingInput, MissingTool, MissingStop, Stalled int
	Trust                                                                                          string
}

func (q *Quality) observe(c *Collection) {
	if c == nil {
		q.Unattributed++
		return
	}
	if c.Origin == "auxiliary" || c.Origin == "likely_auxiliary" {
		q.Auxiliary++
		return
	}
	if c.Origin == "unattributed" {
		q.Unattributed++
	}
	switch c.State {
	case "interrupted", "shutdown":
		q.Interrupted++
		return
	case "pending":
		q.Pending++
		return
	case "stalled":
		q.Stalled++
		return
	case "missing_input":
		q.MissingInput++
	case "unpaired_tool", "missing_tool":
		q.MissingTool++
	case "missing_stop":
		q.MissingStop++
	}
	if c.Origin == "desktop_command" {
		q.CommandCoverage.add(c.State == "complete")
	}
	if c.Origin == "desktop" || c.Origin == "desktop_command" {
		q.DesktopCoverage.add(c.State == "complete")
	}
}
func (q *Quality) conclude(c Compliance) {
	q.Evaluable = RateValue{c.FirstCompliance.Total, c.Exposures}
	switch {
	case q.MissingInput+q.MissingTool+q.MissingStop > 0:
		q.Trust = "GAPS"
	case q.Stalled > 0:
		q.Trust = "STALE"
	case q.DesktopCoverage.Total == 0:
		q.Trust = "UNVERIFIED"
	case q.Evaluable.Count < 10:
		q.Trust = "LOW_SAMPLE"
	case q.Unattributed > 0 || c.Unknown > 0:
		q.Trust = "PARTIAL"
	default:
		q.Trust = "OBSERVED"
	}
}
func qualityLine(w io.Writer, q Quality) {
	fmt.Fprintf(w, "  数据可信度 %s，桌面完整采集率 %s，有命令活动的轮次覆盖率 %s，经验可评估率 %s\n", q.Trust, q.DesktopCoverage, q.CommandCoverage, q.Evaluable)
	fmt.Fprintf(w, "  辅助或疑似辅助 %d，来源未确认 %d，已中断 %d，进行中 %d，超时待查 %d，缺输入 %d，工具不完整 %d，缺 Stop %d\n", q.Auxiliary, q.Unattributed, q.Interrupted, q.Pending, q.Stalled, q.MissingInput, q.MissingTool, q.MissingStop)
}
