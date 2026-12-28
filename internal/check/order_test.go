package check

import "testing"

// TestSequence requires distinct tool boundaries and complete attribution.
func TestSequence(t *testing.T) {
	p := Profile{Generated: map[string]string{"g": "s"}}
	for _, tc := range []struct {
		first snapshot
		want  string
	}{
		{snapshot{"s": "1", "g": "0"}, "source-first"},
		{snapshot{"s": "0", "g": "1"}, "output-first"},
		{snapshot{"s": "1", "g": "1"}, "unknown"},
	} {
		base := snapshot{"s": "0", "g": "0"}
		state := task{Base: base, Seen: base}
		final := snapshot{"s": "1", "g": "1"}
		for _, now := range []snapshot{tc.first, final} {
			state.observeOrder(p, now)
			state.Seen = now
		}
		if got := state.sequence(p, final); got != tc.want {
			t.Fatal(got, tc.want)
		}
		state.Uncertain = true
		if state.sequence(p, final) != "" {
			t.Fatal("concurrent edits")
		}
	}
}
