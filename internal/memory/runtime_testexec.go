package memory

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/mod/modfile"
)

// Run only a reviewed Go package. Copy the exact bytes that
// were hashed. The disposable workspace is isolation from accidental writes,
// not a security sandbox for untrusted code.
type testBundle struct {
	probe92                  string
	liveEnv                  []string
	files                    map[string][]byte
	suite, code, pkg, target string
}

var runtimePath = rx(`^([A-Za-z0-9][A-Za-z0-9_-]*/)*[A-Za-z][A-Za-z0-9_]*\.go$`)
var testName = rx(`^Test[A-Z][A-Za-z0-9_]{0,79}$`)
var testCase = rx(`^[A-Za-z0-9_#/.-]{1,150}$`)

func readBundle(dir, file string) (testBundle, error) {
	return readTestBundle(dir, file, "")
}
func (s *Store) reviewedBundle(root, rule, dir, file, suite string) (testBundle, error) {
	var test string
	if err := s.QueryRow("SELECT coalesce((SELECT p.testfile FROM m87_proofs p JOIN m86_runs r USING(root,rule,suite,code) WHERE p.root=? AND p.rule=? AND p.suite=? AND r.state='enabled' AND r.file=? LIMIT 1),'')", root, rule, suite, file).Scan(&test); err != nil {
		return testBundle{}, err
	}
	b, err := readTestBundle(dir, file, test)
	if err != nil || b.suite == suite {
		return b, err
	}
	// Reconstruct only a byte-identical historical suite. Never grant old
	// approvals to new test code or hide edits to previously bound files.
	rows, er := s.Query(`SELECT output FROM m88_gaps WHERE root=? AND state='verified' AND created>=coalesce((SELECT max(created) FROM m85_reviews WHERE root=?1 AND rule=?2 AND suite=?3),0) ORDER BY first DESC LIMIT 64`, root, rule, suite)
	if er != nil {
		return b, er
	}
	defer rows.Close()
	omit := map[string]bool{}
	base := path.Dir(file)
	if test != "" {
		base = path.Dir(test)
	}
	for rows.Next() {
		var added string
		if er = rows.Scan(&added); er != nil {
			return b, er
		}
		if path.Dir(added) == base && strings.HasPrefix(path.Base(added), "harnessbranch") && strings.HasSuffix(added, "_test.go") {
			omit[added] = true
		}
	}
	if er = rows.Err(); er != nil {
		return b, er
	}
	if len(omit) > 0 {
		return readFilteredBundle(dir, file, test, omit)
	}
	return b, nil
}
func readTestBundle(dir, file, test string) (testBundle, error) {
	return readFilteredBundle(dir, file, test, nil)
}
func readFilteredBundle(dir, file, test string, omit map[string]bool) (testBundle, error) {
	var b testBundle
	if !runtimePath.MatchString(file) || strings.HasSuffix(file, "_test.go") {
		return b, errors.New("expected relative implementation .go file")
	}
	fs, err := os.OpenRoot(dir)
	if err != nil {
		return b, err
	}
	defer fs.Close()
	base := path.Dir(file)
	safeDir := func(d string) bool {
		if !fsValid(d) {
			return false
		}
		for p := d; p != "."; p = path.Dir(p) {
			info, err := fs.Lstat(p)
			if err != nil || !info.IsDir() {
				return false
			}
		}
		return true
	}
	if !safeDir(base) {
		return b, errors.New("invalid package path")
	}
	if test != "" {
		if !runtimePath.MatchString(test) || !strings.HasSuffix(test, "_test.go") {
			return b, errors.New("invalid test path")
		}
		base = path.Dir(test)
		if !safeDir(base) {
			return b, errors.New("invalid test package")
		}
	}
	module := base
	for {
		_, er := fs.Lstat(path.Join(module, "go.mod"))
		if er == nil {
			break
		}
		if !os.IsNotExist(er) || module == "." {
			return b, errors.New("no module root")
		}
		module = path.Dir(module)
	}
	relative := func(n string) string {
		if module == "." {
			return n
		}
		if n == module {
			return "."
		}
		return strings.TrimPrefix(n, module+"/")
	}
	b.pkg = relative(base)
	b.target = relative(file)
	b.files = map[string][]byte{}
	budget := int64(4 << 20)
	read := func(n string) ([]byte, error) {
		info, er := fs.Lstat(n)
		if er != nil || !info.Mode().IsRegular() || info.Size() > budget || len(b.files) >= 256 {
			return nil, errors.New("unsupported package input or budget exceeded")
		}
		f, er := fs.Open(n)
		if er != nil {
			return nil, er
		}
		data, er := io.ReadAll(io.LimitReader(f, budget+1))
		f.Close()
		if er != nil || int64(len(data)) != info.Size() {
			return nil, errors.New("unstable input")
		}
		budget -= info.Size()
		b.files[relative(n)] = data
		return data, nil
	}
	mod, err := read(path.Join(module, "go.mod"))
	if err != nil {
		return b, err
	}
	m, err := modfile.Parse("go.mod", mod, nil)
	if err != nil || m.Module == nil || len(m.Replace) > 0 {
		return b, errors.New("requires go.mod without replace")
	}
	if _, err = fs.Lstat(path.Join(module, "go.sum")); err == nil {
		if _, err = read(path.Join(module, "go.sum")); err != nil {
			return b, err
		}
	} else if !os.IsNotExist(err) {
		return b, err
	}
	prefix := m.Module.Mod.Path
	queue := []string{base}
	seen := map[string]bool{base: true}
	h := sha256.New()
	if base != path.Dir(file) {
		fmt.Fprintf(h, "testpkg:%s\n", b.pkg)
	}
	for len(queue) > 0 {
		pkg := queue[0]
		queue = queue[1:]
		if len(seen) > 24 || !safeDir(pkg) {
			return b, errors.New("unsupported local import or package limit exceeded")
		}
		for p := pkg; p != module; p = path.Dir(p) {
			if p == "." {
				return b, errors.New("escaped module")
			}
			if _, er := fs.Lstat(path.Join(p, "go.mod")); !os.IsNotExist(er) {
				return b, errors.New("nested module")
			}
		}
		d, er := fs.Open(pkg)
		if er != nil {
			return b, er
		}
		entries, er := d.ReadDir(257)
		d.Close()
		if er != nil && er != io.EOF || len(entries) > 256 {
			return b, errors.New("package scan incomplete")
		}
		for _, entry := range entries {
			n := entry.Name()
			if strings.HasPrefix(n, ".") || strings.HasPrefix(n, "_") {
				continue
			}
			if strings.HasSuffix(n, ".s") || strings.HasSuffix(n, ".c") || strings.HasSuffix(n, ".syso") {
				return b, errors.New("native build inputs unsupported")
			}
			if !strings.HasSuffix(n, ".go") || pkg != base && strings.HasSuffix(n, "_test.go") {
				continue
			}
			full := path.Join(pkg, n)
			if omit[full] {
				continue
			}
			data, er := read(full)
			if er != nil {
				return b, er
			}
			tree, er := parser.ParseFile(token.NewFileSet(), n, data, parser.SkipObjectResolution)
			if er != nil || bytes.Contains(data, []byte("//go:embed")) {
				return b, errors.New("unsupported Go input")
			}
			if full == file {
				if bytes.Contains(data, []byte("//go:build")) || bytes.Contains(data, []byte("// +build")) || platformFile.MatchString(n) {
					return b, errors.New("conditional target")
				}
				b.code = fmt.Sprintf("%x", sha256.Sum256(data))
				fmt.Fprintf(h, "target:%s:%s\n", relative(file), tree.Name.Name)
				for _, decl := range tree.Decls {
					if fn, ok := decl.(*ast.FuncDecl); ok && fn.Name.IsExported() {
						sig := *fn
						sig.Body = nil
						if er := format.Node(h, token.NewFileSet(), &sig); er != nil {
							return b, er
						}
					}
				}
			}
			for _, imp := range tree.Imports {
				ip, er := strconv.Unquote(imp.Path.Value)
				if er != nil || ip == "C" {
					return b, errors.New("unsupported import")
				}
				if ip != prefix && !strings.HasPrefix(ip, prefix+"/") {
					continue
				}
				tail := strings.TrimPrefix(strings.TrimPrefix(ip, prefix), "/")
				if tail != "" && !fsValid(tail) {
					return b, errors.New("bad local import")
				}
				local := path.Join(module, tail)
				if !seen[local] {
					seen[local] = true
					queue = append(queue, local)
				}
			}
		}
	}
	if b.code == "" || test != "" && b.files[relative(test)] == nil {
		return b, errors.New("missing target")
	}
	var names []string
	for n := range b.files {
		if n != relative(file) {
			names = append(names, n)
		}
	}
	sort.Strings(names)
	for _, n := range names {
		fmt.Fprintf(h, "%q:%x\n", n, sha256.Sum256(b.files[n]))
	}
	b.suite = fmt.Sprintf("%x", h.Sum(nil))
	return b, nil
}

