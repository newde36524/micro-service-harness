package check

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/newde36524/micro-service-harness/internal/memory"
	"github.com/newde36524/micro-service-harness/internal/metrics"
	"os"
	"regexp"
	"strings"
)

// Configure explicitly opts this project into a local profile, never loaded from a checkout automatically.
func Configure(db *sql.DB, root string, args []string) error {
	return ConfigureAt(db, root, root, args)
}

// ConfigureAt validates physical files while storing policy under a stable project ID.
func ConfigureAt(db *sql.DB, root, dir string, args []string) error {
	if len(args) == 1 && args[0] == "auto" {
		return Refresh(db, root, dir, true)
	}
	if len(args) == 1 && args[0] == "status" {
		var body string
		var strict bool
		err := db.QueryRow("SELECT body,strict FROM profiles WHERE root=?", root).Scan(&body, &strict)
		if errors.Is(err, sql.ErrNoRows) {
			fmt.Println("auto: no active mapping")
			return nil
		}
		if err != nil {
			return err
		}
		if body == "off" {
			fmt.Println("off")
			return nil
		}
		fmt.Printf("strict=%t %s\n", strict, body)
		return nil
	}
	if len(args) == 1 && args[0] == "off" {
		_, err := db.Exec("INSERT OR REPLACE INTO profiles VALUES(?,'off',0)", root)
		return err
	}
	if len(args) < 1 || len(args) > 2 || len(args) == 2 && args[1] != "--strict" {
		return errors.New("policy FILE [--strict] | policy auto|off|status|discover")
	}
	data, err := os.ReadFile(args[0])
	if err != nil {
		return err
	}
	p, err := Parse(data)
	if err != nil {
		return err
	}
	if p.Auto || len(p.Sources) > 0 || len(p.Unresolved) > 0 {
		return errors.New("automatic fields are reserved")
	}
	if _, err = capture(dir, p); err != nil {
		return err
	}
	_, err = db.Exec("INSERT OR REPLACE INTO profiles(root,body,strict) VALUES(?,?,?)", root, encode(p), len(args) == 2)
	return err
}

type task struct {
	Order       map[string]string
	Base        snapshot
	Seen        snapshot
	Pending     string // Read state written before M10.4.
	Tracking    tracking
	Owned       map[string]bool
	Uncertain   bool
	Skip        bool
	Failures    int   // Failed controlled checks for this turn.
	LastAttempt int64 // Last receipt reported to the model.
}

type Response struct {
	Decision string `json:"decision,omitempty"`
	Reason   string `json:"reason,omitempty"`
	Message  string `json:"systemMessage,omitempty"`
}

var consult = regexp.MustCompile("仅咨询|只讨论|不要修改|仅分析|暂不实施|等我确认|不要运行|不要测试|禁止测试|不要执行|不用测试|不运行测试|禁止运行|不要补验|不允许测试|do not run|no tests|仅评审|只读|do not (edit|run|test)|review only")
var waiting = regexp.MustCompile("请确认|等待确认|等待批准|是否允许|需要授权|无法运行|环境不可用|请授权|等待你|awaiting approval|permission denied")

