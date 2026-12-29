// Command harness manages project-local Codex hooks and explicit engineering memories.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/newde36524/micro-service-harness/internal/check"
	"github.com/newde36524/micro-service-harness/internal/hooks"
	"github.com/newde36524/micro-service-harness/internal/memory"
	"github.com/newde36524/micro-service-harness/internal/metrics"
	"github.com/newde36524/micro-service-harness/internal/project"
	"io"
	"os"

	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const usage = "harness register [PATH] | stack | unregister [PATH] | projects [enable PATH | disable PATH | move OLD NEW] | extension install|on|off|status|uninstall|detect | runtime [stack | gaps | auto on|off|run|status | discover [--json]|observe ID file TestName|repair ID|disable ID|audit] | guidance [history|retry|stats] | lifecycle [--trials|--trial NAME] [--json] | lifecycle keep TOKEN | audit [TURN] | guards [graph|reverse] [approve|disable ID] | health [--session ID] [--json] [--details] | weekly [--all|--current] | stats [--days N] [--cohort live|legacy|trial|all] [--trial NAME] [--json] [--details] [--advice] | trial NAME on|off|end | rate TURN KEY useful|false-positive|clear | policy FILE [--strict] | policy auto|off|status|discover | check | verify TURN | init [--apply] | doctor | uninstall | hook | memory similar | memory merge SOURCE TARGET | memory replay-semantic TURN | memory replay-trial TURN | memory list | memory scope project|template|framework|language|global ID ... | memory mute|unmute ID | memory explain ID | memory approve|reject|disable|rollback ID | worker [--once] | evaluate FILE [--activate]"

