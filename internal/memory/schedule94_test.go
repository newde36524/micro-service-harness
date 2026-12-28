package memory

import (
	"bytes"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSchedule94(t *testing.T) {
	read := func(file string) []byte {
		src, err := os.ReadFile("../../testdata/" + file)
		if err != nil {
			t.Fatal(err)
		}
		return src
	}
	dir := "apps/job/internal/logic/demo/"
	source := strings.Replace(string(read("m93/dispatch.go")), "import (", "import (\n \"github.com/zeromicro/go-zero/core/stores/redis\"", 1) + string(read("m94/scheduled.inc"))
	b := testBundle{target: dir + "dispatch.go", files: map[string][]byte{"go.mod": []byte("module micro-service-template\n"), dir + "ledger/model.go": read("m93/ledger/model.go"), dir + "dispatch.go": []byte(source)}}
	p := discover92(b)
	if !p.ready() || p.broken || !p.model.scheduled || !p.model.lease {
		t.Fatalf("%+v", p)
	}
	main := p.render("TestCompensation")
	if bytes.Contains(main, []byte("75 * time.Millisecond")) || !bytes.Contains(main, []byte(proof94)) {
		t.Fatal("not using scheduler")
	}
	for _, src := range [][]byte{main, p.expand(recovery94, "TestCompensation")} {
		if _, err := parser.ParseFile(token.NewFileSet(), "worker_test.go", src, 0); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"AcquireCtx", "SetExpire", "ReleaseCtx"} {
		b.files[b.target] = []byte(strings.Replace(source, name, "Missing", 1))
		if !discover92(b).broken {
			t.Fatal(name)
		}
	}
	b.files[b.target] = []byte(strings.Replace(source, "RegisterCompensation(", "Other(", 1))
	if discover92(b).model.scheduled {
		t.Fatal("unsupported entry")
	}
}

func TestLeaseWarning94(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "common/lock/redislock.go")
	if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
		t.Fatal(err)
	}
	for _, call := range []string{"", "raw.SetExpire(2);"} {
		src := "package lock\nfunc WithExpireSecond(){}\nfunc TryLock(){" + call + "raw.AcquireCtx(ctx)}"
		if err := os.WriteFile(file, []byte(src), 0600); err != nil {
			t.Fatal(err)
		}
		if LeaseWarning94(dir) != (call == "") {
			t.Fatal(call)
		}
	}
}
