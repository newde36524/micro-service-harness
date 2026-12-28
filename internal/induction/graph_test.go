package induction

import (
	"os"
	"path/filepath"
	"testing"
)

func graphFixture(t *testing.T) (func(string, string), func(string) Facts) {
	t.Helper()
	base := t.TempDir()
	put := func(name, body string) {
		file := filepath.Join(base, name)
		if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	put("go.mod", "module example.test/app\n")
	return put, func(name string) Facts {
		f, ok := inspectPath(base, name)
		if !ok || f.Code == "" {
			t.Fatalf("unreadable %s", name)
		}
		return f
	}
}

func TestGraphCallbackChains(t *testing.T) {
	put, get := graphFixture(t)
	const head = "package demo;func Run(commit func()error,notify func())error"
	const forwarding = "package demo;func deliver(f func()){send(f)};func send(f func()){f()};func save(f func()error)error{return f()}"
	put("helpers.go", forwarding)
	put("run.go", head+"{deliver(notify);return save(commit)}")
	early := get("run.go")
	if early.Wrapped != "early" || early.WrapDepth != 2 || early.Order != "unknown" || early.Target == "" {
		t.Fatal(early)
	}
	put("run.go", head+"{if err:=save(commit);err!=nil{return err};deliver(notify);return nil}")
	fixed := get("run.go")
	if fixed.Wrapped != "guarded" || fixed.Target != early.Target {
		t.Fatal(fixed)
	}
	for _, wrong := range []string{
		"package demo;func deliver(f func()){deliver(f)}",
		"package demo;func deliver(f func()){if true{f()}}",
		"package demo;func deliver(f func()){go f()}",
		"package demo;func deliver(f func()){f();f()}",
		"//go:build linux\n" + forwarding,
	} {
		put("helpers.go", wrong)
		put("run.go", head+"{deliver(notify);return commit()}")
		if f := get("run.go"); f.Wrapped != "" {
			t.Fatal(wrong, f)
		}
	}
}

func TestGraphImports(t *testing.T) {
	put, get := graphFixture(t)
	put("domain/main.go", `package domain;import "example.test/app/port"`)
	put("port/lib.go", `package port;import "example.test/app/infra/store"`)
	put("infra/store/s.go", `package store;import db "database/sql"`)
	f := get("domain/main.go")
	if f.InfraDepth != 2 || f.SQLDepth != 3 || !f.GraphComplete || f.Boundary != "core-clean" {
		t.Fatal(f)
	}
	put("port/lib.go", "package port")
	put("port/demo_test.go", `package port;import "database/sql"`)
	f = get("domain/main.go")
	if f.InfraDepth != 0 || f.SQLDepth != 0 || !f.GraphComplete {
		t.Fatal(f)
	}
	for _, dependency := range []string{"example.test/app/missing", "example.test/app/domain", "example.test/app/../outside", "third.party/external"} {
		put("port/lib.go", "package port;import \""+dependency+"\"")
		if f = get("domain/main.go"); f.GraphComplete {
			t.Fatal(dependency, f)
		}
	}
	put("port/lib.go", "package port")
	put("port/go.mod", "module nested")
	if get("domain/main.go").GraphComplete {
		t.Fatal("crossed nested module")
	}
}