// Handle records observations independently of M1 event deduplication so a second Stop can recheck.
func Handle(ctx context.Context, db *sql.DB, e memory.Event) (Response, error) {
	var r Response
	var body string
	var strict bool
	err := db.QueryRowContext(ctx, "SELECT body,strict FROM profiles JOIN projects USING(root) WHERE root=? AND enabled=1", e.Root).Scan(&body, &strict)
	if errors.Is(err, sql.ErrNoRows) {
		return r, nil
	}
	if err != nil {
		return r, err
	}
	if body == "off" {
		return r, nil
	}
	p, err := Parse([]byte(body))
	if err != nil {
		return r, err
	}
	p.Strict = strict
	dir := e.Dir
	if dir == "" {
		dir = e.Root
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return r, err
	}
	defer tx.Rollback()
	// SQLite immediate transactions serialize the snapshot with its state transition.
	now, snapErr := capture(dir, p)
	key := e.Turn
	if e.Active {
		var prior string
		if tx.QueryRow("SELECT turn FROM checks WHERE root=? AND session=? AND blocked=1 AND created>unixepoch()-86400 AND id=(SELECT max(id) FROM checks WHERE root=? AND session=?)", e.Root, e.Session, e.Root, e.Session).Scan(&prior) == nil {
			key = prior
		}
	}
	var state, prev string
	var blocked bool
	err = tx.QueryRow("SELECT state,body,blocked FROM checks WHERE root=? AND session=? AND turn=?", e.Root, e.Session, key).Scan(&state, &prev, &blocked)
	if errors.Is(err, sql.ErrNoRows) {
		// Delegated desktop turns may start without a user prompt. Track tools
		// for collision detection but never infer consent or full coverage.
		if e.Kind == "PreToolUse" && e.Session != "" && key != "" && e.Ref != "" && snapErr == nil {
			t := task{Base: now, Seen: now, Uncertain: true}
			t.Tracking.Fatal = missingPrompt
			if _, err = t.observe(tx, p, e, key, now); err != nil {
				return r, err
			}
			if _, err = tx.Exec("INSERT INTO checks(root,session,turn,body,state) VALUES(?,?,?,?,?)", e.Root, e.Session, key, body, encode(t)); err != nil {
				return r, err
			}
			return r, tx.Commit()
		}
		if e.Kind != "UserPromptSubmit" {
			if e.Kind == "Stop" {
				r.Message = "harness unknown: missing baseline"
			}
			return r, nil
		}
		if err = supersede(tx, e.Root, e.Session); err != nil {
			return r, err
		}
		if snapErr == nil {
			if _, err = tx.Exec("UPDATE m5_tasks SET baseline=? WHERE root=? AND turn=? AND cohort='trial'", digest(now), e.Root, key); err != nil {
				return r, err
			}
		}
		t := task{Base: now, Seen: now, Owned: map[string]bool{}, Uncertain: snapErr != nil, Skip: consult.MatchString(strings.ToLower(e.Prompt))}
		if snapErr != nil {
			t.Tracking.SnapshotReason = snapshotReason(snapErr)
		}
		_, err = tx.Exec("INSERT INTO checks(root,session,turn,body,state) VALUES(?,?,?,?,?)", e.Root, e.Session, key, body, encode(t))
		if err != nil {
			return r, err
		}
		return r, tx.Commit()
	}
	if err != nil {
		return r, err
	}
	if e.Kind == "UserPromptSubmit" {
		return r, nil
	}
	var t task
	if err = json.Unmarshal([]byte(state), &t); err != nil {
		return r, err
	}
	if t.Tracking.Fatal == interrupted {
		return r, nil
	}
	if e.Kind == "Stop" && !p.current(dir) {
		t.Uncertain = true
		t.Tracking.Fatal = "mapping changed; start a new turn"
	}
	if prev != body {
		t.Uncertain = true
		t.Tracking.Fatal = "policy changed"
	}
	if snapErr != nil {
		t.Tracking.SnapshotErrors++
		t.Tracking.SnapshotReason = snapshotReason(snapErr)
		if e.Kind == "Stop" {
			report := "unknown: snapshot unavailable (" + t.Tracking.SnapshotReason + ")"
			r.Message = "harness: " + report
			if _, err = tx.Exec("UPDATE checks SET report=? WHERE root=? AND session=? AND turn=?", report, e.Root, e.Session, key); err != nil {
				return r, err
			}
			if _, err = tx.Exec("INSERT INTO reports(root,session,turn,report,retry) VALUES(?,?,?,?,0)", e.Root, e.Session, key, report); err != nil {
				return r, err
			}
		}
		_, err = tx.Exec("UPDATE checks SET state=? WHERE root=? AND session=? AND turn=?", encode(t), e.Root, e.Session, key)
		if err != nil {
			return r, err
		}
		return r, tx.Commit()
	}
	changed, err := t.observe(tx, p, e, key, now)
	if err != nil {
		return r, err
	}
	scoped, _, receipt := t.scope(p, now)
	switch e.Kind {
	case "PreToolUse":
	case "PostToolUse":
		if p.Auto && changed && !t.Skip && !t.Uncertain && len(packages(scoped, t.Base, now)) > 0 {
			r.Reason = fmt.Sprintf("自动发现契约关联的 Go 包，当前仅报告。如任务允许测试，可在项目根目录运行 %s verify %s。", shellArg(os.Args[0]), shellArg(key))
		}
		if strict && !t.Skip && !t.Uncertain && len(packages(scoped, t.Base, now)) > 0 {
			var attempt int64
			var result, hash string
			if err = tx.QueryRow("SELECT result,hash,coalesce((SELECT max(id) FROM m5_tests WHERE root=? AND turn=?),0),(SELECT count(*) FROM m5_tests WHERE root=? AND turn=? AND result='fail') FROM checks WHERE root=? AND session=? AND turn=?", e.Root, key, e.Root, key, e.Root, e.Session, key).Scan(&result, &hash, &attempt, &t.Failures); err != nil {
				return r, err
			}
			switch {
			case t.Failures >= 2:
				if attempt > t.LastAttempt && strings.HasPrefix(result, "fail|") {
					r.Reason = "受控复检仍失败，请停止自动修复并报告剩余问题。"
				}
			case attempt > t.LastAttempt && hash == receipt && strings.HasPrefix(result, "fail|"):
				r.Reason = "受控测试失败。" + guidance(key, true)
			case changed && hash != receipt:
				r.Reason = "映射契约或关联文件已变更。" + guidance(key, false)
			}
			t.LastAttempt = attempt
		}
	case "Stop":
		var result, hash string
		if err = tx.QueryRow("SELECT result,hash FROM checks WHERE root=? AND turn=? AND session=?", e.Root, key, e.Session).Scan(&result, &hash); err != nil {
			return r, err
		}
		report, fail := evaluate(p, t, now, result, hash)
		retry := fail && t.Failures < 2 && strict && !blocked && !e.Active && !t.Skip && !waiting.MatchString(strings.ToLower(e.Last))
		if retry {
			r.Decision = "block"
			r.Reason = fmt.Sprintf("[harness-m3:%s] %s。%s", key, report, guidance(key, strings.HasPrefix(result, "fail") && hash == receipt))
		} else if report != "skipped" && (t.Tracking.Fatal != missingPrompt || digest(now) != digest(t.Base)) {
			r.Message = "harness: " + report
		}
		_, err = tx.Exec("UPDATE checks SET blocked=max(blocked,?),report=? WHERE root=? AND session=? AND turn=?", retry, report, e.Root, e.Session, key)
		if err != nil {
			return r, err
		}
		if _, err = tx.Exec("INSERT INTO m53_evidence(root,turn,sequence) VALUES(?,?,?) ON CONFLICT(root,turn) DO UPDATE SET sequence=excluded.sequence", e.Root, key, t.sequence(p, now)); err != nil {
			return r, err
		}
		if err = metrics.Stop(tx, e.Root, key, report, retry); err != nil {
			return r, err
		}
		_, err = tx.Exec("INSERT INTO reports(root,session,turn,report,retry) VALUES(?,?,?,?,?)", e.Root, e.Session, key, report, retry)
		if err != nil {
			return r, err
		}
	default:
		return r, nil
	}
	_, err = tx.Exec("UPDATE checks SET state=? WHERE root=? AND session=? AND turn=?", encode(t), e.Root, e.Session, key)
	if err != nil {
		return r, err
	}
	return r, tx.Commit()
}

func shellArg(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'" }

// guidance delegates tests to Codex under its existing tool permissions.
func guidance(turn string, failed bool) string {
	exe, err := os.Executable()
	if err != nil {
		return "无法定位 harness，请说明未验证范围。"
	}
	cmd := fmt.Sprintf("'%s' verify %s", strings.ReplaceAll(exe, "'", "'\\''"), turn)
	action := "完成编辑后在项目根目录运行 " + cmd + " 。若测试失败，依据失败输出在授权范围内修复原因并再次运行同一命令。"
	if failed {
		action = "在授权范围内修复失败原因，然后在项目根目录复检 " + cmd + " 。"
	}
	return action + "禁止削弱测试或绕过审批。最多修复一次，权限不足、环境异常或复检仍失败时停止并报告。"
}
