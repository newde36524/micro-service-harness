package memory

import (
	"database/sql"
	"fmt"
	"github.com/newde36524/micro-service-harness/internal/metrics"
	"sort"
	"strings"
)

// Freeze eligibility before any routing or budget decisions. Store only
// supported evidence families, never a prompt, source text or repository path.
const opportunitySchema = `
CREATE TABLE IF NOT EXISTS m69_eligible(root TEXT,turn TEXT,rule TEXT,version INTEGER,family TEXT,PRIMARY KEY(root,turn,rule));
CREATE TABLE IF NOT EXISTS m69_facts(root TEXT,turn TEXT,family TEXT,proof INTEGER,reason TEXT,PRIMARY KEY(root,turn,family));`

const (
	transactionEffect = "tx.effect"
	handlerSQL        = "handler.sql"
	domainSQL         = "core.sql"
)

func opportunityFamily(topic, advice string) string {
	if topic == "事务" && features(advice)["effect"] && postCommit.MatchString(advice) && !reverseOrder.MatchString(advice) {
		return transactionEffect
	}
	if topic == "架构" && forbidInfra.MatchString(advice) {
		return coreInfra
	}
	if forbidSQL.MatchString(strings.ToLower(advice)) {
		if topic == "分层" && features(advice)["handler"] {
			return handlerSQL
		}
		if topic == "架构" && rx("核心|领域").MatchString(advice) {
			return domainSQL
		}
	}
	return ""
}

func freezeEligible(tx *sql.Tx, e Event) error {
	rows, err := tx.Query(visible+` SELECT v.id,v.version,v.key,c.topic,c.advice FROM visible v LEFT JOIN m61_cards c ON c.rule=v.id WHERE active=1 AND NOT muted ORDER BY priority,v.key,v.id`, e.Root)
	if err != nil {
		return err
	}
	defer rows.Close()
	seen := map[string]bool{}
	for rows.Next() {
		var id, key string
		var version int
		var topic, advice sql.NullString
		if err = rows.Scan(&id, &version, &key, &topic, &advice); err != nil {
			return err
		}
		if seen[key] {
			continue
		}
		seen[key] = true
		family := opportunityFamily(topic.String, advice.String)
		if family != "" {
			if _, err = tx.Exec("INSERT OR IGNORE INTO m69_eligible VALUES(?,?,?,?,?)", e.Root, e.Turn, id, version, family); err != nil {
				return err
			}
		}
	}
	return rows.Err()
}

// A change of import boundary or a changed commit/effect function is
// sufficient to establish relevance. It does not establish compliance.
func captureOpportunities(tx *sql.Tx, e Event) error {
	pairs, err := codeChanges(tx, e, e.Turn)
	if err != nil {
		return err
	}
	var ordered []changePair
	for _, p := range pairs {
		ordered = append(ordered, p)
	}
	sort.Slice(ordered, func(i, j int) bool { return ordered[i].proof < ordered[j].proof })
	for _, p := range ordered {
		a, b := p.before, p.after
		record := func(family, reason string) error {
			_, err := tx.Exec("INSERT OR IGNORE INTO m69_facts VALUES(?,?,?,?,?)", e.Root, e.Turn, family, p.proof, reason)
			return err
		}
		for _, family := range []string{transactionEffect, handlerSQL, domainSQL, coreInfra} {
			if impact := b.Reverse[family]; newReverseImpact(p, family) {
				if err = record(family, fmt.Sprintf("reverse:%s:%d:%d", family, impact.Entries, impact.Depth)); err != nil {
					return err
				}
			}
			if graphSignal(family, p) || family == transactionEffect && b.Wrapped == "guarded" && a.Wrapped != b.Wrapped {
				if err = record(family, graphEvidence(family, p)); err != nil {
					return err
				}
			}
		}
		if b.Effect != "" && b.Effect != a.Effect {
			if err = record(transactionEffect, "commit-effect-change"); err != nil {
				return err
			}
		}
		for layer, family := range map[string]string{"handler": handlerSQL, "core": domainSQL} {
			if a.Boundary != b.Boundary && (b.Boundary == layer+"-sql" || a.Boundary == layer+"-sql" && b.Boundary == layer+"-clean") {
				if err = record(family, b.Boundary); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

type SemanticProof struct {
	LateState           string
	LateEmitted         bool
	LateFirst, LateLast int64
	Turn, Reason        string
	Event               int64
}

// Join against the exact historical approval, never retroactively apply
// today's visible rules to pre-approval or muted turns.
func loadOpportunities(tx *sql.Tx, root string, l *Lifecycle) error {
	rows, err := tx.Query(`SELECT e.rule,e.version,e.family,e.turn,coalesce(f.proof,d.first),coalesce(f.reason,'post-tool'),coalesce(d.state,''),coalesce(d.emitted,0),coalesce(d.first,0),coalesce(d.last,0)
 FROM m69_eligible e JOIN m5_tasks t USING(root,turn)
 LEFT JOIN m69_facts f USING(root,turn,family)
 LEFT JOIN m7_runs d ON d.root=e.root AND d.turn=e.turn AND d.rule=e.rule AND d.version=e.version
 WHERE (f.proof IS NOT NULL OR d.first IS NOT NULL) AND e.root=? AND t.started BETWEEN ? AND ?`, root, l.Since, l.Until)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id, family string
		var version int
		var p SemanticProof
		if err = rows.Scan(&id, &version, &family, &p.Turn, &p.Event, &p.Reason, &p.LateState, &p.LateEmitted, &p.LateFirst, &p.LateLast); err != nil {
			return err
		}
		for _, r := range l.Rules {
			if r.ID == id && r.Version == version && r.Recall != nil && r.Recall.Family == family {
				if !r.graphEligible && (strings.HasPrefix(p.Reason, "reverse:") || strings.HasPrefix(p.Reason, "graph:")) {
					continue
				}
				r.proofs[p.Turn] = p
			}
		}
	}
	return rows.Err()
}

func (r *LifeRule) opportunity(t *metrics.Task, v *metrics.RuleResult) bool {
	if r.Recall == nil || t.Arm == "off" || t.Started < r.eligibleSince {
		return false
	}
	if v != nil && v.Rule != "" && (v.Rule != r.ID || v.Version != r.Version) {
		return false
	}
	if r.Recall.Family == "" {
		return v != nil && (v.First != "" || v.Final != "")
	}
	p, ok := r.proofs[t.Turn]
	if ok {
		r.Recall.Proofs = append(r.Recall.Proofs, p)
		if p.LateEmitted {
			r.Recall.Secondary++
			if p.LateState == "fixed" && p.LateLast > p.LateFirst {
				r.Recall.Rechecked++
			}
		}
	}
	return ok
}

var skipOpportunity = rx("不要提醒|禁止提醒|无需提醒|不提醒|别提醒|不要注入|忽略经验|不使用经验")
