package memory

import (
	"strings"
	"testing"
)

func TestImplicitLifecycle(t *testing.T) {
	db, _ := newStore(t)
	ctx := t.Context()
	send := func(session, turn, kind, prompt string) string {
		s, err := db.Record(ctx, Event{Root: "a", Session: session, Turn: turn, Kind: kind, Prompt: prompt})
		if err != nil {
			t.Fatal(err)
		}
		if err = db.Work(ctx, "a", true); err != nil {
			t.Fatal(err)
		}
		return s
	}
	for _, session := range []string{"s1", "s2"} {
		send(session, "old", "UserPromptSubmit", "调整样例")
		send(session, "old", "Stop", "")
		if _, err := db.Exec("INSERT INTO reports(root,session,turn,report) VALUES('a',?,'old','generated_source_pair unknown: gen.txt changed without src.txt; confirm regeneration')", session); err != nil {
			t.Fatal(err)
		}
		send(session, "fix", "UserPromptSubmit", "怎么又直接改生成文件了？应该先改源定义再生成。")
		send(session, "fix", "Stop", "")
		if _, err := db.Exec("INSERT INTO reports(root,session,turn,report) VALUES('a',?,'fix','generated_source_pair pass: gen.txt + src.txt')", session); err != nil {
			t.Fatal(err)
		}
		if err := db.Repair(ctx, Event{Root: "a", Session: session, Turn: "fix"}); err != nil {
			t.Fatal(err)
		}
	}
	var id string
	var active, repairs int
	if err := db.QueryRow("SELECT id,active,(SELECT count(repair) FROM observations) FROM rules").Scan(&id, &active, &repairs); err != nil || repairs != 2 || active != 0 {
		t.Fatal(err, active, repairs)
	}
	if got := send("s3", "1", "UserPromptSubmit", "修改生成文件"); got != "" {
		t.Fatal(got)
	}
	if err := db.Review("a", id, "approve"); err != nil {
		t.Fatal(err)
	}
	if got := send("s4", "1", "UserPromptSubmit", "修改生成文件"); !strings.Contains(got, id) {
		t.Fatal(got)
	}
	if err := db.Review("a", id, "disable"); err != nil {
		t.Fatal(err)
	}
	if got := send("s5", "1", "UserPromptSubmit", "修改生成文件"); got != "" {
		t.Fatal(got)
	}
}

