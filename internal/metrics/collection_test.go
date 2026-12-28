package metrics

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestReconcile(t *testing.T) {
	db := ledger(t)
	dir := t.TempDir()
	t.Setenv("CODEX_HOME", dir)
	exec := func(d *sql.DB, q string) {
		t.Helper()
		if _, err := d.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	local := func(name, q string) *sql.DB {
		d, err := sql.Open("sqlite", filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { d.Close() })
		exec(d, q)
		return d
	}
	exec(db, `CREATE TABLE events(root,session,turn,kind,ref,created);
 INSERT INTO events VALUES ('p','real','r','UserPromptSubmit','',10),('p','real','r','Stop','',20),
 ('p','aux','a','UserPromptSubmit','',22),('p','noend','n','UserPromptSubmit','',22),
 ('p','active','run','UserPromptSubmit','',23),('p','other','loose','UserPromptSubmit','',24),
 ('p','manual','cancel','UserPromptSubmit','',24),('p','tool','tool','UserPromptSubmit','',30),
 ('p','tool','tool','PreToolUse','x',31),('p','tool','tool','Stop','',32);
 INSERT INTO m5_tasks(root,turn,started,finished,cohort)
 SELECT root,turn,created,CASE WHEN turn IN ('r','tool') THEN 32 END,'live' FROM events WHERE kind='UserPromptSubmit';`)
	local("state_5.sqlite", `CREATE TABLE threads(id,thread_source,cwd,originator,source,recency_at);
 INSERT INTO threads SELECT column1,'user','/repo','Codex Desktop','vscode',100 FROM (VALUES ('real'),('noend'),('active'),('manual'),('tool'),('nohook'));
 INSERT INTO threads VALUES('x','user','/else','Codex Desktop','vscode',100);`)
	local("thread_history_1.sqlite", `CREATE TABLE thread_turns(thread_id,turn_id,status,started_at,completed_at,first_user_item_id);
 CREATE TABLE thread_items(thread_id,turn_id,item_type);
 INSERT INTO thread_items VALUES('nohook','missing','commandExecution');
 INSERT INTO thread_turns VALUES('real','r','completed',10,20,1),('noend','n','completed',22,45,1),('active','run','inProgress',23,NULL,1),('manual','cancel','interrupted',24,25,1),('tool','tool','completed',30,32,1),('nohook','missing','completed',33,34,1),('x','outsider','completed',21,22,1);`)
	local("logs_2.sqlite", `CREATE TABLE logs(thread_id,ts,target,feedback_log_body);
 INSERT INTO logs VALUES('aux',26,'codex_core::tasks','op.dispatch.shutdown aborting running task sub_id="a"'),('manual',25,'codex_core::tasks','op.dispatch.shutdown aborting running task sub_id="cancel"'),('other',26,'codex_core::tasks','op.dispatch.shutdown aborting running task sub_id="otherturn"');`)
	refresh := func(now int64) Summary {
		if err := Refresh(context.Background(), db, "p", "/repo", now); err != nil {
			t.Fatal(err)
		}
		tasks, err := Load(db, "p")
		if err != nil {
			t.Fatal(err)
		}
		return summarize(tasks, 0, now)
	}
	if q := refresh(80).Quality; q.MissingInput != 0 || q.MissingStop != 0 {
		t.Fatal(q)
	}
	s := refresh(8000)
	q := s.Quality
	if s.Prompts != 5 || q.Auxiliary != 1 || q.Interrupted != 1 || q.Stalled != 1 || q.Pending != 1 || q.MissingInput != 1 || q.MissingStop != 1 || q.MissingTool != 1 || q.DesktopCoverage != (RateValue{1, 4}) || q.CommandCoverage != (RateValue{0, 1}) || q.Trust != "GAPS" {
		t.Fatalf("%+v", s)
	}
	body, err := CurrentWeek(db, "p", time.Unix(8000, 0).UTC())
	if err != nil || !strings.Contains(body, "数据可信度 GAPS") {
		t.Fatal(body, err)
	}
	exec(db, `INSERT INTO events VALUES('p','noend','n','Stop','',50);UPDATE m5_tasks SET finished=50 WHERE turn='n'`)
	if q := refresh(8100).Quality; q.MissingStop != 0 || q.DesktopCoverage.Count != 2 {
		t.Fatal(q)
	}
	t.Setenv("CODEX_HOME", t.TempDir())
	if q := refresh(8200).Quality; q.Auxiliary != 1 || q.MissingInput != 1 {
		t.Fatal(q)
	}
}
