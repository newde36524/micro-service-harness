package metrics

import (
	"fmt"
	"io"
	"sort"
)

// Daily counts rule-turns, not sessions. Only reliably completed desktop
// tasks contribute execution evidence. Absence of evidence is not a failure.
type Daily struct {
	Raw, Auxiliary, Incomplete, Delivered, Observed, Supported, Tested, Repaired int
}

func (s *Summary) daily(t *Task) {
	if t.Cohort != "live" {
		return
	}
	for key, r := range t.Rules {
		if !r.Shown {
			continue
		}
		d := s.Daily[key]
		d.Raw++
		c := t.Collection
		switch {
		case c != nil && (c.Origin == "auxiliary" || c.Origin == "likely_auxiliary"):
			d.Auxiliary++
		case c == nil || !t.Completed || !t.Emitted || c.State != "complete" || (c.Origin != "desktop" && c.Origin != "desktop_command"):
			d.Incomplete++
		default:
			d.Delivered++
			switch r.Verdict {
			case "verified", "source-first", "consistent", "check-observed":
				d.Observed++
				d.Supported++
			case "retest-failed", "retest-observed", "output-first", "diverged", "missing-receipt", "test-failed", "pair-only":
				d.Observed++
			}
			if r.Verdict == "verified" && key == Consumer && t.LastTest == "pass" {
				d.Tested++
			}
			if a := r.Audit; a != nil && a.Repair == "fixed" && a.LastProof > a.FirstProof && a.FirstProof > 0 {
				d.Repaired++
			}
		}
		s.Daily[key] = d
	}
}

func (s Summary) dailyLines(w io.Writer, label string) {
	keys := make([]string, 0, len(s.Daily))
	for k := range s.Daily {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, key := range keys {
		d := s.Daily[key]
		fmt.Fprintf(w, "%s 日常 %s 选中 %d，辅助或疑似 %d，未确认 %d，完整任务输出 %d，行为可观察 %d，支持 %d，调用方测试通过 %d，语义修复复检成功 %d\n", label, key, d.Raw, d.Auxiliary, d.Incomplete, d.Delivered, d.Observed, d.Supported, d.Tested, d.Repaired)
	}
}
