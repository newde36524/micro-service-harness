package metrics

import (
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
)

// TestDesktopGap covers old sessions, idle projects, missing data and other roots.
func TestDesktopGap(t *testing.T) {
	db := ledger(t)
	dir := t.TempDir()
	t.Setenv("CODEX_HOME", dir)
	must := func(d *sql.DB, q string) {
		t.Helper()
		if _, err := d.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	must(db, `CREATE TABLE projects(root TEXT,enabled INTEGER); INSERT INTO projects VALUES('p',1);
 CREATE TABLE events(root TEXT,session TEXT,kind TEXT,created INTEGER);
 INSERT INTO events VALUES('other','new','UserPromptSubmit',99998);
 INSERT INTO m5_tasks(root,turn,started,cohort) VALUES('p','trial',90000,'trial')`)
	check := func(state, collection string) {
		t.Helper()
		h, err := Inspect(db, "p", "/repo", "new", 100000)
		if err != nil || h.Session.State != state || h.Collection != collection {
			t.Fatal(h, err)
		}
	}
	check("NOT_OBSERVED", "UNKNOWN")
	meta, err := sql.Open("sqlite", filepath.Join(dir, "state_5.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer meta.Close()
	must(meta, `CREATE TABLE threads(id TEXT,cwd TEXT,originator TEXT,source TEXT,archived INTEGER,recency_at INTEGER);
 INSERT INTO threads VALUES('old','/repo','Codex Desktop','vscode',0,50000),('x','/other','Codex Desktop','vscode',0,99900)`)
	check("NOT_OBSERVED", "NO_LIVE_SAMPLE")
	must(meta, "INSERT INTO threads VALUES('new','/repo','Codex Desktop','vscode',0,99000)")
	check("NOT_OBSERVED", "POSSIBLE_GAP")
	if Alert(db, "p", "/repo", "new", 100000) == "" || Alert(db, "p", "/repo", "new", 100001) != "" {
		t.Fatal("cooldown")
	}
	must(db, "INSERT INTO events VALUES('p','new','SessionStart',98999)")
	check("PARTIAL", "POSSIBLE_GAP")
	must(db, "INSERT INTO events VALUES('p','new','UserPromptSubmit',99000); INSERT INTO m5_tasks(root,turn,started,cohort) VALUES('p','x',99000,'live')")
	check("PROMPT_OBSERVED", "LIVE_OBSERVED")
	must(db, "UPDATE m5_tasks SET started=91000 WHERE turn='x'")
	check("PROMPT_OBSERVED", "OPEN_OVER_1H")
	must(db, "UPDATE projects SET enabled=0")
	check("PROMPT_OBSERVED", "DISABLED")
}

// TestBehavior deliberately separates evidence from mere selection.
func TestBehavior(t *testing.T) {
	task := &Task{Completed: true, Stops: 1, LastTest: "pass"}
	r := &RuleResult{Shown: true, Final: "pass"}
	if verdict(Consumer, r, task) != "output-unconfirmed" {
		t.Fatal("old record")
	}
	task.Emitted = true
	if verdict(Consumer, r, task) != "verified" || verdict(Generated, r, task) != "pair-only" {
		t.Fatal("wrong evidence")
	}
	task.Sequence = "output-first"
	if verdict(Generated, r, task) != "output-first" {
		t.Fatal("order")
	}
	task.Sequence = "source-first"
	if verdict(Generated, r, task) != "source-first" {
		t.Fatal("order")
	}
	r.Corrected = true
	if !strings.Contains(verdict(Generated, r, task), "corrected") {
		t.Fatal("correction")
	}
}
