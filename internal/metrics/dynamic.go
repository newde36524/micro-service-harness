package metrics

import (
	"fmt"
	"io"
)

type LateResult struct {
	Rule, State                string
	Emitted                    bool
	Review, First, Last, Retry int64
}

type DynamicSummary struct {
	Delivered, Unconfirmed, Advisory, Requested, Immediate, AfterRetry, Failed, Unknown int
	RepairSuccess                                                                       RateValue
}

// Only a later linked proof contributes a successful repair. Advice-only
// exposure is measured separately and never treated as a repair request.
func (d *DynamicSummary) observe(r LateResult) {
	if !r.Emitted {
		d.Unconfirmed++
		return
	}
	d.Delivered++
	if r.Review == 0 {
		d.Advisory++
		return
	}
	if r.Retry > 0 {
		d.Requested++
	}
	switch {
	case r.State == "fixed" && r.First > 0 && r.Last > r.First && r.Retry == 0:
		d.Immediate++
		d.RepairSuccess.add(true)
	case r.State == "fixed" && r.Retry > r.First && r.Last > r.Retry:
		d.AfterRetry++
		d.RepairSuccess.add(true)
	case r.State == "failed" || r.State == "unchanged":
		d.Failed++
		d.RepairSuccess.add(false)
	default:
		d.Unknown++
	}
}
func (d DynamicSummary) print(w io.Writer, label string) {
	fmt.Fprintf(w, "%s M7 二次输出 %d，仅提醒 %d，首次 Stop 前修复 %d，请求续跑 %d，续跑修复 %d，未修复 %d，待确认 %d，输出未确认 %d，可判定修复率 %s\n", label, d.Delivered, d.Advisory, d.Immediate, d.Requested, d.AfterRetry, d.Failed, d.Unknown, d.Unconfirmed, d.RepairSuccess)
}
