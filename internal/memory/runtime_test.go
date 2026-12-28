package memory

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRuntimeEvidence(t *testing.T) {
	valid := `{"Action":"run","Test":"TestDebit"}
{"Action":"pass","Test":"TestDebit"}
{"Action":"pass"}`
	if testEvidence([]byte(valid), "TestDebit", true).State != "pass" {
		t.Fatal("complete test rejected")
	}
	for _, input := range []string{
		`{"Action":"pass"}`,
		`{"Action":"run","Test":"TestDebit"}
{"Action":"skip","Test":"TestDebit"}
{"Action":"pass"}`,
		`{"Action":"pass","Test":"TestDebit"}
{"Action":"pass"}`,
		valid + "\nnot-json",
	} {
		if testEvidence([]byte(input), "TestDebit", true).State != "unknown" {
			t.Error(input)
		}
	}
	if testEvidence([]byte(valid), "TestDebit", false).State != "unknown" {
		t.Fatal("exit mismatch")
	}
}
func TestRuntimePackageBoundary(t *testing.T) {
	dir := t.TempDir()
	put := func(file, data string) {
		p := filepath.Join(dir, file)
		if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	put("go.mod", "module example.org/app\ngo 1.23\n")
	put("lib/helpers.go", "package lib;const Value=1")
	file := "services/pay/pay.go"
	put(file, `package pay;import "example.org/app/lib";func Amount()int{return lib.Value}`)
	put("services/pay/pay_test.go", `package pay;import "testing";func TestAmount(t *testing.T){if Amount()!=1{t.Fail()}}`)
	a, err := readBundle(dir, file)
	if err != nil || len(a.files) != 4 {
		t.Fatal(err)
	}
	put(file, `package pay;import "example.org/app/lib";func Amount()int{return lib.Value+1}`)
	b, err := readBundle(dir, file)
	if err != nil || a.suite != b.suite || a.code == b.code {
		t.Fatal("body-only change")
	}
	put("lib/helpers.go", "package lib;const Value=2")
	c, err := readBundle(dir, file)
	if err != nil || a.suite == c.suite {
		t.Fatal("dependency drift")
	}
	put(file, `package pay;import "example.org/app/lib";func Amount(x int)int{return lib.Value+x}`)
	d, err := readBundle(dir, file)
	if err != nil || c.suite == d.suite {
		t.Fatal("signature drift")
	}
	for _, bad := range []string{"../pay.go", "services/pay/pay_test.go", "/tmp/pay.go"} {
		if _, err := readBundle(dir, bad); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
	if err := os.Symlink(filepath.Join(dir, "lib"), filepath.Join(dir, "alias")); err != nil {
		t.Fatal(err)
	}
	if _, err := readBundle(dir, "alias/helpers.go"); err == nil {
		t.Fatal("followed symlink")
	}
}

func TestRuntimeUpgradeExistingStore(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("INSERT INTO projects VALUES('legacy',1);DROP TABLE m85_reviews;DROP TABLE m85_results;DROP TABLE m85_runs"); err != nil {
		t.Fatal(err)
	}
	db.Close()
	db, err = Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var n int
	if err = db.QueryRow("SELECT count(*) FROM projects WHERE root='legacy'").Scan(&n); err != nil || n != 1 {
		t.Fatal(err, n)
	}
	if err = db.Runtime("legacy", dir, nil); err != nil {
		t.Fatal(err)
	}
	if err = db.Runtime("legacy", dir, []string{"audit"}); err != nil {
		t.Fatal(err)
	}
	if err = db.QueryRow("SELECT count(*) FROM m85_runs").Scan(&n); err != nil || n != 0 {
		t.Fatal(err, n)
	}
}
