package state

import "testing"

func returns(t *testing.T, s State, want map[string]int) {
	t.Helper()
	for id, n := range want {
		if got := s.Lines[LineID(id)].Returns; got != n {
			t.Fatalf("line %s's returns are %d, want %d", id, got, n)
		}
	}
}

// A line's returns count its charges since its first offer
// (docs/configurable-policy.md §3): a train's charge (L17) and the line
// check's (L33) raise them; a new offer, a requeue by hand and another
// line's charge do not change them.
func TestReturnsCountChargesAndNothingElse(t *testing.T) {
	s := apply(t, New("trunk0", Config{Depth: 2}), cat(ready("a", "b"), testing_("t1", "a", "b"),
		CIFailed{Train: "t1", Blamed: ids("a"), Evidence: "a's test fails"})...)
	returns(t, s, map[string]int{"a": 1, "b": 0})
	s = apply(t, s, offerBy("", "a", "a2"), GateAccept{Line: "a"})
	returns(t, s, map[string]int{"a": 1})
	s = apply(t, s, LineChecked{Line: "a", Heads: []Head{"a2"}, Trunk: "trunk0", Evidence: "a's test fails"})
	returns(t, s, map[string]int{"a": 2})
	s = apply(t, s, offerBy("", "a", "a3"), GateAccept{Line: "a"}, RequeueByHand{Line: "a", Reason: "start again"})
	returns(t, s, map[string]int{"a": 2, "b": 0})
}
