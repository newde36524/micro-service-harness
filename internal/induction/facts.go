// Package induction compares local, bounded observations. Only structural
// properties and digests leave this package, never user text or file bodies.
package induction

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"
)

var pathRE = regexp.MustCompile(`(?:^|[\s"'=+:>])((?:[.]/)?(?:[a-zA-Z0-9_-]+/)*[a-zA-Z0-9_-]+[.][a-zA-Z0-9]+)`)
var kindRE = regexp.MustCompile(`^(json|jsonl|yaml|yml|toml|xml|md|txt|csv|tsv|sql|go|py|js|ts|css|html|sh|proto|ini|properties|envexample|rs|java|kt|rb|php|c|h|cpp|swift|vue)$`)
var indentRE = regexp.MustCompile(`(?m)^( +)[^ \t\r\n]`)

// Facts describes one observed workspace artifact.
type Facts struct {
	LocalPath            string                 `json:"-"`
	Flow                 *FlowFact              `json:",omitempty"`
	Cursor               string                 `json:",omitempty"`
	Reverse              map[string]ReverseFact `json:",omitempty"`
	Surface              string                 `json:",omitempty"`
	Wrapped              string                 `json:",omitempty"`
	WrapDepth            int                    `json:",omitempty"`
	SQLDepth             int                    `json:",omitempty"`
	InfraDepth           int                    `json:",omitempty"`
	GraphComplete        bool                   `json:",omitempty"`
	Effect               string                 `json:",omitempty"`
	Target               string                 `json:",omitempty"`
	Boundary             string                 `json:",omitempty"`
	Order                string                 `json:",omitempty"`
	Kind, PathID, Digest string
	Code                 string `json:",omitempty"`
	Fields               map[string]string
}

// Extract at most four supported relative paths per tool call. Never follow symlinks,
// scan directories, retain command text or read outside the checkout.
func paths(dir, args string) []string {
	if dir == "" || len(args) > 65536 {
		return nil
	}
	var cmd struct {
		Command string
		Patch   string
		Input   string
	}
	if json.Unmarshal([]byte(args), &cmd) != nil {
		return nil
	}
	data := cmd.Command + " " + cmd.Patch + " " + cmd.Input
	var names []string
	for _, m := range pathRE.FindAllStringSubmatchIndex(data, -1) {
		if m[3] < len(data) && !strings.ContainsRune(" \t\r\n\"';", rune(data[m[3]])) {
			continue
		}
		name := filepath.Clean(data[m[2]:m[3]])
		if !kindRE.MatchString(strings.TrimPrefix(filepath.Ext(name), ".")) {
			continue
		}
		if !slices.Contains(names, name) {
			names = append(names, name)
		}
		if len(names) > 4 {
			return nil
		}
	}
	return names
}

func Inspect(dir, args string) (Facts, bool) {
	names := paths(dir, args)
	if len(names) != 1 {
		return Facts{}, false
	}
	return inspectPath(dir, names[0])
}

// Observe handles compound Go edits, pairing each relative path independently.
// A temporary test helper must never mask the real workspace change.
func Observe(dir, args string) []Facts {
	names := paths(dir, args)
	var result []Facts
	for _, name := range names {
		if len(names) > 1 && !strings.HasSuffix(name, ".go") {
			return nil
		}
		f, ok := inspectPath(dir, name)
		if !ok {
			return nil
		}
		result = append(result, f)
	}
	return result
}

