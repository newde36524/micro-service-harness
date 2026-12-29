package memory

import (
	"fmt"
	"github.com/newde36524/micro-service-harness/internal/metrics"
	"strings"
	"testing"
	"time"
)

func TestLifecycleSignals(t *testing.T) {
	const now = 2000000
	var tasks []*metrics.Task
	for i := 0; i < 10; i++ {
		a := &metrics.AuditResult{Initial: "consistent"}
		if i < 3 {
			a.Initial = "diverged"
			a.Repair = "failed"
		}
		if i == 2 {
			a.Repair = "fixed"
		}
		r := &metrics.RuleResult{Rule: "a", Version: 1, Shown: true, Audit: a, Review: "useful"}
		if i < 3 {
			r.Review = "false-positive"
		}
		if i >= 5 {
			r.Version = 2
		}
		tasks = append(tasks, &metrics.Task{Turn: fmt.Sprint(i), Cohort: "live", Started: now - 13*86400 + int64(i), Completed: true, Emitted: true, Collection: &metrics.Collection{Origin: "desktop_command", State: "complete"}, Rules: map[string]*metrics.RuleResult{"k": r}})
	}
	run := func() *Lifecycle {
		l := &Lifecycle{Until: now, Reliable: true, Rules: []*LifeRule{{ID: "a", Key: "k", Active: true, Version: 1}, {ID: "b", Active: true}}}
		l.evaluate(tasks)
		return l
	}
	l := run()
	for _, kind := range []string{"frequent", "ineffective", "low_value", "dormant"} {
		if !strings.Contains(l.String(), kind) {
			t.Fatal(l.String())
		}
	}
	if l.Rules[0].Hits != 5 || l.Rules[0].Fixed != 1 {
		t.Fatal(l.String())
	}
	tasks[0].Collection.State = "missing_stop"
	if l = run(); l.Reliable || len(l.Rules[0].Findings)+len(l.Rules[1].Findings) != 0 {
		t.Fatal(l.String())
	}
}

func TestLifecycleReviewIsolation(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	_, err = s.Exec(`INSERT INTO rules VALUES('a','p','a',1,1),('b','p','b',0,1),('c','q','c',1,1),('d','p','d',0,1),('e','p','e',0,1);
 INSERT INTO cards VALUES('b','candidate','',1),('d','merged','',1),('e','candidate','',1);
 INSERT INTO m61_cards VALUES('a','事务','','提交成功后通知'),('b','事务','','事务提交前先通知'),('e','事务','','禁止提交前通知');`)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	report := func(trial bool) *Lifecycle {
		l, err := s.LifecycleReport("p", now, trial)
		if err != nil {
			t.Fatal(err)
		}
		return l
	}
	l := report(false)
	if l.Pending != 1 || len(l.Rules) != 3 || !strings.Contains(l.String(), "conflict") {
		t.Fatal(l.String())
	}
	token := l.Rules[0].Findings[0].Token
	if report(true).Rules[0].Findings[0].Token != "" || s.Keep("q", token, now) == nil {
		t.Fatal("leaked decision")
	}
	if err = s.Keep("p", token, now); err != nil {
		t.Fatal(err)
	}
	if report(false).Pending != 0 || s.Keep("p", token, now) == nil {
		t.Fatal("duplicate review")
	}
	var active int
	if err = s.QueryRow("SELECT sum(active) FROM rules WHERE root='p' AND id='a'").Scan(&active); err != nil || active != 1 {
		t.Fatal(err, active)
	}
}

func TestRecallIndependentOfReminder(t *testing.T) {
	r := &LifeRule{Key: metrics.Generated, ID: "r", Active: true, Version: 1, Recall: &Recall{}, eligibleSince: 10}
	l := Lifecycle{Until: 20, Rules: []*LifeRule{r}}
	var tasks []*metrics.Task
	for i := 0; i < 7; i++ {
		v := &metrics.RuleResult{First: "pass"}
		task := &metrics.Task{Turn: fmt.Sprint(i), Started: 12, Cohort: "live", Completed: true, Collection: &metrics.Collection{Origin: "desktop_command", State: "complete"}, Rules: map[string]*metrics.RuleResult{r.Key: v}}
		switch i {
		case 0, 1:
			v.Shown = true
			v.Rule = "r"
			v.Version = 1
			task.Emitted = i == 0
		case 2:
			v.First = "unknown"
		case 3:
			task.Arm = "off"
		case 4:
			task.Started = 9
		case 5:
			task.Collection.State = "missing_stop"
		case 6:
			v.First = ""
		}
		tasks = append(tasks, task)
	}
	l.evaluate(tasks)
	if r.Recall.Opportunities != 3 || r.Recall.Unconfirmed != 1 || fmt.Sprint(r.Recall.Missing) != "[2]" || !strings.Contains(l.String(), "50.0% (1/2)") || !strings.Contains(l.String(), "recall_gap") {
		t.Fatal(l.String())
	}
}
