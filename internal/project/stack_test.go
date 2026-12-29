package project

import (
	"github.com/newde36524/micro-service-harness/internal/memory"
	"os"
	"path/filepath"
	"testing"
)

func TestStackRefresh(t *testing.T) {
	d := t.TempDir()
	state := t.TempDir()
	db, err := memory.Open(state)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	write := func(name, body string) {
		path := filepath.Join(d, name)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("go.mod", "module renamed\nrequire (\ngithub.com/zeromicro/go-zero v1.0.0\ngithub.com/hibiken/asynq v0.1.0\ngoogle.golang.org/grpc v1.0.0\n)\n")
	p, err := Register(db.DB, d)
	if err != nil || p.Template != "" {
		t.Fatal(p, err)
	}
	for _, app := range []string{"admin", "client", "job", "sys"} {
		write("apps/"+app+"/"+app+".go", "package main")
	}
	write("apps/sys/proto/sys.proto", "syntax = \"proto3\";")
	id, err := Lookup(db.DB, d)
	if err != nil || id.Template != Family || id.Key != p.Key {
		t.Fatal(id, err)
	}
	write("go.mod", "module other\n")
	if _, err = db.Exec("DROP TABLE m13_stack"); err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	// Reopen the same v5 schema without M13 tables.
	db, err = memory.Open(state)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	id, err = Lookup(db.DB, d)
	if err != nil || id.Template != "" || id.Key != p.Key {
		t.Fatal(id, err)
	}
	write("web/package.json", `{"dependencies":{"express":"5"}}`)
	if _, err = Lookup(db.DB, filepath.Join(d, "web")); err == nil {
		t.Fatal("nested project inherited")
	}
	for _, test := range []struct{ file, data, lang, fw string }{
		{"web/package.json", `{"dependencies":{"express":"5"}}`, "javascript", "express"},
		{"web/tsconfig.json", "{}", "typescript", "express"},
		{"web/go.mod", "module test", "", ""},
		{"py/requirements.txt", "Flask>=2", "python", "flask"},
		{"rs/Cargo.toml", "[package]", "rust", ""},
		{"java/pom.xml", "<project/>", "java", ""},
		{"bad/package.json", "oops", "", ""},
	} {
		write(test.file, test.data)
		path := filepath.Dir(filepath.Join(d, test.file))
		stack, err := Detect(path)
		if err != nil || stack.Language != test.lang || stack.Framework != test.fw || stack.Template != "" {
			t.Fatal(test, stack, err)
		}
	}
}
