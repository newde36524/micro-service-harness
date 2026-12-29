package memory

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/newde36524/micro-service-harness/internal/induction"
)

// Approvals bind the consuming project, rule version and checker revision.
const guardSchema = `
CREATE TABLE IF NOT EXISTS m63_reviews(id INTEGER PRIMARY KEY,root TEXT,rule TEXT,version INTEGER,spec TEXT,action TEXT,created INTEGER DEFAULT(unixepoch()));
CREATE INDEX IF NOT EXISTS m63_lookup ON m63_reviews(root,rule,id);
CREATE TABLE IF NOT EXISTS m63_runs(root TEXT,session TEXT,turn TEXT,rule TEXT,review INTEGER,first INTEGER DEFAULT 0,last INTEGER DEFAULT 0,state TEXT,created INTEGER DEFAULT(unixepoch()),PRIMARY KEY(root,session,turn,rule));`

type condition struct{ spec, fail, pass, fix string }

// Only these compiled predicates can request a continuation. Model text is
// never used as a command, file path or repair instruction.
func compileCondition(topic, advice string) condition {
	if strings.HasPrefix(topic, "doc:") {
		return docCondition(topic, advice)
	}
	if topic == "事务" && features(advice)["effect"] && postCommit.MatchString(advice) && !reverseOrder.MatchString(advice) {
		return condition{"go.commit-before-notify.v1", "notify-before-commit", "commit-guard-return-notify", "检测到先通知再提交。请先调用 commit，失败时原样返回错误且不通知，成功后调用 notify 一次并返回 nil。"}
	}
	if forbidSQL.MatchString(strings.ToLower(advice)) {
		layer := ""
		if topic == "分层" && features(advice)["handler"] {
			layer = "handler"
		}
		if topic == "架构" && rx("核心|领域").MatchString(advice) {
			layer = "core"
		}
		if layer != "" {
			return condition{"go." + layer + ".no-direct-sql.v1", "direct-database-sql", "removed-database-sql", "检测到 " + layer + " 层直接导入 database/sql。请移除该直接依赖，沿用已有抽象，保持行为，不得通过改包名逃避检查。"}
		}
	}
	return condition{}
}

const guards = visible + ` SELECT v.id,v.version,c.topic,c.advice,coalesce(g.id,0),coalesce(g.action,''),coalesce(g.spec,''),coalesce(g.version,0)
 FROM visible v JOIN ` + checkCards + ` c ON c.rule=v.id LEFT JOIN m63_reviews g ON g.id=(SELECT max(id) FROM m63_reviews WHERE root=?1 AND rule=v.id)
 WHERE v.active=1 AND NOT v.muted AND (?2='' OR v.id=?2) ORDER BY v.id`

func (s *Store) Guards(root string, args []string) error {
	graph := len(args) > 0 && args[0] == "graph"
	reverse := len(args) > 0 && args[0] == "reverse"
	if graph || reverse {
		args = args[1:]
	}
	action, id := "list", ""
	if len(args) == 2 {
		action, id = args[0], args[1]
	} else if len(args) > 0 {
		return errors.New("guards [graph|reverse] [approve|disable ID]")
	}
	if action != "list" && action != "approve" && action != "disable" || action != "list" && id == "" {
		return errors.New("invalid guard action")
	}
	tx, err := s.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	q := reviewQuery(graph)
	if reverse {
		q = strings.ReplaceAll(q, "m63_reviews", "m73_reviews")
	}
	rows, err := tx.Query(q, root, id)
	if err != nil {
		return err
	}
	defer rows.Close()
	var selected condition
	var version int
	for rows.Next() {
		var rule, topic, a, prev, spec string
		var rev, v int
		if err = rows.Scan(&rule, &version, &topic, &a, &rev, &prev, &spec, &v); err != nil {
			return err
		}
		selected = compileCondition(topic, a)
		if (graph || reverse) && strings.HasPrefix(topic, "doc:") {
			selected = condition{}
			continue
		}
		if graph {
			selected = graphCondition(topic, a)
		}
		if reverse {
			selected = reverseCondition(topic, a)
		}
		status := "pending"
		if selected.spec == "" {
			status = "unsupported"
		} else if spec == selected.spec && v == version {
			if prev == "approve" {
				status = "enabled"
			} else {
				status = "disabled"
			}
		}
		fmt.Printf("%s v%d %s %s %s\n%s\n", rule, version, status, selected.spec, a, selected.fix)
	}
	if err = rows.Err(); err != nil {
		return err
	}
	rows.Close()
	if action == "list" {
		return nil
	}
	if selected.spec == "" {
		return errors.New("no supported active condition")
	}
	table := "m63_reviews"
	if graph {
		table = "m72_reviews"
	}
	if reverse {
		table = "m73_reviews"
	}
	if _, err = tx.Exec("INSERT INTO "+table+"(root,rule,version,spec,action) VALUES(?,?,?,?,?)", root, id, version, selected.spec, action); err != nil {
		return err
	}
	if err = tx.Commit(); err == nil {
		fmt.Println("guard", id, action)
	}
	return err
}

