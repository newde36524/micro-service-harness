package metrics

import (
	"context"
	"database/sql"
	"encoding/json"
	"flag"
	"fmt"
	"io"

	"os"

	"slices"
	"sort"
	"time"
)

// SessionHealth describes observed events, never inferred user messages.
type SessionHealth struct {
	LatestOrigin, LatestState                             string
	ID, State                                             string
	Prompt, Tools, Stop, Events                           int
	Last, LastPrompt, LastTool, LastStop, DesktopActivity int64
}
type Health struct {
	Filtered7                                     int
	LastMonitor                                   int64
	Auxiliary, MissingInput, MissingStop, ToolGap int
	HistoryAvailable, LogsAvailable               bool
	LastReconcile                                 int64
	Enabled                                       bool
	Session                                       SessionHealth
	Desktop, Collection                           string
	Live7, LiveOpen, RecentDesktop                int
	LastLive, LastPrompt, LastTool, LastStop      int64
	Suspects                                      []string
}

// desktopActivity only reads local metadata for this checkout. Missing or
// incompatible Codex databases must not be interpreted as inactivity.
func desktopActivity(ctx context.Context, dir string, since int64) (map[string]int64, error) {
	db, err := localDB("state_5.sqlite")
	if err != nil {
		return nil, err
	}
	defer db.Close()
	rows, err := db.QueryContext(ctx, "SELECT id,recency_at FROM threads WHERE cwd=? AND originator='Codex Desktop' AND source='vscode' AND archived=0 AND recency_at>=?", dir, since)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := map[string]int64{}
	for rows.Next() {
		var id string
		var at int64
		if err = rows.Scan(&id, &at); err != nil {
			return nil, err
		}
		result[id] = at
	}
	return result, rows.Err()
}

