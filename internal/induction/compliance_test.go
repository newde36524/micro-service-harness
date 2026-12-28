package induction

import (
	"go/parser"
	"go/token"
	"testing"
)

func TestEffectOrder(t *testing.T) {
	for body, want := range map[string]string{
		"if err:=commit();err!=nil{return err};notify();return nil": "guarded",
		"e:=commit();if e!=nil{return e};notify();return nil":       "guarded",
		"notify();return commit()":                                  "early",
		"if e:=commit();e!=nil{return nil};notify();return nil":     "unknown",
		"defer notify();return commit()":                            "unknown",
		"commit();notify();return nil":                              "unknown",
	} {
		f, err := parser.ParseFile(token.NewFileSet(), "", "package demo;func F(commit func() error,notify func())error{"+body+"}", 0)
		if err != nil {
			t.Fatal(err)
		}
		if got := effectOrder(f); got != want {
			t.Errorf("%s: %s", body, got)
		}
	}
}
func TestDirectImport(t *testing.T) {
	for src, want := range map[string]string{
		"package handler;import db \"database/sql\"": "handler-sql",
		"package domain;import _ \"database/sql\"":   "core-sql",
		"package core; // database/sql":              "core-clean",
		"package model;import \"database/sql\"":      "",
	} {
		f, err := parser.ParseFile(token.NewFileSet(), "", src, 0)
		if err != nil {
			t.Fatal(err)
		}
		if got := sqlBoundary(f); got != want {
			t.Errorf("%s: %s", src, got)
		}
	}
}

func TestEffectScope(t *testing.T) {
	parse := func(src string) string {
		f, err := parser.ParseFile(token.NewFileSet(), "", "package p;"+src, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		return effectDigest(f)
	}
	const fn = "func run(){tx.Commit();bus.Publish(msg)}"
	if parse(fn) == "" || parse(fn) != parse(fn+";func other(){println(1)}") {
		t.Fatal("unrelated edit affected opportunity")
	}
	for _, s := range []string{"func run(){tx.Commit()}", "func run(){tx.Commit();f:=func(){notify()}}", "func one(){commit()};func two(){notify()}", fn + ";func second(){commit();notify()}"} {
		if parse(s) != "" {
			t.Fatal(s)
		}
	}
}