func main() {
	args := os.Args[1:]
	if err := run(args); err != nil {
		if len(args) > 0 && args[0] == "hook" {
			fmt.Fprintln(os.Stderr, "harness: event unavailable, continuing")
			return
		}
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// run handles one invocation, keeping all protocol output isolated from CLI diagnostics.
func run(a []string) error {
	if len(a) == 0 {
		return errors.New(usage)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	dir := filepath.Join(home, ".micro-service-harness")
	if a[0] == "extension" && !(len(a) == 2 && a[1] == "detect") {
		return extension(dir, home, a[1:])
	}
	if a[0] == "hook" {
		if paused(dir) {
			return nil
		}
		userHook := len(a) == 2 && a[1] == "--family"
		if len(a) > 1 && !userHook {
			return errors.New(usage)
		}
		start := time.Now()
		e, err := hooks.Decode(os.Stdin)
		if err != nil || e.Kind == "" {
			return err
		}
		if userHook {
			exe, er := os.Executable()
			if er != nil {
				return er
			}
			if n, er := hooks.ConfigureUser(codexDir(home), exe, false, false); er != nil || n != len(hooks.Names) {
				return nil
			}
		}
		if !project.Registered(dir, e.Root) {
			return nil
		}
		db, err := memory.Open(dir)
		if err != nil {
			return err
		}
		defer db.Close()
		identity, err := project.Lookup(db.DB, e.Root)
		if errors.Is(err, project.ErrUnregistered) || os.IsNotExist(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if userHook {
			exe, er := os.Executable()
			if er != nil {
				return er
			}
			if n, _ := hooks.Configure(identity.Path, exe, false, false); n == len(hooks.Names) {
				return nil
			}
		}
		e.Dir = identity.Path
		e.Root = identity.Key
		if hooks.FilterAuxiliary(db.DB, codexDir(home), e) {
			return nil
		}
		if e.Kind == "SessionStart" || e.Kind == "UserPromptSubmit" || e.Kind == "Stop" {
			if er := db.Guidance(e.Root, e.Dir); er != nil {
				fmt.Fprintln(os.Stderr, "harness: guidance unavailable")
			}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 900*time.Millisecond)
		defer cancel()
		advice, err := db.RecordHook(ctx, &e)
		if err != nil {
			return err
		}
		if identity.GoModule && (e.Kind == "SessionStart" || e.Kind == "UserPromptSubmit" || e.Kind == "Stop" && strings.Contains(e.Last, "HARNESS81|")) {
			if e.Kind == "Stop" {
				_ = queueDiscovery(db, e.Root, e.Dir)
			}
			if e.Kind != "UserPromptSubmit" || !memory.SkipRuntime(e.Prompt) {
				startDiscovery(db, e.Root, e.Dir)
			}
		}
		if e.Kind == "Stop" && e.StopID == 0 {
			return nil
		}
		if e.Kind == "UserPromptSubmit" || e.Kind == "Stop" {
			if _, workErr := db.ProcessOne(ctx, e.Root); workErr != nil {
				fmt.Fprintln(os.Stderr, "harness: learning deferred")
			}
		}
		if e.Kind == "UserPromptSubmit" || e.Kind == "PreToolUse" || e.Kind == "PostToolUse" || e.Kind == "Stop" {
			var resp check.Response
			var checkErr error
			if identity.GoModule {
				resp, checkErr = check.Handle(ctx, db.DB, e)
			}
			if checkErr != nil {
				fmt.Fprintln(os.Stderr, "harness self-check unavailable")
			}
			if e.Kind == "PostToolUse" {
				if checkErr != nil {
					resp.Reason = ""
				}
				resp.Reason = strings.TrimSpace(resp.Reason + "\n" + advice)
				if resp.Reason == "" {
					return nil
				}
				err = json.NewEncoder(os.Stdout).Encode(map[string]any{"hookSpecificOutput": map[string]string{"hookEventName": "PostToolUse", "additionalContext": resp.Reason}})
				if err == nil && e.LateID != 0 {
					return db.LateEmitted(e)
				}
				return err
			}
			if identity.GoModule && e.Kind == "Stop" && checkErr == nil {
				reason, note, gateErr := db.GuardStop(ctx, e, resp.Decision == "block")
				if gateErr != nil {
					fmt.Fprintln(os.Stderr, "harness: semantic recheck unavailable")
				} else {
					if reason != "" {
						resp.Decision = "block"
						resp.Reason = strings.TrimSpace(resp.Reason + "\n" + reason)
					}
					if note != "" {
						resp.Message = strings.TrimSpace(resp.Message + "\n" + note)
					}
				}
				if er := db.Repair(ctx, e); er != nil {
					fmt.Fprintln(os.Stderr, "harness: evidence deferred")
				}
				if gateErr == nil {
					why, info, er := db.RuntimeStop(e, resp.Decision == "block")
					if er != nil {
						fmt.Fprintln(os.Stderr, "harness: runtime evidence unavailable", er)
					} else {
						if why != "" {
							resp.Decision = "block"
							resp.Reason = why
						}
						if info != "" {
							resp.Message = strings.TrimSpace(resp.Message + "\n" + info)
						}
					}
				}
			}
			if identity.GoModule && e.Kind == "Stop" && checkErr == nil && resp.Decision != "block" {
				reason, note, er := db.BranchStop(e)
				if strings.HasPrefix(note, "[harness-m9]") && er == nil {
					if er = startStack(db, e); er != nil {
						resp.Message = strings.TrimSpace(resp.Message + "\n[harness-m9] 无法启动复检")
					}
				}
				if er != nil {
					fmt.Fprintln(os.Stderr, "harness: branch evidence unavailable", er)
				} else {
					if reason != "" {
						resp.Decision = "block"
						resp.Reason = reason
					}
					if note != "" {
						resp.Message = strings.TrimSpace(resp.Message + "\n" + note)
					}
				}
			}
			if e.Kind == "Stop" && checkErr == nil && (resp.Message != "" || resp.Decision != "") {
				return json.NewEncoder(os.Stdout).Encode(resp)
			}
		}
		if e.Kind == "UserPromptSubmit" {
			matched := strings.HasPrefix(advice, "[harness:")
			var last int64
			if db.QueryRow("SELECT coalesce(max(checked),0) FROM m66_meta WHERE root=?", e.Root).Scan(&last) == nil && last < time.Now().Unix()-60 {
				_ = metrics.RefreshLocal(db.DB, e.Root, e.Dir, 150*time.Millisecond)
			}
			notice, noticeErr := notices(db.DB, e.Root, time.Now())
			if noticeErr != nil {
				fmt.Fprintln(os.Stderr, "harness: notification deferred")
			}
			if warning := metrics.Alert(db.DB, e.Root, e.Dir, e.Session, time.Now().Unix()); warning != "" {
				notice += "\n" + warning
			}
			metrics.Timing(db.DB, e.Root, e.Turn, start)
			if notice != "" {
				response := map[string]any{"systemMessage": notice}
				if advice != "" {
					response["hookSpecificOutput"] = map[string]string{"hookEventName": "UserPromptSubmit", "additionalContext": advice}
				}
				err = json.NewEncoder(os.Stdout).Encode(response)
			} else {
				err = hooks.Reply(os.Stdout, advice)
			}
			if err == nil && matched {
				err = metrics.Emitted(db.DB, e.Root, e.Turn)
			}
			return err
		}
		return nil
	}
	if (a[0] == "monitor-auto" || a[0] == "monitor-due" || a[0] == "weekly-due") && len(a) == 2 {
		if paused(dir) {
			return nil
		}
		db, err := memory.Open(dir)
		if err != nil {
			return err
		}
		defer db.Close()
		var enabled bool
		if err = db.QueryRow("SELECT enabled FROM projects JOIN m12_paths ON project=root WHERE registered=1 AND root=?", a[1]).Scan(&enabled); err != nil || !enabled {
			return err
		}
		var dir string
		if db.QueryRow("SELECT path FROM identities WHERE project=?", a[1]).Scan(&dir) == nil {
			if a[0] == "monitor-auto" {
				return runDiscovery(db, a[1], dir)
			}
			if er := metrics.RefreshLocal(db.DB, a[1], dir, 3*time.Second); er != nil {
				return er
			}
		}
		if _, err = db.LifecycleReport(a[1], time.Now(), false); err != nil {
			return err
		}
		if a[0] == "monitor-due" {
			if dir == "" {
				return errors.New("missing project path")
			}
			_, err = db.Exec("INSERT OR REPLACE INTO m66_monitor VALUES(?,unixepoch())", a[1])
			if err != nil {
				return err
			}
			return queueDiscovery(db, a[1], dir)
		}
		_, err = metrics.Weekly(db.DB, a[1], time.Now())
		return err
	}
	cwd, err := os.Getwd()
	if err != nil {
		return err
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if a[0] == "init" && len(a) == 1 {
		fmt.Printf("Preview only. Register %s with harness register PATH.\n", cwd)
		return nil
	}
	db, err := memory.Open(dir)
	if err != nil {
		return err
	}
	defer db.Close()
	switch a[0] {
	case "register", "unregister", "projects", "init", "uninstall":
		return registration(db.DB, cwd, a)
	}
	identity, err := project.Lookup(db.DB, cwd)
	if a[0] == "extension" {
		if errors.Is(err, project.ErrUnregistered) {
			fmt.Println("unregistered")
			return nil
		}
		if err != nil {
			return err
		}
		fmt.Printf("registered=%s root=%s template=%s\n", identity.Key, identity.Path, identity.Template)
		return nil
	}
	if err != nil {
		return err
	}
	root, dirPath := identity.Key, identity.Path
	if a[0] == "stack" {
		stack, er := project.Detect(dirPath)
		if er != nil {
			return er
		}
		return json.NewEncoder(os.Stdout).Encode(stack)
	}
	if !identity.GoModule && (a[0] == "stack-worker" || a[0] == "runtime" || a[0] == "verify" || a[0] == "policy" && !(len(a) == 2 && (a[1] == "off" || a[1] == "status"))) {
		return errors.New("this check requires a Go module; use harness stack for general project detection")
	}
	if a[0] == "policy" && len(a) == 2 && a[1] == "discover" {
		p, er := check.Discover(dirPath)
		if er != nil {
			return er
		}
		return json.NewEncoder(os.Stdout).Encode(p)
	}
	switch a[0] {
	case "health", "doctor", "weekly", "stats", "lifecycle":
		if er := metrics.RefreshLocal(db.DB, root, dirPath, 3*time.Second); er != nil {
			fmt.Fprintln(os.Stderr, "harness: collection refresh unavailable", er)
		}
	}
	switch a[0] {
	case "stack-worker":
		if len(a) != 2 || paused(dir) {
			return errors.New("unavailable project")
		}
		stop, er := strconv.ParseInt(a[1], 10, 64)
		if er != nil {
			return er
		}
		return db.StackWorker(root, dirPath, stop)
	case "runtime":
		if err = db.Guidance(root, dirPath); err != nil {
			return err
		}
		if len(a) == 2 && a[1] == "lock-check" {
			return memory.CheckLease94(dirPath)
		}
		if len(a) == 3 && a[1] == "plan" {
			return memory.Plan92(dirPath, a[2])
		}
		if len(a) == 2 && a[1] == "stack" {
			return db.StackReport(root)
		}
		if len(a) == 2 && a[1] == "gaps" {
			return db.BranchReport(root)
		}
		if len(a) == 3 && a[1] == "auto" {
			return db.AutoTests(root, dirPath, a[2])
		}
		if len(a) >= 2 && a[1] == "discover" && (len(a) == 2 || len(a) == 3 && a[2] == "--json") {
			return db.Discover(root, dirPath, "", len(a) == 3)
		}
		return db.Runtime(root, dirPath, a[1:])
	case "guidance":
		if len(a) == 2 && a[1] == "stats" {
			return db.NormStats(root)
		}
		if err = db.Guidance(root, dirPath); err != nil {
			return err
		}
		if len(a) == 2 && a[1] == "history" {
			return db.NormHistory(root)
		}
		if len(a) == 2 && a[1] == "retry" {
			_, err = db.Exec("UPDATE m81_sources SET attempts=0 WHERE root=? AND present=1 AND rule='' AND attempts>=3", root)
			return err
		}
		if len(a) != 1 {
			return errors.New("guidance [history|retry|stats]")
		}
		return db.Sources(root, "")
	case "lifecycle":
		if len(a) == 3 && a[1] == "keep" {
			return db.Keep(root, a[2], time.Now())
		}
		var trials, asJSON bool
		var experiment string
		for i := 1; i < len(a); i++ {
			arg := a[i]
			switch arg {
			case "--trial":
				if i+1 >= len(a) || experiment != "" || trials || a[i+1] == "" {
					return errors.New(usage)
				}
				i++
				experiment = a[i]
			case "--trials":
				if experiment != "" {
					return errors.New(usage)
				}
				trials = true
			case "--json":
				asJSON = true
			default:
				return errors.New(usage)
			}
		}
		var l *memory.Lifecycle
		if experiment != "" {
			l, err = db.ExperimentReport(root, time.Now(), experiment)
		} else {
			l, err = db.LifecycleReport(root, time.Now(), trials)
		}
		if err != nil {
			return err
		}
		if asJSON {
			return json.NewEncoder(os.Stdout).Encode(l)
		}
		fmt.Print(l.String())
		return db.Discover(root, dirPath, "", false)
	case "audit":
		if len(a) > 2 {
			return errors.New(usage)
		}
		turn := ""
		if len(a) == 2 {
			turn = a[1]
		}
		return db.Audit(root, turn, "")
	case "guards":
		return db.Guards(root, a[1:])
	case "health":
		if memory.LeaseWarning94(dirPath) {
			fmt.Println("redis_lock=expiry_not_forwarded? check common/lock/redislock.go with harness runtime lock-check")
		}
		return metrics.PrintHealth(db.DB, root, dirPath, a[1:], os.Stdout)
	case "weekly":
		l, err := db.LifecycleReport(root, time.Now(), false)
		if err != nil {
			return err
		}
		if err = weekly(db.DB, root, a[1:]); err == nil && len(a) == 2 && a[1] == "--current" {
			fmt.Print(l.String())
			return db.Discover(root, dirPath, "", false)
		}
		return err
	case "stats":
		return metrics.Report(db.DB, root, a[1:], os.Stdout)
	case "rate":
		if len(a) != 4 {
			return errors.New(usage)
		}
		return metrics.Rate(db.DB, root, a[1], a[2], a[3])
	case "trial":
		if len(a) != 3 {
			return errors.New(usage)
		}
		return metrics.Trial(db.DB, root, a[1], a[2])
	case "worker":
		if len(a) > 2 || len(a) == 2 && a[1] != "--once" {
			return errors.New(usage)
		}
		return db.Work(context.Background(), root, len(a) == 2)
	case "evaluate":
		if len(a) != 2 && (len(a) != 3 || a[2] != "--activate") {
			return errors.New(usage)
		}
		return db.Evaluate(root, a[1], len(a) == 3)
	case "policy":
		return check.ConfigureAt(db.DB, root, dirPath, a[1:])
	case "check":
		return check.Report(db.DB, root)
	case "verify":
		if len(a) != 2 {
			return errors.New(usage)
		}
		return check.VerifyAt(db.DB, root, dirPath, a[1])
	case "doctor":
		fmt.Printf("identity=%s template=%s\n", root, identity.Template)
		n, err := hooks.ConfigureUser(codexDir(home), exe, false, false)
		if err != nil {
			return err
		}
		var enabled, events int
		if err = db.QueryRow("SELECT coalesce((SELECT enabled FROM projects WHERE root=?),0),(SELECT count(*) FROM events WHERE root=?)", root, root).Scan(&enabled, &events); err != nil {
			return err
		}
		fmt.Printf("root=%s configured=%d/%d enabled=%d events=%d trust=%s user_trust=%s (see /hooks) worker=local\n", dirPath, n, len(hooks.Names), enabled, events, hooks.Trust(dirPath, filepath.Clean(exe)), hooks.TrustUser(dirPath, exe))
		if err = db.LearningStatus(root); err != nil {
			return err
		}
		if memory.LeaseWarning94(dirPath) {
			fmt.Println("redis_lock=expiry_not_forwarded? check common/lock/redislock.go with harness runtime lock-check")
		}
		return metrics.PrintHealth(db.DB, root, dirPath, a[1:], os.Stdout)
	case "memory":
		if len(a) == 2 && a[1] == "similar" {
			return db.Merge(root, "", "")
		}
		if len(a) == 4 && a[1] == "merge" && a[2] != "" {
			return db.Merge(root, a[2], a[3])
		}
		if len(a) == 3 && a[1] == "replay-semantic" {
			b, er := io.ReadAll(io.LimitReader(os.Stdin, 4096))
			if er != nil {
				return er
			}
			return db.ReplaySemantic(root, a[2], string(b))
		}
		if len(a) == 3 && a[1] == "replay-trial" {
			b, er := io.ReadAll(io.LimitReader(os.Stdin, 2049))
			if er != nil {
				return er
			}
			return db.ReplayTrial(root, a[2], string(b))
		}
		if len(a) >= 4 && a[1] == "scope" {
			return db.Scope(root, a[2], a[3:])
		}
		if len(a) == 3 && (a[1] == "mute" || a[1] == "unmute") {
			return db.Mute(root, a[2], a[1] == "mute")
		}
		if len(a) == 3 && a[1] != "explain" {
			if a[1] == "approve" {
				var doc bool
				if err = db.QueryRow("SELECT EXISTS(SELECT 1 FROM m81_sources WHERE root=? AND rule=?)", root, a[2]).Scan(&doc); err != nil {
					return err
				}
				if doc {
					if err = db.Guidance(root, dirPath); err != nil {
						return err
					}
				}
			}
			if err = db.Review(root, a[2], a[1]); err == nil && a[1] == "approve" && identity.GoModule {
				if er := db.Discover(root, dirPath, a[2], false); er != nil {
					fmt.Fprintln(os.Stderr, "测试推荐失败", er)
				}
			}
			return err
		}
		filter := ""
		if len(a) == 3 && a[1] == "explain" {
			filter = a[2]
		} else if len(a) != 2 || a[1] != "list" {
			return errors.New(usage)
		}
		rows, err := db.List(root, filter)
		if err != nil {
			return err
		}
		defer rows.Close()
		found, owned := false, false
		for rows.Next() {
			var id, key, status, scope string
			var muted bool
			var active, v, refs, uses int
			if err = rows.Scan(&id, &key, &active, &v, &status, &refs, &uses, &scope, &muted, &owned); err != nil {
				return err
			}
			found = true
			fmt.Printf("%s %s active=%d v%d feedback=%d outputs=%d status=%s scope=%s muted=%t owned=%t\n", id, key, active, v, refs, uses, status, scope, muted, owned)
		}
		if err = rows.Err(); err != nil {
			return err
		}
		if filter == "" {
			return nil
		}
		if !found {
			return errors.New("unknown rule")
		}
		if er := db.Sources(root, filter); er != nil {
			return er
		}
		if msg, er := db.LearnedAdvice(filter); er != nil {
			return er
		} else if msg != "" {
			fmt.Println(msg)
		}
		history, err := db.Query(`SELECT f.decision,e.session,e.turn,f.created FROM feedback f JOIN events e ON e.id=f.event WHERE (f.rule=?1 OR f.rule IN(SELECT source FROM m62_merge WHERE target=?1)) AND e.root=?2 UNION ALL SELECT 'matched',session,turn,created FROM applications WHERE rule=? AND root=? ORDER BY 4`, filter, root, filter, root)
		if err != nil {
			return err
		}
		defer history.Close()
		for history.Next() {
			var action, s, t string
			var at int64
			if err = history.Scan(&action, &s, &t, &at); err != nil {
				return err
			}
			fmt.Println(time.Unix(at, 0).UTC(), action, s, t)
		}
		if err = history.Err(); err != nil {
			return err
		}
		if !owned {
			return nil
		}
		if err = db.Audit(root, "", filter); err != nil {
			return err
		}
		if err = db.Assessments(root, filter); err != nil {
			return err
		}
		return db.ExplainLearning(filter)
	}
	return errors.New(usage)
}
