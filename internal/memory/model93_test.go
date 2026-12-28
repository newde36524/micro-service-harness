package memory

import (
	"bytes"
	"go/parser"
	"go/token"
	"os"
	"strings"
	"testing"
)

func TestDiscovery93(t *testing.T) {
	read := func(file string) []byte {
		src, err := os.ReadFile("../../testdata/m93/" + file)
		if err != nil {
			t.Fatal(err)
		}
		return src
	}
	dir := "apps/job/internal/logic/demo/"
	model := dir + "ledger/model.go"
	b := testBundle{target: dir + "dispatch.go", files: map[string][]byte{"go.mod": []byte("module micro-service-template\n"), model: read("ledger/model.go"), dir + "dispatch.go": read("dispatch.go")}}
	p := discover92(b)
	if !p.ready() || p.broken || p.model.inbox != "shop_inbox" || p.table != "shop_orders" || p.box != "shop_outbox" {
		t.Fatalf("%+v", p)
	}
	src := p.render("TestArchive")
	if _, err := parser.ParseFile(token.NewFileSet(), "generated_test.go", src, 0); err != nil || bytes.Contains(src, []byte("@")) {
		t.Fatal(err)
	}
	original := string(b.files[model])
	for _, tc := range [][2]string{{"sq.Insert(orders)", "sq.Insert(runtimeName())"}, {"INSERT INTO %s", "INSERT INTO %d"}, {"\"id\", \"amount\", \"applied\"", "\"id\", \"amount\", \"unexpected\""}} {
		b.files[model] = []byte(strings.Replace(original, tc[0], tc[1], 1))
		if discover92(b).ready() {
			t.Fatalf("unsupported %s", tc[1])
		}
	}
	b.files[model] = []byte(strings.Replace(original, "const prefix = \"shop_\"", "", 1))
	b.files[dir+"ledger/constants.go"] = []byte("package ledger\nconst prefix=\"custom_\"")
	b.files[b.target] = bytes.Replace(b.files[b.target], []byte("ledger.Claim"), []byte("ledger.Skip"), 1)
	p = discover92(b)
	if !p.ready() || !p.broken || p.table != "custom_orders" || p.model.consume {
		t.Fatalf("cross-file %+v", p)
	}
}

func TestModelMetadata93(t *testing.T) {
	b := testBundle{target: "model/model.go", files: map[string][]byte{
		"go.mod":               []byte("module renamed\n"),
		"model/model.go":       []byte("package model"),
		"model/generated.go":   []byte("package model\nimport \"gorm.io/gorm\"\ntype Item struct{ID string `gorm:\"column:item_id;primaryKey\"`};func q(db *gorm.DB){db.Table(\"inventory\")}"),
		"model/ignore_test.go": []byte("package model\ntype Ignore struct{X int `db:\"hidden\"`}"),
	}}
	p := discover92(b)
	if p.ready() || strings.Join(p.model.orm, ",") != "inventory" || strings.Join(p.model.models, ",") != "item_id" {
		t.Fatalf("%+v", p)
	}
}