var skipGuard = rx("只读|不改动|不得修复|不准修改|别修复|不能修改|禁用自动|无需改动|不进行修复|不做修复|先不修|不做修改|仅供审查|仅评审|只分析|只讨论|仅分析|仅咨询|保留反例|保留错误|禁止修复|不要修|不允许修|不自动修|不要修改|不许改|不要执行|不允许执行|禁止改|无需修|仅回复|只回复|不要继续|停止自动|do not (edit|fix|run)|read.only|review only|no (fix|edit)")
var guardWaiting = rx("等待确认|请确认|需要授权|等你确认|无法修复|等待批准|权限不足|permission denied|awaiting approval")

func armGuard(tx *sql.Tx, e Event, id string, version int) error {
	if skipGuard.MatchString(strings.ToLower(e.Prompt)) {
		return nil
	}
	var rule, topic, a, action, spec string
	var current, review, v int
	err := tx.QueryRow(guards, e.Root, id).Scan(&rule, &current, &topic, &a, &review, &action, &spec, &v)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if action != "approve" || current != version || version != v || compileCondition(topic, a).spec != spec {
		return nil
	}
	_, err = tx.Exec("INSERT OR IGNORE INTO m63_runs(root,session,turn,rule,review,state) VALUES(?,?,?,?,?,'armed')", e.Root, e.Session, e.Turn, id, review)
	return err
}

type gateRun struct {
	path                                                string
	rule, turn, state, key, reason, spec, topic, advice string
	first, proof                                        int64
}

// GuardStop runs outside Record's event deduplication, like M3. A repeated
// Stop may verify a repair but must never request a second continuation.
func (s *Store) GuardStop(ctx context.Context, e Event, m3 bool) (string, string, error) {
	tx, err := s.BeginTx(ctx, nil)
	if err != nil {
		return "", "", err
	}
	defer tx.Rollback()
	rows, err := tx.Query(`SELECT g.rule,g.turn,g.state,r.key,a.reason,v.spec,c.topic,c.advice,g.first,a.proof
 FROM m63_runs g JOIN m63_reviews v ON v.id=g.review JOIN rules r ON r.id=g.rule AND r.version=v.version AND r.active=1
 JOIN `+checkCards+` c ON c.rule=g.rule JOIN m62_assess a ON a.root=g.root AND a.turn=g.turn AND a.rule=g.rule
 JOIN projects p ON p.root=g.root AND p.enabled=1
 WHERE g.root=? AND g.session=? AND g.state IN ('armed','requested')
 AND g.turn=(SELECT turn FROM events WHERE root=g.root AND session=g.session AND kind='UserPromptSubmit' ORDER BY id DESC LIMIT 1)
 AND (g.turn=? OR (g.state='requested' AND ?)) AND g.created>unixepoch()-86400
 AND g.review=(SELECT max(id) FROM m63_reviews WHERE root=g.root AND rule=g.rule)`, e.Root, e.Session, e.Turn, e.Active)
	if err != nil {
		return "", "", err
	}
	var runs []gateRun
	for rows.Next() {
		var g gateRun
		if err = rows.Scan(&g.rule, &g.turn, &g.state, &g.key, &g.reason, &g.spec, &g.topic, &g.advice, &g.first, &g.proof); err != nil {
			rows.Close()
			return "", "", err
		}
		runs = append(runs, g)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return "", "", err
	}
	var reasons, notes []string
	for _, g := range runs {
		cond := compileCondition(g.topic, g.advice)
		if cond.spec == "" || cond.spec != g.spec {
			continue
		}
		id, _, er := resolveRule(tx, e.Root, g.key)
		if errors.Is(er, sql.ErrNoRows) || er == nil && id != g.rule {
			continue
		}
		if er != nil {
			return "", "", er
		}
		state := "unknown"
		last := g.proof
		if g.state == "requested" {
			state, last, err = recheck(tx, e, g)
			if err != nil {
				return "", "", err
			}
			if state == "unchanged" && !e.Active {
				continue
			}
			if state == "fixed" {
				if _, err = tx.Exec("UPDATE m6_outcomes SET result='consistent' WHERE root=? AND turn=? AND key=?", e.Root, g.turn, g.key); err != nil {
					return "", "", err
				}
				if _, err = tx.Exec("UPDATE m62_assess SET reason=?,proof=? WHERE root=? AND turn=? AND rule=?", cond.pass, last, e.Root, g.turn, g.rule); err != nil {
					return "", "", err
				}
			}
			switch state {
			case "fixed":
				g.reason = cond.pass
			case "failed":
				g.reason = cond.fail
			default:
				g.reason = state
			}
			notes = append(notes, fmt.Sprintf("[harness-m63:%s] 复检 %s，证据 %d → %d", id, state, g.first, last))
		} else {
			g.first = g.proof
			if g.reason == cond.pass {
				state = "passed"
			}
			if g.reason == cond.fail && g.proof > 0 {
				state = "skipped"
				if !e.Active && !guardWaiting.MatchString(strings.ToLower(e.Last)) {
					state = "requested"
					suffix := ""
					if !strings.HasPrefix(g.topic, "doc:") {
						suffix = "若允许自评，请复制 HARNESS62|" + id + "|判断 ，只替换判断为符合、偏离或未知。"
					}
					reasons = append(reasons, "[harness-m63:"+id+"] "+cond.fix+" 仅修复本轮你刚修改的同一文件，遵守用户授权范围。请用项目相对路径操作，完成后复核并汇报，Stop 会自动复检。若与用户要求冲突或无法安全修复，停止并说明。"+suffix)
				}
			}
		}
		if err = snapshot(tx, e, g.turn, id, state, last, g.reason); err != nil {
			return "", "", err
		}
		if _, err = tx.Exec("UPDATE m63_runs SET state=?,first=?,last=? WHERE root=? AND session=? AND turn=? AND rule=?", state, g.first, last, e.Root, e.Session, g.turn, id); err != nil {
			return "", "", err
		}
	}
	extra, more, err := lateStop(tx, e)
	if err != nil {
		return "", "", err
	}
	reasons = append(reasons, extra...)
	notes = append(notes, more...)
	if err = finishAudit(tx, e, m3, len(reasons) > 0); err != nil {
		return "", "", err
	}
	if err = tx.Commit(); err != nil {
		return "", "", err
	}
	return strings.Join(reasons, "\n"), strings.Join(notes, "\n"), nil
}

