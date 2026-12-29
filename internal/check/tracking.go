package check

import (
	"database/sql"
	"encoding/json"
	"github.com/newde36524/micro-service-harness/internal/memory"
	"regexp"
	"sort"
	"strings"
)

// Persist only reference IDs, configured paths and counters, never shell input.
type tracking struct {
	Late                                                              map[string]bool
	Open                                                              map[string][]string
	Waiting                                                           map[string]string
	Problems                                                          map[string]string
	Fatal, SnapshotReason                                             string
	Peak, Matched, MissingPre, MissingPost, SnapshotErrors, Recovered int
	Closed                                                            map[string]bool
}

// Only standalone, service-scoped generation commands can claim mapped
// outputs. They cannot claim a change to a contract or unrelated service.
var makeAPI = regexp.MustCompile(`^(?:make -C (?:[.]/)?(apps/[a-zA-Z0-9_-]+) api|cd (?:[.]/)?(apps/[a-zA-Z0-9_-]+) && make api)$`)
var patchTarget = regexp.MustCompile(`(?m)^\*\*\* (?:Add File|Update File|Delete File|Move to): ([^\r\n]+)`)
var redirect = regexp.MustCompile(`(?:>>?|\b(?:write|tee|touch|rm)\s+)\s*['"]?([^\s'";&|<>]+)`)
var copyTarget = regexp.MustCompile(`\b(?:cp|mv)\s+\S+\s+['"]?([^\s'";&|<>]+)`)

