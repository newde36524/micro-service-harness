package memory

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/newde36524/micro-service-harness/internal/metrics"
	"strings"
	"time"
)

const lifecycleSchema = `
CREATE TABLE IF NOT EXISTS m67_reviews(root TEXT,token TEXT,rule TEXT,reason TEXT,evidence TEXT,created INTEGER DEFAULT(unixepoch()),PRIMARY KEY(root,token));
CREATE TABLE IF NOT EXISTS m67_snapshot(root TEXT PRIMARY KEY,checked INTEGER,pending INTEGER,body TEXT,sent INTEGER DEFAULT 0);`

var earlyEffect = rx("提交前(先|就|必须|应)?(通知|发布消息|触发外部副作用)|先通知再提交")
var negatedEffect = rx("不|禁止|避免|勿|严禁|错误|不能|无需|拒绝")

type Finding struct {
	Reason, Advice, Token string
	Reviewed              bool
}

// Recall uses independent M3 file-change evidence, even when no reminder matched.
type Recall struct {
	Secondary, Rechecked                  int
	Family                                string
	Proofs                                []SemanticProof
	Opportunities, Delivered, Unconfirmed int
	Missing                               []string
}
type LifeRule struct {
	graphEligible                                                  bool
	proofs                                                         map[string]SemanticProof
	Recall                                                         *Recall
	eligibleSince                                                  int64
	ID, Key, Scope, Status                                         string
	Version                                                        int
	Active                                                         bool
	Hits, Checked, Violations, Fixed, Failed, Rated, FalsePositive int
	LastHit                                                        int64
	Turns                                                          []string
	Findings                                                       []Finding
	kind, field, value                                             string
}
type Lifecycle struct {
	Experiment                  string
	Trials                      bool
	Since, Until                int64
	Complete, Excluded, Pending int
	Reliable                    bool
	Rules                       []*LifeRule
}

func (r *LifeRule) flag(reason, advice string) {
	r.Findings = append(r.Findings, Finding{Reason: reason, Advice: advice})
}

// Only count independently identified, completed desktop turns. A repair
// changes the final result, never the initial violation count.
func (l *Lifecycle) evaluate(tasks []*metrics.Task) {
	var earliest int64
	for _, t := range tasks {
		if l.Experiment != "" && t.Experiment != l.Experiment {
			continue
		}
		if t.Started < l.Since || t.Started > l.Until || !(l.Trials && t.Cohort == "trial" || !l.Trials && t.Cohort == "live") {
			continue
		}
		c := t.Collection
		if c != nil && (c.Origin == "auxiliary" || c.Origin == "likely_auxiliary" || c.State == "interrupted" || c.State == "shutdown") {
			l.Excluded++
			continue
		}
		if c == nil || (c.Origin != "desktop" && c.Origin != "desktop_command" && !(l.Trials && l.Experiment != "" && c.Origin == "unattributed")) || c.State != "complete" || !t.Completed {
			l.Excluded++
			if c == nil || c.State != "pending" {
				l.Reliable = false
			}
			continue
		}
		l.Complete++
		if earliest == 0 || earliest > t.Started {
			earliest = t.Started
		}
		for _, r := range l.Rules {
			v := t.Rules[r.Key]
			if r.opportunity(t, v) {
				q := r.Recall
				q.Opportunities++
				switch {
				case v == nil || !v.Shown:
					q.Missing = append(q.Missing, t.Turn)
				case !t.Emitted:
					q.Unconfirmed++
				default:
					q.Delivered++
				}
			}
			if !r.Active || v == nil || v.Rule != r.ID || v.Version != r.Version || !v.Shown {
				continue
			}
			if !t.Emitted {
				l.Reliable = false
				continue
			}
			r.Hits++
			r.LastHit = max(r.LastHit, t.Started)
			r.Turns = append(r.Turns, t.Turn)
			switch v.Review {
			case "useful":
				r.Rated++
			case "false-positive":
				r.Rated++
				r.FalsePositive++
			}
			if a := v.Audit; a != nil {
				switch a.Initial {
				case "consistent":
					r.Checked++
				case "diverged":
					r.Checked++
					r.Violations++
					switch a.Repair {
					case "fixed":
						r.Fixed++
					case "failed", "unchanged":
						r.Failed++
					}
				}
			} else if v.Verdict == "output-first" || v.First == "missing-receipt" {
				r.Checked++
				r.Violations++
			} else if v.Verdict == "verified" || v.Verdict == "source-first" {
				r.Checked++
			}
		}
	}
	l.Reliable = l.Reliable && l.Complete >= 10 && earliest <= l.Until-12*86400
	for i, r := range l.Rules {
		if r.Status == "conflict" {
			r.flag("conflict", "存在相反纠正，核对原始审核记录")
		}
		for _, other := range l.Rules[i+1:] {
			if r.kind != "" && r.kind == other.kind && r.field == other.field && r.value != other.value && (r.Active || other.Active) {
				r.flag("conflict", "与 "+other.ID+" 的同一属性取值不一致，确认适用范围和保留值")
			}
		}
		if !r.Active {
			continue
		}
		if r.Recall != nil && len(r.Recall.Missing) > 0 {
			r.flag("recall_gap", "检查发现相关变更但未匹配提醒，核对当时的静音、用户限制和触发词")
		} else if l.Reliable && r.Hits == 0 && !l.Trials {
			r.flag("dormant", "近两周未命中，核对是否仍有适用任务及触发词")
		}
		if r.Violations >= 3 && 2*r.Violations >= r.Checked {
			r.flag("frequent", "首次违规较多，补充正反例及可执行检查")
		}
		if r.Failed >= 2 && 2*r.Failed >= r.Fixed+r.Failed {
			r.flag("ineffective", "多次修复后仍违规，复核检查条件与修复指令")
		}
		if !l.Trials && r.Hits >= 5 && r.Checked == 0 {
			r.flag("no_evidence", "至少五次完整日常提醒缺少可判断的执行证据，核对范围和验证手段后再决定是否降级")
		}
		if r.Rated >= 5 && 2*r.FalsePositive >= r.Rated {
			r.flag("low_value", "人工误报占比偏高，缩小匹配范围或考虑静音")
		}
	}
}

