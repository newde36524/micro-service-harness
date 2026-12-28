package metrics

import "testing"

func TestDocumentQuality(t *testing.T) {
	var d DocumentQuality
	task := &Task{Completed: true, Emitted: true}
	key := "learned.norm.example"
	for _, tc := range []struct {
		state string
		last  int64
	}{{"passed", 4}, {"fixed", 9}, {"fixed", 4}, {"failed", 8}, {"unknown", 4}, {"requested", 4}} {
		d.observe(task, key, &RuleResult{Rule: "r", Shown: true, Audit: auditResult("audit", tc.state, 4, tc.last)})
	}
	d.observe(&Task{Cohort: "trial", Arm: "off", Completed: true}, key, &RuleResult{Rule: "r", Audit: auditResult("control", "passed", 1, 1)})
	if d.First != (RateValue{1, 5}) || d.Final != (RateValue{2, 5}) || d.Control != (RateValue{1, 1}) || d.Recovered != 1 || d.Unknown != 1 {
		t.Fatal(d)
	}
}
