package metrics

import "testing"

func TestDynamicSummary(t *testing.T) {
	d := DynamicSummary{}
	for _, r := range []LateResult{
		{Emitted: true, Review: 1, First: 1, Last: 3, State: "fixed"},
		{Emitted: true, Review: 1, First: 1, Retry: 2, Last: 3, State: "fixed"},
		{Emitted: true, Review: 1, First: 1, Retry: 2, Last: 2, State: "fixed"},
		{Emitted: true, Review: 1, First: 1, Retry: 2, State: "unchanged"},
		{Emitted: true, State: "fixed"},
		{Emitted: true, Review: 1, State: "requested"},
		{State: "fixed"},
	} {
		d.observe(r)
	}
	if d.Delivered != 6 || d.Unconfirmed != 1 || d.Advisory != 1 || d.Requested != 3 || d.Immediate != 1 || d.AfterRetry != 1 || d.Failed != 1 || d.Unknown != 2 || d.RepairSuccess != (RateValue{2, 3}) {
		t.Fatal(d)
	}
}
