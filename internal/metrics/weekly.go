package metrics

import (
	"database/sql"
	"fmt"
	"sort"
	"strings"
	"time"
)

// Monday returns the local start of the current calendar week.
func Monday(now time.Time) time.Time {
	day := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	return day.AddDate(0, 0, -(int(day.Weekday())+6)%7)
}

// Weekly stores immutable summaries for closed weeks. Active projects catch
// up after idle intervals, with at most one year of history.
func Weekly(db *sql.DB, root string, now time.Time) (int, error) {
	end := Monday(now)
	var last sql.NullInt64
	if err := db.QueryRow("SELECT max(until) FROM weekly WHERE root=?", root).Scan(&last); err != nil {
		return 0, err
	}
	if last.Valid && last.Int64 >= end.Unix() {
		return 0, nil
	}
	tasks, err := Load(db, root)
	if err != nil {
		return 0, err
	}
	live := tasks[:0]
	for _, t := range tasks {
		if t.Cohort == "live" {
			live = append(live, t)
		}
	}
	n := 0
	// Save oldest first so interrupted backfills resume at the first missing week.
	first := 0
	for last.Valid && first < 51 && end.AddDate(0, 0, -7*(first+1)).Unix() > last.Int64 {
		first++
	}
	for i := first; i >= 0; i-- {
		hi := end.AddDate(0, 0, -7*i)
		if i > 0 && (!last.Valid || hi.Unix() <= last.Int64) {
			break
		}
		lo := hi.AddDate(0, 0, -7)
		cur := summarize(live, lo.Unix(), hi.Unix())
		prev := summarize(live, lo.AddDate(0, 0, -7).Unix(), lo.Unix())
		header := fmt.Sprintf("Harness 周报 %s 至 %s · 日常任务", lo.Format(time.DateOnly), hi.AddDate(0, 0, -1).Format(time.DateOnly))
		body := weeklyBody(header, cur, prev)
		if i == 0 {
			var snapshot string
			if db.QueryRow("SELECT body FROM m67_snapshot WHERE root=? AND checked BETWEEN ? AND ?", root, now.Unix()-7200, now.Unix()).Scan(&snapshot) == nil {
				body += "生成时快照 · " + now.Format(time.DateTime) + "\n" + snapshot
			}
		}
		res, err := db.Exec("INSERT OR IGNORE INTO weekly(root,until,body) VALUES(?,?,?)", root, hi.Unix(), body)
		if err != nil {
			return n, err
		}
		count, _ := res.RowsAffected()
		n += int(count)
	}
	return n, nil
}

// CurrentWeek compares equal portions of adjacent calendar weeks without
// publishing, delivering or changing an archived report.
func CurrentWeek(db *sql.DB, root string, now time.Time) (string, error) {
	tasks, err := Load(db, root)
	if err != nil {
		return "", err
	}
	live := tasks[:0]
	for _, t := range tasks {
		if t.Cohort == "live" {
			live = append(live, t)
		}
	}
	lo := Monday(now)
	cur := summarize(live, lo.Unix(), now.Unix()+1)
	prev := summarize(live, lo.AddDate(0, 0, -7).Unix(), now.AddDate(0, 0, -7).Unix()+1)
	return weeklyBody(fmt.Sprintf("Harness 周报预览 %s 至 %s · 日常任务，与上周同期比较", lo.Format(time.DateOnly), now.Format(time.DateTime)), cur, prev), nil
}

func weeklyBody(header string, cur, prev Summary) string {
	var b strings.Builder
	fmt.Fprintln(&b, header)
	line := func(label string, s Summary) {
		fmt.Fprintf(&b, "%s 任务 %d，完成 %d，首次交付 %s，首次测试 %s，复发 %s，续跑通过 %s，补验 %s，阻断失败后通过 %s，首测失败后复检通过 %s，误报 %s，未知检查 %d，无适用检查 %d\n", label, s.Prompts, s.Completed, s.FirstCheck, s.FirstTest, s.Recurrence, s.Recovery, s.ReceiptRecovery, s.FailureRecovery, s.TestRecovery, s.FalsePositive, s.Unknown, s.NoCheck)
		complianceLine(&b, label, s.Compliance)
		s.Documents.print(&b, label)
		s.Runtime.print(&b, label)
		s.Dynamic.print(&b, label)
		qualityLine(&b, s.Quality)
		s.dailyLines(&b, label)
	}
	line("本周", cur)
	line("上周", prev)
	comparison(&b, cur, prev)
	keys := []string{}
	for k := range cur.Effects {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		a := cur.Effects[k]
		if a.Compliance.Exposures > 0 {
			complianceLine(&b, k, a.Compliance)
		}
		fmt.Fprintf(&b, "%s 已输出 %d 行为支持 %d 反向信号 %d 证据不足 %d\n", k, a.Emitted, a.Supported, a.Contrary, a.Unverified)
		fmt.Fprintf(&b, "%s 提醒 %d，提醒后首检 %s，未提醒首检 %s，纠正 %d，复发 %s，已评误报 %s\n", k, a.Shown, a.FirstShown, a.FirstOther, a.Corrections, a.Recurrence, a.FalsePositive)
	}
	for _, note := range Suggest(cur) {
		fmt.Fprintln(&b, "待人工审核 ·", note)
	}
	return b.String()
}
