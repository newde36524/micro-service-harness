package check

import (
	"context"
	"github.com/newde36524/micro-service-harness/internal/memory"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const profile = `{"contracts":{"api.txt":["./client"]},"generated":{"gen.go":"api.txt"},"requireReceipt":true}`

func write(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
}

// TestStopCycle exercises a real package test and two Stop calls on the same task.
func TestStopCycle(t *testing.T) {
	root := t.TempDir()
	db, err := memory.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.Exec("INSERT INTO projects VALUES(?,1)", root); err != nil {
		t.Fatal(err)
	}
	if err = os.Mkdir(filepath.Join(root, "client"), 0700); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(root, "go.mod"), "module sample\ngo 1.24\n")
	write(t, filepath.Join(root, "client", "client_test.go"), "package client\nimport \"testing\"\nfunc TestConsumer(t *testing.T){}")
	write(t, filepath.Join(root, "profile"), profile)
	write(t, filepath.Join(root, "api.txt"), "dirty")
	if err = Configure(db.DB, root, []string{filepath.Join(root, "profile"), "--strict"}); err != nil {
		t.Fatal(err)
	}
	e := memory.Event{Session: "s", Root: root, Turn: "t", Ref: "call", ToolArgs: "api.txt"}
	send := func(kind string) Response {
		t.Helper()
		e.Kind = kind
		r, err := Handle(context.Background(), db.DB, e)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	send("UserPromptSubmit")
	send("PreToolUse")
	write(t, filepath.Join(root, "api.txt"), "new")
	send("PostToolUse")
	if r := send("Stop"); r.Decision != "block" || !strings.Contains(r.Reason, "./client") {
		t.Fatal(r)
	}
	if r := send("Stop"); r.Decision != "" {
		t.Fatal("duplicate retry")
	}
	if err = Verify(db.DB, root, e.Turn); err != nil {
		t.Fatal(err)
	}
	e.Active = true
	if r := send("Stop"); !strings.Contains(r.Message, "pass") {
		t.Fatal(r)
	}
	send("PreToolUse")
	write(t, filepath.Join(root, "client", "new.go"), "package client")
	send("PostToolUse")
	if r := send("Stop"); !strings.Contains(r.Message, "stale") || r.Decision != "" {
		t.Fatal(r)
	}
}

func TestSafety(t *testing.T) {
	p, err := Parse([]byte(profile))
	if err != nil {
		t.Fatal(err)
	}
	base := snapshot{"gen.go": "x", "api.txt": "a"}
	now := snapshot{"gen.go": "y", "api.txt": "a"}
	state := task{Base: base, Seen: now}
	if msg, fail := evaluate(p, state, now, "", ""); fail || !strings.Contains(msg, "unknown") {
		t.Fatal(msg)
	}
	if msg, fail := evaluate(p, state, base, "", ""); fail || !strings.Contains(msg, "unknown") {
		t.Fatal(msg)
	}
	if _, err = Parse([]byte(strings.Replace(profile, "./client", "./../oops", 1))); err == nil {
		t.Fatal("unsafe package")
	}
	if _, err = Parse([]byte(strings.Replace(profile, "./client", "./x;cmd", 1))); err == nil {
		t.Fatal("shell input")
	}
	if parseResults(strings.NewReader(`{"Action":"pass","Package":"x"}`), 1) != "unknown" {
		t.Fatal("missing test")
	}
}

// TestStopGuards prevents a reminder from becoming a loop or overriding consultation.
func TestStopGuards(t *testing.T) {
	for _, tc := range []struct {
		name, prompt, last   string
		strict, active, want bool
	}{
		{"report", "", "", false, false, false},
		{"waiting", "", "请确认是否继续", true, false, false},
		{"consult", "仅咨询", "", true, false, false},
		{"continued", "", "", true, true, false},
		{"required", "", "", true, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, err := memory.Open(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			root := t.TempDir()
			if _, err = db.Exec("INSERT INTO projects VALUES(?,1)", root); err != nil {
				t.Fatal(err)
			}
			if _, err = db.Exec("INSERT INTO profiles VALUES(?,?,?)", root, profile, tc.strict); err != nil {
				t.Fatal(err)
			}
			e := memory.Event{Session: "s", Root: root, Turn: "t", Ref: "x", Prompt: tc.prompt, Last: tc.last, ToolArgs: "api.txt"}
			for _, kind := range []string{"UserPromptSubmit", "PreToolUse", "PostToolUse", "Stop"} {
				e.Kind = kind
				if kind == "PostToolUse" {
					write(t, filepath.Join(root, "api.txt"), "new")
				}
				e.Active = kind == "Stop" && tc.active
				r, err := Handle(t.Context(), db.DB, e)
				if err != nil {
					t.Fatal(err)
				}
				if kind == "Stop" && (r.Decision == "block") != tc.want {
					t.Fatal(r)
				}
			}
		})
	}
}

func TestUnprovenIsNotFailure(t *testing.T) {
	p, err := Parse([]byte(profile))
	if err != nil {
		t.Fatal(err)
	}
	p.RequireReceipt = false
	now := snapshot{"api.txt": "new"}
	task := task{Owned: map[string]bool{"api.txt": true}, Base: snapshot{"api.txt": "old"}, Seen: now}
	for _, tc := range []struct {
		result string
		fail   bool
	}{{"", false}, {"unknown", false}, {"fail", true}, {"pass", false}} {
		msg, fail := evaluate(p, task, now, tc.result, digest(now))
		if fail != tc.fail {
			t.Fatal(msg)
		}
	}
}

func TestTestResultEvidence(t *testing.T) {
	for _, tc := range []struct{ stream, want string }{
		{`{"Action":"fail","Package":"sample","Test":"TestVersion"}`, "fail"},
		{`{"Action":"fail","Package":"sample"}`, "unknown"},
		{`{"Action":"pass","Package":"sample","Test":"TestVersion"} {"Action":"pass","Package":"sample"}`, "pass"},
		{`{"Action":"pass","Package":"sample","Test":"TestVersion"} {`, "unknown"},
	} {
		if got := parseResults(strings.NewReader(tc.stream), 1); got != tc.want {
			t.Fatalf("got %s want %s", got, tc.want)
		}
	}
}

// TestMixedEvidence requires real tests and an explicit no-test signal for the other package.
func TestMixedEvidence(t *testing.T) {
	empty := `{"Action":"output","Package":"a","Output":"?   \ta\t[no test files]\n"} {"Action":"skip","Package":"a"}`
	tested := `{"Action":"pass","Package":"b","Test":"TestX"} {"Action":"pass","Package":"b"}`
	for _, tc := range []struct {
		s     string
		n     int
		allow bool
		want  string
	}{
		{empty, 1, true, "unknown"}, {empty + tested, 2, true, "pass"}, {empty + tested, 2, false, "unknown"}, {tested + `{"Action":"skip","Package":"a"}`, 2, true, "unknown"},
	} {
		if v, _ := evidence(strings.NewReader(tc.s), tc.n, tc.allow); v != tc.want {
			t.Fatal(v)
		}
	}
}

// TestControlledFeedback exercises verification requests and the failure budget.
func TestControlledFeedback(t *testing.T) {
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
	e := memory.Event{Root: root, Session: "s", Turn: "t", ToolArgs: "api.txt"}
	send := func(kind string) Response {
		t.Helper()
		e.Kind = kind
		r, err := Handle(t.Context(), db.DB, e)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	send("UserPromptSubmit")
	e.Ref = "edit"
	send("PreToolUse")
	write(t, filepath.Join(root, "api.txt"), "v2")
	if !strings.Contains(send("PostToolUse").Reason, "verify t") {
		t.Fatal("missing prompt")
	}
	p, _ := Parse([]byte(profile))
	files, err := capture(root, p)
	if err != nil {
		t.Fatal(err)
	}
	for _, ref := range []string{"verify", "recheck"} {
		e.Ref = ref
		send("PreToolUse")
		if _, err = db.Exec("UPDATE checks SET result='fail|test failure',hash=?", digest(files)); err != nil {
			t.Fatal(err)
		}
		if _, err = db.Exec("INSERT INTO m5_tests(root,turn,result) VALUES(?,'t','fail')", root); err != nil {
			t.Fatal(err)
		}
		note := send("PostToolUse").Reason
		if ref == "verify" && !strings.Contains(note, "复检") || ref == "recheck" && !strings.Contains(note, "停止") {
			t.Fatal(note)
		}
	}
	if r := send("Stop"); r.Decision != "" {
		t.Fatal(r)
	}
}
