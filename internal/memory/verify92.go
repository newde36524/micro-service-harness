package memory

import (
	"bytes"
	"maps"
	"path"
	"strings"
	"time"
)

const queued92 = "[harness-m9] 已自动生成投递恢复测试，后台复检中。"
const recovered92 = "h92:rollback=1 retry=1 pending=1 rejected=1 crash=1 recovered=1 replay=1 queued=1"

// Inject a generated test only in the disposable package snapshot.
func (s *Store) verify92(e Event, j branchJob, b testBundle, broken bool) (string, string, map[string]string) {
	var kind string
	if err := s.QueryRow("SELECT kind FROM m90_sites WHERE root=? AND session=? AND turn=? AND kind IN ('outbox.replay','outbox.scan-consume','outbox.schedule','lease.fencing')", e.Root, e.Session, j.turn).Scan(&kind); err != nil {
		return "unknown", "kind", nil
	}
	results := map[string]string{kind: "unknown"}
	var p plan92
	var fp plan95
	if kind == kind95 {
		fp = detect95(b.files[b.target])
		if !fp.ready() || fp.broken() {
			return "unverified", "missing lease contract", results
		}
	} else {
		p = discover92(b)
		if !p.ready() || p.broken || (p.model.inbox != "") != (kind != "outbox.replay") || (kind == "outbox.schedule") != p.model.scheduled {
			return "unverified", "missing replay contract", results
		}
	}
	output := path.Join(b.pkg, path.Base(j.output))
	if b.files[output] != nil || b.suite != j.suite || (!broken && j.code != b.code) {
		return "stale", "unexpected edits", results
	}
	var altered bool
	if err := s.QueryRow("SELECT EXISTS(SELECT 1 FROM m6_changes WHERE root=? AND session=? AND turn=? AND proof>? AND json_extract(after,'$.PathID')<>?)", e.Root, e.Session, j.turn, j.first, branchHash([]byte(j.file))).Scan(&altered); err != nil || altered {
		return "stale", "unrelated edits", results
	}
	if kind == kind95 {
		b.files[output] = []byte(strings.NewReplacer("@PKG@", fp.pkg, "@TEST@", j.name()).Replace(recovery95))
	} else {
		b.files[output] = p.render(j.name())
	}
	if p.model.scheduled {
		helper := path.Join(b.pkg, "harness94workers_test.go")
		if b.files[helper] != nil {
			return "stale", "worker path in use", results
		}
		b.files[helper] = p.expand(recovery94, j.name())
	}
	deadline := time.Now().Add(150 * time.Second)
	env, cleanup, err := start91()
	defer cleanup()
	if err != nil {
		return "unavailable", err.Error(), results
	}
	b.liveEnv = env
	first, second, proof, prefix := "ack", "identity", recovered92, "h92:"
	if p.model.inbox != "" {
		first, second, proof, prefix = "scan", "receipt", "h93:archived=1 retries=1 ticks=2 published=1 deliveries=3 receipts=1 applied=17 rollback=1", "h93:"
	}
	metrics := ""
	if kind == kind95 {
		first, second, proof, prefix = "renew", "fence", proof95, "h95:"
	}
	if p.model.scheduled {
		first, second, proof, prefix = "split", "identity", proof94, "h94:"
	}
	for i, mode := range []string{"", first, second, ""} {
		if time.Until(deadline) <= 0 {
			return "unknown", "deadline", results
		}
		name := j.name()
		if i == 0 {
			name = ""
		}
		b.probe92 = mode
		var raw []byte
		probe := b
		if kind == kind95 && mode != "" {
			probe.files = maps.Clone(b.files)
			probe.files[b.target] = fp.mutate(b.files[b.target], mode)
		}
		r := runGoTrace(probe, name, time.Until(deadline), nil, &raw)
		if name == "" && r.State == "pass" {
			r = namedEvidence(raw, j.name())
		}
		if mode == "" {
			if kind == kind95 {
				metrics = string(rx("h95 duration_ms=[0-9]+ ttl_ms=[0-9]+ refreshes=[0-9]+ old=[0-9]+ new=[0-9]+").Find(raw))
				if metrics == "" {
					return "failed", "missing long task evidence", results
				}
			}
			if p.model.scheduled {
				metrics = string(rx("h94 ttl_ms=[0-9]+ takeover_ms=[0-9]+ ticks_a=[0-9]+ ticks_b=[0-9]+").Find(raw))
				if metrics == "" {
					return "failed", "missing lease evidence", results
				}
			}
			if r.State != "pass" || !bytes.Contains(raw, []byte(proof)) {
				return "failed", "recovery control", results
			}
		} else if r.State != "fail" || !r.asserted || !bytes.Contains(raw, []byte(prefix+mode)) {
			return "partial", "undetected " + mode, results
		}
	}
	after, err := readBundle(e.Dir, j.file)
	if err != nil || after.code != b.code || after.suite != b.suite {
		return "stale", "drift", results
	}
	results[kind] = "detected"
	return "verified", proof + " " + first + "=detected " + second + "=detected " + metrics, results
}
