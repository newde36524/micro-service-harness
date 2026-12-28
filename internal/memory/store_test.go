package memory

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
)

const correction = "纠正：以后本项目修改 RPC 接口必须验证所有调用方。"
const task = "给 RPC 接口增加字段。仅回复收到的 harness 规则 ID 和建议，未收到回复 NONE。请勿调用工具。"

func TestClassification(t *testing.T) {
	for _, p := range []string{"为什么这样设计？", "这次先不用检查客户端", "记住：积分改为每天发两次", "以后本项目改 RPC 不要验证调用方", "例如：以后修改RPC必须检查调用方", "以后所有项目改 RPC 必须测试调用方", "请记住以后改接口必须检查调用方吗？", "以后改 RPC 检查客户端。还要部署。", "以后修改RPC接口验证调用方并修改生成文件后重新生成"} {
		if k, _ := Match(p); k != "" {
			t.Errorf("unsafe promotion %q: %s", p, k)
		}
	}
	for _, p := range []string{correction, "\x60" + correction + "\x60\n", "记住：以后不要直接修改生成文件，先修改源定义再生成。", "以后修改 RPC 必须检查调用方"} {
		if k, h := Match(p); k == "" || len(h) != 0 {
			t.Errorf("missed %q", p)
		}
	}
	for _, p := range []string{"修改文档里的接口说明", "如何修改 RPC？", "增加积分", "本次修改RPC不用检查调用方"} {
		if _, h := Match(p); len(h) != 0 {
			t.Errorf("wrong recall %q", p)
		}
	}
}

func newStore(t *testing.T) (*Store, string) {
	t.Helper()
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if _, err = db.Exec("INSERT INTO projects VALUES ('a',1),('b',1)"); err != nil {
		t.Fatal(err)
	}
	return db, dir
}

func TestLifecycle(t *testing.T) {
	db, dir := newStore(t)
	send := func(root, s, p string) string {
		t.Helper()
		out, err := db.Record(t.Context(), Event{Root: root, Session: s, Turn: "1", Kind: "UserPromptSubmit", Prompt: p})
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	if send("a", "1", task) != "" || send("a", "2", correction) != "" || send("a", "2", correction) != "" {
		t.Fatal("unexpected output")
	}
	other, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	db = other
	if send("b", "3", task) != "" || send("c", "3", task) != "" || send("a", "4", "调整积分") != "" {
		t.Fatal("scope")
	}
	if !strings.Contains(send("a", "5", task), "contract.verify_consumers") || send("a", "5", task) != "" {
		t.Fatal("first turn or replay")
	}
	if _, err = db.Exec("UPDATE rules SET active=0"); err != nil {
		t.Fatal(err)
	}
	send("a", "6", correction)
	if send("a", "7", task) != "" {
		t.Fatal("disabled memory resurrected")
	}
	var count int
	if err = db.QueryRow("SELECT count(*) FROM applications").Scan(&count); err != nil || count != 1 {
		t.Fatal(count, err)
	}
}

func TestConcurrentHooks(t *testing.T) {
	db, dir := newStore(t)
	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Go(func() {
			s, err := Open(dir)
			if err != nil {
				t.Error(err)
				return
			}
			defer s.Close()
			for _, k := range []string{"UserPromptSubmit", "Stop", "Stop"} {
				_, err = s.Record(context.Background(), Event{Root: "a", Session: fmt.Sprint(i), Turn: "turn", Kind: k, Prompt: correction})
				if err != nil {
					t.Error(err)
				}
			}
		})
	}
	wg.Wait()
	var n int
	if err := db.QueryRow("SELECT count(*) FROM events").Scan(&n); err != nil || n != 12 {
		t.Fatal(n, err)
	}
}

func TestRollback(t *testing.T) {
	db, _ := newStore(t)
	if _, err := db.Exec("DROP TABLE feedback"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Record(t.Context(), Event{Root: "a", Session: "s", Turn: "t", Kind: "UserPromptSubmit", Prompt: correction}); err == nil {
		t.Fatal("expected rollback")
	}
	var n int
	if err := db.QueryRow("SELECT count(*) FROM rules").Scan(&n); err != nil || n != 0 {
		t.Fatal(n, err)
	}
}

// TestTemporaryScope checks that temporary requests never become lasting preferences.
func TestTemporaryScope(t *testing.T) {
	for _, prompt := range []string{"以后本次修改RPC要验证调用方", "本次又直接改生成文件，应该先改源定义再生成", "这次又只测服务端，漏了调用方，需要补测试"} {
		if k, _ := Match(prompt); k != "" || (Local{}).Classify(prompt).Key != "" {
			t.Fatal(prompt)
		}
	}
}
