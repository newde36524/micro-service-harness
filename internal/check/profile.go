// Package check compares per-turn snapshots. Only the explicit verify command runs tests.
package check

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// Profile is a locally approved mapping. All paths are relative to the Git root.
type Profile struct {
	Auto             bool                `json:"auto,omitempty"`
	Sources          map[string][]string `json:"sources,omitempty"`
	Unresolved       []string            `json:"unresolved,omitempty"`
	Contracts        map[string][]string `json:"contracts"`
	Generated        map[string]string   `json:"generated"`
	Watch            []string            `json:"watch"`
	AllowCompileOnly bool                `json:"allowCompileOnly,omitempty"` // Explicitly distinguish packages with no tests.
	RequireReceipt   bool                `json:"requireReceipt"`
	Strict           bool                `json:"-"`
}

var safe = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_./-]*$`)

// Parse rejects unbounded, shell-like and escaping paths.
func Parse(data []byte) (Profile, error) {
	var p Profile
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if err := d.Decode(&p); err != nil {
		return p, err
	}
	if d.Decode(new(any)) != io.EOF || len(p.Contracts)+len(p.Generated) == 0 {
		return p, errors.New("expected one nonempty profile")
	}
	paths := append([]string{}, p.Watch...)
	for file, packages := range p.Contracts {
		if len(packages) == 0 {
			return p, errors.New("empty consumer mapping")
		}
		paths = append(paths, file)
		for _, pkg := range packages {
			if p.Auto && pkg == "." {
				continue
			}
			if !strings.HasPrefix(pkg, "./") {
				return p, errors.New("use ./relative/package")
			}
			paths = append(paths, pkg[2:])
		}
	}
	for g, s := range p.Generated {
		if g == s {
			return p, errors.New("source equals generated file")
		}
		paths = append(paths, g, s)
	}
	if p.Auto {
		paths = uniqueSorted(paths)
	}
	if len(paths) > 128 {
		return p, errors.New("too many paths")
	}
	for _, v := range paths {
		if !safe.MatchString(v) || filepath.Clean(v) != v || strings.Contains(v, "...") || len(v) > 180 || strings.Contains("/"+v+"/", "/.git/") {
			return p, fmt.Errorf("invalid path %q", v)
		}
	}
	return p, nil
}

type snapshot map[string]string

// Only omit runtime logs found through directory traversal. Directly
// configured paths still go through visit, including explicit log watches.
var runtimeLog = regexp.MustCompile(`[.]log(?:[.-][0-9][0-9.-]*)?(?:[.]gz)?$`)

// capture hashes the worktree as seen by Go, including preexisting edits and new files.
// os.Root confines reads. A missing file has a different digest from an empty file.
func capture(root string, p Profile) (snapshot, error) {
	fs, err := os.OpenRoot(root)
	if err != nil {
		return nil, err
	}
	defer fs.Close()
	out := snapshot{}
	budget := int64(16 << 20)
	var visit func(string) error
	visit = func(path string) error {
		if _, ok := out[path]; ok {
			return nil
		}
		if len(out) >= 1024 {
			return errors.New("snapshot entry limit")
		}
		info, err := fs.Lstat(path)
		if os.IsNotExist(err) {
			out[path] = "missing"
			return nil
		}
		if err != nil {
			return err
		}
		if info.IsDir() {
			out[path] = "dir"
			dir, err := fs.Open(path)
			if err != nil {
				return err
			}
			list, err := dir.ReadDir(4097)
			dir.Close()
			if err != nil && err != io.EOF {
				return err
			}
			if len(list) > 4096 {
				return errors.New("snapshot directory limit")
			}
			for _, entry := range list {
				if entry.Name() == ".git" || (filepath.Base(path) == "logs" && entry.Type().IsRegular() && runtimeLog.MatchString(entry.Name())) {
					continue
				}
				if err = visit(filepath.Join(path, entry.Name())); err != nil {
					return err
				}
			}
			return nil
		}
		if !info.Mode().IsRegular() {
			return errors.New("unsafe file")
		}
		f, err := fs.Open(path)
		if err != nil {
			return err
		}
		defer f.Close()
		h := sha256.New()
		n, err := io.Copy(h, io.LimitReader(f, budget+1))
		if err != nil {
			return err
		}
		budget -= n
		if budget < 0 {
			return errors.New("snapshot byte limit")
		}
		out[path] = fmt.Sprintf("%x", h.Sum(nil))
		return nil
	}
	paths := append([]string{"go.mod", "go.sum", "go.work", "go.work.sum"}, p.Watch...)
	visited := map[string]bool{}
	for file, pkgs := range p.Contracts {
		paths = append(paths, file)
		for _, pkg := range pkgs {
			if p.Auto {
				if visited[pkg] {
					continue
				}
				visited[pkg] = true
				dir := strings.TrimPrefix(pkg, "./")
				folder, err := fs.Open(dir)
				if err != nil {
					return nil, err
				}
				entries, err := folder.ReadDir(1025)
				folder.Close()
				if err == io.EOF {
					err = nil
				}
				if len(entries) > 1024 {
					return nil, errors.New("snapshot limit")
				}
				if err != nil {
					return nil, err
				}
				for _, entry := range entries {
					if strings.HasSuffix(entry.Name(), ".go") {
						paths = append(paths, filepath.Join(dir, entry.Name()))
					}
				}
				continue
			}
			paths = append(paths, pkg[2:])
		}
	}
	for gen, src := range p.Generated {
		paths = append(paths, gen, src)
	}
	for _, path := range paths {
		if err := visit(path); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func encode(v any) string      { b, _ := json.Marshal(v); return string(b) }
func digest(s snapshot) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(encode(s)))) }

// packages returns the union of explicitly mapped consumers touched since the baseline.
func packages(p Profile, base, now snapshot) []string {
	set := map[string]bool{}
	for path, pkgs := range p.Contracts {
		if base[path] != now[path] {
			for _, pkg := range pkgs {
				set[pkg] = true
			}
		}
	}
	var out []string
	for pkg := range set {
		out = append(out, pkg)
	}
	sort.Strings(out)
	return out
}

// Never persist filesystem error strings, which can contain sensitive paths.
func snapshotReason(err error) string {
	switch err.Error() {
	case "snapshot byte limit", "snapshot entry limit", "snapshot directory limit", "unsafe file", "snapshot limit":
		return err.Error()
	}
	if os.IsNotExist(err) {
		return "missing path"
	}
	if os.IsPermission(err) {
		return "permission denied"
	}
	return "read error"
}
