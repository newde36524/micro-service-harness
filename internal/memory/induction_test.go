package memory

import (
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestObservedWorkflow(t *testing.T) {
	for _, tc := range []struct {
		scenario string
		want     bool
	}{
		{"observed", true}, {"already-checked", false}, {"different-session", false}, {"failed", false}, {"no-check", false}, {"unrelated", false},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			db, _ := newStore(t)
			dir := t.TempDir()
			e := Event{Root: "a", Dir: dir, Turn: "one", Session: "s"}
			send := func(k string) string {
				t.Helper()
				e.Kind = k
				v, err := db.Record(t.Context(), e)
				if err != nil {
					t.Fatal(err)
				}
				return v
			}
			lint := func() {
				e.Ref = "check"
				e.ToolArgs = `{"command":"go vet ./..."}`
				e.Summary = "shell exit=0"
				if tc.scenario == "failed" {
					e.Summary = "shell exit=1"
				}
				send("PreToolUse")
				send("PostToolUse")
			}
			e.Prompt = "更新 Go 文件"
			send("UserPromptSubmit")
			e.Ref = "edit"
			e.ToolArgs = `{"command":"write server.go"}`
			send("PreToolUse")
			if err := os.WriteFile(filepath.Join(dir, "server.go"), []byte("package sample"), 0600); err != nil {
				t.Fatal(err)
			}
			send("PostToolUse")
			if tc.scenario == "already-checked" {
				lint()
			}
			send("Stop")
			e.Turn = "two"
			e.Prompt = "你漏了 go vet，修改 Go 文件以后需要补跑。"
			if tc.scenario == "different-session" {
				e.Session = "other"
			}
			if tc.scenario == "unrelated" {
				e.Prompt = "你忘了 go test。"
			}
			send("UserPromptSubmit")
			if tc.scenario != "no-check" {
				lint()
			}
			send("Stop")
			var id string
			err := db.QueryRow("SELECT id FROM rules WHERE key='learned.go.check.govet' AND active=0").Scan(&id)
			if (err == nil) != tc.want {
				t.Fatal(err, id)
			}
			if !tc.want {
				return
			}
			if err = db.Review("a", id, "approve"); err != nil {
				t.Fatal(err)
			}
			e.Turn = "three"
			e.Session = "new"
			e.Prompt = "修改 Go 服务"
			if !strings.Contains(send("UserPromptSubmit"), "go vet") {
				t.Fatal("missing approved workflow")
			}
		})
	}
}

// TestInductionBoundaries checks approval, suppression and continuity across turns.
func TestInductionBoundaries(t *testing.T) {
	for _, scenario := range []string{"approve", "no-repair", "other-file", "session", "intervening", "mismatch", "reject", "conflict", "replay"} {
		t.Run(scenario, func(t *testing.T) {
			db, _ := newStore(t)
			e := Event{Dir: t.TempDir(), Root: "a", Session: "s", Turn: "first"}
			send := func(kind string) string {
				t.Helper()
				e.Kind = kind
				out, err := db.Record(t.Context(), e)
				if err != nil {
					t.Fatal(err)
				}
				return out
			}
			write := func(name string, n int) {
				t.Helper()
				e.Ref = e.Turn
				e.ToolArgs = `{"command":"write ` + name + `"}`
				send("PreToolUse")
				b := []byte("{\n" + strings.Repeat(" ", n) + "\"private_field\":1\n}\n")
				if err := os.WriteFile(filepath.Join(e.Dir, name), b, 0600); err != nil {
					t.Fatal(err)
				}
				send("PostToolUse")
			}
			e.Prompt = "添加 JSON"
			send("UserPromptSubmit")
			write("secret.json", 4)
			send("Stop")
			if scenario == "session" {
				e.Session = "another"
			}
			if scenario == "intervening" {
				e.Turn = "middle"
				send("UserPromptSubmit")
				send("Stop")
			}
			e.Turn = "fix"
			e.Prompt = "[M5:check6] 四个空格缩进太宽了，JSON 应该改用两个空格缩进。\n"
			send("UserPromptSubmit")
			if scenario == "replay" {
				if _, err := db.Exec("UPDATE m6_focus SET field='indent=4'"); err != nil {
					t.Fatal(err)
				}
			}
			switch scenario {
			case "other-file":
				write("other.json", 2)
			case "no-repair":
			case "mismatch":
				write("secret.json", 3)
			default:
				write("secret.json", 2)
			}
			send("Stop")
			if scenario == "replay" {
				if db.ReplayTrial(e.Root, e.Turn, "应该改用两个空格缩进") == nil {
					t.Fatal("unmatched replay")
				}
				if err := db.ReplayTrial(e.Root, e.Turn, e.Prompt); err != nil {
					t.Fatal(err)
				}
				if db.ReplayTrial(e.Root, e.Turn, e.Prompt) == nil {
					t.Fatal("duplicate replay")
				}
			}
			var id string
			err := db.QueryRow("SELECT id FROM rules WHERE key='learned.json.indent.2' AND active=0").Scan(&id)
			switch scenario {
			case "approve", "reject", "conflict", "replay":
				if err != nil {
					t.Fatal(err)
				}
			default:
				if err != sql.ErrNoRows {
					t.Fatalf("unexpected rule %q %v", id, err)
				}
				return
			}
			var raw int
			if err = db.QueryRow("SELECT count(*) FROM m6_changes WHERE before LIKE '%private_field%' OR after LIKE '%secret.json%'").Scan(&raw); err != nil || raw != 0 {
				t.Fatal("raw input persisted", err)
			}
			e.Session = "next"
			e.Turn = "before"
			e.Prompt = "新建 JSON 文件"
			if out := send("UserPromptSubmit"); out != "" {
				t.Fatal(out)
			}
			send("Stop")
			if scenario == "reject" {
				if err = db.Review("a", id, "reject"); err != nil {
					t.Fatal(err)
				}
			} else if err = db.Review("a", id, "approve"); err != nil {
				t.Fatal(err)
			}
			e.Turn = "after"
			if strings.Contains(send("UserPromptSubmit"), id) != (scenario != "reject") {
				t.Fatal("approval gate")
			}
			if scenario == "conflict" {
				write("secret.json", 4)
				send("Stop")
				e.Turn = "new-fix"
				e.Prompt = "缩进应该改成三个空格"
				send("UserPromptSubmit")
				write("secret.json", 3)
				send("Stop")
				var other string
				if err = db.QueryRow("SELECT id FROM rules WHERE key='learned.json.indent.3'").Scan(&other); err != nil {
					t.Fatal(err)
				}
				if db.Review("a", other, "approve") == nil {
					t.Fatal("conflicting activation")
				}
			}
			e.Root = "b"
			e.Turn = "outside"
			e.Prompt = "创建 JSON"
			if out := send("UserPromptSubmit"); out != "" {
				t.Fatal(out)
			}
		})
	}
}
