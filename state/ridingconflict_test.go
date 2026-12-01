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

// When the train ahead lands, trunk moves, and the line is tried again: a
// conflict that remains is with trunk, and goes the way of row L40.
func TestALineWaitingForTheChainIsTriedWhenTheTrainAheadLands(t *testing.T) {
	s := apply(t, New("trunk0", Config{Depth: 2}), cat(ready("a", "b"), built("t1", "a"), assemble("t2", "b"), trunkConflict("t2", "b"))...)
	s = apply(t, s, Opened{Train: "t1", PR: "pr-t1", Head: "h-t1"}, CIPassed{Train: "t1", Head: "h-t1"})
	s = apply(t, s, verify(s, "t1"), PushOK{Train: "t1"})
	b := s.Lines["b"]
	if b.BlockedBy != "" || b.Blocked != "" || !s.CanRide(b, nil) {
		t.Fatalf("line b still waits on %q (%q) after train t1 landed", b.BlockedBy, b.Blocked)
	}
	s = apply(t, s, assemble("t3", "b"), trunkConflict("t3", "b"))
	if b := s.Lines["b"]; b.Conflict == "" || b.ConflictOn != "h-t1" || b.Cause != CauseConflict {
		t.Fatalf("line b, conflicting with trunk, is not in conflict: %q on %q (%s)", b.Conflict, b.ConflictOn, b.Cause)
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
