package memory

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestDiscoverStatic(t *testing.T) {
	dir := t.TempDir()
	write := func(name, text string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("debit.go", "package app; func Charge(){}")
	write("debit_test.go", `package app
 import "testing"
 func TestDebit(t *testing.T){ Charge();t.Run("ConcurrentDuplicate",func(t *testing.T){t.Fail()}) }
 func TestSkip(t *testing.T){t.Skip();Charge();t.Fail()}
 func TestNoAssertion(t *testing.T){Charge()}
 func TestShadow(t *testing.T){Charge:=func(){};Charge();t.Fail()}
 func TestNameOnly(t *testing.T){t.Fail()}
 func TestBad(t *testing.B){Charge();t.Fail()}`)
	links, partial, err := discoverLinks(dir)
	if err != nil || partial || len(links) != 1 {
		t.Fatal(links, partial, err)
	}
	subject := "并发重复提交"
	if x := rankLinks(links, subject, "", ""); len(x) != 0 {
		t.Fatal(x)
	}
	x := rankLinks(links, subject, "", "扣款请求必须保证并发重复提交只扣款一次")
	if !uniqueTest(x) || x[0].Call != "Charge" {
		t.Fatal(x)
	}
	if uniqueTest(append(x, x[0])) {
		t.Fatal("tie accepted")
	}
	x = rankLinks(links, subject, "", "扣款请求必须并发幂等，失败回滚")
	if uniqueTest(x) || !slices.Contains(x[0].Missing, "回滚") {
		t.Fatal(x)
	}
	write("bad.go", "invalid")
	if _, partial, _ = discoverLinks(dir); !partial {
		t.Fatal("parse errors silently ignored")
	}
}
func TestAutoOffPreservesManual(t *testing.T) {
	s, dir := newStore(t)
	if err := s.AutoTests("a", dir, "on"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Exec(`INSERT INTO m85_reviews(root,rule,mode) VALUES('a','x','repair'),('a','y','observe');
 INSERT INTO m86_runs(root,rule,review) VALUES('a','x',1)`); err != nil {
		t.Fatal(err)
	}
	if err := s.AutoTests("a", dir, "off"); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := s.QueryRow("SELECT count(*) FROM m85_reviews WHERE mode='disabled' AND rule='x'").Scan(&n); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	if err := s.QueryRow("SELECT count(*) FROM m85_reviews WHERE rule='y'").Scan(&n); err != nil || n != 1 {
		t.Fatal(n, err)
	}
}
