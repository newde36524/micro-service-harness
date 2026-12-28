package induction

import (
	"os"
	"path/filepath"
	"testing"
)

func TestReverseEvidence(t *testing.T) {
	dir := t.TempDir()
	put := func(name, src string) {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(src), 0600); err != nil {
			t.Fatal(err)
		}
	}
	read := func() map[string]ReverseFact {
		fs := ObserveReverse(dir, `{"command":"write middle/call.go"}`)
		if len(fs) != 1 {
			t.Fatal(fs)
		}
		return fs[0].Reverse
	}
	put("go.mod", "module example.test/repo")
	put("one/run.go", `package handler;import "example.test/repo/middle"`)
	put("two/run.go", `package controller;import "example.test/repo/other"`)
	put("other/run.go", `package other;import "example.test/repo/middle"`)
	put("domain/run.go", `package domain;import "example.test/repo/middle"`)
	put("store/db.go", `package store;import "database/sql"`)
	put("infra/db.go", `package infra;import "example.test/repo/store"`)
	put("middle/call.go", "package middle")
	clean := read()["handler.sql"]
	if clean.Depth != 0 || clean.Entries != 2 || clean.Incomplete || clean.Residual {
		t.Fatal(clean)
	}
	put("middle/call.go", `package middle;import "example.test/repo/infra"`)
	graph := read()
	if graph["handler.sql"].Depth != 4 || graph["core.sql"].Depth != 4 || graph["core.infra"].Depth != 2 || graph["handler.sql"].Witness != clean.Witness {
		t.Fatal(graph)
	}
	put("middle/call.go", "package middle")
	put("one/run.go", `package handler;import "example.test/repo/middle";var Changed int`)
	if read()["handler.sql"].Witness == clean.Witness {
		t.Fatal("caller edit was not detected")
	}
	put("middle/extra.go", `package middle;import "database/sql"`)
	if f := read()["handler.sql"]; f.Depth != 0 || !f.Residual {
		t.Fatal(f)
	}
	put("middle/extra.go", `package middle;import "example.test/repo/missing"`)
	if !read()["handler.sql"].Incomplete {
		t.Fatal("missing package")
	}
	put("middle/extra.go", "package middle")
	put("two/go.mod", "module different")
	if f := read()["handler.sql"]; f.Entries != 1 || f.Witness == clean.Witness {
		t.Fatal(f)
	}
	put("one/run.go", "package handler")
	if _, ok := read()["handler.sql"]; ok {
		t.Fatal("unreachable package counted")
	}
}
