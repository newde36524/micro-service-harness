package check

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sort"
	"strings"
	"time"
)

// evaluate separates unknown test status from a definite workflow violation.
func evaluate(p Profile, t task, now snapshot, result, hash string) (string, bool) {
	if t.Uncertain || t.Base == nil {
		if t.Tracking.Fatal != "" {
			return "unknown: " + t.Tracking.Fatal, false
		}
		return "unknown: unreliable baseline", false
	}
	if digest(t.Seen) != digest(now) {
		return "unknown: snapshot changed before evaluation", false
	}
	if t.Skip {
		return "skipped", false
	}
	scoped, notes, receipt := t.scope(p, now)
	for gen := range p.Generated {
		src := p.sourceFor(gen, t.Base, now, t.Tracking.Problems)
		if t.Base[gen] == now[gen] {
			continue
		}
		if t.Tracking.Problems[gen] != "" || t.Tracking.Problems[src] != "" {
			notes = append(notes, "generated_source_pair unknown: unconfirmed changes to "+gen+" or "+src)
		} else if t.Base[src] == now[src] || now[src] == "missing" {
			notes = append(notes, "generated_source_pair unknown: "+gen+" changed without "+src+"; confirm regeneration")
		} else {
			notes = append(notes, "generated_source_pair pass: "+gen+" + "+src)
		}
	}
	sort.Strings(notes)
	fail := false
	pkgs := packages(scoped, t.Base, now)
	if len(pkgs) > 0 {
		result, coverage, _ := strings.Cut(result, "|")
		status := "unknown"
		switch {
		case hash == receipt && result == "pass":
			status = "pass"
		case hash == receipt && result == "fail":
			status = "fail"
			fail = true
		case hash == receipt && result == "unknown":
			status = "unknown: verification unavailable"
		case p.RequireReceipt:
			status = "unknown; required verification receipt missing or stale (workflow fail)"
			fail = true
		}
		if coverage != "" && hash == receipt {
			notes = append(notes, coverage)
		}
		notes = append(notes, "consumer_test_evidence "+status+": "+strings.Join(pkgs, ", "))
	}
	if len(notes) == 0 {
		return "skipped", false
	}
	return strings.Join(notes, " / "), fail
}

// Verify runs exactly the changed contracts' configured packages. No shell interpolation.
// It writes evidence only for the same project, turn, mapping and stable snapshot.
func Verify(db *sql.DB, root, key string) error { return VerifyAt(db, root, root, key) }

