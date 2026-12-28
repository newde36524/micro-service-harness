package metrics

import (
	"fmt"
	"io"
	"strings"
)

// Count rule opportunities, not Stops. Unproved repairs never improve the
// numerator. The control arm is opt-in and cannot enter daily exposure rates.
type DocumentQuality struct {
	First, Final, Control              RateValue
	Unknown, ControlUnknown, Recovered int
}

func (d *DocumentQuality) observe(t *Task, key string, v *RuleResult) {
	if !strings.HasPrefix(key, "learned.norm.") || v.Rule == "" {
		return
	}
	control := t.Cohort == "trial" && t.Arm == "off" && !v.Shown
	if !control && (!v.Shown || !t.Emitted) {
		return
	}
	a := v.Audit
	if !t.Completed || a == nil || a.FirstProof <= 0 || (a.Initial != "consistent" && a.Initial != "diverged") || (control && a.Source != "control") {
		if control {
			d.ControlUnknown++
		} else {
			d.Unknown++
		}
		return
	}
	ok := a.Initial == "consistent"
	if control {
		d.Control.add(ok)
		return
	}
	fixed := !ok && a.Repair == "fixed" && a.LastProof > a.FirstProof
	d.First.add(ok)
	d.Final.add(ok || fixed)
	if fixed {
		d.Recovered++
	}
}
func (d DocumentQuality) print(w io.Writer, label string) {
	if d.First.Total+d.Control.Total+d.Unknown+d.ControlUnknown == 0 {
		return
	}
	fmt.Fprintf(w, "%s 文档经验 · 首次符合 %s，含复检确认符合 %s，修复新增符合 %d，未知 %d\n", label, d.First, d.Final, d.Recovered, d.Unknown)
	if d.Control.Total+d.ControlUnknown > 0 {
		fmt.Fprintf(w, "  关闭提醒对照 · 首次符合 %s，未知 %d\n", d.Control, d.ControlUnknown)
	}
}
