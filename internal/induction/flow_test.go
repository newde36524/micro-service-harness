package induction

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const flowLib = `package steps
func Save(f func()error)error{return save(f)}
func save(f func()error)error{return f()}
func Check(f func()error)error{return f()}
func Publish(f func()){f()}`
const flowMain = `package usecase
import stage "example.org/steps"
func Order(validate,commit func()error,notify func())error{
 if err:=stage.Check(validate);err!=nil{return err}
 stage.Publish(notify)
 return stage.Save(commit)
}`

func TestLocalFlow(t *testing.T) {
	dir := t.TempDir()
	write := func(p, b string) {
		file := filepath.Join(dir, p)
		if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(b), 0600); err != nil {
			t.Fatal(err)
		}
	}
	read := func(code, state string) *FlowFact {
		t.Helper()
		write("app/run.go", code)
		f, ok := inspectPath(dir, "app/run.go")
		if !ok || state == "" && f.Flow != nil || state != "" && (f.Flow == nil || f.Flow.State != state || f.Flow.Modules != 2) {
			t.Fatalf("want %s got %+v", state, f.Flow)
		}
		return f.Flow
	}
	write("app/go.mod", "module example.org/app\ngo 1.23\nrequire example.org/steps v0.0.0\nreplace example.org/steps => ../steps\n")
	write("steps/go.mod", "module example.org/steps\ngo 1.23\n")
	write("steps/helpers.go", flowLib)
	early := read(flowMain, "early")
	good := strings.Replace(flowMain, "stage.Publish(notify)\n return stage.Save(commit)", "if err:=stage.Save(commit);err!=nil{return err};stage.Publish(notify);return nil", 1)
	if read(good, "ordered").Chain != early.Chain {
		t.Fatal("changed dependency")
	}
	read(strings.Replace(good, "return err", "return nil", 1), "lost-validation-error")
	read(strings.Replace(good, "if err:=stage.Save(commit);err!=nil{return err}", "_=stage.Save(commit)", 1), "lost-commit-error")
	read(strings.Replace(good, "stage.Publish(notify)", "stage.Publish(notify);stage.Publish(notify)", 1), "")
	read(strings.NewReplacer("stage.Check(validate)", "stage.Save(commit)", "stage.Save(commit)", "stage.Check(validate)").Replace(good), "late-validation")
	write("steps/helpers.go", strings.Replace(flowLib, "return f()", "return nil", 1))
	read(good, "")
	write("steps/helpers.go", flowLib)
	write("app/go.mod", "module example.org/app\ngo 1.23\n")
	read(good, "")
	write("go.work", "go 1.23\nuse (\n ./app\n ./steps\n)\n")
	read(good, "ordered")
	write("steps/hidden_linux.go", "package steps")
	read(good, "")
}
