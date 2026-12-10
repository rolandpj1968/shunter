package state

import (
	"errors"
	"slices"
	"testing"
)

// stackLanded is a gated queue in which line b, stacked on line a, waits
// with a green line check taken with a beneath it and one cycle counted,
// and line a has landed alone.
func stackLanded(t *testing.T) State {
	t.Helper()
	s := checkedQueue(t, cat(ready("a"), stacked("b", "a"), GateAccept{Line: "b"}, pass("a", "a1"), pass("b", "b1"),
		assemble("t1", "a", "b"), LeaveOut{Train: "t1", Line: "b", Reason: "past the cap"},
		Built{Train: "t1", Head: "h-t1"}, Opened{Train: "t1", PR: "pr-t1", Head: "h-t1"}, CIPassed{Train: "t1", Head: "h-t1"})...)
	return andThen(t, s, verify(s, "t1"), PushOK{Train: "t1"})
}

// andThen applies events to a state, checking every invariant and step.
func andThen(t *testing.T, s State, evs ...Event) State {
	t.Helper()
	for _, ev := range evs {
		next, fx, err := Next(s, ev)
		if err != nil {
			t.Fatalf("%s refused: %v", Name(ev), err)
		}
		if errs := append(Check(next), CheckStep(s, next, fx)...); len(errs) > 0 {
			t.Fatalf("after %s: %v", Name(ev), errs)
		}
		s = next
	}
	return s
}

// A line stacked on a line that lands is re-targeted onto trunk in place
// (row L42), once the forge declares it on trunk. It is the same line: its
// age, its count and its green line check stay, since its check ran with
// its base beneath it and the base's landing is trunk moving, which ends no
// verdict (§5.4). It is not stale, and assembly takes it with no new check.
// Seen live: the line was stale ("it targets trunk on the forge, not a
// change of line a"), and only withdrawing it and offering it again, as a
// new line that checked again, cleared it.
func TestALineWhoseBaseLandedIsRetargetedInPlace(t *testing.T) {
	s := stackLanded(t)
	before := *s.Lines["b"]
	if before.Count != 1 || !before.CheckCurrent() || s.Lines["a"].State != LineLanded {
		t.Fatalf("setup: b counts %d, checked %v; a is %s", before.Count, before.CheckCurrent(), s.Lines["a"].State)
	}
	// A reading before the re-target found it stale: the re-target clears it.
	s = andThen(t, s, Stale{Line: "b", Reason: "it targets trunk on the forge, not a change of line a, the line it was offered behind: offer it again"})
	next, fx, err := Next(s, Retarget{Line: "b", Base: "a"})
	if err != nil {
		t.Fatal(err)
	}
	if errs := append(Check(next), CheckStep(s, next, fx)...); len(errs) > 0 {
		t.Fatal(errs)
	}
	b := next.Lines["b"]
	switch {
	case b.State != LineWaiting || b.Cause != CauseRetarget:
		t.Fatalf("line b is %s (%s), want waiting (%s)", b.State, b.Cause, CauseRetarget)
	case b.Base != "":
		t.Fatalf("line b is still stacked on %q", b.Base)
	case b.Stale != "":
		t.Fatalf("line b is still stale: %q", b.Stale)
	case b.Seq != before.Seq || b.Count != before.Count || b.Owner != before.Owner:
		t.Fatalf("line b is age %d count %d owner %q, was %d %d %q", b.Seq, b.Count, b.Owner, before.Seq, before.Count, before.Owner)
	case !b.CheckCurrent() || !slices.Equal(b.Checked, before.Checked) || b.CheckedOn != before.CheckedOn || b.CheckedBy != before.CheckedBy:
		t.Fatalf("line b's check is %v on %s by %q, was %v on %s by %q", b.Checked, b.CheckedOn, b.CheckedBy, before.Checked, before.CheckedOn, before.CheckedBy)
	case !slices.Equal(b.Landed, s.BaseHeads(s.Lines["b"])) || len(b.Landed) == 0 || !slices.Equal(next.BaseHeads(b), b.Landed):
		// shunter#77: a's heads as offered stay, so that a build replays
		// only b's own commits when a landed as new ones.
		t.Fatalf("line b kept %v of its landed base's heads, want %v", b.Landed, s.BaseHeads(s.Lines["b"]))
	}
	rec := hasEffect(fx, EffRecord)
	if rec == nil || rec.Line != "b" || rec.From != "waiting" || rec.To != "waiting" || rec.Cause != CauseRetarget {
		t.Fatalf("the re-target is not recorded as a transition: %v", fx)
	}
	if !next.CanRide(b, nil) {
		t.Fatal("line b, re-targeted with a green check, can't ride")
	}
	// Assembly takes it on its green check: no new check.
	next = andThen(t, next, assemble("t2", "b"))
	if l := next.Lines["b"]; l.State != LineRiding || l.Train != "t2" {
		t.Fatalf("line b is %s in %q, want riding t2", l.State, l.Train)
	}
}

