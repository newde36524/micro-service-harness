package check

// observeOrder compares distinct completed tool calls, never command text.
// Multiple output edits retain the weakest observed ordering.
func (t *task) observeOrder(p Profile, now snapshot) {
	if t.Order == nil {
		t.Order = map[string]string{}
	}
	for gen := range p.Generated {
		src := p.sourceFor(gen, t.Seen, now, t.Tracking.Problems)
		if t.Seen[src] == now[src] {
			src = p.sourceFor(gen, t.Base, now, t.Tracking.Problems)
		}
		if t.Seen[gen] == now[gen] {
			if t.Seen[src] != now[src] && t.Order[gen] == "source-first" {
				t.Order[gen] = "source-revised"
			}
			continue
		}
		switch {
		case t.Order[gen] == "output-first":
			continue
		case t.Seen[src] != now[src]:
			t.Order[gen] = "same-call"
		case now[src] == t.Base[src] || now[src] == "missing":
			t.Order[gen] = "output-first"
		case t.Order[gen] == "":
			t.Order[gen] = "source-first"
		}
	}
}

// sequence reports the weakest evidence among all changed outputs.
func (t task) sequence(p Profile, now snapshot) string {
	if t.Skip || t.Uncertain || t.Pending != "" || digest(t.Seen) != digest(now) {
		return ""
	}
	result := ""
	for gen := range p.Generated {
		if t.Base[gen] == now[gen] || now[gen] == "missing" {
			continue
		}
		if t.Tracking.Problems[gen] != "" || t.Tracking.Problems[p.sourceFor(gen, t.Base, now, t.Tracking.Problems)] != "" {
			return "unknown"
		}
		switch t.Order[gen] {
		case "output-first":
			return "output-first"
		case "source-first":
			if result == "" {
				result = "source-first"
			}
		default:
			result = "unknown"
		}
	}
	return result
}
