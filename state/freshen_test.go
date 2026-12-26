package state

import (
	"errors"
	"fmt"
	"math/rand"
	"strings"
	"testing"
)

// Freshening an aged line (PROTOCOL.md §5.4). Line "a" has one change "a"
// at "a1", on trunk "trunk0"; the pre-flight's version is "" in a new queue.

func freshKey(line, head string) CheckKey {
	return CheckKey{Heads: []Head{Head(head)}, Trunk: "trunk0"}
}

func freshen(line string) Event {
	return FreshenStarted{Line: LineID(line), Key: freshKey(line, line+"1"), Max: 1}
}

func freshenMax(line string, max int) Event {
	return FreshenStarted{Line: LineID(line), Key: freshKey(line, line+"1"), Max: max}
}

func freshened(line string, f func(*Freshened)) Event {
	e := Freshened{Line: LineID(line), Key: freshKey(line, line+"1")}
	f(&e)
	return e
}

func freshPass(line string) Event { return freshened(line, func(e *Freshened) { e.Pass = true }) }

func freshFail(line, evidence string) Event {
	return freshened(line, func(e *Freshened) { e.Evidence = evidence })
}

// freshenTransitions are the rows a freshen takes, named by row: only L33,
// which a freshen's failure shares with a red line check (the same returns
// path, not a train's charge).
var freshenTransitions = []tcase{
	{name: "L33: a freshen fails: the waiting line is charged as by its line check, not by a train", setup: cat(ready("a"), freshen("a")),
		ev:    freshFail("a", "pre-flight step build failed: undefined: settlement.AskedAt\nit passes on trunk alone (trunk0)"),
		lines: lineWant{"a": LineReturned}, fx: []EffectKind{EffNotify}, check: func(t *testing.T, s State) {
			l := s.Lines["a"]
			switch {
			case l.Cause != CauseCharged || !strings.HasPrefix(l.Reason, "freshen: "):
				t.Errorf("cause %s, reason %q", l.Cause, l.Reason)
			case l.Returns != 1 || l.TrainReturns != 0:
				t.Errorf("returns %d, train returns %d: a freshen is not a train's charge", l.Returns, l.TrainReturns)
			case l.ChargedBy != (Verdict{Checker: CheckerPreflight}):
				t.Errorf("charged by %v", l.ChargedBy)
			case !l.AtChargedHeads() || l.Freshening != nil:
				t.Errorf("charged at %v, freshening %v", l.ChargedAt, l.Freshening)
			}
		}},
}

func init() {
	transitions = append(transitions, freshenTransitions...)
	refusals = append(refusals, freshenRefusals...)
}

// freshenRefusals: what a freshen may not start on, by the guard.
var freshenRefusals = []tcase{
	{name: "freshen: no cap", setup: ready("a"), ev: freshenMax("a", 0), err: ErrInput},
	{name: "freshen: an unknown line", ev: freshen("zz"), err: ErrUnknown},
	{name: "freshen: a line not waiting", setup: cat(ready("a"), Hold{Line: "a", Reason: "r"}), ev: freshen("a"), err: ErrState},
	{name: "freshen: a riding line", setup: cat(ready("a"), assemble("t1", "a")), ev: freshen("a"), err: ErrState},
	{name: "freshen: twice", setup: cat(ready("a"), freshen("a")), ev: freshen("a"), err: ErrDuplicate},
	{name: "freshen: at other heads", setup: ready("a"), ev: FreshenStarted{Line: "a", Key: freshKey("a", "a0"), Max: 1}, err: ErrState},
	{name: "freshen: onto another trunk", setup: ready("a"), ev: FreshenStarted{Line: "a", Key: CheckKey{Heads: []Head{"a1"}, Trunk: "trunk9"}, Max: 1}, err: ErrState},
	{name: "freshen: by another pre-flight", setup: ready("a"), ev: FreshenStarted{Line: "a", Key: CheckKey{Heads: []Head{"a1"}, Trunk: "trunk0", Checker: "old"}, Max: 1}, err: ErrState},
	{name: "freshen: a line in conflict", setup: cat(ready("a"), LineChecked{Line: "a", Heads: []Head{"a1"}, Trunk: "trunk0", Conflict: "x.go"}), ev: freshen("a"), err: ErrJoin},
	{name: "freshen: a line stacked on a base that has not landed: its base is freshened", setup: cat(ready("a"), stacked("b", "a"), GateAccept{Line: "b"}),
		ev: freshen("b"), err: ErrJoin},
	{name: "freshen: past the cap", setup: cat(ready("a", "b"), freshen("a")), ev: freshen("b"), err: ErrBudget},
	{name: "freshen: a line being freshened is not assembled", setup: cat(ready("a"), freshen("a")), ev: assemble("t1", "a"), err: ErrJoin},
	{name: "freshen: a failure needs its evidence (I6)", setup: cat(ready("a"), freshen("a")), ev: freshFail("a", ""), err: ErrEvidence},
}