var platformFile = rx(`_(linux|darwin|windows|android|ios|freebsd|openbsd|netbsd|aix|plan9|solaris|js|wasip1|amd64|arm64|386|arm|riscv64|wasm)(_|[.])`)

func fsValid(n string) bool { return fs.ValidPath(n) && !strings.ContainsAny(n, "\\:") }

type runtimeResult struct {
	State, Cases, Failed string
	asserted             bool
}

var assertionLine = rx(`^\s*[^\s]+_test\.go:[0-9]+:`)

func testEvidence(data []byte, name string, ok bool) runtimeResult {
	unknown := runtimeResult{State: "unknown"}
	events := map[string]string{}
	asserts := map[string]bool{}
	abnormal := false
	pkg := ""
	scan := bufio.NewScanner(bytes.NewReader(data))
	for scan.Scan() {
		var v struct{ Action, Test, Package, Output string }
		if json.Unmarshal(scan.Bytes(), &v) != nil {
			return unknown
		}
		if strings.Contains(v.Output, "panic:") || strings.Contains(v.Output, "fatal error:") {
			abnormal = true
		}
		if v.Test == "" {
			if v.Action == "pass" || v.Action == "fail" {
				pkg = v.Action
			}
			continue
		}
		if v.Test != name && !strings.HasPrefix(v.Test, name+"/") {
			return unknown
		}
		switch v.Action {
		case "output":
			if assertionLine.MatchString(v.Output) {
				asserts[v.Test] = true
			}
		case "run":
			if events[v.Test] != "" || len(events) > 128 || !testCase.MatchString(v.Test) {
				return unknown
			}
			events[v.Test] = "run"
		case "pass", "fail":
			if events[v.Test] != "run" {
				return unknown
			}
			events[v.Test] = v.Action
		case "skip":
			return unknown
		}
	}
	if scan.Err() != nil || events[name] != pkg || pkg == "" || ok != (pkg == "pass") {
		return unknown
	}
	var names, failed []string
	for k, v := range events {
		if v == "run" {
			return unknown
		}
		names = append(names, k)
		if v == "fail" && k != name {
			failed = append(failed, k)
		}
	}
	sort.Strings(names)
	sort.Strings(failed)
	asserted := false
	for key := range asserts {
		if events[key] == "fail" {
			asserted = true
		}
	}
	return runtimeResult{pkg, strings.Join(names, ","), strings.Join(failed, ","), asserted && !abnormal}
}

