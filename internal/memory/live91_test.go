package memory

import (
	"os"
	"strings"
	"testing"
)

func TestLivePackageScope(t *testing.T) {
	src, err := os.ReadFile("../../testdata/m91/dispatch_test.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"app/helper_test.go", "app/x.go", "other/helper_test.go", "app/sub/helper_test.go"} {
		if livePackage(testBundle{pkg: "app", files: map[string][]byte{f: src}}) != (f == "app/helper_test.go") {
			t.Fatal(f)
		}
	}
	t.Setenv("DOCKER_HOST", "tcp://example.invalid:2375")
	if _, cleanup, err := start91(); err == nil {
		cleanup()
		t.Fatal("accepted remote docker")
	}
}
func TestLiveEvidence(t *testing.T) {
	raw := []byte(`{"Action":"output","Test":"TestLive/child","Output":"helper_test.go:88: live evidence {Rows:1 Published:1 Calls:4 Retries:1 Trace:true Early:false Archived:true} secret"}`)
	if ev := evidence91(raw, "TestLive"); !strings.HasPrefix(ev, "live evidence {Rows:1") || strings.Contains(ev, "secret") {
		t.Fatal(ev)
	}
	if evidence91(raw, "TestOther") != "" || evidence91([]byte("invalid"), "TestLive") != "" {
		t.Fatal("unrelated output")
	}
}
func TestLiveProbes(t *testing.T) {
	src, err := os.ReadFile("../../testdata/m91/dispatch.go")
	if err != nil {
		t.Fatal(err)
	}
	bad := strings.Replace(string(src), "n == 1", "n >= 0", 1)
	found := false
	for _, p := range stackSites([]byte(bad)) {
		if p.Kind == "mysql.once" && p.Broken {
			found = true
		}
	}
	if !found {
		t.Fatal("missed unconditional upsert")
	}
	probes := map[string]string{}
	for _, p := range stackSites(src) {
		if strings.HasPrefix(p.Kind, "mysql.") {
			probes[p.Kind] = string(src[p.start:p.end])
		}
	}
	if len(probes) != 2 || probes["mysql.once"] != "n == 1" || probes["mysql.rollback"] != `errors.New("rejected")` {
		t.Fatal(probes)
	}
}
