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

// A line's TrainReturns counts the charges of trains it rode, in CI or
// pre-flight, and not those of its own line check (Roland, 26 Dec): a red
// line check says how it fares alone on trunk, nothing of how it fares in
// company, which is what solo_after_returns is for. Returns counts both,
// as before, and a new offer keeps both.
func TestOnlyATrainsChargeCountsAsATrainReturn(t *testing.T) {
	s := apply(t, New("trunk0", Config{Depth: 2}), offerBy("ann", "a", "a1"), GateAccept{Line: "a"},
		LineChecked{Line: "a", Heads: []Head{"a1"}, Trunk: "trunk0", Evidence: "a's test fails"})
	want := func(state LineState, returns, train int) {
		t.Helper()
		if l := s.Lines["a"]; l.State != state || l.Returns != returns || l.TrainReturns != train {
			t.Fatalf("a is %s with %d returns, %d by a train; want %s, %d and %d", l.State, l.Returns, l.TrainReturns, state, returns, train)
		}
	}
	want(LineReturned, 1, 0)
	s = apply(t, s, offerBy("ann", "a", "a2"), GateAccept{Line: "a"},
		LineChecked{Line: "a", Heads: []Head{"a2"}, Trunk: "trunk0", Evidence: "a's test fails"})
	want(LineReturned, 2, 0)
	s = apply(t, s, cat(offerBy("ann", "a", "a3"), GateAccept{Line: "a"}, testing_("t1", "a"),
		CIFailed{Train: "t1", Blamed: ids("a"), Evidence: "a's test fails in CI"})...)
	want(LineReturned, 3, 1)
	s = apply(t, s, offerBy("ann", "a", "a4"), GateAccept{Line: "a"}, assemble("t2", "a"),
		PreflightFailed{Train: "t2", Blamed: ids("a"), Evidence: "a fails pre-flight"})
	want(LineReturned, 4, 2)
	s = apply(t, s, offerBy("ann", "a", "a5"), GateAccept{Line: "a"})
	want(LineWaiting, 4, 2)
}