func runBundle(b testBundle, name string, timeout time.Duration) runtimeResult {
	return runGoBundle(b, name, timeout, nil)
}
func runGoBundle(b testBundle, name string, timeout time.Duration, profile *[]byte) runtimeResult {
	return runGoTrace(b, name, timeout, profile, nil)
}
func runGoTrace(b testBundle, name string, timeout time.Duration, profile, trace *[]byte) runtimeResult {
	unknown := runtimeResult{State: "unknown"}
	if !testName.MatchString(name) && !(name == "" && (profile != nil || trace != nil)) {
		return unknown
	}
	work, err := os.MkdirTemp("", "harness85-")
	if err != nil {
		return unknown
	}
	defer os.RemoveAll(work)
	for n, data := range b.files {
		if os.MkdirAll(filepath.Dir(filepath.Join(work, n)), 0700) != nil || os.WriteFile(filepath.Join(work, n), data, 0600) != nil {
			return unknown
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	args := []string{"test", "-json", "-count=1", "-mod=readonly", "-timeout=5s"}
	if len(b.liveEnv) > 0 {
		args[len(args)-1] = "-timeout=50s"
	}
	if name != "" {
		args = append(args, "-run", "^"+name+"$")
	}
	if profile != nil {
		args = append(args, "-coverprofile="+filepath.Join(work, "coverage.out"))
	}
	cmd := exec.CommandContext(ctx, "go", append(args, ".")...)
	cmd.Dir = filepath.Join(work, b.pkg)
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + work, "TMPDIR=" + filepath.Dir(work), "GOENV=off", "GOWORK=off", "GOPROXY=off", "GOTOOLCHAIN=local", "GOFLAGS=", "CGO_ENABLED=0"}
	cmd.Env = append(cmd.Env, b.liveEnv...)
	if b.probe92 != "" {
		cmd.Env = append(cmd.Env, "H92_MUTANT="+b.probe92)
	}
	cache := os.Getenv("GOCACHE")
	if cache == "" {
		base, err := os.UserCacheDir()
		if err != nil {
			return unknown
		}
		cache = filepath.Join(base, "go-build")
	}
	mod := os.Getenv("GOMODCACHE")
	if mod == "" {
		gp := os.Getenv("GOPATH")
		if gp == "" {
			gp = filepath.Join(os.Getenv("HOME"), "go")
		}
		mod = filepath.Join(filepath.SplitList(gp)[0], "pkg", "mod")
	}
	cmd.Env = append(cmd.Env, "GOCACHE="+cache, "GOMODCACHE="+mod)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 300 * time.Millisecond
	pipe, err := cmd.StdoutPipe()
	if err != nil || cmd.Start() != nil {
		return unknown
	}
	data, readErr := io.ReadAll(io.LimitReader(pipe, (1<<20)+1))
	if len(data) > 1<<20 {
		cancel()
	}
	err = cmd.Wait()
	if readErr != nil || ctx.Err() != nil || cmd.ProcessState == nil || cmd.ProcessState.ExitCode() > 1 || cmd.ProcessState.ExitCode() < 0 {
		return unknown
	}
	if trace != nil && name != "" && (b.probe92 != "" || len(b.liveEnv) > 0) {
		*trace = data
		return testEvidence(data, name, err == nil)
	}
	if len(b.liveEnv) > 0 && name != "" && evidence91(data, name) == "" {
		return unknown
	}
	if trace != nil {
		if err != nil {
			return unknown
		}
		*trace = data
		if name == "" {
			return runtimeResult{State: "pass"}
		}
	}
	if profile != nil {
		if err != nil {
			return unknown
		}
		p, er := os.Open(filepath.Join(work, "coverage.out"))
		if er != nil {
			return unknown
		}
		defer p.Close()
		raw, er := io.ReadAll(io.LimitReader(p, 1<<20))
		if er != nil || len(raw) >= 1<<20 {
			return unknown
		}
		*profile = raw
		if name == "" {
			return runtimeResult{State: "pass"}
		}
	}
	return testEvidence(data, name, err == nil)
}