// Inspect uses a seven-day window and a two-minute delay for late Hook writes.
func Inspect(db *sql.DB, root, dir, session string, now int64) (Health, error) {
	var h Health
	h.Session = SessionHealth{ID: session, State: "UNSPECIFIED"}
	since := now - 7*86400
	if err := db.QueryRow("SELECT count(*) FROM m14_filtered WHERE root=? AND created>=?", root, since).Scan(&h.Filtered7); err != nil {
		return h, err
	}
	if err := db.QueryRow(`SELECT coalesce((SELECT enabled FROM projects WHERE root=?),0),
 count(CASE WHEN started>=? THEN 1 END),count(CASE WHEN started>=? AND finished IS NULL AND started<? THEN 1 END),coalesce(max(started),0) FROM m5_tasks t WHERE root=? AND cohort='live' AND NOT EXISTS(SELECT 1 FROM m66_turns c WHERE c.root=t.root AND c.turn=t.turn AND (origin IN ('auxiliary','likely_auxiliary') OR state IN ('interrupted','shutdown')))`, root, since, since, now-3600, root).Scan(&h.Enabled, &h.Live7, &h.LiveOpen, &h.LastLive); err != nil {
		return h, err
	}
	rows, err := db.Query(`SELECT session,kind,count(*),max(created) FROM events WHERE root=? AND (created>=? OR session=?) GROUP BY session,kind`, root, since, session)
	if err != nil {
		return h, err
	}
	defer rows.Close()
	prompts := map[string]int64{}
	observed := map[string]int64{}
	for rows.Next() {
		var id, k string
		var n int
		var at int64
		if err = rows.Scan(&id, &k, &n, &at); err != nil {
			return h, err
		}
		observed[id] = max(observed[id], at)
		s := &h.Session
		if id == session {
			s.Events += n
			s.Last = max(s.Last, at)
		}
		switch k {
		case "UserPromptSubmit":
			prompts[id] = at
			h.LastPrompt = max(h.LastPrompt, at)
			if id == session {
				s.Prompt = n
				s.LastPrompt = at
			}
		case "PostToolUse", "PreToolUse":
			h.LastTool = max(h.LastTool, at)
			if id == session {
				s.Tools += n
				s.LastTool = max(s.LastTool, at)
			}
		case "Stop":
			h.LastStop = max(h.LastStop, at)
			if id == session {
				s.Stop = n
				s.LastStop = at
			}
		}
	}
	if err = rows.Err(); err != nil {
		return h, err
	}
	if session != "" {
		switch {
		case h.Session.Prompt > 0:
			h.Session.State = "PROMPT_OBSERVED"
		case h.Session.Events > 0:
			h.Session.State = "PARTIAL"
		default:
			h.Session.State = "NOT_OBSERVED"
		}
	}
	var first int64
	if err = db.QueryRow("SELECT coalesce(min(started),0) FROM m5_tasks WHERE root=?", root).Scan(&first); err != nil {
		return h, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
	defer cancel()
	activity, err := desktopActivity(ctx, dir, max(first, since))
	h.Desktop = "available"
	if err != nil {
		h.Desktop = "unavailable"
	}
	h.RecentDesktop = len(activity)
	h.Session.DesktopActivity = activity[session]
	for id, at := range activity {
		if at > now || prompts[id] > 0 && at <= observed[id]+120 {
			continue
		}
		// A thread update alone is not proof of a new prompt.
		if at <= now-120 || id == session && prompts[id] == 0 {
			h.Suspects = append(h.Suspects, id)
		}
	}
	if err = db.QueryRow("SELECT coalesce(max(checked),0),coalesce(max(history),0),coalesce(max(logs),0) FROM m66_meta WHERE root=?", root).Scan(&h.LastReconcile, &h.HistoryAvailable, &h.LogsAvailable); err != nil {
		return h, err
	}
	if err = db.QueryRow("SELECT coalesce(max(heartbeat),0) FROM m66_monitor WHERE root=?", root).Scan(&h.LastMonitor); err != nil {
		return h, err
	}
	gaps, err := db.Query("SELECT session,state,origin FROM m66_turns WHERE root=? AND started>=?", root, since)
	if err != nil {
		return h, err
	}
	for gaps.Next() {
		var id, state, origin string
		if err = gaps.Scan(&id, &state, &origin); err != nil {
			gaps.Close()
			return h, err
		}
		if origin == "auxiliary" || origin == "likely_auxiliary" {
			h.Auxiliary++
			if id == session {
				h.Session.State = "AUXILIARY_SUSPECTED"
			}
			continue
		}
		switch state {
		case "missing_input":
			h.MissingInput++
		case "missing_stop":
			h.MissingStop++
		case "unpaired_tool", "missing_tool":
			h.ToolGap++
		default:
			continue
		}
		if !slices.Contains(h.Suspects, id) {
			h.Suspects = append(h.Suspects, id)
		}
	}
	err = gaps.Err()
	gaps.Close()
	if err != nil {
		return h, err
	}
	if session != "" {
		er := db.QueryRow("SELECT origin,state FROM m66_turns WHERE root=? AND session=? ORDER BY started DESC LIMIT 1", root, session).Scan(&h.Session.LatestOrigin, &h.Session.LatestState)
		if er != nil && er != sql.ErrNoRows {
			return h, er
		}
	}
	sort.Strings(h.Suspects)
	if h.Session.Prompt > 0 && activity[session] > h.Session.Last+120 && activity[session] <= now-120 {
		h.Session.State = "POSSIBLE_GAP"
	}
	switch {
	case !h.Enabled:
		h.Collection = "DISABLED"
	case h.MissingInput+h.MissingStop+h.ToolGap > 0:
		h.Collection = "HOOK_GAP"
	case len(h.Suspects) > 0:
		h.Collection = "POSSIBLE_GAP"
	case h.LiveOpen > 0:
		h.Collection = "OPEN_OVER_1H"
	case h.Desktop == "unavailable":
		h.Collection = "UNKNOWN"
	case h.Live7 == 0:
		h.Collection = "NO_LIVE_SAMPLE"
	default:
		h.Collection = "LIVE_OBSERVED"
	}
	return h, nil
}

func timestamp(v int64) string {
	if v == 0 {
		return "—"
	}
	return time.Unix(v, 0).Local().Format(time.RFC3339)
}

// PrintHealth accepts an explicit thread ID when run from a regular terminal.
func PrintHealth(db *sql.DB, root, dir string, args []string, w io.Writer) error {
	f := flag.NewFlagSet("health", flag.ContinueOnError)
	session := f.String("session", os.Getenv("CODEX_THREAD_ID"), "Codex thread ID")
	details := f.Bool("details", false, "show turn diagnoses")
	js := f.Bool("json", false, "machine readable")
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() != 0 || *details && *js {
		return fmt.Errorf("health [--session ID] [--json|--details]")
	}
	h, err := Inspect(db, root, dir, *session, time.Now().Unix())
	if err != nil {
		return err
	}
	if *js {
		return json.NewEncoder(w).Encode(h)
	}
	s := h.Session
	fmt.Fprintf(w, "session=%s status=%s events=%d prompts=%d tool_events=%d stops=%d last_event=%s desktop_activity=%s\n", s.ID, s.State, s.Events, s.Prompt, s.Tools, s.Stop, timestamp(s.Last), timestamp(s.DesktopActivity))
	fmt.Fprintf(w, "collection=%s live_7d=%d open_over_1h=%d last_live=%s desktop=%s recent_threads=%d suspects=%d\n", h.Collection, h.Live7, h.LiveOpen, timestamp(h.LastLive), h.Desktop, h.RecentDesktop, len(h.Suspects))
	fmt.Fprintf(w, "project last_prompt=%s last_tool=%s last_stop=%s\n", timestamp(h.LastPrompt), timestamp(h.LastTool), timestamp(h.LastStop))
	fmt.Fprintf(w, "filtered_before_recall_7d=%d\n", h.Filtered7)
	fmt.Fprintf(w, "auxiliary_or_likely=%d missing_input=%d missing_stop=%d incomplete_tools=%d history=%t logs=%t checked=%s\n", h.Auxiliary, h.MissingInput, h.MissingStop, h.ToolGap, h.HistoryAvailable, h.LogsAvailable, timestamp(h.LastReconcile))
	if len(h.Suspects) > 0 {
		fmt.Fprintf(w, "suspect_sessions=%v\n", h.Suspects)
		fmt.Fprintln(w, "请核对缺口所在会话的 /hooks。只有桌面活动时间变化时，不能据此断定有输入。")
	}
	fmt.Fprintf(w, "last_independent_monitor=%s\n", timestamp(h.LastMonitor))
	if s.LatestState != "" {
		fmt.Fprintf(w, "latest_origin=%s latest_state=%s\n", s.LatestOrigin, s.LatestState)
	}
	if *details {
		return CollectionDetails(db, root, w)
	}
	return nil
}

// Alert checks once per input and limits warnings to one per project per day.
// Without a working input hook, doctor or health is the independent check.
func Alert(db *sql.DB, root, dir, session string, now int64) string {
	var sent int64
	if err := db.QueryRow("SELECT coalesce((SELECT sent FROM m53_alerts WHERE root=?),0)", root).Scan(&sent); err != nil || sent > now-86400 {
		return ""
	}
	h, err := Inspect(db, root, dir, session, now)
	if err != nil || !h.Enabled || len(h.Suspects) == 0 && h.LiveOpen == 0 {
		return ""
	}
	res, err := db.Exec("INSERT INTO m53_alerts(root,sent) VALUES(?,?) ON CONFLICT(root) DO UPDATE SET sent=excluded.sent WHERE sent<=?", root, now, now-86400)
	if err != nil {
		return ""
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return ""
	}
	if h.Collection == "HOOK_GAP" {
		return fmt.Sprintf("Harness 近七天缺输入 %d 轮，缺 Stop %d 轮，工具事件不完整 %d 轮。用 harness health --details 核对，旧会话请检查 /hooks。", h.MissingInput, h.MissingStop, h.ToolGap)
	}
	return fmt.Sprintf("Harness 有 %d 个桌面会话疑似缺少输入事件，%d 个日常任务超过一小时未结束。请用 harness health 核对，长任务或桌面活动也可能触发提醒。", len(h.Suspects), h.LiveOpen)
}