// LifecycleReport shares the same scope resolution as prompt injection.
func (s *Store) LifecycleReport(root string, now time.Time, trials bool) (*Lifecycle, error) {
	return s.lifecycleReport(root, now, trials, "")
}

func (s *Store) ExperimentReport(root string, now time.Time, name string) (*Lifecycle, error) {
	if !rx("^[a-zA-Z0-9_-]{1,48}$").MatchString(name) {
		return nil, errors.New("invalid trial name")
	}
	return s.lifecycleReport(root, now, true, name)
}

func (s *Store) lifecycleReport(root string, now time.Time, trials bool, name string) (*Lifecycle, error) {
	l := &Lifecycle{Experiment: name, Trials: trials, Since: now.Unix() - 14*86400, Until: now.Unix()}
	tasks, err := metrics.Load(s.DB, root)
	if err != nil {
		return nil, err
	}
	tx, err := s.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	err = tx.QueryRow("SELECT EXISTS(SELECT 1 FROM m66_meta WHERE root=? AND history=1 AND checked BETWEEN ? AND ?)", root, l.Until-3600, l.Until).Scan(&l.Reliable)
	if err != nil {
		return nil, err
	}
	rows, err := tx.Query(visible+`SELECT v.id,v.key,v.scope,v.version,v.active,coalesce(c.status,'active'),coalesce(m.kind,''),coalesce(m.field,''),coalesce(m.value,''),coalesce(sc.topic,''),coalesce(sc.advice,''),
 coalesce(c.updated,(SELECT max(created) FROM feedback WHERE rule=v.id),0),coalesce((SELECT max(created) FROM scope_log WHERE rule=v.id),0)
 FROM visible v LEFT JOIN cards c ON c.rule=v.id LEFT JOIN m6_cards m ON m.rule=v.id LEFT JOIN m61_cards sc ON sc.rule=v.id
 WHERE NOT v.muted AND (v.active=1 OR (v.root=?1 AND c.status IN ('candidate','conflict'))) ORDER BY v.priority,v.key,v.id`, root)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	seen := map[string]bool{}
	recent := map[string]bool{}
	for rows.Next() {
		r := new(LifeRule)
		var updated, shared int64
		var topic, advice string
		if err = rows.Scan(&r.ID, &r.Key, &r.Scope, &r.Version, &r.Active, &r.Status, &r.kind, &r.field, &r.value, &topic, &advice, &updated, &shared); err != nil {
			return nil, err
		}
		if topic == "事务" && features(advice)["effect"] {
			switch {
			case postCommit.MatchString(advice) && !reverseOrder.MatchString(advice):
				r.kind, r.field, r.value = "transaction", "notify", "after"
			case earlyEffect.MatchString(advice) && !negatedEffect.MatchString(advice) && !postCommit.MatchString(advice):
				r.kind, r.field, r.value = "transaction", "notify", "before"
			}
		}
		if r.Active && seen[r.Key] {
			continue
		}
		if r.Active {
			seen[r.Key] = true
		}
		r.eligibleSince = max(updated, shared)
		if r.Active && r.eligibleSince > 0 && (r.Key == metrics.Generated || r.Key == metrics.Consumer) {
			r.Recall = &Recall{}
		}
		if family := opportunityFamily(topic, advice); r.Active && family != "" {
			r.graphEligible = graphCondition(topic, advice).spec != ""
			r.Recall = &Recall{Family: family}
			r.proofs = map[string]SemanticProof{}
		}
		recent[r.ID] = max(updated, shared) > l.Since || max(updated, shared) == 0
		l.Rules = append(l.Rules, r)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	if err = loadOpportunities(tx, root, l); err != nil {
		return nil, err
	}
	l.evaluate(tasks)
	for _, r := range l.Rules {
		var keep []Finding
		for _, f := range r.Findings {
			if f.Reason == "dormant" && recent[r.ID] {
				continue
			}
			if !trials {
				digest := sha256.Sum256([]byte(fmt.Sprint(root, "/", r.ID, "/", r.Version, "/", r.Scope, "/", f.Reason, "/", f.Advice, "/", r.Turns, "/", r.Recall, "/", r.Violations, "/", r.Failed, "/", r.Fixed, "/", r.Checked, "/", r.FalsePositive, "/", r.Rated, "/", l.Until/(14*86400))))
				f.Token = fmt.Sprintf("%x", digest[:8])
				if err = tx.QueryRow("SELECT EXISTS(SELECT 1 FROM m67_reviews WHERE root=? AND token=?)", root, f.Token).Scan(&f.Reviewed); err != nil {
					return nil, err
				}
				if !f.Reviewed {
					l.Pending++
				}
			}
			keep = append(keep, f)
		}
		r.Findings = keep
	}
	if !trials {
		_, err = tx.Exec(`INSERT INTO m67_snapshot(root,checked,pending,body) VALUES(?,?,?,?) ON CONFLICT(root) DO UPDATE SET checked=excluded.checked,pending=excluded.pending,body=excluded.body`, root, l.Until, l.Pending, l.String())
		if err != nil {
			return nil, err
		}
	}
	return l, tx.Commit()
}

func (l *Lifecycle) String() string {
	var b strings.Builder
	label := "日常"
	if l.Trials {
		label = "验收模拟，禁止审核"
		if l.Experiment != "" {
			label += " · " + l.Experiment + "（含来源未确认轮次）"
		}
	}
	fmt.Fprintf(&b, "经验生命周期 · %s · 近14天 完整 %d 排除 %d 待审 %d\n", label, l.Complete, l.Excluded, l.Pending)
	if !l.Reliable || l.Trials {
		fmt.Fprintln(&b, "未启用长期未命中判断（覆盖不足或验收模式）")
	}
	for _, r := range l.Rules {
		fmt.Fprintf(&b, "%s %s v%d %s %s 输出 %d 首次违规 %d/%d 修复成功 %d 失败 %d 人工误报 %d/%d\n", r.ID, r.Key, r.Version, r.Scope, r.Status, r.Hits, r.Violations, r.Checked, r.Fixed, r.Failed, r.FalsePositive, r.Rated)
		if q := r.Recall; q != nil {
			label := "M3"
			if q.Family != "" {
				label = q.Family
				if q.Secondary > 0 {
					fmt.Fprintf(&b, "  M7 二次输出 %d 修复经复检确认 %d\n", q.Secondary, q.Rechecked)
				}
			}
			fmt.Fprintf(&b, "  %s 适用机会 %d 确认输出 %d 未匹配 %d 输出未确认 %d 可判定召回率 %s\n", label, q.Opportunities, q.Delivered, len(q.Missing), q.Unconfirmed, metrics.RateValue{Count: q.Delivered, Total: q.Delivered + len(q.Missing)})
		}
		for _, f := range r.Findings {
			state := f.Token
			if f.Reviewed {
				state = "已审核保留"
			}
			fmt.Fprintf(&b, "  %s %s %s\n", f.Reason, f.Advice, state)
		}
	}
	return b.String()
}

// Keep records a human decision for this evidence only. Never edit the rule.
func (s *Store) Keep(root, token string, now time.Time) error {
	l, err := s.LifecycleReport(root, now, false)
	if err != nil {
		return err
	}
	for _, r := range l.Rules {
		for _, f := range r.Findings {
			if f.Token == token && !f.Reviewed {
				data, err := json.Marshal(r)
				if err != nil {
					return err
				}
				_, err = s.Exec("INSERT INTO m67_reviews(root,token,rule,reason,evidence) VALUES(?,?,?,?,?)", root, token, r.ID, f.Reason, string(data))
				if err == nil {
					_, err = s.LifecycleReport(root, now, false)
				}
				return err
			}
		}
	}
	return errors.New("没有匹配的待审建议，请重新运行 lifecycle")
}