func inspectPath(dir, path string) (Facts, bool) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return Facts{}, false
	}
	defer root.Close()
	f := Facts{LocalPath: path, Kind: strings.TrimPrefix(filepath.Ext(path), "."), PathID: fmt.Sprintf("%x", sha256.Sum256([]byte(path)))}
	var part string
	for _, s := range strings.Split(path, "/") {
		part = filepath.Join(part, s)
		info, er := root.Lstat(part)
		if os.IsNotExist(er) {
			f.Digest = "missing"
			return f, true
		}
		if er != nil || info.Mode()&os.ModeSymlink != 0 {
			return Facts{}, false
		}
		if part == path && (!info.Mode().IsRegular() || info.Size() > 131072) {
			return Facts{}, false
		}
	}
	file, err := root.Open(path)
	if err != nil {
		return Facts{}, false
	}
	defer file.Close()
	body, err := io.ReadAll(io.LimitReader(file, 131073))
	if err != nil || len(body) > 131072 || !utf8.Valid(body) || bytes.IndexByte(body, 0) >= 0 {
		return Facts{}, false
	}
	f.Digest = fmt.Sprintf("%x", sha256.Sum256(body))
	if f.Kind == "go" {
		if tree, err := parser.ParseFile(token.NewFileSet(), "", body, parser.SkipObjectResolution); err == nil {
			h := sha256.New()
			// Omit comments and source positions while retaining syntax and ordering.
			if ast.Fprint(h, nil, tree, func(_ string, v reflect.Value) bool {
				return v.Type() != reflect.TypeOf(token.NoPos) && ast.NotNilFilter("", v)
			}) == nil {
				f.Boundary = sqlBoundary(tree)
				f.Order = effectOrder(tree)
				f.Effect = effectDigest(tree)
				if f.Order == "early" || f.Order == "guarded" {
					for _, decl := range tree.Decls {
						if fn, ok := decl.(*ast.FuncDecl); ok && callbacks(fn) {
							f.Target = fmt.Sprintf("%x", sha256.Sum256([]byte(tree.Name.Name+"."+fn.Name.Name)))
							break
						}
					}
				}
				f.Code = fmt.Sprintf("%x", h.Sum(nil))
				enrichGraph(root, path, body, tree, &f)
			}
		}
	}
	f.Fields = properties(body, f.Kind)
	return f, true
}

// properties extracts independent dimensions, so a correction can select
// a newly observed value without a catalog entry for that rule.
func properties(b []byte, kind string) map[string]string {
	fields := map[string]string{}
	if len(b) == 0 {
		return fields
	}
	if kind == "json" && !json.Valid(b) {
		return fields
	}
	s := string(b)
	fields["eof"] = "none"
	if strings.HasSuffix(s, "\n") {
		fields["eof"] = "one"
		if strings.HasSuffix(strings.ReplaceAll(s, "\r\n", "\n"), "\n\n") {
			fields["eof"] = "many"
		}
	}
	if strings.Contains(s, "\n") {
		fields["eol"] = "lf"
		if strings.Contains(s, "\r\n") {
			fields["eol"] = "mixed"
			if !strings.Contains(strings.ReplaceAll(s, "\r\n", ""), "\n") {
				fields["eol"] = "crlf"
			}
		}
	}
	lines := strings.Split(strings.TrimSuffix(strings.ReplaceAll(s, "\r\n", "\n"), "\n"), "\n")
	fields["trailing"] = "clean"
	for _, line := range lines {
		if strings.TrimRight(line, " \t") != line {
			fields["trailing"] = "spaces"
		}
	}
	if strings.Contains(s, "\n\t") {
		fields["indent"] = "tab"
	} else {
		width := 999
		for _, m := range indentRE.FindAllStringSubmatch(s, -1) {
			width = min(width, len(m[1]))
		}
		if width <= 8 {
			fields["indent"] = fmt.Sprint(width)
		} else if kind == "json" {
			fields["indent"] = "flat"
		}
	}
	if kind == "json" && fields["indent"] != "flat" {
		// Compare each level with the JSON nesting, ignoring spacing within lines.
		unit := "\t"
		if fields["indent"] != "tab" {
			unit = strings.Repeat(" ", int(fields["indent"][0]-'0'))
		}
		var formatted bytes.Buffer
		_ = json.Indent(&formatted, bytes.TrimSpace(b), "", unit)
		expected := strings.Split(formatted.String(), "\n")
		actual := strings.Split(strings.TrimSpace(s), "\n")
		if len(actual) != len(expected) {
			delete(fields, "indent")
		} else {
			for i, line := range actual {
				prefix := expected[i][:len(expected[i])-len(strings.TrimLeft(expected[i], " \t"))]
				if line[:len(line)-len(strings.TrimLeft(line, " \t"))] != prefix {
					delete(fields, "indent")
					break
				}
			}
		}
	}
	if kind == "txt" || kind == "jsonl" || kind == "properties" {
		if len(lines) > 1 {
			fields["order"] = "unordered"
			if sort.StringsAreSorted(lines) {
				fields["order"] = "asc"
			} else if sort.IsSorted(sort.Reverse(sort.StringSlice(lines))) {
				fields["order"] = "desc"
			}
			fields["distinct"] = "unique"
			seen := map[string]bool{}
			for _, line := range lines {
				if seen[line] {
					fields["distinct"] = "duplicate"
				}
				seen[line] = true
			}
		}
	}
	return fields
}
