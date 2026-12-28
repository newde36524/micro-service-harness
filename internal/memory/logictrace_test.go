package memory

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLogicTraceShortCircuit(t *testing.T) {
	dir := t.TempDir()
	put := func(n, s string) {
		if err := os.WriteFile(filepath.Join(dir, n), []byte(s), 0600); err != nil {
			t.Fatal(err)
		}
	}
	put("go.mod", "module test.org/p\ngo 1.23\n")
	src := `package p
 var calls int
 func side()bool{calls++;return false}
 func allow(a,b bool)bool{return a && (!b || side())}`
	put("a.go", src)
	put("a_test.go", `package p;import "testing"
 func TestBypass(t *testing.T){calls=0;if !allow(true,false)||allow(false,true)||calls!=0{t.Fatal()}}
 func TestCall(t *testing.T){calls=0;if allow(true,true)||calls!=1{t.Fatal()}}`)
	b, err := readBundle(dir, "a.go")
	if err != nil {
		t.Fatal(err)
	}
	pp := logicPoints([]byte(src))
	if len(pp) != 6 {
		t.Fatal(pp)
	}
	var scopes []pathScope
	for _, p := range pp {
		scopes = append(scopes, pathScope{file: "a.go", relative: "a.go", point: p})
	}
	for _, tc := range []struct {
		name string
		want string
	}{{"TestBypass", "110100"}, {"TestCall", "101001"}} {
		r := measurePaths(b, scopes, tc.name, 25*time.Second)
		if !r.pass || !r.ran {
			t.Fatal(r)
		}
		var got string
		for _, sc := range scopes {
			if r.values[sc.token()] {
				got += "1"
			} else {
				got += "0"
			}
		}
		if got != tc.want {
			t.Errorf("%s %s", tc.name, got)
		}
	}
	if string(b.files["a.go"]) != src {
		t.Fatal("original mutated")
	}
}
func TestRPCWindow(t *testing.T) {
	for _, tc := range []struct {
		events string
		want   bool
	}{
		{"begin Fee.Get,a true,end Fee.Get", true},
		{"a true,begin Fee.Get,end Fee.Get", false},
		{"begin Fee.Get,end Fee.Get,a true", false},
		{"begin Fee.Get,begin Fee.Get,a true,end Fee.Get,end Fee.Get", false},
		{"begin Fee.Get,a true,end Other.Get", false},
		{"begin Fee.Get,a true", false},
	} {
		var data strings.Builder
		for _, ev := range strings.Split(tc.events, ",") {
			fmt.Fprintf(&data, "{\"Action\":\"output\",\"Output\":\"tag %s\"}\n", ev)
		}
		r := decodeTrace([]byte(data.String()), "tag")
		if r.remote["a:true"] != tc.want {
			t.Fatal(tc, r)
		}
	}
}
func TestNegativeReturn(t *testing.T) {
	pts, _ := branchPoints([]byte("package x;func Fee(n int)int{if n<0{return -1};return 0}"))
	if len(pts) != 1 || pts[0].replacement != "0" {
		t.Fatal(pts)
	}
}

func TestPathEvidenceRequiresRPC(t *testing.T) {
	sc := pathScope{relative: "rates/fee.go", point: pathPoint{offset: 7, want: true}, method: "Rates.Quote"}
	r := traceResult{values: map[string]bool{sc.token(): true}, rpc: sc.method}
	if state := checkPathTarget(testBundle{}, sc, r, "TestFee", time.Now()); state != "bypassed" {
		t.Fatal(state)
	}
	r.remote = r.values
	r.rpc = "Other.Call"
	if state := checkPathTarget(testBundle{}, sc, r, "TestFee", time.Now()); state != "bypassed" {
		t.Fatal(state)
	}
	r.values = nil
	if state := checkPathTarget(testBundle{}, sc, r, "TestFee", time.Now()); state != "missed" {
		t.Fatal(state)
	}
}
func TestLogicIdentity(t *testing.T) {
	a := logicPoints([]byte("package p;func f(a,b,c bool)bool{return a&&(b||c)}"))
	b := logicPoints([]byte("package p;func f(a,b,c bool)bool{return a && (b || c)}"))
	c := logicPoints([]byte("package p;func f(a,b,c bool)bool{return a && (b && c)}"))
	if len(a) != 6 || len(b) != 6 || len(c) != 6 {
		t.Fatal(a, b, c)
	}
	for i, p := range a {
		if p.key != b[i].key || p.key == c[i].key {
			t.Fatalf("bad key for %d", i)
		}
	}
	if a[0].key == a[1].key {
		t.Fatal("opposite outcomes collapsed")
	}
}
