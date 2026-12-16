package state

import (
	"errors"
	"strings"
	"testing"
)

// A line that conflicts with the base of a train built on the train ahead
// conflicts with a line that rides: trunk, or a line of a train ahead. It
// waits for the chain to change (row L41): it joins no train while the train
// it was built behind is live, and is not tried again at every assembly.
// Seen live: one line left out of every assembly, 910 times in three hours,
// while the line it conflicted with rode ahead of it.
func TestAConflictWithARidingLineWaitsForTheChain(t *testing.T) {
	s := apply(t, New("trunk0", Config{Depth: 3}), cat(ready("a", "b", "c"), built("t1", "a"), assemble("t2", "b", "c"))...)
	next, fx, err := Next(s, trunkConflict("t2", "b"))
	if err != nil {
		t.Fatal(err)
	}
	b := next.Lines["b"]
	switch {
	case b.State != LineWaiting || b.Cause != CauseBehind:
		t.Fatalf("line b is %s (%s), want waiting (%s)", b.State, b.Cause, CauseBehind)
	case b.BlockedBy != "t1" || b.Blocked == "":
		t.Fatalf("line b waits on %q (%q), want train t1 with a reason", b.BlockedBy, b.Blocked)
	case b.Conflict != "":
		t.Fatalf("line b is in conflict with trunk, which it may merge onto: %q", b.Conflict)
	case b.Count != 1:
		t.Fatalf("line b counts %d cycles, want the one it did not cause", b.Count)
	case hasEffect(fx, EffRebase) != nil:
		t.Fatalf("a conflict with a riding line asked for a rebase: %v", fx)
	}
	if next.CanRide(b, nil) {
		t.Fatal("a line waiting for the chain can ride")
	}
	// The train it was left out of goes on without it; the next assembly
	// can't take it, however often it is tried.
	next = apply(t, next, Built{Train: "t2", Head: "h-t2"})
	for _, tr := range []string{"t3", "t4", "t5"} {
		if _, _, err := Next(next, assemble(tr, "b")); !errors.Is(err, ErrJoin) {
			t.Fatalf("train %s took a line waiting for the chain: %v", tr, err)
		}
	}
	if err := Check(next); len(err) > 0 {
		t.Fatal(err)
	}
}

// When the train it waits on lands, trunk is exactly the head the line did
// not merge onto: the conflict is with trunk, with no test needed, and goes
// the way of row L40 in that step (row L47). It is not tried in another
// train first, and never waits on a second train for the same conflict.
// Seen live: two lines left out of every train for three hours, each time
// behind the train ahead, in conflict with trunk all along, with no rebase
// asked and no return to their owners.
func TestTheTrainALineWaitedOnLandsAndTheConflictIsWithTrunk(t *testing.T) {
	s := apply(t, New("trunk0", Config{Depth: 3}), cat(ready("a", "b", "c"), built("t1", "a"), assemble("t2", "b"), trunkConflict("t2", "b"), built("t3", "c"))...)
	s = apply(t, s, Opened{Train: "t1", PR: "pr-t1", Head: "h-t1"}, CIPassed{Train: "t1", Head: "h-t1"})
	next, fx, err := Next(s, verify(s, "t1"))
	if err != nil {
		t.Fatal(err)
	}
	next, fx, err = Next(next, PushOK{Train: "t1"})
	if err != nil {
		t.Fatal(err)
	}
	b := next.Lines["b"]
	switch {
	case b.BlockedBy != "" || b.Blocked != "" || b.BlockedWhy != "":
		t.Fatalf("line b still waits on %q (%q) after train t1 landed", b.BlockedBy, b.Blocked)
	case b.State != LineWaiting || b.Cause != CauseAheadLanded:
		t.Fatalf("line b is %s (%s), want waiting (%s)", b.State, b.Cause, CauseAheadLanded)
	case b.Conflict == "" || b.ConflictOn != "h-t1":
		t.Fatalf("line b is not in conflict with the trunk that train t1 made: %q on %q", b.Conflict, b.ConflictOn)
	case b.Count != 1:
		t.Fatalf("line b counts %d cycles, want the one of its leave-out", b.Count)
	case hasEffect(fx, EffRebase) == nil:
		t.Fatalf("the landing asked for no rebase of line b: %v", fx)
	case next.CanRide(b, nil):
		t.Fatal("a line in conflict with trunk can ride")
	}
	// Train t3 still rides ahead: the line joins no train behind it, and
	// waits on no second train.
	if _, _, err := Next(next, assemble("t4", "b")); !errors.Is(err, ErrJoin) {
		t.Fatalf("a train took a line in conflict with trunk: %v", err)
	}
	if err := Check(next); len(err) > 0 {
		t.Fatal(err)
	}
	// The runner can't rebase it: it goes back to its owner, uncharged,
	// once (L36).
	next = apply(t, next, RebaseFailed{Line: "b", Reason: "a conflict that needs a person"})
	if b := next.Lines["b"]; b.State != LineReturned || b.Cause != CauseConflict || len(b.ChargedAt) != 0 {
		t.Fatalf("line b is %s (%s), charged at %v; want returned, uncharged", b.State, b.Cause, b.ChargedAt)
	}
}

