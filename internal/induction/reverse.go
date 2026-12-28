package induction

import (
	"crypto/sha256"
	"fmt"
	"go/parser"
	"go/token"
	"io"
	"os"
	"path"
	"sort"
	"strconv"
	"strings"
	"time"
)

// ReverseFact contains no source or package names. Witness binds rechecks to
// the same entry packages. Residual includes other files and alternate paths.
type ReverseFact struct {
	Witness              string
	Depth, Entries       int
	Residual, Incomplete bool
}

type importGraph struct {
	sources        map[string][]string
	edges, parents map[string][]string
	layer          map[string]string
	bad            map[string]bool
	sql, infra     map[string]bool
}

func distances(edges map[string][]string, start string) map[string]int {
	dist := map[string]int{start: 0}
	q := []string{start}
	for len(q) > 0 {
		n := q[0]
		q = q[1:]
		for _, dst := range edges[n] {
			if _, ok := dist[dst]; !ok {
				dist[dst] = dist[n] + 1
				q = append(q, dst)
			}
		}
	}
	return dist
}

func (g *importGraph) impacts(target string, changed []string) map[string]ReverseFact {
	up := distances(g.parents, target)
	// Evaluate only outgoing edges of the edited file for attribution.
	const origin = ":edited:"
	g.edges[origin] = changed
	down := distances(g.edges, origin)
	result := map[string]ReverseFact{}
	for _, family := range []string{"handler.sql", "core.sql", "core.infra"} {
		layer, _, _ := strings.Cut(family, ".")
		sinks := g.sql
		if family == "core.infra" {
			sinks = g.infra
		}
		depth := 0
		for n, d := range down {
			if sinks[n] && (depth == 0 || d < depth) {
				depth = d
			}
		}
		entries := []string{}
		first := 0
		r := ReverseFact{}
		for n, d := range up {
			if d == 0 || d > 5 || g.layer[n] != layer {
				continue
			}
			sort.Strings(g.sources[n])
			entries = append(entries, n+"|"+strings.Join(g.sources[n], ","))
			if first == 0 || d < first {
				first = d
			}
			for dep := range distances(g.edges, n) {
				if sinks[dep] {
					r.Residual = true
				}
				if g.bad[dep] {
					r.Incomplete = true
				}
			}
		}
		if len(entries) == 0 {
			continue
		}
		if depth > 0 {
			r.Depth = first + depth
		}
		sort.Strings(entries)
		r.Witness = fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join(entries, "\n"))))
		r.Entries = len(entries)
		result[family] = r
	}
	if len(result) == 0 {
		return nil
	}
	return result
}

// Index import declarations only in the nearest module. Drop a partial
// index on budget exhaustion, rather than interpreting missing edges as clean.
func reverseFacts(root *os.Root, name string, until time.Time) map[string]ReverseFact {
	dir := path.Dir(name)
	base := dir
	for {
		_, err := root.Lstat(path.Join(base, "go.mod"))
		if err == nil {
			break
		}
		if !os.IsNotExist(err) || base == "." {
			return nil
		}
		base = path.Dir(base)
	}
	reader := graphReader{root: root, remaining: 513, until: until}
	mod := moduleLine.FindSubmatch(reader.read(path.Join(base, "go.mod")))
	if mod == nil {
		return nil
	}
	prefix := string(mod[1])
	const sqlNode = ":database/sql:"
	g := importGraph{sources: map[string][]string{}, edges: map[string][]string{}, parents: map[string][]string{}, layer: map[string]string{}, bad: map[string]bool{}, sql: map[string]bool{sqlNode: true}, infra: map[string]bool{}}
	dirs := []string{base}
	packages := map[string]string{}
	var changed []string
	found := false
	bytes := 0
	for i := 0; i < len(dirs); i++ {
		if len(dirs) > 384 || time.Now().After(until) {
			return nil
		}
		current := dirs[i]
		d, err := root.Open(current)
		if err != nil {
			return nil
		}
		files, err := d.ReadDir(513)
		d.Close()
		if err != nil && err != io.EOF || len(files) > 512 {
			return nil
		}
		for _, item := range files {
			n := item.Name()
			if strings.HasPrefix(n, ".") || strings.HasPrefix(n, "_") || item.Type()&os.ModeSymlink != 0 {
				continue
			}
			p := path.Join(current, n)
			if item.IsDir() {
				if n == "vendor" || n == "testdata" || n == "node_modules" {
					continue
				}
				if _, err := root.Lstat(path.Join(p, "go.mod")); os.IsNotExist(err) {
					dirs = append(dirs, p)
				}
				continue
			}
			if !strings.HasSuffix(n, ".go") || strings.HasSuffix(n, "_test.go") {
				continue
			}
			b := reader.read(p)
			bytes += len(b)
			if b == nil || bytes > 12<<20 {
				return nil
			}
			if conditional(n, b) {
				g.bad[current] = true
				continue
			}
			file, err := parser.ParseFile(token.NewFileSet(), "", b, parser.ImportsOnly|parser.SkipObjectResolution)
			if err != nil {
				return nil
			}
			if prev := packages[current]; prev != "" && prev != file.Name.Name {
				return nil
			}
			packages[current] = file.Name.Name
			g.sources[current] = append(g.sources[current], fmt.Sprintf("%s:%x", n, sha256.Sum256(b)))
			g.layer[current] = strings.Split(sqlBoundary(file), "-")[0]
			if p == name {
				found = true
			}
			for _, imp := range file.Imports {
				dep, err := strconv.Unquote(imp.Path.Value)
				if err != nil {
					return nil
				}
				if strings.HasPrefix(dep, prefix+"/") || dep == prefix {
					rel := strings.TrimPrefix(strings.TrimPrefix(dep, prefix), "/")
					if rel != "" && (!safeName.MatchString(rel) || path.Clean(rel) != rel || strings.HasPrefix(rel, ".") || strings.HasPrefix(rel, "/")) {
						return nil
					}
					dep = path.Join(base, rel)
					for _, part := range strings.Split(rel, "/") {
						if part == "infra" || part == "infrastructure" {
							g.infra[dep] = true
						}
					}
				} else if dep == "database/sql" {
					dep = sqlNode
				} else {
					if dep == "C" || strings.Contains(strings.Split(dep, "/")[0], ".") {
						g.bad[current] = true
					}
					continue
				}
				g.edges[current] = append(g.edges[current], dep)
				g.parents[dep] = append(g.parents[dep], current)
				if p == name {
					changed = append(changed, dep)
				}
			}
		}
	}
	if !found {
		return nil
	}
	for dst := range g.parents {
		if packages[dst] == "" && dst != sqlNode {
			g.bad[dst] = true
		}
	}
	if time.Now().After(until) {
		return nil
	}
	impacts := g.impacts(dir, changed)
	if time.Now().After(until) {
		return nil
	}
	return impacts
}

func ObserveReverse(dir, args string) []Facts {
	names := paths(dir, args)
	facts := Observe(dir, args)
	if len(facts) != len(names) {
		return facts
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return facts
	}
	defer root.Close()
	deadline := time.Now().Add(90 * time.Millisecond)
	for i, name := range names {
		f := &facts[i]
		if f.Kind != "go" || f.Code == "" || f.Boundary != "" || f.Surface == "" {
			continue
		}
		f.Reverse = reverseFacts(root, name, deadline)
	}
	return facts
}
