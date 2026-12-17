package state

import (
	"errors"
	"strings"
	"testing"
)

// PRODUCERS.md P5: the runner's rebase is a recorded act that names its new
// heads, and the line's owner is told, once a rebase, that the head it did
// not push is the runner's: from which head, onto which trunk, and why.
func TestTheRunnersRebaseIsToldToTheOwnerOnce(t *testing.T) {
	s := apply(t, New("trunk0", Config{Depth: 2}), cat(offerBy("ann", "a", "a1"), GateAccept{Line: "a"},
		LineChecked{Line: "a", Heads: []Head{"a1"}, Trunk: "trunk1", Conflict: "x.go"},
		HeadMoved{Line: "a", Change: "a", Head: "a2"})...)
	ev := Rebased{Line: "a", From: []Change{{ID: "a", Head: "a1"}}, To: []Change{{ID: "a", Head: "a2"}}, Trunk: "trunk1", Why: "trunk moved (x.go)"}
	next, fx, err := Next(s, ev)
	if err != nil {
		t.Fatal(err)
	}
	if len(fx) != 1 || fx[0].Kind != EffNotify || fx[0].Line != "a" || fx[0].Cause != CauseRebased || fx[0].To != "" {
		t.Fatalf("the owner is not told once, as advice: %+v", fx)
	}
	for _, want := range []string{"the runner", "a from a1 to a2", "trunk trunk1", "because trunk moved (x.go)", "never push over it"} {
		if !strings.Contains(fx[0].Reason, want) {
			t.Errorf("the notice does not say %q: %s", want, fx[0].Reason)
		}
	}
	if a := next.Lines["a"]; a.State != LineWaiting || a.Changes[0].Head != "a2" {
		t.Fatalf("the record moved the line: %s at %s", a.State, a.Changes[0].Head)
	}
}

// A rebase whose heads the line no longer holds (its owner pushed since, or
// a head-moved event was refused), or of a line that is spent, tells
// nobody: the notice is of the heads the line has.
func TestARebaseTheLineNoLongerHoldsTellsNobody(t *testing.T) {
	base := apply(t, New("trunk0", Config{Depth: 2}), cat(offerBy("ann", "a", "a1"), GateAccept{Line: "a"})...)
	ev := Rebased{Line: "a", From: []Change{{ID: "a", Head: "a1"}}, To: []Change{{ID: "a", Head: "a2"}}, Trunk: "trunk1"}

	moved := apply(t, base, HeadMoved{Line: "a", Change: "a", Head: "a3"})
	if _, fx, err := Next(moved, ev); err != nil || len(fx) != 0 {
		t.Fatalf("a rebase to a2 of a line at a3: %v, %v", fx, err)
	}
	unmoved := base // the head-moved event was refused: still at a1
	if _, fx, err := Next(unmoved, ev); err != nil || len(fx) != 0 {
		t.Fatalf("a rebase to a2 of a line still at a1: %v, %v", fx, err)
	}
	gone := apply(t, apply(t, base, HeadMoved{Line: "a", Change: "a", Head: "a2"}), Withdraw{Line: "a"})
	if _, fx, err := Next(gone, ev); err != nil || len(fx) != 0 {
		t.Fatalf("a rebase of a withdrawn line: %v, %v", fx, err)
	}
	if _, _, err := Next(base, Rebased{Line: "a", To: []Change{{ID: "a", Head: "a2"}}, Trunk: "trunk1"}); !errors.Is(err, ErrReason) {
		t.Fatalf("a rebase that names no old head: %v", err)
	}
	if _, _, err := Next(base, Rebased{Line: "zz", From: ev.From, To: ev.To, Trunk: "trunk1"}); err == nil {
		t.Fatal("a rebase of no line was taken")
	}
}
