package main

import (
	"github.com/newde36524/micro-service-harness/internal/memory"
	"os"
	"path/filepath"
	"testing"
)

// TestProjectCommands exercises real filesystem state with an isolated home without Git.
func TestProjectCommands(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	root := t.TempDir()
	t.Chdir(root)
	if err := os.WriteFile("go.mod", []byte("module test"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"init"}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(".codex"); !os.IsNotExist(err) {
		t.Fatal("preview wrote files")
	}
	if err := run([]string{"init", "--apply"}); err != nil {
		t.Fatal(err)
	}
	db, err := memory.Open(filepath.Join(home, ".micro-service-harness"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var p string
	if err = db.QueryRow("SELECT root FROM projects").Scan(&p); err != nil {
		t.Fatal(err)
	}
	_, err = db.Record(t.Context(), memory.Event{Root: p, Session: "s", Turn: "t", Kind: "UserPromptSubmit", Prompt: "以后修改 RPC 接口要检查所有调用方"})
	if err != nil {
		t.Fatal(err)
	}
	var id string
	if err = db.QueryRow("SELECT id FROM rules").Scan(&id); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"memory", "list"}, {"memory", "explain", id}, {"memory", "disable", id}, {"uninstall"}} {
		if err = run(args); err != nil {
			t.Fatal(args, err)
		}
	}
	var n int
	if err = db.QueryRow("SELECT (SELECT sum(active) FROM rules)+(SELECT sum(enabled) FROM projects)").Scan(&n); err != nil || n != 0 {
		t.Fatal(n, err)
	}
}
