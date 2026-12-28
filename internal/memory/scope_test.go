package memory

import (
	"strings"
	"testing"
)

func TestScopes(t *testing.T) {
	db, _ := newStore(t)
	for _, q := range []string{
		"INSERT INTO projects VALUES ('c',1),('d',1)",
		"INSERT INTO identities VALUES ('a','/a','one@1'),('b','/b','one@1'),('c','/c','one@2'),('d','/d','one@1')",
		"INSERT INTO rules VALUES('r_global','c','generated.edit_source',1,1),('r_template','a','generated.edit_source',1,1),('r_local','d','generated.edit_source',1,1),('r_other','b','contract.verify_consumers',1,1)",
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	scope := func(root, name, id string) {
		t.Helper()
		if err := db.Scope(root, name, []string{id}); err != nil {
			t.Fatal(err)
		}
	}
	scope("c", "global", "r_global")
	scope("a", "template", "r_template")
	n := 0
	recall := func(root, want string) {
		t.Helper()
		n++
		msg, err := db.Record(t.Context(), Event{Root: root, Session: "s", Turn: strings.Repeat("t", n), Kind: "UserPromptSubmit", Prompt: "修改生成文件"})
		if err != nil || strings.Count(msg, "[harness:") != 1 || !strings.Contains(msg, "[harness:"+want+" ") {
			t.Fatal(root, msg, err)
		}
	}
	recall("b", "r_template")
	recall("c", "r_global")
	recall("d", "r_local")
	if err := db.Mute("b", "r_template", true); err != nil {
		t.Fatal(err)
	}
	recall("b", "r_global")
	recall("a", "r_template")
	if err := db.Mute("b", "r_template", false); err != nil {
		t.Fatal(err)
	}
	recall("b", "r_template")
	if err := db.Scope("b", "template", []string{"r_other", "r_template"}); err == nil {
		t.Fatal("foreign edit")
	}
	var nRows int
	if err := db.QueryRow("SELECT count(*) FROM sharing WHERE rule='r_other'").Scan(&nRows); err != nil || nRows != 0 {
		t.Fatal("partial migration", err)
	}
	if err := db.Scope("d", "template", []string{"r_local"}); err == nil {
		t.Fatal("duplicate sharing allowed")
	}
	scope("a", "project", "r_template")
	recall("b", "r_global")
}
