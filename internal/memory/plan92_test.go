package memory

import (
	"bytes"
	"go/parser"
	"go/token"
	"os"
	"strings"
	"testing"
)

func TestPlan92(t *testing.T) {
	load := func(file string) []byte {
		b, err := os.ReadFile("../../testdata/m92/" + file)
		if err != nil {
			t.Fatal(err)
		}
		return bytes.ReplaceAll(b, []byte("micro-service-template"), []byte("example.org/renamed"))
	}
	src := load("dispatch.go")
	ledger := load("ledger/ledger.go")
	dir := "apps/job/internal/logic/demo/"
	b := testBundle{target: dir + "relay.go", files: map[string][]byte{
		"go.mod": []byte("module example.org/renamed\n"), dir + "relay.go": src, dir + "ledger/ledger.go": ledger,
		dir + "unrelated_test.go": []byte("package demo\nconst q=`INSERT INTO other(id) VALUES (?)`"),
		"unrelated/q.go":          []byte("package unrelated\nconst q=`INSERT INTO other(id) VALUES (?)`"),
	}}
	p := discover92(b)
	if !p.ready() || p.broken || p.table != "orders" || p.box != "order_outbox" || strings.Join(p.deps, ",") != "asynq,mysql,redis,sqlx" {
		t.Fatalf("%+v", p)
	}
	test := p.render("TestReplay")
	if _, err := parser.ParseFile(token.NewFileSet(), "auto_test.go", test, 0); err != nil || bytes.Contains(test, []byte("@")) {
		t.Fatal(err)
	}
	b.files[b.target] = bytes.Replace(src, []byte(", asynq.TaskID(id)"), nil, 1)
	if !discover92(b).broken {
		t.Fatal("missing delivery identity")
	}
	b.files[b.target] = src
	b.files[dir+"ledger/ledger.go"] = append(ledger, []byte("\nconst ambiguous=`INSERT INTO unrelated(id) VALUES (?)`")...)
	if discover92(b).ready() {
		t.Fatal("ambiguous schema")
	}
	delete(b.files, dir+"ledger/ledger.go")
	if discover92(b).ready() {
		t.Fatal("missing dependency")
	}
}
