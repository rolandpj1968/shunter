package daemon_test

import (
	"fmt"
	"math/rand"
	"slices"
	"testing"
	"time"

	"github.com/rolandpj1968/shunter/daemon"
	"github.com/rolandpj1968/shunter/state"
)

// soloPolicy is the returns partition with returnees at 1 return, riding
// alone at n.
func soloPolicy(n int) daemon.Policy {
	p := returnsPolicy("")
	p.ReturnsThreshold, p.SoloAfterReturns = 1, n
	return p
}

// A line that keeps returning rides alone (Roland, 13 Dec: "in cases like
// returned 9 times it might well be better to just get the pr thru solo").
// At SoloAfterReturns returns a returnee is a train of its own; below it,
// it rides with the other returnees; a fresh line is unaffected; off, the
// returnees ride together as before.
func TestAReturneeRidesAloneAtSoloAfterReturns(t *testing.T) {
	bag := func() state.State {
		s := waiting(t, 1, 1, 1, 1, 1)
		s.Config.Depth = 3
		return with(s, func(l map[state.LineID]*state.Line) {
			l["l2"].Returns, l["l3"].Returns, l["l4"].Returns = 3, 1, 2
			l["l2"].TrainReturns, l["l3"].TrainReturns, l["l4"].TrainReturns = 3, 1, 2
		})
	}
	s := wantJoin(t, bag(), soloPolicy(3), "l2")
	s = wantJoin(t, s, soloPolicy(3), "l3", "l4")
	wantJoin(t, s, soloPolicy(3), "l1", "l5")

	// Two at the threshold: one train each; l3, below it, rides with the
	// returnees, here none.
	s = wantJoin(t, bag(), soloPolicy(2), "l2")
	s = wantJoin(t, s, soloPolicy(2), "l3")
	wantJoin(t, s, soloPolicy(2), "l4")

	// Off.
	wantJoin(t, bag(), soloPolicy(0), "l2", "l3", "l4")
}

// A returnee that rides alone and is stacked takes what beneath it still
// waits, and nothing else; a line stacked on it does not ride with it.
func TestASoloReturneeRidesWithItsBase(t *testing.T) {
	s := state.New("T0", state.Config{Depth: 3})
	for _, o := range []state.Offer{
		{Line: "a", Changes: []state.Change{{ID: "a", Head: "a1"}}},
		{Line: "b", Changes: []state.Change{{ID: "b", Head: "b1"}}},
		{Line: "c", Changes: []state.Change{{ID: "c", Head: "c1"}}, Base: "a"},
		{Line: "d", Changes: []state.Change{{ID: "d", Head: "d1"}}, Base: "c"},
		{Line: "e", Changes: []state.Change{{ID: "e", Head: "e1"}}},
	} {
		s = apply(t, s, o, state.GateAccept{Line: o.Line})
	}
	s = with(s, func(l map[state.LineID]*state.Line) {
		l["c"].Returns, l["b"].Returns, l["c"].TrainReturns, l["b"].TrainReturns = 3, 1, 3, 1
	})
	p := soloPolicy(3)
	// a, beneath c, rides under it and with nothing else: not ahead of it
	// with the other returnees.
	s2 := wantJoin(t, s, p, "a", "c")
	s2 = wantJoin(t, s2, p, "b")
	wantJoin(t, s2, p, "d", "e")

	// Prioritised, c keeps its place, and still rides with only its base.
	s = with(s, func(l map[state.LineID]*state.Line) {
		l["c"].Priority = &state.Priority{By: "judge", Reason: "through", Until: time.Now().Add(time.Hour)}
	})
	wantJoin(t, s, p, "a", "c")
}

