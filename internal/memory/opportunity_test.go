package memory

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestSemanticOpportunitiesWithoutExposure(t *testing.T) {
	s, dir := newStore(t)
	_, err := s.Exec(`INSERT INTO rules VALUES('t','a','tx',1,1),('h','a','handler',1,1),('d','a','domain',1,1),('muted','a','muted',1,1),('future','a','future',0,1);
 INSERT INTO m61_cards VALUES('t','事务','','事务提交成功后通知'),('h','分层','','处理器不得依赖数据库包'),('d','架构','','领域核心禁止引入数据库驱动'),('muted','事务','','事务提交成功后通知'),('future','事务','','事务提交成功后通知');
 INSERT INTO muted VALUES('a','muted');`)
	if err != nil {
		t.Fatal(err)
	}
	e := Event{Root: "a", Session: "s", Turn: "turn", Dir: dir, Prompt: "复制样本"}
	record := func(kind string) {
		e.Kind = kind
		if _, err := s.Record(context.Background(), e); err != nil {
			t.Fatal(err)
		}
	}
	record("UserPromptSubmit")
	e.Ref = "x"
	e.ToolArgs = `{"command":"write a.go b.go c.go"}`
	record("PreToolUse")
	for path, body := range map[string]string{"a.go": "package demo;func send(){tx.Commit();bus.Publish(msg)}", "b.go": `package handler;import "database/sql"`, "c.go": `package core;import "database/sql"`} {
		if err = os.WriteFile(filepath.Join(dir, path), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	record("PostToolUse")
	record("Stop")
	_, err = s.Exec(`INSERT INTO m66_turns VALUES('a','turn','s',unixepoch(),'desktop_command','complete',0); UPDATE rules SET active=1 WHERE id='future';DELETE FROM muted`)
	if err != nil {
		t.Fatal(err)
	}
	l, err := s.LifecycleReport("a", time.Now(), false)
	if err != nil {
		t.Fatal(err)
	}
	if l.Pending != 3 {
		t.Fatal(l.String())
	}
	for _, r := range l.Rules {
		q := r.Recall
		if r.ID == "muted" || r.ID == "future" {
			if q.Opportunities != 0 {
				t.Fatal(r.ID, q)
			}
			continue
		}
		if len(q.Missing) != 1 || len(q.Proofs) != 1 || q.Proofs[0].Event <= 0 || r.Hits != 0 || r.Findings[0].Reason != "recall_gap" {
			t.Fatal(r.ID, q)
		}
	}
}