// A line left out behind a train that the builder found in conflict with
// trunk alone does not wait for that train: the conflict is with trunk
// whatever rides ahead, and goes the way of row L40 at once (row L46).
// While trains are always built on a train ahead, this is the only way a
// conflict with trunk found at assembly reaches the rebase and the owner.
func TestATrunkConflictFoundBehindATrainDoesNotWaitForIt(t *testing.T) {
	s := apply(t, New("trunk0", Config{Depth: 2}), cat(ready("a", "b"), built("t1", "a"), assemble("t2", "b"))...)
	lo := trunkConflict("t2", "b").(LeaveOut)
	lo.Trunk = true
	next, fx, err := Next(s, lo)
	if err != nil {
		t.Fatal(err)
	}
	b := next.Lines["b"]
	switch {
	case b.State != LineWaiting || b.Cause != CauseTrunkBehind:
		t.Fatalf("line b is %s (%s), want waiting (%s)", b.State, b.Cause, CauseTrunkBehind)
	case b.BlockedBy != "" || b.Blocked != "":
		t.Fatalf("line b waits on train %q for a conflict that is with trunk", b.BlockedBy)
	case b.Conflict == "" || b.ConflictOn != "trunk0":
		t.Fatalf("line b is not in conflict with trunk: %q on %q", b.Conflict, b.ConflictOn)
	case b.Count != 0:
		t.Fatalf("line b counts %d cycles for a conflict with trunk, want none", b.Count)
	case hasEffect(fx, EffRebase) == nil:
		t.Fatalf("no rebase was asked for: %v", fx)
	}
	if err := Check(next); len(err) > 0 {
		t.Fatal(err)
	}
	// Train t1 ending changes nothing for it: it does not wait on it.
	next = apply(t, next, Abort{Train: "t1", Reason: "by hand"})
	if b := next.Lines["b"]; b.Conflict == "" || next.CanRide(b, nil) {
		t.Fatalf("line b lost its conflict with trunk when train t1 ended: %q", b.Conflict)
	}
}

// When the train ahead ends without landing, the riding line it conflicted
// with is gone from the chain, and the line is tried again.
func TestALineWaitingForTheChainIsTriedWhenTheTrainAheadFails(t *testing.T) {
	s := apply(t, New("trunk0", Config{Depth: 2}), cat(ready("a", "b"), built("t1", "a"), assemble("t2", "b"), trunkConflict("t2", "b"))...)
	s = apply(t, s, Abort{Train: "t1", Reason: "by hand"})
	if b := s.Lines["b"]; b.BlockedBy != "" || !s.CanRide(b, nil) {
		t.Fatalf("line b still waits on %q after train t1 ended", b.BlockedBy)
	}
	apply(t, s, assemble("t3", "b"))
}

// A push to the line ends its wait: the new head may merge.
func TestAPushEndsTheWaitForTheChain(t *testing.T) {
	s := apply(t, New("trunk0", Config{Depth: 2}), cat(ready("a", "b"), built("t1", "a"), assemble("t2", "b"), trunkConflict("t2", "b"),
		HeadMoved{Line: "b", Change: "b", Head: "b2"})...)
	if b := s.Lines["b"]; b.BlockedBy != "" {
		t.Fatalf("line b still waits on %q after a push", b.BlockedBy)
	}
	apply(t, s, assemble("t3", "b"))
}

// A starving line that waits for the chain blocks nothing: it is not forced,
// and other lines ride.
func TestAStarvingLineWaitingForTheChainBlocksNothing(t *testing.T) {
	s := apply(t, New("trunk0", Config{Depth: 3}), cat(ready("a", "b", "c"), built("t1", "a"), assemble("t2", "b"), trunkConflict("t2", "b"),
		Starving{Line: "b", Why: "12h"})...)
	if f := s.Forced(); f != "" {
		t.Fatalf("line %s is forced while it waits for the chain", f)
	}
	apply(t, s, assemble("t3", "c"))
}

// status shows what the line waits for.
func TestAWaitForTheChainSaysWhatItWaitsFor(t *testing.T) {
	s := apply(t, New("trunk0", Config{Depth: 2}), cat(ready("a", "b"), built("t1", "a"), assemble("t2", "b"), trunkConflict("t2", "b"))...)
	if w := s.Lines["b"].Blocked; !strings.Contains(w, "t1") || !strings.Contains(w, "x.go") {
		t.Fatalf("the wait does not name the train and the conflict: %q", w)
	}
}
