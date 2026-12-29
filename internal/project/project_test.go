package project

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/newde36524/micro-service-harness/internal/memory"
)

func TestIdentity(t *testing.T) {
	db, err := memory.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	base := t.TempDir()
	path := filepath.Join(base, "old")
	if err = os.MkdirAll(filepath.Join(path, ".git"), 0700); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("INSERT INTO projects VALUES(?,1)", path); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("INSERT INTO events(root,kind) VALUES(?,'legacy')", path); err != nil {
		t.Fatal(err)
	}
	orig, err := Resolve(db.DB, path, true)
	if err != nil {
		t.Fatal(err)
	}
	var root string
	if err = db.QueryRow("SELECT root FROM events").Scan(&root); err != nil || root != orig.Key {
		t.Fatal(root, err)
	}
	for _, dir := range []string{"renamed", "elsewhere/moved"} {
		next := filepath.Join(base, dir)
		if err = os.MkdirAll(filepath.Dir(next), 0700); err != nil {
			t.Fatal(err)
		}
		if err = os.Rename(path, next); err != nil {
			t.Fatal(err)
		}
		path = next
		p, err := Resolve(db.DB, path, false)
		if err != nil || p.Key != orig.Key {
			t.Fatal(p, err)
		}
	}
	copy := filepath.Join(base, "old")
	if err = os.CopyFS(copy, os.DirFS(path)); err != nil {
		t.Fatal(err)
	}
	if _, err = Resolve(db.DB, copy, false); err == nil {
		t.Fatal("copy silently accessed original")
	}
	child, err := Resolve(db.DB, copy, true)
	if err != nil || child.Key == orig.Key {
		t.Fatal(child, err)
	}
	if err = os.WriteFile(filepath.Join(copy, ".harness.yaml"), []byte("template:\n  id: demo\n  version: 1\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = Resolve(db.DB, copy, false); err == nil {
		t.Fatal("binding switched without init")
	}
	p, err := Resolve(db.DB, copy, true)
	if err != nil || p.Key != child.Key || p.Template != "demo@1" {
		t.Fatal(p, err)
	}
}

func TestInvalidTemplate(t *testing.T) {
	dir := t.TempDir()
	for _, s := range []string{"template: {id: ../../x, version: 1}", "template: {id: demo, version: 0}", "template: {id: demo, version: 1, unexpected: x}", "template: {id: demo, version: 1}\n---\n{}"} {
		if err := os.WriteFile(filepath.Join(dir, ".harness.yaml"), []byte(s), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := Template(dir); err == nil {
			t.Fatal(s)
		}
	}
}