func targets(p Profile, e memory.Event) []string {
	var a struct {
		Command, Cmd, Patch, Input, Path, FilePath string
		File                                       string `json:"file_path"`
	}
	raw := e.ToolArgs
	if json.Unmarshal([]byte(raw), &a) != nil {
		var plain string
		if json.Unmarshal([]byte(raw), &plain) == nil {
			raw = plain
		}
		a.Command = raw
	}
	paths := map[string]bool{}
	add := func(s string) {
		s = strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(s), e.Dir+"/"), "./")
		if s == "" {
			return
		}
		if _, ok := p.Contracts[s]; ok {
			paths[s] = true
		}
		if _, ok := p.Generated[s]; ok {
			paths[s] = true
		}
		for _, src := range p.Generated {
			if s == src {
				paths[s] = true
			}
		}
	}
	for _, cmd := range []string{a.Command, a.Cmd, a.Input, a.Patch} {
		add(cmd)
		if match := makeAPI.FindStringSubmatch(strings.TrimSpace(cmd)); match != nil {
			prefix := match[1] + match[2] + "/"
			for gen, source := range p.Generated {
				if strings.HasPrefix(gen, prefix) && strings.HasPrefix(source, prefix) {
					paths[gen] = true
				}
			}
		}
		for _, pattern := range []*regexp.Regexp{patchTarget, redirect, copyTarget} {
			for _, m := range pattern.FindAllStringSubmatch(cmd, -1) {
				add(m[1])
			}
		}
	}
	if strings.HasPrefix(e.Summary, "edit") || strings.HasPrefix(e.Summary, "patch") {
		add(a.File)
		add(a.Path)
		add(a.FilePath)
	}
	var out []string
	for k := range paths {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func (t *task) observe(tx *sql.Tx, p Profile, e memory.Event, key string, now snapshot) (bool, error) {
	x := &t.Tracking
	if x.Open == nil {
		x.Open = map[string][]string{}
	}
	if x.Waiting == nil {
		x.Waiting = map[string]string{}
	}
	if x.Problems == nil {
		x.Problems = map[string]string{}
	}
	if t.Owned == nil {
		t.Owned = map[string]bool{}
	}
	if t.Pending != "" {
		x.Open[t.Pending] = nil
		t.Pending = ""
	}
	if x.Closed == nil {
		x.Closed = map[string]bool{}
	}
	post := e.Kind == "PostToolUse"
	if (post && x.Late[e.Ref]) || (e.Kind != "Stop" && x.Closed[e.Ref]) {
		return false, nil
	}
	paths, paired := x.Open[e.Ref]
	if post {
		if !paired {
			x.MissingPre++
		} else {
			x.Matched++
		}
		if len(paths) == 0 {
			paths = targets(p, e)
			x.Open[e.Ref] = paths
		}
	}
	interest := map[string]bool{}
	for path := range p.Contracts {
		interest[path] = true
	}
	for g, s := range p.Generated {
		interest[g] = true
		interest[s] = true
	}
	changed := false
	for path := range interest {
		if t.Seen[path] == now[path] {
			continue
		}
		delete(t.Owned, path)
		delete(x.Waiting, path)
		if t.Base[path] == now[path] {
			delete(x.Problems, path)
			continue
		}
		candidate := ""
		for ref, list := range x.Open {
			for _, v := range list {
				if v == path {
					if candidate != "" {
						candidate = "!"
						break
					}
					candidate = ref
				}
			}
		}
		switch candidate {
		case "":
			x.Problems[path] = "unattributed change"
		case "!":
			x.Problems[path] = "overlapping writers"
		default:
			x.Waiting[path] = candidate
			x.Problems[path] = "missing PostToolUse"
		}
	}
	if e.Kind == "PreToolUse" && !paired {
		delete(x.Late, e.Ref)
		paths = targets(p, e)
		x.Open[e.Ref] = paths
		if len(x.Open) > x.Peak {
			x.Peak = len(x.Open)
		}
	}
	if (e.Kind == "PreToolUse" && !paired) || post {
		for _, path := range paths {
			if _, err := tx.Exec("INSERT OR IGNORE INTO m104_writers(root,path,session,turn,ref) VALUES(?,?,?,?,?)", e.Root, path, e.Session, key, e.Ref); err != nil {
				return false, err
			}
			if _, err := tx.Exec("UPDATE m104_writers SET conflict=1 WHERE root=? AND path=? AND created>unixepoch()-86400 AND (SELECT count(*) FROM m104_writers WHERE root=? AND path=? AND created>unixepoch()-86400)>1", e.Root, path, e.Root, path); err != nil {
				return false, err
			}
		}
	}
	// If M1 committed the completion but M3 was interrupted, reconcile it
	// against the original reference, session, turn and explicit target.
	if e.Kind == "Stop" && len(x.Open) > 0 {
		rows, err := tx.Query("SELECT ref FROM events WHERE root=? AND session=? AND turn=? AND kind='PostToolUse'", e.Root, e.Session, key)
		if err != nil {
			return false, err
		}
		var refs []string
		for rows.Next() {
			var ref string
			if err = rows.Scan(&ref); err != nil {
				rows.Close()
				return false, err
			}
			if _, ok := x.Open[ref]; ok {
				refs = append(refs, ref)
			}
		}
		if err = rows.Err(); err != nil {
			rows.Close()
			return false, err
		}
		rows.Close()
		for _, ref := range refs {
			if err = t.finish(tx, e, key, ref); err != nil {
				return false, err
			}
			x.Recovered++
		}
	}
	if post {
		before := len(x.Waiting)
		if err := t.finish(tx, e, key, e.Ref); err != nil {
			return false, err
		}
		changed = len(x.Waiting) < before
	}
	if e.Kind == "Stop" {
		for ref := range x.Open {
			// A late completion cannot establish ownership after a known collision.
			var conflict int
			if err := tx.QueryRow("SELECT coalesce(max(conflict),0) FROM m104_writers WHERE root=? AND session=? AND turn=? AND ref=?", e.Root, e.Session, key, ref).Scan(&conflict); err != nil {
				return false, err
			}
			if conflict != 0 {
				x.Closed[ref] = true
				for path, id := range x.Waiting {
					if id == ref {
						delete(x.Waiting, path)
						x.Problems[path] = "overlapping writers"
					}
				}
			}
		}
		x.MissingPost += len(x.Open)
		if _, err := tx.Exec("DELETE FROM m104_writers WHERE (root=? AND session=? AND turn=?) OR created<unixepoch()-86400", e.Root, e.Session, key); err != nil {
			return false, err
		}
		clear(x.Open)
		if x.Late == nil {
			x.Late = map[string]bool{}
		}
		for id := range x.Closed {
			x.Late[id] = true
		}
		clear(x.Closed)

	}
	t.observeOrder(p, now)
	t.Seen = now
	return changed, nil
}

func (t *task) finish(tx *sql.Tx, e memory.Event, key, id string) error {
	x := &t.Tracking
	for path, ref := range x.Waiting {
		if ref != id {
			continue
		}
		delete(x.Waiting, path)
		var conflict int
		if err := tx.QueryRow("SELECT coalesce(max(conflict),0) FROM m104_writers WHERE root=? AND path=? AND session=? AND turn=? AND ref=?", e.Root, path, e.Session, key, ref).Scan(&conflict); err != nil {
			return err
		}
		if conflict != 0 {
			x.Problems[path] = "overlapping writers"
			continue
		}
		delete(x.Problems, path)
		t.Owned[path] = true

	}
	if _, err := tx.Exec("DELETE FROM m104_writers WHERE root=? AND session=? AND turn=? AND ref=?", e.Root, e.Session, key, id); err != nil {
		return err
	}
	delete(x.Open, id)
	x.Closed[id] = true
	return nil
}

// Unknown files cannot trigger verification or claim coverage for another file.
func (t task) scope(p Profile, now snapshot) (Profile, []string, string) {
	scoped := p
	scoped.Contracts = map[string][]string{}
	var notes []string
	for path, pkgs := range p.Contracts {
		if now[path] == t.Base[path] {
			continue
		}
		if t.Owned[path] {
			scoped.Contracts[path] = pkgs
			continue
		}
		reason := t.Tracking.Problems[path]
		if reason == "" {
			reason = "unattributed change"
		}
		notes = append(notes, "unknown: "+reason+" ("+path+")")
	}
	sort.Strings(notes)
	hash := digest(now)
	if len(notes) > 0 {
		hash += ":" + encode(packages(scoped, t.Base, now))
	}
	return scoped, notes, hash
}
