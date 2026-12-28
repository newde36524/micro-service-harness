package memory

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path"
	"time"
)

// Check the wrapper in a disposable package with a dedicated Redis. Never
// expose the credentials or the package test output in the report.
func CheckLease94(dir string) error {
	b, err := readBundle(dir, "common/lock/redislock.go")
	if err != nil {
		return err
	}
	const name = "TestHarnessLease94"
	target := path.Join(b.pkg, "harnesslease94_test.go")
	if b.files[target] != nil {
		return fmt.Errorf("test path in use")
	}
	b.files[target] = []byte(`package lock
import (
 "os"
 "testing"
 "time"
 r "github.com/redis/go-redis/v9"
 z "github.com/zeromicro/go-zero/core/stores/redis"
)
func TestHarnessLease94(t *testing.T){
 ctx:=t.Context()
 host,pw:=os.Getenv("HARNESS91_REDIS"),os.Getenv("HARNESS91_PASSWORD")
 c:=r.NewClient(&r.Options{Addr:host,Password:pw});defer c.Close()
 store:=z.New(host,z.WithPass(pw))
 const key="probe94"
 l:=NewRedisLock(store,key,WithExpireSecond(2))
 ok,err:=l.TryLock(ctx);if !ok||err!=nil{t.Fatal("acquire")}
 ttl,err:=c.PTTL(ctx,key).Result();if err!=nil||ttl<=0{t.Fatal("ttl")}
 time.Sleep(800*time.Millisecond)
 second:=NewRedisLock(store,key,WithExpireSecond(2))
 overlap,err:=second.TryLock(ctx);if err!=nil{t.Fatal("contender")}
 released,err:=l.Unlock(ctx);if err!=nil{t.Fatal("release")}
 protected:=true
 if overlap{protected,err=second.Unlock(ctx);if err!=nil{t.Fatal("second release")}}
 t.Logf("lease94 requested_ms=2000 observed_ms=%d overlap=%t owner_safe=%t",ttl.Milliseconds(),overlap,protected && released!=overlap)
 if overlap||ttl<1800*time.Millisecond||ttl>2600*time.Millisecond||!released{t.Fatal("lease mismatch")}
}`)
	env, cleanup, err := services91(false)
	defer cleanup()
	if err != nil {
		return err
	}
	b.liveEnv = env
	var raw []byte
	result := runGoTrace(b, name, 90*time.Second, nil, &raw)
	report := rx("lease94 requested_ms=2000 observed_ms=[0-9]+ overlap=(true|false) owner_safe=(true|false)").Find(raw)
	if len(report) == 0 {
		return fmt.Errorf("lease probe unavailable")
	}
	fmt.Println(string(report))
	if result.State != "pass" {
		return fmt.Errorf("lease mismatch: check SetExpire before AcquireCtx")
	}
	return nil
}

// LeaseWarning94 is a static hint only. The runtime probe measures Redis PTTL.
func LeaseWarning94(dir string) bool {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return false
	}
	defer root.Close()
	const name = "common/lock/redislock.go"
	info, err := root.Lstat(name)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 65536 {
		return false
	}
	raw, err := root.ReadFile(name)
	if err != nil {
		return false
	}
	f, err := parser.ParseFile(token.NewFileSet(), name, raw, parser.SkipObjectResolution)
	if err != nil {
		return false
	}
	var option, acquire, expire bool
	for _, decl := range f.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Body == nil {
			continue
		}
		if fn.Name.Name == "WithExpireSecond" {
			option = true
		}
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			if call, ok := n.(*ast.CallExpr); ok {
				if sel, ok := call.Fun.(*ast.SelectorExpr); ok {
					if sel.Sel.Name == "AcquireCtx" && fn.Name.Name == "TryLock" {
						acquire = true
					}
					if sel.Sel.Name == "SetExpire" {
						expire = true
					}
				}
			}
			return true
		})
	}
	return option && acquire && !expire
}
