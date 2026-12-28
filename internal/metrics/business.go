package metrics

import (
	"fmt"
	"io"
)

// Runtime test results have their own denominator. They do not turn a static
// unknown into a verified assertion about unrelated execution paths.
type BusinessQuality struct {
	First, Final, Repair         RateValue
	Unknown, Pending, Unverified int
}

func (b *BusinessQuality) observe(state string) {
	switch state {
	case "passed", "skipped", "requested", "fixed", "failed", "unchanged", "unverified":
		b.First.add(state == "passed")
		b.Final.add(state == "passed" || state == "fixed")
		if state != "passed" && state != "skipped" {
			b.Repair.add(state == "fixed")
		}
		if state == "requested" {
			b.Pending++
		}
		if state == "unchanged" || state == "unverified" {
			b.Unverified++
		}
	default:
		b.Unknown++
	}
}
func (b BusinessQuality) print(w io.Writer, label string) {
	if b.First.Total+b.Unknown == 0 {
		return
	}
	fmt.Fprintf(w, "%s 业务测试 · 首次通过 %s，含复检通过 %s，自动修复 %s，初检未知 %d，待复检 %d，复检证据不足 %d\n", label, b.First, b.Final, b.Repair, b.Unknown, b.Pending, b.Unverified)
}
