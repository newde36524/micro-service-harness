package hooks

import (
	"github.com/newde36524/micro-service-harness/internal/memory"
	"testing"
)

func TestAuxiliaryBoundary(t *testing.T) {
	home := t.TempDir()
	db, err := memory.Open(home)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	e := memory.Event{Root: "a", Session: "s", Turn: "t", Kind: "UserPromptSubmit", Prompt: "You are a helpful assistant. You will be presented with a user prompt, and your task is to generate a short title. Create config.json"}
	if !FilterAuxiliary(db.DB, home, e) {
		t.Fatal("helper")
	}
	e.Kind = "Stop"
	if !FilterAuxiliary(db.DB, home, e) {
		t.Fatal("orphan stop")
	}
	e.Session = "other"
	if FilterAuxiliary(db.DB, home, e) {
		t.Fatal("other session")
	}
	e.Session = "s"
	e.Turn = "new"
	e.Kind = "UserPromptSubmit"
	e.Prompt = "创建 JSON 配置文件"
	if FilterAuxiliary(db.DB, home, e) {
		t.Fatal("real prompt")
	}
}
