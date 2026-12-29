package metrics

import (
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"sort"
	"strings"
	"time"
)

// RateValue keeps the denominator visible. Empty populations have no percentage.
type RateValue struct{ Count, Total int }

func (r *RateValue) add(v bool) {
	r.Total++
	if v {
		r.Count++
	}
}
func (r RateValue) String() string {
	if r.Total == 0 {
		return "— (0/0)"
	}
	return fmt.Sprintf("%.1f%% (%d/%d)", 100*float64(r.Count)/float64(r.Total), r.Count, r.Total)
}

type RuleResult struct {
	Audit                *AuditResult `json:",omitempty"`
	Observed             string
	Verdict              string
	Rule                 string
	Version              int
	Shown, Corrected     bool
	Review, First, Final string
}
type Task struct {
	RuntimeStates                                              []string     `json:",omitempty"`
	Late                                                       []LateResult `json:",omitempty"`
	Collection                                                 *Collection  `json:",omitempty"`
	Emitted                                                    bool
	Sequence                                                   string
	Repair                                                     bool
	Turn, Cohort, Model, Experiment, Arm, PromptHash, Baseline string
	Started                                                    int64
	Completed                                                  bool
	LatencyUS                                                  int64
	Rules                                                      map[string]*RuleResult
	First, Final, FirstTest, LastTest, RetryKey                string
	Tests, Stops                                               int
	Auto                                                       bool
}

func (t *Task) rule(k string) *RuleResult {
	if t.Rules[k] == nil {
		t.Rules[k] = &RuleResult{}
	}
	return t.Rules[k]
}

