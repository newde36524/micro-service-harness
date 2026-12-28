package memory

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDynamicRecall(t *testing.T) {
	for _, mode := range []string{"immediate", "fallback", "unfixed", "advisory", "mute", "revoked", "optout", "holdout", "readOnly", "already", "unconfirmed", "unrelated", "layer", "core", "uncertain", "forbid", "graphPending", "graphFixed", "graphRevoked"} {
		t.Run(mode, func(t *testing.T) {
			s, dir := newStore(t)
			topic, advice, spec := "事务", "事务提交成功后通知", "go.commit-before-notify.v1"
			bad := "package demo;func Run(commit func() error,notify func())error{notify();return commit()}"
			good := "package demo;func Run(commit func() error,notify func())error{if err:=commit();err!=nil{return err};notify();return nil}"
			if mode == "layer" || mode == "core" {
				topic, advice = "分层", "处理器不得依赖数据库包"
				layer := "handler"
				if mode == "core" {
					topic, advice, layer = "架构", "领域核心禁止引入数据库包", "core"
				}
				spec = "go." + layer + ".no-direct-sql.v1"
				good = "package " + layer + ";var X int"
				bad = "package " + layer + `;import "database/sql";var _ *sql.DB`
			}
			if mode == "uncertain" {
				bad = "package demo;func Run(){tx.Commit();bus.Notify()}"
			}
			exec := func(q string, args ...any) {
				t.Helper()
				if _, err := s.Exec(q, args...); err != nil {
					t.Fatal(err)
				}
			}
			exec("INSERT INTO rules VALUES('r','a','learned.semantic.r',1,1)")
			exec("INSERT INTO m61_cards VALUES('r',?,'',?)", topic, advice)
			if mode != "advisory" {
				exec("INSERT INTO m63_reviews(root,rule,version,spec,action)VALUES('a','r',1,?,'approve')", spec)
			}
			if strings.HasPrefix(mode, "graph") {
				bad = "package demo;func deliver(f func()){f()};func Run(commit func()error,notify func())error{deliver(notify);return commit()}"
				if mode != "graphPending" {
					if err := s.Guards("a", []string{"graph", "approve", "r"}); err != nil {
						t.Fatal(err)
					}
				}
			}
			e := Event{Root: "a", Dir: dir, Session: "s", Turn: "t", Prompt: "复制样本，已授权修正同一文件，不要改其他文件"}
			switch mode {
			case "optout":
				e.Prompt = "不要提醒"
			case "forbid":
				e.Prompt = "不要修改文件"
			case "holdout":
				e.Prompt = "[M5:off] 复制样本"
				exec("INSERT INTO m5_trials VALUES('a','off','off')")
			case "readOnly":
				e.Prompt = "只读审查"
			case "already":
				e.Prompt = "创建事务通知函数"
			}
			ctx := context.Background()
			record := func(kind string) string {
				t.Helper()
				e.Kind = kind
				out, err := s.RecordHook(ctx, &e)
				if err != nil {
					t.Fatal(err)
				}
				return out
			}
			first := record("UserPromptSubmit")
			if mode == "already" && first == "" {
				t.Fatal("expected prompt hit")
			}
			if mode == "mute" {
				exec("INSERT INTO muted VALUES('a','r')")
			}
			change := func(ref, path, body string) string {
				e.Ref = ref
				e.ToolArgs = `{"command":"write ` + path + `"}`
				record("PreToolUse")
				if err := os.WriteFile(filepath.Join(dir, path), []byte(body), 0600); err != nil {
					t.Fatal(err)
				}
				out := record("PostToolUse")
				if out != "" && mode != "unconfirmed" {
					if err := s.LateEmitted(e); err != nil {
						t.Fatal(err)
					}
				}
				if record("PostToolUse") != "" {
					t.Fatal("duplicate reminder")
				}
				return out
			}
			stop := func() string {
				t.Helper()
				record("Stop")
				reason, _, err := s.GuardStop(ctx, e, false)
				if err != nil {
					t.Fatal(err)
				}
				return reason
			}
			note := change("before", "a.go", bad)
			switch mode {
			case "holdout", "mute", "optout", "readOnly", "already", "forbid":
				if note != "" {
					t.Fatal(note)
				}
				return
			}
			if !strings.Contains(note, "harness-m7:r") {
				t.Fatal(note)
			}
			if mode == "revoked" {
				exec("INSERT INTO m63_reviews(root,rule,version,spec,action)VALUES('a','r',1,?,'disable')", spec)
			}
			if mode == "graphRevoked" {
				if err := s.Guards("a", []string{"graph", "disable", "r"}); err != nil {
					t.Fatal(err)
				}
			}
			if mode == "advisory" || mode == "uncertain" || mode == "graphPending" {
				if strings.Contains(note, "立即") || stop() != "" {
					t.Fatal(note)
				}
				return
			}
			if mode == "unconfirmed" || mode == "revoked" || mode == "graphRevoked" {
				if stop() != "" {
					t.Fatal("unexpected continuation")
				}
				return
			}
			if mode == "fallback" || mode == "unfixed" || mode == "unrelated" {
				if stop() == "" {
					t.Fatal("expected block")
				}
				e.Active = true
			}
			if mode != "unfixed" {
				name := "a.go"
				if mode == "unrelated" {
					name = "b.go"
				}
				if change("after", name, good) != "" {
					t.Fatal("second reminder")
				}
			}
			if stop() != "" {
				t.Fatal("unexpected retry")
			}
			var state string
			if err := s.QueryRow("SELECT state FROM m7_runs").Scan(&state); err != nil {
				t.Fatal(err)
			}
			if mode == "graphFixed" {
				var reason string
				if err := s.QueryRow("SELECT reason FROM m69_facts WHERE root='a' AND turn='t' AND family='tx.effect'").Scan(&reason); err != nil || reason != "graph:tx.effect:1" {
					t.Fatal(reason, err)
				}
			}
			want := "fixed"
			if mode == "unfixed" || mode == "unrelated" {
				want = "unchanged"
			}
			if state != want {
				t.Fatal(state)
			}
		})
	}
}
