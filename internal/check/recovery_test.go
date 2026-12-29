package check

import (
	"github.com/newde36524/micro-service-harness/internal/memory"
	"path/filepath"
	"strings"
	"testing"
)

func TestRecovery105(t *testing.T) {
	root := t.TempDir()
	db, err := memory.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.Exec("INSERT INTO projects VALUES(?,1)", root); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("INSERT INTO profiles VALUES(?,?,1)", root, profile); err != nil {
		t.Fatal(err)
	}
	e := memory.Event{Root: root, Session: "a", Turn: "old", Ref: "ref", ToolArgs: "api.txt"}
	call := func(kind string) Response {
		t.Helper()
		e.Kind = kind
		r, err := Handle(t.Context(), db.DB, e)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	call("UserPromptSubmit")
	call("PreToolUse")
	e.Session = "b"
	call("UserPromptSubmit")
	call("PreToolUse")
	e.Session = "a"
	e.Turn = "new"
	call("UserPromptSubmit")
	e.Turn = "old"
	call("PostToolUse")
	call("Stop")
	var count int
	if err = db.QueryRow("SELECT count(*) FROM m104_writers WHERE session='b' AND conflict=1").Scan(&count); err != nil || count != 1 {
		t.Fatal(count, err)
	}
	var report string
	if err = db.QueryRow("SELECT report FROM checks WHERE session='a' AND turn='old'").Scan(&report); err != nil || !strings.Contains(report, "interrupted") {
		t.Fatal(report, err)
	}
	e.Session = "b"
	write(t, filepath.Join(root, "api.txt"), "v1")
	for _, kind := range []string{"Stop", "PostToolUse", "Stop"} {
		if r := call(kind); kind == "Stop" && (!strings.Contains(r.Message, "overlapping writers") || r.Decision != "") {
			t.Fatal(r)
		}
	}
	e.Session = "a"
	e.Turn = "new"
	call("PreToolUse")
	write(t, filepath.Join(root, "api.txt"), "v2")
	call("PostToolUse")
	e.Dir = filepath.Join(root, "absent")
	if r := call("Stop"); !strings.Contains(r.Message, "snapshot unavailable") {
		t.Fatal(r)
	}
	e.Dir = root
	if r := call("Stop"); r.Decision != "block" {
		t.Fatal(r)
	}
	if err = db.QueryRow("SELECT json_extract(state,'$.Tracking.SnapshotErrors') FROM checks WHERE turn='new'").Scan(&count); err != nil || count != 1 {
		t.Fatal(count, err)
	}
}

func TestMissingPrompt105(t *testing.T) {
	root := t.TempDir()
	db, err := memory.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.Exec("INSERT INTO projects VALUES(?,1)", root); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("INSERT INTO profiles VALUES(?,?,1)", root, profile); err != nil {
		t.Fatal(err)
	}
	e := memory.Event{Root: root, Session: "desk", Turn: "turn", Ref: "ref", ToolArgs: "api.txt"}
	for _, kind := range []string{"PreToolUse", "PostToolUse", "Stop"} {
		e.Kind = kind
		if kind == "PostToolUse" {
			write(t, filepath.Join(root, "api.txt"), "v2")
		}
		r, err := Handle(t.Context(), db.DB, e)
		if err != nil || r.Reason != "" || r.Decision != "" || kind == "Stop" && !strings.Contains(r.Message, missingPrompt) {
			t.Fatal(r, err)
		}
	}
	if err = Verify(db.DB, root, e.Turn); err == nil {
		t.Fatal("untrusted baseline")
	}
}
