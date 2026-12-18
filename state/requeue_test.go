package state

import "testing"

// A requeue by hand of a returned line tells its owner in the same act
// (L37), with the state the line went to and cause requeue-by-hand, so that
// a notify hook can undo what it did on the return before the line rides.
func TestRequeueByHandTellsTheOwner(t *testing.T) {
	s := apply(t, New("trunk0", Config{Depth: 2}), cat(ready("a", "b"), testing_("t1", "a", "b"),
		CIFailed{Train: "t1", Blamed: ids("a"), Evidence: "a's test fails"})...)
	next, fx, err := Next(s, RequeueByHand{Line: "a", Reason: "the outage, not a's"})
	if err != nil {
		t.Fatal(err)
	}
	if l := next.Lines["a"]; l.State != LineWaiting {
		t.Fatalf("line a is %s", l.State)
	}
	n := hasEffect(fx, EffNotify)
	if n == nil || n.Line != "a" || n.To != LineWaiting.String() || n.Cause != CauseByHand {
		t.Fatalf("the owner is not told of the requeue: %+v", fx)
	}
}

// A line the requeue puts into a park is told once, by the park's own
// notice, with the same cause; a line that does not move is not told.
func TestRequeueByHandIntoAParkTellsOnce(t *testing.T) {
	s := apply(t, New("trunk0", Config{Depth: 2}), cat(ready("a"), testing_("t1", "a"),
		CIFailed{Train: "t1", Blamed: ids("a"), Evidence: "e"}, allPark)...)
	_, fx, err := Next(s, RequeueByHand{Line: "a", Reason: "r"})
	if err != nil {
		t.Fatal(err)
	}
	var told []Effect
	for _, e := range fx {
		if e.Kind == EffNotify {
			told = append(told, e)
		}
	}
	if len(told) != 1 || told[0].To != LineParked.String() || told[0].Cause != CauseByHand {
		t.Fatalf("told %+v", told)
	}
	w := apply(t, New("trunk0", Config{Depth: 2}), ready("a")...)
	if _, fx, err = Next(w, RequeueByHand{Line: "a", Reason: "r"}); err != nil {
		t.Fatal(err)
	}
	if n := hasEffect(fx, EffNotify); n != nil {
		t.Fatalf("a waiting line was told: %+v", n)
	}
}
