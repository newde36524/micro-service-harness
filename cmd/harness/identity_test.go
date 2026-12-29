package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/newde36524/micro-service-harness/internal/memory"
	"github.com/newde36524/micro-service-harness/internal/project"
)

// TestInheritedRecall exercises project initialization, stable keys, and project-only usage history.
func TestInheritedRecall(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	db, err := memory.Open(filepath.Join(home, ".micro-service-harness"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	initProject := func(path string) string {
		t.Helper()
		if err := os.MkdirAll(filepath.Join(path, ".git"), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(path, ".harness.yaml"), []byte("template: {id: demo, version: 1}"), 0600); err != nil {
			t.Fatal(err)
		}
		t.Chdir(path)
		if err := run([]string{"init", "--apply"}); err != nil {
			t.Fatal(err)
		}
		canonical, err := filepath.EvalSymlinks(path)
		if err != nil {
			t.Fatal(err)
		}
		p, err := project.Resolve(db.DB, canonical, false)
		if err != nil {
			t.Fatal(err)
		}
		return p.Key
	}
	parent := initProject(filepath.Join(home, "original"))
	record := func(k, text string) string {
		t.Helper()
		msg, err := db.Record(context.Background(), memory.Event{Root: k, Kind: "UserPromptSubmit", Session: "s", Turn: "t", Prompt: text})
		if err != nil {
			t.Fatal(err)
		}
		return msg
	}
	record(parent, "以后修改 RPC 必须检查所有调用方")
	var id string
	if err = db.QueryRow("SELECT id FROM rules WHERE root=?", parent).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if err = run([]string{"memory", "scope", "template", id}); err != nil {
		t.Fatal(err)
	}
	child := initProject(filepath.Join(home, "child"))
	if child == parent || !strings.Contains(record(child, "修改 RPC 接口"), id) {
		t.Fatal("wrong project or missing inherited rule")
	}
	if err = run([]string{"memory", "disable", id}); err == nil {
		t.Fatal("child disabled parent rule")
	}
	var count int
	if err = db.QueryRow("SELECT count(*) FROM applications WHERE root=? AND rule=?", child, id).Scan(&count); err != nil || count != 1 {
		t.Fatal(count, err)
	}
}
