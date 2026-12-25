package state

import (
	"testing"
)

func cancels(fx []Effect, train TrainID) bool {
	for _, e := range fx {
		if e.Kind == EffCancelRun && e.Train == train {
			return true
		}
	}
	return false
}

// A train is judged at its first decisive failure, and the rest of its run
// is cancelled (docs/queue-as-bag.md §6): when it waits at J1, and when its
// failure is kept behind a train ahead.
func TestADecidedRedTrainsRunIsCancelled(t *testing.T) {
	s := apply(t, New("trunk0", Config{Depth: 3}), cat(ready("a", "b", "c"), testing_("t1", "a", "b"), testing_("t2", "c"))...)
	_, fx, err := Next(s, CIFailed{Train: "t2", Blamed: ids("c"), Evidence: "c's test fails"})
	if err != nil || !cancels(fx, "t2") {
		t.Fatalf("a kept failure's run is not cancelled: %v %v", err, fx)
	}
	_, fx, err = Next(s, CIFailed{Train: "t1", Evidence: "a test fails"})
	if err != nil || !cancels(fx, "t1") {
		t.Fatalf("the run of a train at J1 is not cancelled: %v %v", err, fx)
	}
}