// A forced line that rides above a solo returnee takes it, and the train
// is that stack alone.
func TestAForcedTrainHoldingASoloReturneeTakesNoOtherLine(t *testing.T) {
	s := state.New("T0", state.Config{Depth: 2})
	for _, o := range []state.Offer{
		{Line: "a", Changes: []state.Change{{ID: "a", Head: "a1"}}},
		{Line: "b", Changes: []state.Change{{ID: "b", Head: "b1"}}},
		{Line: "c", Changes: []state.Change{{ID: "c", Head: "c1"}}, Base: "a"},
	} {
		s = apply(t, s, o, state.GateAccept{Line: o.Line})
	}
	s = with(s, func(l map[state.LineID]*state.Line) {
		l["a"].Returns, l["b"].Returns, l["a"].TrainReturns, l["b"].TrainReturns = 3, 1, 3, 1
	})
	s = apply(t, s, state.Starving{Line: "c", Why: "3 cycles"})
	wantJoin(t, s, soloPolicy(3), "a", "c")
}

// A solo rider never goes ahead of a starving line (shunter#104): the
// starving lines take the next train, and the solo ride the one after,
// train 2's slot behind their batch. It holds for a returnee riding alone
// that starves first, and for a line offered alone.
func TestASoloRiderNeverGoesAheadOfAStarvingLine(t *testing.T) {
	solo := soloPolicy(3)
	solo.SoloGiveWay = daemon.DefaultSoloGiveWay
	s := waiting(t, 1, 1, 1)
	s.Config.Depth = 2
	s = with(s, func(l map[state.LineID]*state.Line) { l["l1"].Returns, l["l1"].TrainReturns = 3, 3 })
	s = apply(t, s, state.Starving{Line: "l1", Why: "3 cycles"}, state.Starving{Line: "l2", Why: "3 cycles"})
	s = wantJoin(t, s, solo, "l2", "l3")
	if n := s.Lines["l1"].GaveWay; n != 1 {
		t.Fatalf("l1 gave way %d times, want 1", n)
	}
	s = wantJoin(t, s, solo, "l1")
	if n := s.Lines["l1"].GaveWay; n != 0 {
		t.Fatalf("l1 rides with gave-way %d, want 0", n)
	}

	alone := daemon.Policy{Caps: daemon.Caps{Lines: 8}, SoloGiveWay: daemon.DefaultSoloGiveWay}
	s = waiting(t, -1, 1)
	s.Config.Depth = 2
	s = apply(t, s, state.Starving{Line: "l1", Why: "3 cycles"}, state.Starving{Line: "l2", Why: "3 cycles"})
	s = wantJoin(t, s, alone, "l2")
	wantJoin(t, s, alone, "l1")

	// Off, or for a prioritised solo line, the solo rider keeps its place.
	s = waiting(t, -1, 1)
	s = apply(t, s, state.Starving{Line: "l1", Why: "3 cycles"}, state.Starving{Line: "l2", Why: "3 cycles"})
	wantJoin(t, s, daemon.Policy{Caps: daemon.Caps{Lines: 8}}, "l1")
	s = apply(t, s, state.Prioritise{Line: "l1", By: "judge", Reason: "fixes trunk", Until: time.Now().Add(time.Hour)})
	wantJoin(t, s, alone, "l1")
}

// The give-way is bounded (solo_give_way): at depth 1 the chain is empty at
// every assembly, and a solo rider gives way SoloGiveWay times, a train
// each, then rides whatever waits.
func TestASoloRiderGivesWayAtMostSoloGiveWayTimes(t *testing.T) {
	p := daemon.Policy{Caps: daemon.Caps{Lines: 1}, SoloGiveWay: 2}
	s := waiting(t, -1, 1, 1)
	for _, id := range []state.LineID{"l1", "l2", "l3"} {
		s = apply(t, s, state.Starving{Line: id, Why: "3 cycles"})
	}
	for round, want := range []state.LineID{"l2", "l2", "l1"} {
		got := daemon.JoinPolicy(s, p)
		if !slices.Equal(got, []state.LineID{want}) {
			t.Fatalf("round %d: join took %v, want [%s]", round+1, got, want)
		}
		id := state.TrainID(fmt.Sprintf("t%d", round+1))
		s = apply(t, s, state.Assemble{Train: id, Lines: got}, state.Abort{Train: id, Reason: "round over"})
	}
}

