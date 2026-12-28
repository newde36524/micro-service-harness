package metrics

import (
	"strings"
	"testing"
	"time"
)

func TestComplianceWindows(t *testing.T) {
	task := func(n int64, state string) *Task {
		r := &RuleResult{Rule: "id", Version: 1, Shown: true, Audit: auditResult("audit", state, 1, 2)}
		return &Task{Started: n, Completed: true, Emitted: true, Cohort: "live", Rules: map[string]*RuleResult{"learned.semantic.x": r}}
	}
	other := task(2, "passed")
	other.Cohort = "trial"
	rev := task(3, "passed")
	rev.Rules["learned.semantic.x"].Version = 2
	excluded := task(5, "failed")
	excluded.Repair = true
	withheld := task(6, "failed")
	withheld.Emitted = false
	unknown := task(7, "unknown")
	unknown.Rules["learned.semantic.x"].Audit = nil
	list := []*Task{task(1, "fixed"), other, rev, task(4, "passed"), excluded, withheld, unknown, task(8, "failed"), task(9, "fixed"), task(10, "requested"), task(11, "unchanged"), task(12, "skipped"), task(13, "passed")}
	s := summarize(list, 2, 13)
	a := s.Compliance
	if a.FirstCompliance != (RateValue{3, 8}) || a.RepairSuccess != (RateValue{1, 4}) || a.RepeatViolation != (RateValue{5, 6}) || a.Exposures != 9 || a.Unknown != 1 || a.Failed != 1 || a.Pending != 1 || a.Unverified != 1 || a.Skipped != 1 || a != s.Effects["learned.semantic.x"].Compliance {
		t.Fatalf("%+v", a)
	}
	if auditResult("guard", "fixed", 10, 10).Repair == "fixed" {
		t.Fatal("reused evidence")
	}
}

func TestComplianceCalendar(t *testing.T) {
	db := ledger(t)
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	mon := Monday(now)
	if _, err := db.Exec(`CREATE TABLE weekly(root TEXT,until INTEGER,body TEXT,PRIMARY KEY(root,until));
 INSERT INTO m5_tasks(root,turn,started,finished,cohort) VALUES ('p','one',?,1,'live'),('p','two',?,1,'live'),('p','test',?,1,'trial');
 INSERT INTO m5_rules(root,turn,key,rule,version,exposed) SELECT root,turn,'learned.semantic.x','r',1,1 FROM m5_tasks;
 INSERT INTO m53_evidence(root,turn,emitted) SELECT root,turn,1 FROM m5_tasks;
 INSERT INTO m6_outcomes SELECT root,turn,key,'consistent' FROM m5_rules;
 INSERT INTO m65_checks VALUES('p','one','r',1,'audit','fixed',2,5);`, mon.Unix(), mon.Unix()+3, mon.Unix()+4); err != nil {
		t.Fatal(err)
	}
	preview, err := CurrentWeek(db, "p", now)
	if err != nil {
		t.Fatal(err)
	}
	var n int
	if err = db.QueryRow("SELECT count(*) FROM weekly").Scan(&n); err != nil || n != 0 {
		t.Fatal("preview modified archive")
	}
	if n, err = Weekly(db, "p", mon.AddDate(0, 0, 7)); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	var report string
	if err = db.QueryRow("SELECT body FROM weekly").Scan(&report); err != nil {
		t.Fatal(err)
	}
	for _, body := range []string{preview, report} {
		for _, want := range []string{"本周 任务 2，", "经验首次遵循率 50.0% (1/2)", "自动修复成功率 100.0% (1/1)", "重复违规率 0.0% (0/1)", "较上期 · 首次遵循 样本不足"} {
			if !strings.Contains(body, want) {
				t.Fatalf("missing %s in %s", want, body)
			}
		}
	}
}