// A freshen's outcomes, each on the key of the freshen in flight.
func TestFreshenOutcomes(t *testing.T) {
	cases := []struct {
		name  string
		ev    Event
		state LineState
		fx    []EffectKind
		check func(*testing.T, *Line)
	}{
		{"a pass is kept on the line, which rides as before", freshPass("a"), LineWaiting, nil, func(t *testing.T, l *Line) {
			if !l.FreshCurrent() || l.FreshenedOn != "trunk0" || l.Freshening != nil {
				t.Errorf("fresh %v on %s, freshening %v", l.Freshened, l.FreshenedOn, l.Freshening)
			}
		}},
		{"a conflict with trunk is a line check's conflict: the runner is asked to rebase", freshened("a", func(e *Freshened) { e.Conflict = "conflict in gen/api.go" }),
			LineWaiting, []EffectKind{EffRebase}, func(t *testing.T, l *Line) {
				if l.Conflict == "" || l.ConflictOn != "trunk0" || l.Count != 1 || l.Freshening != nil {
					t.Errorf("conflict %q on %s, count %d", l.Conflict, l.ConflictOn, l.Count)
				}
			}},
		{"no verdict charges nobody and records nothing", freshened("a", func(e *Freshened) { e.NoVerdict = "the hosts were lost" }), LineWaiting, nil, func(t *testing.T, l *Line) {
			if l.Freshening != nil || len(l.Freshened) > 0 || l.Conflict != "" {
				t.Errorf("freshening %v, fresh %v, conflict %q", l.Freshening, l.Freshened, l.Conflict)
			}
		}},
		{"an answer on another key is late: the freshen in flight stands", freshened("a", func(e *Freshened) { e.Key.Trunk = "trunk9"; e.Evidence = "e" }), LineWaiting, nil, func(t *testing.T, l *Line) {
			if l.Freshening == nil {
				t.Error("a late answer ended the freshen in flight")
			}
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h := newHarness(t)
			h.must(cat(ready("a"), freshen("a"))...)
			fx, err := h.step(c.ev)
			if err != nil {
				t.Fatal(err)
			}
			if got := h.s.Lines["a"].State; got != c.state {
				t.Fatalf("line a is %s, want %s", got, c.state)
			}
			for _, k := range c.fx {
				if hasEffect(fx, k) == nil {
					t.Errorf("no %s effect in %v", k, fx)
				}
			}
			c.check(t, h.s.Lines["a"])
		})
	}
	// After a pass the line rides, its green from the freshen shown.
	h := newHarness(t)
	h.must(cat(ready("a"), freshen("a"), freshPass("a"), assemble("t1", "a"))...)
	if h.s.Lines["a"].State != LineRiding {
		t.Fatalf("a freshened line did not board: %s", h.s.Lines["a"].State)
	}
}

// A freshen is of a waiting line at its heads: a push, a hold, a withdrawal
// or a new pre-flight ends it, and its answer, arriving later, changes
// nothing.
func TestAFreshenEndsWithItsLinesWait(t *testing.T) {
	for _, c := range []struct {
		name string
		ev   Event
	}{
		{"a push", HeadMoved{Line: "a", Change: "a", Head: "a2"}},
		{"a hold", Hold{Line: "a", Reason: "r"}},
		{"a withdrawal", Withdraw{Line: "a"}},
		{"a new pre-flight", CheckerChanged{Checker: CheckerPreflight, Version: "v2"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newHarness(t)
			h.must(cat(ready("a"), freshen("a"), c.ev)...)
			if l := h.s.Lines["a"]; l.Freshening != nil {
				t.Fatalf("%s left the freshen in flight", c.name)
			}
			h.must(freshFail("a", "late"))
			if l := h.s.Lines["a"]; l.State == LineReturned && l.Cause == CauseCharged {
				t.Fatalf("a late failure charged the line after %s", c.name)
			}
		})
	}
	// A pass on old heads is no green at the new ones.
	h := newHarness(t)
	h.must(cat(ready("a"), freshen("a"), freshPass("a"), HeadMoved{Line: "a", Change: "a", Head: "a2"})...)
	if h.s.Lines["a"].FreshCurrent() {
		t.Fatal("a freshen's pass outlived a push")
	}
}

