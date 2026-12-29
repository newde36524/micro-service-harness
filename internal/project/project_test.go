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
	base, err := Physical(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(base, "old")
	if err = os.MkdirAll(path, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("INSERT INTO projects VALUES(?,1)", path); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("INSERT INTO events(root,kind) VALUES(?,'legacy')", path); err != nil {
		t.Fatal(err)
	}
	orig, err := Register(db.DB, path)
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
		if _, e := Lookup(db.DB, next); e == nil {
			t.Fatal("moved path implicitly active")
		}
		if err = Move(db.DB, path, next); err != nil {
			t.Fatal(err)
		}
		path = next
		p, err := Lookup(db.DB, path)
		if err != nil || p.Key != orig.Key {
			t.Fatal(p, err)
		}
	}
	copy := filepath.Join(base, "old")
	if err = os.CopyFS(copy, os.DirFS(path)); err != nil {
		t.Fatal(err)
	}
	if _, err = Lookup(db.DB, copy); err == nil {
		t.Fatal("copy silently accessed original")
	}
	child, err := Register(db.DB, copy)
	if err != nil || child.Key == orig.Key {
		t.Fatal(child, err)
	}

	sub := filepath.Join(copy, "apps", "client")
	if err = os.MkdirAll(sub, 0700); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(base, "alias")
	if err = os.Symlink(sub, alias); err != nil {
		t.Fatal(err)
	}
	if id, err := Lookup(db.DB, alias); err != nil || id.Key != child.Key {
		t.Fatal(id, err)
	}
	if err = os.WriteFile(filepath.Join(sub, "go.mod"), []byte("module nested"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Lookup(db.DB, sub); err == nil {
		t.Fatal("nested module inherited parent")
	}
	inner, err := Register(db.DB, sub)
	if err != nil || inner.Key == child.Key {
		t.Fatal(inner, err)
	}
	for _, action := range []string{"disable", "enable", "unregister"} {
		if err = Set(db.DB, inner.Path, action); err != nil {
			t.Fatal(err)
		}
		_, e := Lookup(db.DB, sub)
		if (e == nil) != (action == "enable") {
			t.Fatal(action, e)
		}
		if action == "disable" {
			if _, e = Register(db.DB, sub); e == nil {
				t.Fatal("resumed disabled project")
			}
		}
	}
	re, err := Register(db.DB, sub)
	if err != nil || re.Key != inner.Key {
		t.Fatal(re, err)
	}
}

func TestLegacyPath(t *testing.T) {
	db, err := memory.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	dir, err := Physical(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("INSERT INTO identities VALUES('project:old',?,?)", dir, Family); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("INSERT INTO projects VALUES('project:old',1)"); err != nil {
		t.Fatal(err)
	}
	if _, err = Lookup(db.DB, dir); err == nil {
		t.Fatal("legacy auto-activation")
	}
	id, err := Register(db.DB, dir)
	if err != nil || id.Key != "project:old" {
		t.Fatal(id, err)
	}
}
