package memory

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBranchCoordinatesAndIdentity(t *testing.T) {
	src := "package p;func Fee(n int)int{if n>0{return 42}else{return 0}}"
	p, _ := branchPoints([]byte(src))
	q, _ := branchPoints([]byte(strings.Replace(src, "n>0", "n > 0", 1)))
	r, _ := branchPoints([]byte(strings.Replace(src, "n>0", "n>=0", 1)))
	if len(p) != 2 || p[0].key != q[0].key || p[0].key == r[0].key || p[0].key == p[1].key {
		t.Fatal(p, q, r)
	}
	profile := []byte("mode: set\nexample.org/app/p.go:1.35,1.46 1 1\nexample.org/app/p.go:1.50,1.61 1 0\n")
	if branchHits(profile, "p.go", p[0]) != 1 || branchHits(profile, "p.go", p[1]) != 0 || branchHits(profile, "x.go", p[1]) != -1 {
		t.Fatal(p)
	}
	pts, _ := branchPoints([]byte("package p;func F(n int)string{switch n{case 0:return \"zero\";default:return \"many\"}}"))
	if len(pts) != 2 {
		t.Fatal(pts)
	}
	for _, prompt := range []string{"只改业务代码", "不要新增测试", "仅修改 fee.go", "只读", "no new files", "do not run tests", "不运行测试"} {
		if wantsBranches(prompt) {
			t.Fatal(prompt)
		}
	}
}
func TestSupplementVerification(t *testing.T) {
	if testing.Short() {
		t.Skip("runs isolated Go tests")
	}
	s, dir := newStore(t)
	put := func(file, body string) {
		if err := os.WriteFile(filepath.Join(dir, file), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	put("go.mod", "module example.org/fee\ngo 1.23\n")
	src := "package fee;func Fee(n int)int{if n>=100{return 0};return 12}"
	put("fee.go", src)
	put("fee_test.go", `package fee;import "testing";func TestExisting(t *testing.T){if Fee(1)!=12{t.Fatal("fee")}}`)
	b, err := readBundle(dir, "fee.go")
	if err != nil {
		t.Fatal(err)
	}
	points, _ := branchPoints([]byte(src))
	j := branchJob{file: "fee.go", output: "added_test.go", code: b.code, suite: b.suite, key: points[0].key, line: 1}
	e := Event{Dir: dir, Root: "a"}
	for _, tc := range []struct{ body, state string }{
		{"if Fee(1)!=12{t.Fatal()}", "missed"},
		{"_ = Fee(100)", "survived"},
		{"if Fee(100)!=0{panic(1)}", "unverified"},
		{"if Fee(100)!=0{t.Fatal(1)}", "verified"},
		{"t.Skip()", "baseline_failed"},
	} {
		put(j.output, `package fee;import "testing";func `+j.name()+"(t *testing.T){"+tc.body+"}")
		if got := s.checkSupplement(e, j); got != tc.state {
			t.Errorf("%s: got %s want %s", tc.body, got, tc.state)
		}
	}
	put("fee_test.go", "package fee")
	if got := s.checkSupplement(e, j); got != "stale" {
		t.Fatal(got)
	}
}

func TestBranchPreserveOldBinding(t *testing.T) {
	s, dir := newStore(t)
	put := func(file, body string) {
		if err := os.WriteFile(filepath.Join(dir, file), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	put("go.mod", "module example.org/app\ngo 1.23\n")
	put("fee.go", "package fee;func Fee()int{return 12}")
	put("fee_test.go", "package fee")
	old, err := readBundle(dir, "fee.go")
	if err != nil {
		t.Fatal(err)
	}
	put("harnessbranchabc_test.go", "package fee")
	if _, err = s.Exec("INSERT INTO m88_gaps(root,session,turn,output,state) VALUES('a','s','t','harnessbranchabc_test.go','verified')"); err != nil {
		t.Fatal(err)
	}
	check := func(root string, want bool) {
		b, err := s.reviewedBundle(root, "r", dir, "fee.go", old.suite)
		if err != nil || (old.suite == b.suite) != want {
			t.Fatal(root, want, err)
		}
	}
	check("a", true)
	check("b", false)
	put("fee_test.go", "package fee // changed")
	check("a", false)
}