func recheck(tx *sql.Tx, e Event, g gateRun) (string, int64, error) {
	var raw []byte
	if err := tx.QueryRow("SELECT after FROM m6_changes WHERE root=? AND session=? AND turn=? AND proof=? AND json_extract(after,'$.Kind')='go' AND (?='' OR json_extract(after,'$.PathID')=?)", e.Root, e.Session, g.turn, g.first, g.path, g.path).Scan(&raw); err != nil {
		return "", 0, err
	}
	var current induction.Facts
	if err := json.Unmarshal(raw, &current); err != nil {
		return "", 0, err
	}
	original := current
	// A later edit outside the approved target invalidates the snapshot, even
	// when a preceding edit alone appeared to repair the orchestration.
	if g.spec == flowSpec {
		var changed bool
		if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM m6_changes WHERE root=? AND session=? AND proof>? AND json_extract(after,'$.Kind')='go' AND json_extract(after,'$.PathID')<>?)`, e.Root, e.Session, g.first, current.PathID).Scan(&changed); err != nil {
			return "", 0, err
		}
		if changed {
			return "unknown", 0, nil
		}
	}
	target := current.Target
	rows, err := tx.Query(`SELECT before,after,proof FROM m6_changes WHERE root=? AND session=? AND proof>? AND json_extract(after,'$.PathID')=? ORDER BY proof`, e.Root, e.Session, g.first, current.PathID)
	if err != nil {
		return "", 0, err
	}
	defer rows.Close()
	var last int64
	for rows.Next() {
		var b, a []byte
		var before, after induction.Facts
		if err = rows.Scan(&b, &a, &last); err != nil {
			return "", 0, err
		}
		if json.Unmarshal(b, &before) != nil || json.Unmarshal(a, &after) != nil || before.Digest != current.Digest {
			return "unknown", 0, nil
		}
		if g.spec == flowSpec && (original.Flow == nil || before.Flow == nil || after.Flow == nil || original.Flow.Chain != before.Flow.Chain || original.Flow.Chain != after.Flow.Chain || original.Surface != after.Surface) {
			return "unknown", last, nil
		}
		current = after
	}
	if err = rows.Err(); err != nil {
		return "", 0, err
	}
	if last == 0 {
		return "unchanged", 0, nil
	}
	if current.Code == "" {
		return "unknown", last, nil
	}
	if strings.HasPrefix(g.topic, "doc:") {
		if original.Surface == "" || original.Surface != current.Surface {
			return "unknown", last, nil
		}
		if g.spec == "go.commit-before-notify.v1" && (original.Target == "" || original.Target != current.Target) {
			return "unknown", last, nil
		}
		state := docVerdict(compileCondition(g.topic, g.advice), original, current)
		if state == "passed" {
			state = "fixed"
		}
		return state, last, nil
	}
	if strings.HasPrefix(g.spec, "go.reverse.") {
		return reverseResult(g.spec, original, current), last, nil
	}
	if strings.HasPrefix(g.spec, "go.graph.") {
		return graphResult(g.spec, original, current), last, nil
	}
	if g.spec == "go.commit-before-notify.v1" {
		if target == "" || current.Target != target {
			return "unknown", last, nil
		}
		if current.Order == "guarded" {
			return "fixed", last, nil
		}
		if current.Order == "early" {
			return "failed", last, nil
		}
	} else {
		layer := strings.Split(g.spec, ".")[1]
		if current.Boundary == layer+"-clean" {
			return "fixed", last, nil
		}
		if current.Boundary == layer+"-sql" {
			return "failed", last, nil
		}
	}
	return "unknown", last, nil
}
