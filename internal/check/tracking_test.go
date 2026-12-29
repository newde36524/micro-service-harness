package check

import (
	"encoding/json"
	"github.com/newde36524/micro-service-harness/internal/memory"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTracking104(t *testing.T) {
	for _, mode := range []string{"parallel", "no-op", "orphan", "partial", "cross", "collision", "interrupted", "missing", "late", "external", "read", "duplicate"} {
		t.Run(mode, func(t *testing.T) {
			root := t.TempDir()
			db, err := memory.Open(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			if _, err = db.Exec("INSERT INTO projects VALUES(?,1)", root); err != nil {
				t.Fatal(err)
			}
			if _, err = db.Exec("INSERT INTO profiles VALUES(?,?,1)", root, `{"contracts":{"api.txt":["./client"],"other.txt":["./other"]},"requireReceipt":true}`); err != nil {
				t.Fatal(err)
			}
			write(t, filepath.Join(root, "go.mod"), "module sample\ngo 1.24\n")
			if err = os.Mkdir(filepath.Join(root, "client"), 0700); err != nil {
				t.Fatal(err)
			}
			write(t, filepath.Join(root, "client", "consumer_test.go"), "package client\nimport \"testing\"\nfunc TestConsumer(t *testing.T){}")
			call := func(session, kind, id, args string) Response {
				t.Helper()
				r, e := Handle(t.Context(), db.DB, memory.Event{Root: root, Session: session, Turn: session, Kind: kind, Ref: id, ToolArgs: args})
				if e != nil {
					t.Fatal(e)
				}
				return r
			}
			const pre, post = "PreToolUse", "PostToolUse"
			const cmd = `{"command":"printf v2 > api.txt"}`
			call("s", "UserPromptSubmit", "", "")
			edit := func() { write(t, filepath.Join(root, "api.txt"), "v2") }
			switch mode {
			case "parallel", "no-op":
				call("s", pre, "sleep", "sleep 1")
				call("s", pre, "write", cmd)
				if mode == "parallel" {
					edit()
				}
				call("s", post, "sleep", "sleep 1")
				call("s", post, "write", cmd)
			case "orphan":
				edit()
				call("s", post, "write", cmd)
			case "partial":
				call("s", pre, "write", cmd)
				edit()
				write(t, filepath.Join(root, "other.txt"), "external")
				call("s", post, "write", cmd)
			case "cross", "collision":
				second := "s"
				if mode == "cross" {
					second = "z"
					call(second, "UserPromptSubmit", "", "")
				}
				call("s", pre, "a", cmd)
				call(second, pre, "b", cmd)
				edit()
				call(second, post, "b", cmd)
				call("s", post, "a", cmd)
				if second != "s" && call(second, "Stop", "", "").Decision != "" {
					t.Fatal("other writer blocked")
				}
			case "interrupted", "missing", "late":
				call("s", pre, "write", cmd)
				edit()
				if mode == "interrupted" {
					if _, err = db.Exec("INSERT INTO events(root,session,turn,kind,ref) VALUES(?,'s','s','PostToolUse','write')", root); err != nil {
						t.Fatal(err)
					}
				}
				if mode == "late" {
					if r := call("s", "Stop", "", ""); r.Decision != "" || !strings.Contains(r.Message, "missing PostToolUse") {
						t.Fatal(r)
					}
					call("s", post, "write", cmd)
				}
			case "external":
				edit()
			case "read":
				call("s", pre, "read", "cat api.txt")
				edit()
				call("s", post, "read", "cat api.txt")
			case "duplicate":
				call("s", pre, "a", cmd)
				call("s", post, "a", cmd)
				edit()
				call("s", post, "a", cmd)
			}
			r := call("s", "Stop", "", "")
			var raw string
			if err = db.QueryRow("SELECT state FROM checks WHERE session='s'").Scan(&raw); err != nil {
				t.Fatal(err)
			}
			var state task
			if err = json.Unmarshal([]byte(raw), &state); err != nil {
				t.Fatal(err)
			}
			if strings.Contains(raw, "printf") || state.Uncertain {
				t.Fatal(raw)
			}
			switch mode {
			case "no-op":
				if r.Message != "" || r.Decision != "" || state.Tracking.Peak != 2 {
					t.Fatal(r)
				}
			case "external", "missing", "collision", "cross", "read", "duplicate":
				if r.Decision != "" || !strings.Contains(r.Message, "api.txt") {
					t.Fatal(r)
				}
			default:
				if r.Decision != "block" || !strings.Contains(r.Reason, "./client") || strings.Contains(r.Reason, "./other") {
					t.Fatal(r)
				}
				if mode == "partial" {
					if err = Verify(db.DB, root, "s"); err != nil {
						t.Fatal(err)
					}
					final := call("s", "Stop", "", "")
					if !strings.Contains(final.Message, "other.txt") || !strings.Contains(final.Message, "consumer_test_evidence pass") {
						t.Fatal(final)
					}
				}
				if mode == "interrupted" && state.Tracking.Recovered != 1 {
					t.Fatal(raw)
				}
			}
		})
	}
}

// Exercise independent SQLite connections, as used by concurrent Hook processes.
func TestIndependentWriters104(t *testing.T) {
	root, home := t.TempDir(), t.TempDir()
	const count = 6
	var stores []*memory.Store
	for i := 0; i < count; i++ {
		s, err := memory.Open(home)
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		stores = append(stores, s)
	}
	db := stores[0]
	if _, err := db.Exec("INSERT INTO projects VALUES(?,1)", root); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO profiles VALUES(?,?,1)", root, profile); err != nil {
		t.Fatal(err)
	}
	event := memory.Event{Root: root, Session: "parallel", Turn: "test", Kind: "UserPromptSubmit"}
	if _, err := Handle(t.Context(), db.DB, event); err != nil {
		t.Fatal(err)
	}
	run := func(kind string) {
		done := make(chan error, count)
		for i, s := range stores {
			e := event
			e.Kind = kind
			e.Ref = string(rune('a' + i))
			e.ToolArgs = "cat api.txt"
			if i == 0 {
				e.ToolArgs = "write api.txt"
			}
			go func() { _, err := Handle(t.Context(), s.DB, e); done <- err }()
		}
		for range count {
			if err := <-done; err != nil {
				t.Fatal(err)
			}
		}
	}
	run("PreToolUse")
	write(t, filepath.Join(root, "api.txt"), "new")
	run("PostToolUse")
	event.Kind = "Stop"
	r, err := Handle(t.Context(), db.DB, event)
	if err != nil || r.Decision != "block" {
		t.Fatal(err, r)
	}
	var peak, paired int
	if err = db.QueryRow("SELECT json_extract(state,'$.Tracking.Peak'),json_extract(state,'$.Tracking.Matched') FROM checks").Scan(&peak, &paired); err != nil || peak != count || paired != count {
		t.Fatal(err, peak, paired)
	}
}

func TestRuntimeLogsAndGeneration(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "apps/sys/logs"), 0700); err != nil {
		t.Fatal(err)
	}
	path := "apps/sys/logs/access.log"
	write(t, filepath.Join(root, path), "")
	if err := os.Truncate(filepath.Join(root, path), 18<<20); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(root, "apps/sys/logs/source.go"), "package logs")
	p := Profile{Watch: []string{"apps"}, Generated: map[string]string{"apps/sys/out.go": "apps/sys/in.proto", "apps/other/out.go": "apps/other/in.proto"}}
	now, err := capture(root, p)
	if err != nil || now[path] != "" || now["apps/sys/logs/source.go"] == "" {
		t.Fatal(err, now)
	}
	p.Watch = append(p.Watch, path)
	if _, err := capture(root, p); err == nil || snapshotReason(err) != "snapshot byte limit" {
		t.Fatal(err)
	}
	for _, cmd := range []string{"make -C apps/sys api", "cd apps/sys && make api"} {
		paths := targets(p, memory.Event{ToolArgs: cmd})
		if len(paths) != 1 || paths[0] != "apps/sys/out.go" {
			t.Fatal(paths)
		}
	}
	if len(targets(p, memory.Event{ToolArgs: "echo make -C apps/sys api"})) > 0 {
		t.Fatal("read claimed output")
	}
}