// Load uses a single read snapshot. A Stop retry remains part of the original task.
func Load(db *sql.DB, root string) ([]*Task, error) {
	tx, err := db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var list []*Task
	index := map[string]*Task{}
	read := func(query string, scan func(*sql.Rows) error) error {
		rows, err := tx.Query(query, root)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			if err = scan(rows); err != nil {
				return err
			}
		}
		return rows.Err()
	}
	err = read(`SELECT turn,started,repair,cohort,model,experiment,arm,prompt_hash,baseline,coalesce(latency_us,-1),finished IS NOT NULL FROM m5_tasks WHERE root=? ORDER BY started,rowid`, func(rows *sql.Rows) error {
		t := &Task{Rules: map[string]*RuleResult{}}
		if er := rows.Scan(&t.Turn, &t.Started, &t.Repair, &t.Cohort, &t.Model, &t.Experiment, &t.Arm, &t.PromptHash, &t.Baseline, &t.LatencyUS, &t.Completed); er != nil {
			return er
		}
		list = append(list, t)
		index[t.Turn] = t
		return nil
	})
	if err != nil {
		return nil, err
	}
	err = read("SELECT turn,key,rule,version,exposed,corrected,review FROM m5_rules WHERE root=?", func(rows *sql.Rows) error {
		var id, key string
		v := &RuleResult{}
		if er := rows.Scan(&id, &key, &v.Rule, &v.Version, &v.Shown, &v.Corrected, &v.Review); er != nil {
			return er
		}
		if t := index[id]; t != nil {
			t.Rules[key] = v
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	err = read("SELECT turn,generated,consumer,retry FROM m5_checks WHERE root=? ORDER BY id", func(rows *sql.Rows) error {
		var id, g, c string
		var retry bool
		if er := rows.Scan(&id, &g, &c, &retry); er != nil {
			return er
		}
		t := index[id]
		if t == nil {
			return nil
		}
		t.Stops++
		for k, result := range map[string]string{Generated: g, Consumer: c} {
			if result == "" && t.Rules[k] == nil {
				continue
			}
			v := t.rule(k)
			if t.Stops == 1 {
				v.First = result
			}
			v.Final = result
			if retry && isFail(result) {
				t.RetryKey = k
			}
		}
		if retry {
			t.Auto = true
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	err = read("SELECT turn,result FROM m5_tests WHERE root=? ORDER BY id", func(rows *sql.Rows) error {
		var id, result string
		if er := rows.Scan(&id, &result); er != nil {
			return er
		}
		if t := index[id]; t != nil {
			t.Tests++
			t.LastTest = result
			if t.Tests == 1 {
				t.FirstTest = result
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	err = read("SELECT turn,emitted,sequence FROM m53_evidence WHERE root=?", func(rows *sql.Rows) error {
		var id, seq string
		var emitted bool
		if er := rows.Scan(&id, &emitted, &seq); er != nil {
			return er
		}
		if t := index[id]; t != nil {
			t.Emitted = emitted
			t.Sequence = seq
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	err = read("SELECT turn,key,result FROM m6_outcomes WHERE root=?", func(rows *sql.Rows) error {
		var id, key, result string
		if er := rows.Scan(&id, &key, &result); er != nil {
			return er
		}
		if t := index[id]; t != nil && t.Rules[key] != nil {
			t.Rules[key].Observed = result
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	err = read(`SELECT a.turn,a.state,EXISTS(SELECT 1 FROM m85_results b WHERE b.root=a.root AND b.turn=a.turn AND b.rule=a.rule AND b.state='requested') FROM m85_runs a WHERE a.root=? AND a.state NOT IN ('armed','observe')`, func(rows *sql.Rows) error {
		var turn, state string
		var requested bool
		if err := rows.Scan(&turn, &state, &requested); err != nil {
			return err
		}
		if t := index[turn]; t != nil {
			if requested && (state == "unknown" || state == "stale") {
				state = "unverified"
			}
			t.RuntimeStates = append(t.RuntimeStates, state)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	err = read(`SELECT c.turn,m.key,c.source,c.state,c.first,c.last FROM m65_checks c JOIN m5_rules m ON m.root=c.root AND m.turn=c.turn AND m.rule=c.rule AND m.version=c.version WHERE c.root=?`, func(rows *sql.Rows) error {
		var turn, key, source, state string
		var first, last int64
		if er := rows.Scan(&turn, &key, &source, &state, &first, &last); er != nil {
			return er
		}
		if t := index[turn]; t != nil && t.Rules[key] != nil {
			t.Rules[key].Audit = auditResult(source, state, first, last)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	err = read(`SELECT d.turn,d.rule,d.emitted,d.review,d.first,d.last,d.state,coalesce(r.event,0) FROM m7_runs d LEFT JOIN m7_retry r USING(root,turn,rule) WHERE d.root=? ORDER BY d.turn,d.rule`, func(rows *sql.Rows) error {
		var turn string
		var d LateResult
		if er := rows.Scan(&turn, &d.Rule, &d.Emitted, &d.Review, &d.First, &d.Last, &d.State, &d.Retry); er != nil {
			return er
		}
		if t := index[turn]; t != nil {
			t.Late = append(t.Late, d)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	err = read("SELECT turn,session,started,origin,state,abort_seconds FROM m66_turns WHERE root=?", func(rows *sql.Rows) error {
		var id string
		var start int64
		var c Collection
		if er := rows.Scan(&id, &c.Session, &start, &c.Origin, &c.State, &c.AbortSeconds); er != nil {
			return er
		}
		if t := index[id]; t != nil {
			t.Collection = &c
		} else if c.State == "missing_input" {
			list = append(list, &Task{Turn: id, Started: start, Cohort: "live", Collection: &c})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	for _, t := range list {
		for k, r := range t.Rules {
			r.Verdict = verdict(k, r, t)
			if r.Audit == nil && t.Completed && (r.Observed == "consistent" || r.Observed == "diverged") {
				r.Audit = &AuditResult{Source: "outcome", Initial: r.Observed}
			}
		}
		t.First = t.outcome(true)
		t.Final = t.outcome(false)
	}
	return list, nil
}

func isFail(v string) bool   { return v == "missing-receipt" || v == "test-failure" }
func resolved(v string) bool { return v == "pass" || isFail(v) }
func (t *Task) outcome(first bool) string {
	state := ""
	for _, v := range t.Rules {
		x := v.Final
		if first {
			x = v.First
		}
		if isFail(x) {
			return "fail"
		}
		if x == "unknown" {
			state = "unknown"
		}
		if x == "pass" && state == "" {
			state = "pass"
		}
	}
	return state
}

type Effect struct {
	Compliance                                        Compliance
	Emitted, Supported, Contrary, Unverified          int
	Unprompted, ShownIssues                           int
	Shown, WithCheck, Corrections, WithTest           int
	FirstShown, FirstOther, FalsePositive, Recurrence RateValue
}
type Summary struct {
	Daily                                                                    map[string]Daily
	Runtime                                                                  BusinessQuality
	Documents                                                                DocumentQuality
	Dynamic                                                                  DynamicSummary
	Quality                                                                  Quality
	Compliance                                                               Compliance
	ReceiptRecovery, FailureRecovery, TestRecovery                           RateValue
	HumanRepairs                                                             int
	Prompts, Completed, Unknown, NoCheck, AutoPending, TestUnknown, LatencyN int
	FirstCheck, FirstTest, Recurrence, Recovery, FalsePositive               RateValue
	Effects                                                                  map[string]*Effect
	P95MS                                                                    float64
	delays                                                                   []int64
}

// summarize counts one outcome per task and one exposure per rule. Recurrence
// requires a prior observed error and a comparable, assessable opportunity.
func summarize(tasks []*Task, lo, hi int64) Summary {
	s := Summary{Daily: map[string]Daily{}, Effects: map[string]*Effect{}}
	prior := map[string]bool{}
	seen := map[string]bool{}
	for _, t := range tasks {
		if t.Started >= hi {
			continue
		}
		include := t.Started >= lo
		if include {
			s.Quality.observe(t.Collection)
			s.daily(t)
		}
		if c := t.Collection; c != nil && (c.Origin == "auxiliary" || c.Origin == "likely_auxiliary" || c.State == "missing_input" || c.State == "interrupted" || c.State == "shutdown") {
			continue
		}
		if t.Repair {
			if include {
				s.HumanRepairs++
			}
			continue
		}
		if include {
			s.Prompts++
			for _, state := range t.RuntimeStates {
				s.Runtime.observe(state)
			}
			if t.Collection != nil && t.Collection.State == "complete" && t.Completed && (t.Cohort == "trial" || t.Collection.Origin == "desktop" || t.Collection.Origin == "desktop_command") {
				for _, d := range t.Late {
					s.Dynamic.observe(d)
				}
			}
			if t.Completed {
				s.Completed++
			}
			if t.LatencyUS >= 0 {
				s.delays = append(s.delays, t.LatencyUS)
			}
			switch t.First {
			case "pass", "fail":
				s.FirstCheck.add(t.First == "pass")
			case "unknown":
				s.Unknown++
			default:
				s.NoCheck++
			}
			switch t.FirstTest {
			case "pass", "fail":
				s.FirstTest.add(t.FirstTest == "pass")
			case "unknown":
				s.TestUnknown++
			}
			if t.FirstTest == "fail" {
				s.TestRecovery.add(t.Tests > 1 && t.LastTest == "pass" && t.Final == "pass" && t.Rules[Consumer] != nil && t.Rules[Consumer].Final == "pass")
			}
			if t.Auto {
				success := false
				if t.Stops > 1 && t.RetryKey != "" {
					success = t.Rules[t.RetryKey].Final == "pass" && t.Final == "pass"
				}
				s.Recovery.add(success)
				if cause := t.Rules[t.RetryKey]; cause != nil {
					switch cause.First {
					case "missing-receipt":
						s.ReceiptRecovery.add(success)
					case "test-failure":
						s.FailureRecovery.add(success)
					}
				}
				if t.Stops < 2 || t.Final == "" || t.Final == "unknown" {
					s.AutoPending++
				}
			}
		}
		for key, v := range t.Rules {
			group := t.Cohort + "|" + t.Experiment + "|" + key
			known := resolved(v.First) || v.Corrected
			issue := isFail(v.First) || v.Corrected
			category := v.First
			if !isFail(category) && v.Corrected {
				category = "user-corrected"
			}
			repeated := issue && seen[group+"|"+category]
			if include {
				a := s.Effects[key]
				if a == nil {
					a = &Effect{}
					s.Effects[key] = a
				}
				if v.Shown {
					a.Shown++
					if t.Emitted {
						a.Emitted++
					}
					switch v.Verdict {
					case "verified", "source-first", "consistent", "check-observed":
						a.Supported++
					case "output-first", "missing-receipt", "corrected", "diverged":
						a.Contrary++
					default:
						a.Unverified++
					}
					if issue {
						a.ShownIssues++
					}
					if v.First != "" {
						a.WithCheck++
					}
					if key == Consumer && t.Tests > 0 {
						a.WithTest++
					}
					if v.Review != "" {
						a.FalsePositive.add(v.Review == "false-positive")
						s.FalsePositive.add(v.Review == "false-positive")
					}
				}
				if !v.Shown && v.First != "" && t.Arm != "off" {
					a.Unprompted++
				}
				if v.Corrected {
					a.Corrections++
				}
				if resolved(v.First) {
					if v.Shown {
						a.FirstShown.add(v.First == "pass")
					} else {
						a.FirstOther.add(v.First == "pass")
					}
				}
				if seen[group] && known {
					a.Recurrence.add(repeated)
					s.Recurrence.add(repeated)
				}
			}
			if include {
				s.Documents.observe(t, key, v)
			}
			s.compliance(t, key, v, prior, include)
			if issue {
				seen[group] = true
				seen[group+"|"+category] = true
			}
		}
	}
	s.Quality.conclude(s.Compliance)
	sort.Slice(s.delays, func(i, j int) bool { return s.delays[i] < s.delays[j] })
	s.LatencyN = len(s.delays)
	if s.LatencyN > 0 {
		s.P95MS = float64(s.delays[(s.LatencyN*95-1)/100]) / 1000
	}
	return s
}

type Result struct {
	Advice            []string `json:",omitempty"`
	Cohort            string
	WindowDays        int
	EndUTC            string
	Current, Previous Summary
	Groups            map[string]Summary
	Details           []*Task `json:",omitempty"`
}

func Report(db *sql.DB, root string, args []string, w io.Writer) error {
	flags := flag.NewFlagSet("stats", flag.ContinueOnError)
	days := flags.Int("days", 7, "window length")
	cohort := flags.String("cohort", "live", "live, legacy, trial or all")
	name := flags.String("trial", "", "one experiment")
	js := flags.Bool("json", false, "machine readable")
	advice := flags.Bool("advice", false, "read-only suggestions for human review")
	details := flags.Bool("details", false, "per-turn results")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *name != "" {
		*cohort = "trial"
	}
	if flags.NArg() != 0 || *days < 1 || *days > 3650 || (*cohort != "live" && *cohort != "legacy" && *cohort != "trial" && *cohort != "all") {
		return errors.New("invalid stats options")
	}
	all, err := Load(db, root)
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	hi := now.Unix() + 1
	span := int64(*days) * 86400
	r := Result{Cohort: *cohort, WindowDays: *days, EndUTC: now.Format(time.RFC3339), Groups: map[string]Summary{}}
	var tasks []*Task
	groups := map[string][]*Task{}
	for _, t := range all {
		if *cohort != "all" && t.Cohort != *cohort || *name != "" && t.Experiment != *name {
			continue
		}
		tasks = append(tasks, t)
		if t.Started >= hi-span && *details {
			r.Details = append(r.Details, t)
		}
		if t.Cohort == "trial" {
			group := strings.Join([]string{t.Experiment, t.Model, t.PromptHash, t.Baseline, t.Arm}, "/")
			if t.Model == "" || t.PromptHash == "" || t.Baseline == "" || t.Arm == "" {
				group = "unmatched/" + t.Turn
			}
			groups[group] = append(groups[group], t)
		}
	}
	r.Current = summarize(tasks, hi-span, hi)
	r.Previous = summarize(tasks, hi-2*span, hi-span)
	for k, g := range groups {
		if s := summarize(g, hi-span, hi); s.Prompts > 0 {
			r.Groups[k] = s
		}
	}
	if *advice {
		r.Advice = Suggest(r.Current)
	}
	if *js {
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(r)
	}
	fmt.Fprintf(w, "%s · %d 天窗口 · 截至 %s\n", *cohort, *days, r.EndUTC)
	show := func(title string, s Summary) {
		fmt.Fprintf(w, "%s 输入 %d 完成 %d，另有人工纠正轮 %d，首次交付通过 %s，首次测试通过 %s，复发 %s，续跑后通过 %s，已评误报 %s\n", title, s.Prompts, s.Completed, s.HumanRepairs, s.FirstCheck, s.FirstTest, s.Recurrence, s.Recovery, s.FalsePositive)
		fmt.Fprintf(w, "  未知检查 %d 无适用检查 %d 未知测试 %d 续跑待核实 %d", s.Unknown, s.NoCheck, s.TestUnknown, s.AutoPending)
		if s.Recovery.Total > 0 {
			fmt.Fprintf(w, " 补验后通过 %s 失败后通过 %s", s.ReceiptRecovery, s.FailureRecovery)
		}
		if s.TestRecovery.Total > 0 {
			fmt.Fprintf(w, " 首测失败后复检通过 %s", s.TestRecovery)
		}
		if s.LatencyN > 0 {
			fmt.Fprintf(w, " 输入钩子 p95 %.2fms (n=%d)", s.P95MS, s.LatencyN)
		}
		fmt.Fprintln(w)
		complianceLine(w, title, s.Compliance)
		s.Documents.print(w, title)
		s.Runtime.print(w, title)
		s.Dynamic.print(w, title)
		qualityLine(w, s.Quality)
		s.dailyLines(w, title)
		keys := []string{}
		for k := range s.Effects {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			a := s.Effects[k]
			if a.Compliance.Exposures > 0 {
				complianceLine(w, "  "+k, a.Compliance)
			}
			fmt.Fprintf(w, "  %s 已输出 %d 行为支持 %d 反向信号 %d 证据不足 %d\n", k, a.Emitted, a.Supported, a.Contrary, a.Unverified)
			fmt.Fprintf(w, "  %s 召回 %d 命中检查 %d 受控测试 %d 纠正 %d 召回后首检 %s 未召回首检 %s 复发 %s 误报 %s\n", k, a.Shown, a.WithCheck, a.WithTest, a.Corrections, a.FirstShown, a.FirstOther, a.Recurrence, a.FalsePositive)
		}
	}
	show("本期", r.Current)
	show("上期", r.Previous)
	comparison(w, r.Current, r.Previous)
	for _, note := range r.Advice {
		fmt.Fprintln(w, "待人工审核 ·", note)
	}
	names := []string{}
	for k := range r.Groups {
		names = append(names, k)
	}
	sort.Strings(names)
	for _, k := range names {
		show(k, r.Groups[k])
	}
	for _, t := range r.Details {
		b, _ := json.Marshal(t)
		fmt.Fprintln(w, string(b))
	}
	return nil
}
