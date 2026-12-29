package metrics

import "testing"

func TestDaily(t *testing.T) {
	task := &Task{Turn: "one", Cohort: "live", Started: 1, Completed: true, Emitted: true, Rules: map[string]*RuleResult{Consumer: {Shown: true, Verdict: "verified"}}, LastTest: "pass", Collection: &Collection{Origin: "desktop", State: "complete"}}
	helper := *task
	helper.Collection = &Collection{Origin: "likely_auxiliary", State: "shutdown"}
	missing := *task
	missing.Collection = nil
	trial := *task
	trial.Cohort = "trial"
	s := summarize([]*Task{task, &helper, &missing, &trial}, 0, 2)
	if got := s.Daily[Consumer]; got != (Daily{Raw: 3, Auxiliary: 1, Incomplete: 1, Delivered: 1, Observed: 1, Supported: 1, Tested: 1}) {
		t.Fatal(got)
	}
}
