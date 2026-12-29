package memory

import (
	"database/sql"
	"fmt"
	"github.com/newde36524/micro-service-harness/internal/metrics"
	"strings"
)

// Each stop references an actual event; no synthetic history is backfilled.
const auditSchema = `
CREATE TABLE IF NOT EXISTS m64_stops(event INTEGER PRIMARY KEY REFERENCES events(id) ON DELETE CASCADE,active INTEGER,decision TEXT DEFAULT 'pending',m3 INTEGER DEFAULT 0);
CREATE TABLE IF NOT EXISTS m64_audit(event INTEGER REFERENCES m64_stops(event) ON DELETE CASCADE,task TEXT,rule TEXT,version INTEGER,review INTEGER,state TEXT,proof INTEGER,reason TEXT,self TEXT,source TEXT,PRIMARY KEY(event,rule));
CREATE INDEX IF NOT EXISTS m64_task ON m64_audit(task,rule);
`

type rating struct{ value, source string }

// Resolve only identifiers unique within this task's delivered semantic cards.
// A digest colliding with a different rule ID is deliberately ambiguous.
func ratings(tx *sql.Tx, e Event, task string) (map[string]rating, error) {
	rows, err := tx.Query(`SELECT m.rule,m.key FROM m5_rules m JOIN `+checkCards+` c ON c.rule=m.rule JOIN m53_evidence x USING(root,turn)
 JOIN applications p ON p.root=m.root AND p.turn=m.turn AND p.rule=m.rule
 WHERE m.root=? AND m.turn=? AND p.session=? AND m.exposed=1 AND x.emitted=1`, e.Root, task, e.Session)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	aliases := map[string]string{}
	out := map[string]rating{}
	for rows.Next() {
		var id, key string
		if err = rows.Scan(&id, &key); err != nil {
			return nil, err
		}
		out[id] = rating{"unknown", "missing"}
		for _, alias := range []string{id, strings.TrimPrefix(key, "learned.semantic."), key} {
			if prev, ok := aliases[alias]; ok && prev != id {
				aliases[alias] = ""
			} else {
				aliases[alias] = id
			}
		}
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	for _, line := range strings.Split(e.Last, "\n") {
		parts := strings.Split(strings.Trim(strings.TrimSpace(line), "`"), "|")
		if len(parts) != 3 || parts[0] != "HARNESS62" {
			continue
		}
		alias := strings.ToLower(strings.TrimSpace(parts[1]))
		id := aliases[alias]
		if id == "" {
			continue
		}
		if out[id].source != "missing" {
			out[id] = rating{"unknown", "duplicate"}
			continue
		}
		source := "id"
		if alias != id {
			source = "alias"
		}
		value := strings.TrimSpace(parts[2])
		switch value {
		case "符合", "偏离":
		case "未知":
			value = "unknown"
		default:
			value = "unknown"
			source = "invalid"
		}
		out[id] = rating{value, source}
	}
	return out, nil
}

// Audit displays the original and continuation turn separately when they differ.
func (s *Store) Audit(root, turn, rule string) error {
	rows, err := s.Query(`SELECT e.id,e.turn,s.active,s.decision,s.m3,coalesce(a.task,e.turn),coalesce(a.rule,'-'),coalesce(a.version,0),coalesce(a.review,0),coalesce(a.state,'-'),coalesce(a.proof,0),coalesce(a.reason,'-'),coalesce(a.self,'unknown'),coalesce(a.source,'-'),e.created,
 coalesce((SELECT ' flow='||json_extract(m.after,'$.Flow.State')||' modules='||json_extract(m.after,'$.Flow.Modules')
 FROM m6_changes m WHERE m.root=e.root AND m.session=e.session AND m.proof=a.proof AND json_extract(m.after,'$.Flow.State') IS NOT NULL LIMIT 1),'')
 FROM m64_stops s JOIN events e ON e.id=s.event LEFT JOIN m64_audit a ON a.event=e.id
 WHERE e.root=?1 AND (?2='' OR a.task=?2 OR e.turn=?2) AND (?3='' OR a.rule=?3)
 ORDER BY e.id DESC,a.rule LIMIT 100`, root, turn, rule)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var event, version, review, proof, at int64
		var active, m3 bool
		var physical, decision, task, id, state, reason, self, source, detail string
		if err = rows.Scan(&event, &physical, &active, &decision, &m3, &task, &id, &version, &review, &state, &proof, &reason, &self, &source, &at, &detail); err != nil {
			return err
		}
		fmt.Printf("M6.4 stop=%d time=%d task=%s turn=%s active=%t decision=%s m3_block=%t rule=%s v%d review=%d state=%s proof=%d reason=%s self=%s source=%s%s\n", event, at, task, physical, active, decision, m3, id, version, review, state, proof, reason, self, source, detail)
	}
	return rows.Err()
}

func snapshot(tx *sql.Tx, e Event, task, id, state string, proof int64, reason string) error {
	scores, err := ratings(tx, e, task)
	if err != nil {
		return err
	}
	v, ok := scores[id]
	if !ok {
		return nil
	}
	if _, err = tx.Exec(`INSERT INTO m64_audit(event,task,rule,version,review,state,proof,reason,self,source)
 SELECT ?,m.turn,m.rule,m.version,coalesce(g.review,0),?,?,?,?,? FROM m5_rules m LEFT JOIN m63_runs g ON g.root=m.root AND g.turn=m.turn AND g.rule=m.rule AND g.session=?
 WHERE m.root=? AND m.turn=? AND m.rule=?`, e.StopID, state, proof, reason, v.value, v.source, e.Session, e.Root, task, id); err != nil {
		return err
	}
	_, err = tx.Exec("UPDATE m62_assess SET self=? WHERE root=? AND turn=? AND rule=?", v.value, e.Root, task, id)
	return err
}

func finishAudit(tx *sql.Tx, e Event, m3, guard bool) error {
	decision := "allow"
	if guard || m3 {
		decision = "block"
	}
	if _, err := tx.Exec("UPDATE m64_stops SET decision=?,m3=? WHERE event=?", decision, m3, e.StopID); err != nil {
		return err
	}
	// Include non-blocking semantic reminders as well, without re-running induction.
	rows, err := tx.Query(`SELECT a.rule,a.proof,a.reason FROM m62_assess a WHERE a.root=? AND a.turn=?
 AND NOT EXISTS(SELECT 1 FROM m64_audit WHERE event=? AND rule=a.rule)`, e.Root, e.Turn, e.StopID)
	if err != nil {
		return err
	}
	type row struct {
		id, reason string
		proof      int64
	}
	var rest []row
	for rows.Next() {
		var r row
		if err = rows.Scan(&r.id, &r.proof, &r.reason); err != nil {
			rows.Close()
			return err
		}
		rest = append(rest, r)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	for _, r := range rest {
		if err = snapshot(tx, e, e.Turn, r.id, "observed", r.proof, r.reason); err != nil {
			return err
		}
	}
	return metrics.Capture(tx, e.StopID)
}