// Over thousands of random bags, at depth 1 and 2, with trains assembled
// and ended in turn: join and joinNext differ only where a forced line that
// rides alone gives way within its bound, at an empty chain; at the bound
// it rides as before; no line's give-way count passes the bound; neither
// ever finds no train where the other finds one; and the machine accepts
// every train.
func TestTheSoloGiveWayIsBoundedOverRandomBags(t *testing.T) {
	r := rand.New(rand.NewSource(20261224))
	gave := 0
	for i := range 20000 {
		s := randomBag(r)
		s.Config.Depth = 1 + r.Intn(2)
		p := daemon.Policy{Caps: randomCaps(r), SoloGiveWay: 1 + r.Intn(3)}
		if r.Intn(2) == 0 {
			p.Partition, p.ReturnsThreshold, p.SoloAfterReturns = daemon.PartitionReturns, 1, 1+r.Intn(3)
		}
		for round := range 8 {
			got, next := daemon.JoinPolicy(s, p), daemon.JoinNext(s, p)
			if (len(got) == 0) != (len(next) == 0) {
				t.Fatalf("bag %d round %d: join took %v, joinNext %v", i, round, got, next)
			}
			if len(got) == 0 {
				break
			}
			f := s.Forced()
			if !slices.Equal(got, next) {
				if f == "" || len(s.Chain) > 0 || s.Lines[f].GaveWay >= p.SoloGiveWay || slices.Contains(got, f) {
					t.Fatalf("bag %d round %d: join took %v over %v with forced %q", i, round, got, next, f)
				}
				gave++
			}
			id := state.TrainID(fmt.Sprintf("t%d", round+1))
			next2, _, err := state.Next(s, state.Assemble{Train: id, Lines: got})
			if err != nil {
				t.Fatalf("bag %d round %d: %v refused: %v", i, round, got, err)
			}
			for _, l := range next2.Lines {
				if l.GaveWay > p.SoloGiveWay {
					t.Fatalf("bag %d round %d: line %s gave way %d times, past %d", i, round, l.ID, l.GaveWay, p.SoloGiveWay)
				}
			}
			s = apply(t, next2, state.Abort{Train: id, Reason: "round over"})
		}
	}
	if gave == 0 {
		t.Fatal("no bag gave way: the property is empty")
	}
}

// Over thousands of random bags: each train is one the state machine
// accepts, and a train that holds a returnee riding alone, or a line
// beneath a ready one, is the train of a returnee riding alone (it and what
// beneath it still waits) or the forced line's.
func TestASoloReturneeNeverHasCompany(t *testing.T) {
	r := rand.New(rand.NewSource(1213))
	solos := 0
	for i := range 20000 {
		s := randomBag(r)
		p := daemon.Policy{Caps: randomCaps(r), Partition: daemon.PartitionReturns, ReturnsThreshold: 1 + r.Intn(2),
			Exempt: []string{daemon.ExemptNone, daemon.ExemptInert}[r.Intn(2)], SoloAfterReturns: 1 + r.Intn(3)}
		got := daemon.JoinPolicy(s, p)
		if len(got) == 0 {
			continue
		}
		if _, _, err := state.Next(s, state.Assemble{Train: "t1", Lines: got}); err != nil {
			t.Fatalf("bag %d, policy %+v: %v refused: %v", i, p, got, err)
		}
		// The solo lines, and the lines beneath a ready one.
		isSolo := func(id state.LineID) bool {
			l := s.Lines[id]
			return l.State == state.LineWaiting && l.TrainReturns >= p.SoloAfterReturns && stackGeneration(s, p, id) && !(p.Exempt == daemon.ExemptInert && l.Inert)
		}
		trains := [][]state.LineID{}
		under := map[state.LineID]bool{}
		for _, id := range s.Waiting() {
			if !isSolo(id) {
				continue
			}
			trains = append(trains, s.ForcedTrain(id))
			if ready(s, s.ForcedTrain(id)) {
				for _, k := range s.ForcedTrain(id) {
					under[k] = true
				}
			}
		}
		if f := s.Forced(); f != "" {
			trains = append(trains, s.ForcedTrain(f))
		}
		if !slices.ContainsFunc(got, func(id state.LineID) bool { return isSolo(id) || under[id] }) {
			continue
		}
		solos++
		if !slices.ContainsFunc(trains, func(t []state.LineID) bool { return slices.Equal(t, got) }) {
			for _, id := range s.Waiting() {
				l := s.Lines[id]
				t.Logf("%s: base %q returns %d inert %v prio %v starving %v solo %v", id, l.Base, l.Returns, l.Inert, l.Priority != nil, l.Starving, isSolo(id))
			}
			t.Fatalf("bag %d, policy %+v: %v holds a solo line or its base, and is no solo train (%v)", i, p, got, trains)
		}
	}
	if solos < 500 {
		t.Fatalf("only %d solo trains", solos)
	}
}

