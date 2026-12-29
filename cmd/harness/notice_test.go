package main

import (
	"github.com/newde36524/micro-service-harness/internal/memory"
	"strings"
	"testing"
	"time"
)

// TestNotices checks that human review is required, even after multiple weeks.
func TestNotices(t *testing.T) {
	s, err := memory.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	now := time.Date(2026, 12, 21, 11, 0, 0, 0, time.Local)
	_, err = s.Exec(`INSERT INTO projects VALUES('p',1),('q',1);
 INSERT INTO rules VALUES('r','p','generated.edit_source',0,1);
 INSERT INTO cards VALUES('r','candidate','test',1);
 INSERT INTO m5_tasks(root,turn,cohort,started,finished) VALUES('p','a','live',?,2),('p','b','trial',?,2);`, now.AddDate(0, 0, -1).Unix(), now.AddDate(0, 0, -1).Unix())
	if err != nil {
		t.Fatal(err)
	}
	get := func(root string, at time.Time) string {
		t.Helper()
		n, err := notices(s.DB, root, at)
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := get("p", now); !strings.Contains(n, "[r]") || !strings.Contains(n, "周报") {
		t.Fatal(n)
	}
	if n := get("q", now); strings.Contains(n, "[r]") {
		t.Fatal(n)
	}
	if get("p", now) != "" || !strings.Contains(get("p", now.Add(24*time.Hour)), "[r]") {
		t.Fatal("reminder interval")
	}
	var report string
	if err = s.QueryRow("SELECT body FROM weekly WHERE root='p'").Scan(&report); err != nil || !strings.Contains(report, "本周 任务 1，") {
		t.Fatal(report, err)
	}
	if err = s.Review("p", "r", "reject"); err != nil {
		t.Fatal(err)
	}
	if n := get("p", now.AddDate(0, 0, 21)); strings.Contains(n, "[r]") || !strings.Contains(n, "3 份") {
		t.Fatal(n)
	}
}

func TestLifecycleNotice(t *testing.T) {
	s, err := memory.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	now := time.Now()
	if _, err = s.Exec("INSERT INTO projects VALUES('p',1); INSERT INTO m67_snapshot VALUES('p',unixepoch(),1,'sample',0)"); err != nil {
		t.Fatal(err)
	}
	n, err := notices(s.DB, "p", now)
	if err != nil || !strings.Contains(n, "harness lifecycle") {
		t.Fatal(n, err)
	}
	n, err = notices(s.DB, "p", now.Add(time.Minute))
	if err != nil || n != "" {
		t.Fatal(n, err)
	}
	var body string
	if err = s.QueryRow("SELECT body FROM weekly WHERE root='p'").Scan(&body); err != nil || !strings.Contains(body, "sample") {
		t.Fatal(body, err)
	}
}

func TestStackNotice(t *testing.T) {
	s, err := memory.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	now := time.Now()
	_, err = s.Exec(`INSERT INTO projects VALUES('p',1);
 INSERT INTO m90_jobs(root,session,turn,state,updated) VALUES('p','a','1','running',0),('p','a','2','verified',0),('p','a','3','queued',unixepoch()),('q','a','4','running',0)`)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []bool{true, false} {
		n, err := notices(s.DB, "p", now)
		if err != nil || strings.Contains(n, "复检通过 1/2") != want {
			t.Fatal(n, err)
		}
	}
	var count int
	if err = s.QueryRow("SELECT count(*) FROM m90_jobs WHERE state='interrupted'").Scan(&count); err != nil || count != 1 {
		t.Fatal(count, err)
	}
}
