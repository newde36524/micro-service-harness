package memory

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func TestCrossPackageProof(t *testing.T) {
	dir := t.TempDir()
	write := func(p, body string) {
		file := filepath.Join(dir, p)
		if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("go.mod", "module example.org/svc\ngo 1.23\n")
	write("stock/limit.go", `package stock
 type Policy struct{}
 func(Policy) Allow(quantity int) bool{return quantity>0}`)
	const prefix = `package verify_test
 import("testing"; inv "example.org/svc/stock")
 type checker interface{Allow(int) bool}
 func check(c checker) bool{return c.Allow(0)}
 func TestStockLimit(t *testing.T){ok:=check(inv.Policy{});`
	for _, tc := range []struct{ suffix, want string }{
		{`if ok != ok {t.Fatal("tautology")}}`, "survived"},
		{`if ok {panic("broken")}; if ok!=ok{ t.Fail() }}`, "unverified"},
		{`if ok!=false {t.Fatal("accepted zero")}}`, "pass"},
	} {
		write("verify/limit_test.go", prefix+tc.suffix)
		links, partial, err := discoverLinks(dir)
		if err != nil || partial || len(links) != 1 || !slices.Equal(links[0].chain, []string{"TestStockLimit", "check", "Allow"}) {
			t.Fatal(links, partial, err)
		}
		picks := rankLinks(links, "库存", "", "库存边界")
		if len(picks) != 1 {
			t.Fatal(links)
		}
		p := picks[0]
		b, err := readTestBundle(dir, p.File, p.TestFile)
		if err != nil {
			t.Fatal(err)
		}
		baseline := runBundle(b, p.Test, 30*time.Second)
		if baseline.State != "pass" {
			t.Fatal(baseline)
		}
		state, detail := probeTest(b, p, baseline)
		if state != tc.want {
			t.Fatal(state, detail)
		}
		if string(b.files[b.target]) != string(mustRead87(t, filepath.Join(dir, p.File))) {
			t.Fatal("changed original source")
		}
	}
}
func mustRead87(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestProbeRejectsAmbiguousReceiver(t *testing.T) {
	src := []byte("package p; type A int;type B int;func(A) Validate()bool{return false};func(B) Validate()bool{return true}")
	if len(probes(src, "Validate")) != 0 {
		t.Fatal("ambiguous method")
	}
}

func TestBundleOriginIsolation(t *testing.T) {
	s, dir := newStore(t)
	for p, data := range map[string]string{"go.mod": "module example.org/isolated\ngo 1.23\n", "limit.go": "package isolated;func Limit()bool{return true}"} {
		if err := os.WriteFile(filepath.Join(dir, p), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	_, err := s.Exec(`INSERT INTO m87_proofs(root,rule,suite,code,testfile) VALUES('a','r','same','version','another/limit_test.go');
 INSERT INTO m86_runs(root,rule,suite,code,name,file,state) VALUES('a','r','same','version','TestLimit','limit.go','enabled')`)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range [][2]string{{"b", "r"}, {"a", "other"}} {
		if _, err = s.reviewedBundle(tc[0], tc[1], dir, "limit.go", "same"); err != nil {
			t.Fatal("foreign test location", err)
		}
	}
	if _, err = s.reviewedBundle("a", "r", dir, "limit.go", "same"); err == nil {
		t.Fatal("missing test location ignored")
	}
}