// What stalls the queue (Roland, 13 Dec: "especially don't stall on a
// WIP/out-of-q PR"): a returnee offered, or waiting for its line check or
// its base's, stalls it; one back with its owner, stuck, at its charged
// heads or stacked on a line out of the queue does not.
func TestOnlyAReturneeInTheQueueStalls(t *testing.T) {
	p := returnsPolicy("")
	p.ReturnsThreshold = 1
	bag := func() state.State {
		s := state.New("T0", state.Config{Depth: 2, RequireCheck: true})
		for _, o := range []state.Offer{
			{Line: "a", Changes: []state.Change{{ID: "a", Head: "a1"}}},
			{Line: "b", Changes: []state.Change{{ID: "b", Head: "b1"}}, Base: "a"},
		} {
			s = apply(t, s, o, state.GateAccept{Line: o.Line})
		}
		return s
	}
	for name, tc := range map[string]struct {
		set  func(a, b *state.Line)
		want string
	}{
		"waiting for its base's check": {func(a, b *state.Line) {}, "waiting, not ready"},
		"offered":                      {func(a, b *state.Line) { b.State = state.LineOffered }, "offered, the gate has not answered"},
		"with its owner":               {func(a, b *state.Line) { b.State = state.LineReturned }, ""},
		"on a returned base":           {func(a, b *state.Line) { a.State = state.LineReturned }, ""},
		"on a held base":               {func(a, b *state.Line) { a.State = state.LineHeld }, ""},
		"stuck":                        {func(a, b *state.Line) { b.Stuck = "the rebase failed" }, ""},
		"on a stuck base":              {func(a, b *state.Line) { a.Stuck = "the rebase failed" }, ""},
		"at its charged heads":         {func(a, b *state.Line) { b.ChargedAt = []state.Head{"b1"} }, ""},
		"fresh":                        {func(a, b *state.Line) { trainReturned(b, 0) }, ""},
	} {
		s := bag()
		a, b := s.Lines["a"], s.Lines["b"]
		trainReturned(b, 1)
		tc.set(a, b)
		if got := daemon.StallWhy(s, p, b); got != tc.want {
			t.Errorf("%s: b stalls %q, want %q", name, got, tc.want)
		}
	}
}

// ready reports whether the lines ids, bottom first, can ride together.
func ready(s state.State, ids []state.LineID) bool {
	taken := map[state.LineID]bool{}
	for _, id := range ids {
		l := s.Lines[id]
		if !s.CanRide(l, taken) || (l.Alone && len(ids) > 1) || l.Group != s.Lines[ids[0]].Group {
			return false
		}
		taken[id] = true
	}
	return true
}