// A re-target needs a base that has landed. A base that fails, or is
// withdrawn, returns the line with it, uncharged (L24), as before; a base
// that is still riding, landing, held or waiting is still its need (I3).
func TestALineWhoseBaseDidNotLandIsNotRetargeted(t *testing.T) {
	base := func(evs ...Event) State {
		return checkedQueue(t, cat(ready("a"), stacked("b", "a"), GateAccept{Line: "b"}, pass("a", "a1"), pass("b", "b1"), evs)...)
	}
	for name, s := range map[string]State{
		"its base failed":    base(cat(assemble("t1", "a"), Built{Train: "t1", Head: "h-t1"}, Opened{Train: "t1", PR: "pr-t1", Head: "h-t1"}, CIFailed{Train: "t1", Blamed: ids("a"), Evidence: "a's test fails"})...),
		"its base withdrawn": base(Withdraw{Line: "a"}),
	} {
		b := s.Lines["b"]
		if b.State != LineReturned || b.Cause != CauseBaseLost || b.Base != "a" {
			t.Fatalf("%s: line b is %s (%s) on %q, want returned uncharged on a", name, b.State, b.Cause, b.Base)
		}
		if _, _, err := Next(s, Retarget{Line: "b", Base: "a"}); !errors.Is(err, ErrState) {
			t.Fatalf("%s: a line whose base did not land was re-targeted: %v", name, err)
		}
	}
	for name, s := range map[string]State{
		"its base waits":   base(),
		"its base rides":   base(assemble("t1", "a")),
		"its base is held": base(Hold{Line: "a", Reason: "r"}),
	} {
		if _, _, err := Next(s, Retarget{Line: "b", Base: "a"}); !errors.Is(err, ErrState) {
			t.Fatalf("%s: re-targeted: %v", name, err)
		}
		if b := s.Lines["b"]; b.Base != "a" || b.State != LineWaiting {
			t.Fatalf("%s: line b is %s on %q", name, b.State, b.Base)
		}
	}
}

// A held line is not re-targeted while it is held; released, it is.
func TestAHeldLineIsRetargetedOnceReleased(t *testing.T) {
	s := andThen(t, stackLanded(t), Hold{Line: "b", Reason: "r"})
	if _, _, err := Next(s, Retarget{Line: "b", Base: "a"}); !errors.Is(err, ErrState) {
		t.Fatalf("a held line was re-targeted: %v", err)
	}
	s = andThen(t, s, Release{Line: "b"}, Retarget{Line: "b", Base: "a"})
	if b := s.Lines["b"]; b.Base != "" || b.State != LineWaiting {
		t.Fatalf("line b is %s on %q", b.State, b.Base)
	}
}

// The invariant check refuses a need dropped from a base that has not
// landed, or changed for another.
func TestCheckStepCatchesANeedDropped(t *testing.T) {
	before := checkedQueue(t, cat(ready("a"), stacked("b", "a"), GateAccept{Line: "b"})...)
	after := before.clone()
	after.Lines["b"].Base = ""
	if errs := CheckStep(before, after, nil); len(errs) == 0 {
		t.Fatal("a need dropped from a waiting base passed the check")
	}
}