// VerifyAt executes only in the currently resolved checkout, even after relocation.
func VerifyAt(db *sql.DB, root, dir, key string) error {
	var state, body string
	err := db.QueryRow(`SELECT state,checks.body FROM checks JOIN profiles USING(root) JOIN projects USING(root)
 WHERE root=? AND turn=? AND checks.body=profiles.body AND enabled=1 AND created>unixepoch()-86400`, root, key).Scan(&state, &body)
	if err != nil {
		return err
	}
	var t task
	if err = json.Unmarshal([]byte(state), &t); err != nil {
		return err
	}
	if t.Uncertain || t.Base == nil {
		return errors.New("baseline unavailable")
	}
	p, err := Parse([]byte(body))
	if err != nil {
		return err
	}
	if !p.current(dir) {
		return errors.New("mapping changed; start a new turn")
	}
	before, err := capture(dir, p)
	if err != nil {
		return err
	}
	if digest(t.Seen) != digest(before) {
		return errors.New("unobserved changes before verification")
	}
	scoped, _, receipt := t.scope(p, before)
	pkgs := packages(scoped, t.Base, before)
	if len(pkgs) == 0 {
		return errors.New("no mapped contract change")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "go", append([]string{"test", "-json", "-count=1"}, pkgs...)...)
	cmd.Dir = dir
	cmd.Stderr = os.Stderr
	fmt.Println("harness verify:", strings.Join(cmd.Args, " "))
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err = cmd.Start(); err != nil {
		return err
	}
	result, coverage := evidence(stdout, len(pkgs), p.AllowCompileOnly)
	fmt.Println(coverage)
	_, _ = io.Copy(io.Discard, stdout)
	runErr := cmd.Wait()
	if ctx.Err() != nil || (result == "pass") != (runErr == nil) {
		result = "unknown"
	}
	after, err := capture(dir, p)
	if err != nil {
		return err
	}
	if digest(after) != digest(before) || !p.current(dir) {
		return errors.New("files changed during tests; rerun verify")
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	updated, err := tx.Exec("UPDATE checks SET hash=?,result=?,exit_code=?,verified=unixepoch(),packages=? WHERE root=? AND turn=? AND body=?", receipt, result+"|"+coverage, cmd.ProcessState.ExitCode(), encode(pkgs), root, key, body)
	if err != nil {
		return err
	}
	if n, _ := updated.RowsAffected(); n != 1 {
		return errors.New("task changed during verification")
	}
	if _, err = tx.Exec("INSERT INTO m5_tests(root,turn,result,at) VALUES(?,?,?,unixepoch())", root, key, result); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	if runErr != nil {
		return runErr
	}
	if result != "pass" {
		return errors.New("incomplete test evidence or package without tests")
	}
	return nil
}

// parseResults requires a passing test and package result per requested package.
func parseResults(r io.Reader, count int) string {
	result, _ := evidence(r, count, false)
	return result
}

// evidence counts explicit Go no-test records separately. A skipped test never qualifies.
func evidence(r io.Reader, count int, allow bool) (string, string) {
	d := json.NewDecoder(r)
	passed, tests := map[string]bool{}, map[string]bool{}
	compiled := map[string]bool{}
	noFiles := map[string]bool{}
	failed := false
	for {
		var row struct{ Package, Action, Test, Output string }
		err := d.Decode(&row)
		if err == io.EOF {
			break
		}
		if err != nil {
			return "unknown", "incomplete evidence"
		}
		if row.Action == "output" && row.Test == "" && strings.Join(strings.Fields(row.Output), " ") == "? "+row.Package+" [no test files]" {
			noFiles[row.Package] = true
		}
		if row.Action == "skip" && row.Test == "" && noFiles[row.Package] {
			compiled[row.Package] = true
		}
		if row.Output != "" {
			fmt.Print(row.Output)
		}
		if row.Action == "fail" && row.Test != "" {
			failed = true
		}
		if row.Action == "pass" {
			if row.Test == "" {
				passed[row.Package] = true
			} else {
				tests[row.Package] = true
			}
		}
	}
	if failed {
		return "fail", "test failure"
	}
	coverage := fmt.Sprintf("tested=%d compile-only=%d", len(tests), len(compiled))
	if len(passed) == 0 || len(passed)+len(compiled) != count || (!allow && len(compiled) > 0) {
		return "unknown", coverage
	}
	for name := range compiled {
		if passed[name] {
			return "unknown", coverage
		}
	}

	for name := range passed {
		if !tests[name] {
			return "unknown", "incomplete evidence"
		}
	}
	return "pass", coverage
}

// Report shows recent decisions including both the rejected and completed attempts.
func Report(db *sql.DB, root string) error {
	rows, err := db.Query("SELECT r.turn,r.report,r.retry,coalesce(json_extract(c.state,'$.Tracking'),'{}') FROM reports r LEFT JOIN checks c USING(root,session,turn) WHERE r.root=? ORDER BY r.id DESC LIMIT 10", root)
	if err != nil {
		return err
	}
	defer rows.Close()
	found := false
	for rows.Next() {
		var key, msg, audit string
		var retry bool
		if err = rows.Scan(&key, &msg, &retry, &audit); err != nil {
			return err
		}
		found = true
		var x tracking
		if json.Unmarshal([]byte(audit), &x) == nil && (x.Peak > 1 || x.MissingPre+x.MissingPost+x.Recovered+x.SnapshotErrors > 0) {
			msg += fmt.Sprintf(" [turn peak=%d paired=%d missing_pre=%d missing_post=%d recovered=%d snapshot_errors=%d]", x.Peak, x.Matched, x.MissingPre, x.MissingPost, x.Recovered, x.SnapshotErrors)
		}
		fmt.Printf("%s retry=%t %s\n", key, retry, msg)
	}
	if !found {
		fmt.Println("unknown: no Stop reports")
	}
	return rows.Err()
}
