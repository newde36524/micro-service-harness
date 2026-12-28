package metrics

import (
	"database/sql"
	_ "modernc.org/sqlite"
	"strings"
	"testing"
)

func ledger(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	if _, err = db.Exec(Schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}
func TestLongitudinal(t *testing.T) {
	db := ledger(t)
	if _, err := db.Exec(`
 INSERT INTO m5_tasks(root,turn,started,cohort,finished) VALUES('p','a',1,'live',1),('p','b',3,'live',4),('p','c',5,'live',6),('p','d',7,'live',8),('p','e',9,'live',10),('other','f',9,'live',10);
 INSERT INTO m5_checks(root,turn,generated,consumer,retry) VALUES
 ('p','a','','missing-receipt',1),('p','a','','pass',0),('p','a','','pass',0),
 ('p','b','','missing-receipt',1),('p','b','','test-failure',0),('p','c','','unknown',0),
 ('p','d','','pass',0),('other','f','','test-failure',1);
 INSERT INTO m5_tests(root,turn,result) VALUES('p','a','fail'),('p','a','pass'),('p','b','unknown'),('p','d','pass');
 INSERT INTO m5_rules(root,turn,key,exposed) VALUES('p','b','contract.verify_consumers',1),('p','e','contract.verify_consumers',1);`); err != nil {
		t.Fatal(err)
	}
	if err := Rate(db, "p", "b", Consumer, "false-positive"); err != nil {
		t.Fatal(err)
	}
	if err := Rate(db, "p", "d", Consumer, "useful"); err == nil {
		t.Fatal("rated a missing injection")
	}
	tasks, err := Load(db, "p")
	if err != nil {
		t.Fatal(err)
	}
	s := summarize(tasks, 0, 12)
	if s.Prompts != 5 || s.FirstCheck != (RateValue{1, 3}) || s.FirstTest != (RateValue{1, 2}) || s.Recovery != (RateValue{1, 2}) || s.Recurrence != (RateValue{1, 2}) || s.Unknown != 1 || s.TestUnknown != 1 || s.NoCheck != 1 || s.FalsePositive != (RateValue{1, 1}) {
		t.Fatalf("%+v", s)
	}
	if s.Effects[Consumer].Shown != 2 || s.Effects[Consumer].WithCheck != 1 {
		t.Fatal("recall counted as verification")
	}
	if summarize(tasks, 3, 5).Recurrence != (RateValue{1, 1}) {
		t.Fatal("lost history before window")
	}
}

func TestTrialBoundaries(t *testing.T) {
	db := ledger(t)
	if err := Trial(db, "p", "demo", "off"); err != nil {
		t.Fatal(err)
	}
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		root, turn, p string
		off           bool
	}{{"p", "a", "[M5:demo] 任务", true}, {"p", "b", "常规", false}, {"p", "c", "[M5:other] 任务", false}, {"q", "a", "[M5:demo] 任务", false}} {
		off, err := Begin(tx, tc.root, tc.turn, tc.p, "model")
		if err != nil || off != tc.off {
			t.Fatal(tc, err)
		}
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if err = Trial(db, "p", "demo", "end"); err != nil {
		t.Fatal(err)
	}
	if v := (RateValue{}).String(); v != "— (0/0)" {
		t.Fatal(v)
	}
}

func TestStatus(t *testing.T) {
	g, c := status("generated_source_pair pass: one / generated_source_pair unknown: two / consumer_test_evidence unknown; required verification receipt missing or stale (workflow fail): ./pkg")
	if g != "unknown" || c != "missing-receipt" {
		t.Fatal(g, c)
	}
}

// TestReviewOnly verifies thresholds and checks that an off arm is not a missed reminder.
func TestReviewOnly(t *testing.T) {
	for _, tc := range []struct {
		rate RateValue
		want string
	}{{RateValue{1, 1}, "补充人工标注"}, {RateValue{1, 5}, "缩小范围"}, {RateValue{5, 10}, "停用"}} {
		a := &Effect{FalsePositive: tc.rate}
		notes := Suggest(Summary{Effects: map[string]*Effect{Generated: a}})
		if len(notes) != 1 || !strings.Contains(notes[0], tc.want) || a.FalsePositive != tc.rate {
			t.Fatal(notes)
		}
	}
	task := &Task{Arm: "off", Rules: map[string]*RuleResult{Generated: {First: "unknown"}}}
	if summarize([]*Task{task}, 0, 1).Effects[Generated].Unprompted != 0 {
		t.Fatal("holdout")
	}
	task.Arm = "on"
	if summarize([]*Task{task}, 0, 1).Effects[Generated].Unprompted != 1 {
		t.Fatal("miss")
	}
}