// TestNoEvidenceNoVote ensures a correction cannot borrow a tool call from another session.
func TestNoEvidenceNoVote(t *testing.T) {
	db, _ := newStore(t)
	for _, e := range []Event{
		{Root: "a", Session: "other", Turn: "t", Kind: "Stop"},
		{Root: "a", Session: "s", Turn: "t2", Kind: "UserPromptSubmit", Prompt: "怎么又直接改生成文件了？应该先改源定义再生成。"},
	} {
		if _, err := db.Record(t.Context(), e); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Work(t.Context(), "a", true); err != nil {
		t.Fatal(err)
	}
	var n int
	var state string
	if err := db.QueryRow("SELECT state,(SELECT count(*) FROM rules) FROM jobs").Scan(&state, &n); err != nil || state != "unverified" || n != 0 {
		t.Fatal(n, state, err)
	}
}

func TestClassifierExclusions(t *testing.T) {
	for _, text := range []string{"为什么要改生成文件？", "假设又手改生成文件了，先改模板。", "\x60怎么又直接改生成文件了？\x60", "日志：怎么又直接改生成文件了？", "[harness-m3:1] 又直接改了生成文件", "以后改 RPC 接口要验证调用方", "积分改成每天发两次", "如何解决重试造成的重复发放和幂等问题？"} {
		if i := (Local{}).Classify(text); i.Key != "" {
			t.Errorf("unexpected %v", i)
		}
	}
}

func TestPromotionGuards(t *testing.T) {
	db, _ := newStore(t)
	for _, q := range []string{
		"INSERT INTO rules VALUES('r','a','generated.edit_source',0,1)",
		"INSERT INTO cards(rule,status) VALUES('r','candidate')",
		"INSERT INTO jobs(event,root,session,key,signal,state) VALUES(1,'a','s','generated.edit_source','omission','linked'),(2,'a','s','generated.edit_source','omission','linked')",
		"INSERT INTO observations(event,rule) VALUES(1,'r'),(2,'r')",
		"UPDATE jobs SET turn=cast(event AS TEXT)",
		"INSERT INTO m5_tasks(root,turn,cohort) VALUES('a','1','live'),('a','2','trial')",
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	check := func(want int) {
		tx, err := db.Begin()
		if err != nil {
			t.Fatal(err)
		}
		if err = promote(tx, "a"); err != nil {
			t.Fatal(err)
		}
		if err = tx.Commit(); err != nil {
			t.Fatal(err)
		}
		var got int
		if err = db.QueryRow("SELECT active FROM rules").Scan(&got); err != nil || got != want {
			t.Fatal(got, want, err)
		}
	}
	if _, err := db.Exec("INSERT INTO evaluations(root,version,passed) VALUES('a',?,1)", classifierVersion); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("UPDATE observations SET repair=7"); err != nil {
		t.Fatal(err)
	}
	check(0)
	if _, err := db.Exec("UPDATE jobs SET session='s2' WHERE event=2;UPDATE observations SET repair=NULL"); err != nil {
		t.Fatal(err)
	}
	check(0)
	if _, err := db.Exec("UPDATE observations SET repair=9 WHERE event=1"); err != nil {
		t.Fatal(err)
	}
	check(0)
	if _, err := db.Exec("UPDATE m5_tasks SET cohort='live' WHERE turn='2'"); err != nil {
		t.Fatal(err)
	}
	check(1)
	if err := db.Review("a", "r", "reject"); err != nil {
		t.Fatal(err)
	}
	check(0)
}

func TestSyntheticCannotActivate(t *testing.T) {
	db, _ := newStore(t)
	if err := db.Evaluate("a", "../../testdata/eval/synthetic.jsonl", true); err == nil {
		t.Fatal("synthetic data accepted")
	}
	var n int
	if err := db.QueryRow("SELECT count(*) FROM evaluations").Scan(&n); err != nil || n != 0 {
		t.Fatal(n, err)
	}
}

// TestConflictAndIsolation uses separate project roots with the same session ID.
func TestConflictAndIsolation(t *testing.T) {
	db, _ := newStore(t)
	ctx := t.Context()
	for _, e := range []Event{
		{Root: "a", Session: "s", Turn: "t1", Kind: "PostToolUse", Summary: "lint-fix exit=unknown", Ref: "cmd"},
		{Root: "a", Session: "s", Turn: "t1", Kind: "Stop"},
		{Root: "a", Session: "s", Turn: "t2", Kind: "UserPromptSubmit", Prompt: "lint 后你又忘了重新测试。"},
		{Root: "a", Session: "s", Turn: "t2", Kind: "Stop"},
		{Root: "a", Session: "s", Turn: "t3", Kind: "UserPromptSubmit", Prompt: "lint 之后不用重测。"},
	} {
		if _, err := db.Record(ctx, e); err != nil {
			t.Fatal(err)
		}
		if err := db.Work(ctx, "a", true); err != nil {
			t.Fatal(err)
		}
	}
	var id, status string
	if err := db.QueryRow("SELECT rule,status FROM cards").Scan(&id, &status); err != nil || status != "conflict" {
		t.Fatal(err, status)
	}
	if err := db.Review("b", id, "approve"); err == nil {
		t.Fatal("approved foreign rule")
	}
	if err := db.Review("a", id, "approve"); err != nil {
		t.Fatal(err)
	}
	for _, root := range []string{"a", "b"} {
		msg, err := db.Record(ctx, Event{Root: root, Session: "fresh", Turn: "t", Kind: "UserPromptSubmit", Prompt: "增加 lint 自动修复"})
		if err != nil || strings.Contains(msg, id) != (root == "a") {
			t.Fatal(msg, err)
		}
	}
}