// The cap is the start's: at most Max at once, and a freshen started under
// a higher cap may run beside another.
func TestFreshensAreCapped(t *testing.T) {
	h := newHarness(t)
	h.must(cat(ready("a", "b", "c"), freshenMax("a", 2), freshenMax("b", 2))...)
	if _, err := h.step(freshenMax("c", 2)); !errors.Is(err, ErrBudget) {
		t.Fatalf("a third freshen under a cap of 2: %v", err)
	}
	h.must(freshPass("a"), freshenMax("c", 2))
	if n := len(h.s.Freshenings()); n != 2 {
		t.Fatalf("%d freshens run", n)
	}
}

// The invariants of state/check.go: a line being freshened is never in a
// train, and no more freshens run than the cap they started under.
func TestFreshenInvariants(t *testing.T) {
	has := func(errs []error, sub string) bool {
		for _, e := range errs {
			if strings.Contains(e.Error(), sub) {
				return true
			}
		}
		return false
	}
	h := newHarness(t)
	h.must(cat(ready("a", "b"), assemble("t1", "a"))...)
	s := h.s.clone()
	s.Lines["a"].Freshening = &CheckKey{Heads: []Head{"a1"}, Trunk: "trunk0"}
	s.FreshenCap = 1
	if errs := Check(s); !has(errs, "being freshened and rides") {
		t.Errorf("a riding line being freshened passed Check: %v", errs)
	}
	s = h.s.clone()
	s.Lines["b"].Freshening = &CheckKey{Heads: []Head{"b1"}, Trunk: "trunk0"}
	s.Lines["a"].Freshening = nil
	if errs := Check(s); !has(errs, "at most 0 at once") {
		t.Errorf("a freshen past the cap passed Check: %v", errs)
	}
	s.FreshenCap = 1
	if errs := Check(s); len(errs) > 0 {
		t.Errorf("one freshen under a cap of one: %v", errs)
	}
}

// A random walk with freshens among offers, pushes, checks, holds,
// assemblies and train endings: Check finds no breach, and no line being
// freshened rides.
func TestRandomWalkWithFreshens(t *testing.T) {
	for seed := int64(1); seed <= 60; seed++ {
		r := rand.New(rand.NewSource(seed))
		s := New("trunk0", Config{Depth: 2})
		names := []string{"a", "b", "c", "d"}
		pick := func() LineID { return LineID(names[r.Intn(len(names))]) }
		trains, started := 0, 0
		for i := 0; i < 400; i++ {
			var ev Event
			switch r.Intn(14) {
			case 0, 1:
				id := pick()
				ev = Offer{Line: id, Changes: []Change{{ID: ChangeID(id), Head: Head(fmt.Sprintf("%s%d", id, i))}}}
			case 2:
				ev = GateAccept{Line: pick()}
			case 3, 4, 5:
				id := pick()
				l := s.Lines[id]
				if l == nil {
					continue
				}
				ev = FreshenStarted{Line: id, Key: CheckKey{Heads: []Head{l.Changes[0].Head}, Trunk: s.Trunk, Checker: s.Checkers[CheckerPreflight]}, Max: 1 + r.Intn(2)}
			case 6, 7:
				id := pick()
				l := s.Lines[id]
				if l == nil || l.Freshening == nil {
					continue
				}
				e := Freshened{Line: id, Key: *l.Freshening}
				switch r.Intn(4) {
				case 0:
					e.Pass = true
				case 1:
					e.Evidence = "build fails"
				case 2:
					e.Conflict = "x.go"
				default:
					e.NoVerdict = "lost"
				}
				ev = e
			case 8:
				ev = HeadMoved{Line: pick(), Change: ChangeID(pick()), Head: Head(fmt.Sprintf("m%d", i))}
			case 9:
				ev = Hold{Line: pick(), Reason: "r"}
			case 10:
				ev = Release{Line: pick()}
			case 11:
				trains++
				ev = Assemble{Train: TrainID(fmt.Sprintf("t%d", trains)), Lines: []LineID{pick()}}
			case 12:
				ev = CINoVerdict{Train: TrainID(fmt.Sprintf("t%d", max(1, trains))), Why: "w"}
			case 13:
				ev = CheckerChanged{Checker: CheckerPreflight, Version: fmt.Sprintf("v%d", r.Intn(3))}
			}
			next, _, err := Next(s, ev)
			if err != nil {
				continue
			}
			if errs := Check(next); len(errs) > 0 {
				t.Fatalf("seed %d step %d %s: %v", seed, i, Name(ev), errs)
			}
			if _, ok := ev.(FreshenStarted); ok {
				started++
			}
			s = next
		}
		if started == 0 {
			t.Fatalf("seed %d: no freshen started in the walk", seed)
		}
	}
}