// starve_alone_after counts only failures settled as unattributed
// (Roland, 26 Dec), a new rule: on, the id hashes what it counts; off, it
// reads no count, and nothing more is hashed.
func TestStarveAloneHashesWhatItCounts(t *testing.T) {
	on := daemon.Config{StarveAlone: 3}.PolicyMark(2)
	if on.Values["unclear_counts"] != "settled" {
		t.Fatalf("on: %v", on.Values)
	}
	if off := (daemon.Config{}).PolicyMark(2); off.Values["unclear_counts"] != "" {
		t.Fatalf("off, what it counts is hashed: %v", off.Values)
	}
}

// solo_after_returns is in the policy id under the returns partition, and
// off (0), it is not hashed, so that the ids before it stand.
func TestSoloAfterReturnsIsInThePolicyID(t *testing.T) {
	gen := daemon.Config{PolicyName: daemon.PolicyGenerational, Tiers: inertRules}
	off := gen.PolicyMark(2)
	if _, ok := off.Values["solo_after_returns"]; ok {
		t.Fatalf("off, it is hashed: %v", off.Values)
	}
	on := gen
	on.SoloAfterReturns = 3
	m := on.PolicyMark(2)
	if _, ok := off.Values["solo_counts"]; ok {
		t.Fatalf("off, what it counts is hashed: %v", off.Values)
	}
	// It counts train charges only (Roland, 26 Dec), a new rule: on, its
	// id is not the one before it.
	if m.Values["solo_after_returns"] != "3" || m.Values["solo_counts"] != "train" || m.ID == off.ID {
		t.Fatalf("on: %s %v, off: %s", m.ID, m.Values, off.ID)
	}
	if p := on.Policy(); p.SoloAfterReturns != 3 {
		t.Fatalf("policy %+v", p)
	}
}

// Only a train's charge counts towards riding alone (Roland, 26 Dec). Seen
// live: lines 14715, 14814 and 14835 rode alone after red line checks, which
// say nothing of how a line fares in company. Three red line checks leave a
// line riding in company (and, since 26 Dec, no returnee at all); three
// charges by trains it rode make it ride alone.
func TestALineCheckRedDoesNotMakeALineSolo(t *testing.T) {
	s := state.New("T0", state.Config{Depth: 1})
	n := 0
	offer := func(id state.LineID) {
		t.Helper()
		n++
		h := state.Head(fmt.Sprintf("%s%d", id, n))
		s = apply(t, s, state.Offer{By: "ann", Line: id, Changes: []state.Change{{ID: state.ChangeID(id), Head: h}}}, state.GateAccept{Line: id})
	}
	checkRed := func(id state.LineID) {
		t.Helper()
		heads := []state.Head{s.Lines[id].Changes[0].Head}
		s = apply(t, s, state.LineChecked{Line: id, Heads: heads, Trunk: "T0", Evidence: "its test fails on trunk"})
	}
	offer("a")
	offer("b")
	for range 3 {
		checkRed("a")
		offer("a")
	}
	checkRed("b")
	offer("b")
	if l := s.Lines["a"]; l.Returns != 3 || l.TrainReturns != 0 {
		t.Fatalf("a: %d returns, %d by a train", l.Returns, l.TrainReturns)
	}
	wantJoin(t, s, soloPolicy(3), "a", "b")

	for i := range 3 {
		id := state.TrainID(fmt.Sprintf("t%d", i+1))
		s = apply(t, s, state.Assemble{Train: id, Lines: []state.LineID{"a"}}, state.Built{Train: id, Head: state.Head("h-" + id)},
			state.Opened{Train: id, PR: "pr-" + string(id), Head: state.Head("h-" + id)},
			state.CIFailed{Train: id, Blamed: []state.LineID{"a"}, Evidence: "a's test fails in CI"})
		offer("a")
	}
	if l := s.Lines["a"]; l.Returns != 6 || l.TrainReturns != 3 {
		t.Fatalf("a: %d returns, %d by a train", l.Returns, l.TrainReturns)
	}
	wantJoin(t, s, soloPolicy(3), "a")
}
