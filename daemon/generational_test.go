package daemon_test

import (
	"math/rand"
	"slices"
	"strings"
	"testing"

	"github.com/rolandpj1968/shunter/daemon"
	"github.com/rolandpj1968/shunter/state"
	"github.com/rolandpj1968/shunter/tier"
)

var inertRules = tier.Rules{Inert: []string{"docs/**"}}

// generational is the named policy with the caps c.
func generational(c daemon.Caps) daemon.Policy {
	p := daemon.Config{PolicyName: daemon.PolicyGenerational, Tiers: inertRules}.Policy()
	p.Caps = c
	return p
}

// The named policy generational is the returns partition at 2 with the
// inert exemption, and its id says so; it refuses another partition and,
// like any inert exemption, a configuration with no inert rule.
func TestTheGenerationalPolicy(t *testing.T) {
	c := daemon.Config{PolicyName: daemon.PolicyGenerational, Tiers: inertRules}
	p := c.Policy()
	if p.Partition != daemon.PartitionReturns || p.ReturnsThreshold != 2 || p.Exempt != daemon.ExemptInert || p.Lines != daemon.DefaultMaxLines {
		t.Fatalf("generational is %+v", p)
	}
	if err := c.CheckPolicy(); err != nil {
		t.Fatal(err)
	}
	m := c.PolicyMark(2)
	if !strings.HasPrefix(m.ID, "generational@") || m.Values["partition"] != "returns" || m.Values["exempt"] != "inert" || m.Values["park_after_returns"] == "" || m.Values["stall_max"] == "" {
		t.Fatalf("mark %+v", m)
	}
	for want, bad := range map[string]daemon.Config{
		"but it is the returns partition": {PolicyName: daemon.PolicyGenerational, Partition: daemon.PartitionNone, Tiers: inertRules},
		"no tiers.inert rule":             {PolicyName: daemon.PolicyGenerational},
	} {
		if err := bad.CheckPolicy(); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%+v: %v, want %q", bad, err, want)
		}
	}
}

// A returnee rides first among its own generation, as a starving line
// does (coordinator #1125, item 4): an older inert line does not take the
// returnees' train's one counted place ahead of it, and still rides,
// past the cap.
func TestAReturneeRidesFirstInItsGeneration(t *testing.T) {
	s := with(waiting(t, 1, 1, 1), func(l map[state.LineID]*state.Line) {
		l["l1"].Inert = true
		trainReturned(l["l2"], 2)
	})
	wantJoin(t, s, generational(daemon.Caps{Lines: 1}), "l2", "l1")
}

// solo says the starving line l rides alone, and only when forced.
func solo(l *state.Line, c daemon.Caps) bool {
	return l.Starving && c.StarveAlone > 0 && l.Unclear >= c.StarveAlone
}

// The three properties of the generational policy (coordinator #1125,
// item 7), over thousands of random bags and caps:
//   - a line returned twice or more never rides with a line returned
//     fewer times, but for an inert line, which is exempt;
//   - an inert line is free: a ready one that the train's split half,
//     the alone rules and the forced line's lead leave room for rides in
//     the next train, whatever its generation;
//   - with no line forced and none prioritised, a ready returnee that can
//     make a train is in the next train assembled;
//   - while a returnee stalls the queue (coordinator #1132), with no line
//     forced and none prioritised, the next train holds no fresh line.
//
// And each train is one the state machine accepts.
func TestGenerationalProperties(t *testing.T) {
	r := rand.New(rand.NewSource(1125))
	var mixed, freed, slotted, stalled int
	for i := range 20000 {
		s := randomBag(r)
		c := randomCaps(r)
		p := generational(c)

		// The hard stall: no fresh train but a prioritised or forced one.
		ps := p
		ps.Stalled = true
		if held := daemon.JoinPolicy(s, ps); len(held) > 0 {
			if _, _, err := state.Next(s, state.Assemble{Train: "t1", Lines: held}); err != nil {
				t.Fatalf("bag %d, caps %+v, stalled: %v refused: %v", i, c, held, err)
			}
			if s.Forced() == "" && !anyReadyPrio(s) {
				for _, id := range held {
					if !s.Lines[id].Inert && !stackGeneration(s, p, id) {
						t.Fatalf("bag %d, caps %+v: stalled, yet fresh %s rides in %v", i, c, id, held)
					}
				}
				stalled++
			}
		}

		got := daemon.JoinPolicy(s, p)
		if len(got) == 0 {
			continue
		}
		if _, _, err := state.Next(s, state.Assemble{Train: "t1", Lines: got}); err != nil {
			t.Fatalf("bag %d, caps %+v: %v refused: %v", i, c, got, err)
		}
		in := map[state.LineID]bool{}
		gens := map[bool]bool{}
		for _, id := range got {
			in[id] = true
			if !s.Lines[id].Inert {
				gens[stackGeneration(s, p, id)] = true
			}
		}
		if len(gens) > 1 {
			t.Fatalf("bag %d: %v mixes a returnee with a line of 0 or 1 returns", i, got)
		}
		if len(gens) == 1 && !gens[false] {
			mixed++
		}

		// Inert is free.
		lead := s.Lines[got[0]]
		forced := s.Forced()
		prio := s.Prioritised()
		allPrio := !slices.ContainsFunc(got, func(id state.LineID) bool { return !prio[id] })
		single := len(got) == 1 && (lead.Alone || (c.Changes > 0 && len(lead.Changes) >= c.Changes) || solo(lead, c))
		soloForced := forced != "" && solo(s.Lines[forced], c)
		prioOnly := forced != "" && allPrio
		withAlone := slices.ContainsFunc(got, func(id state.LineID) bool { return s.Lines[id].Alone })
		if !single && !soloForced && !prioOnly && !withAlone {
			for _, id := range s.Waiting() {
				l := s.Lines[id]
				if !l.Inert || in[id] || l.Alone || l.Group != lead.Group || !s.CanRide(l, in) || solo(l, c) {
					continue
				}
				for _, id := range s.Waiting() {
					l := s.Lines[id]
					t.Logf("%s: base %q returns %d inert %v prio %v starving %v alone %v group %d changes %d unclear %d", id, l.Base, l.Returns, l.Inert, l.Priority != nil, l.Starving, l.Alone, l.Group, len(l.Changes), l.Unclear)
				}
				t.Fatalf("bag %d, caps %+v: inert %s is ready and left out of %v (forced %q)", i, c, id, got, forced)
			}
			freed++
		}

		// A ready returnee takes the next slot.
		if forced != "" {
			continue
		}
		none := map[state.LineID]bool{}
		readyPrio, readyReturnee := false, false
		for _, id := range s.Waiting() {
			l := s.Lines[id]
			if !s.CanRide(l, none) {
				continue
			}
			readyPrio = readyPrio || prio[id]
			if !l.Inert && stackGeneration(s, p, id) && !solo(l, c) {
				readyReturnee = true
			}
		}
		if readyPrio || !readyReturnee {
			continue
		}
		if !slices.ContainsFunc(got, func(id state.LineID) bool { return !s.Lines[id].Inert && stackGeneration(s, p, id) }) {
			for _, id := range s.Waiting() {
				l := s.Lines[id]
				t.Logf("%s: base %q returns %d inert %v prio %v starving %v alone %v group %d changes %d ready %v", id, l.Base, l.Returns, l.Inert, l.Priority != nil, l.Starving, l.Alone, l.Group, len(l.Changes), s.CanRide(l, none))
			}
			t.Fatalf("bag %d, caps %+v: a returnee is ready and the next train is %v", i, c, got)
		}
		slotted++
	}
	// The bags reach every case.
	if mixed < 500 || freed < 500 || slotted < 500 || stalled < 500 {
		t.Fatalf("returnee trains %d, inert checked %d, slots taken %d, stalled trains %d", mixed, freed, slotted, stalled)
	}
}

// anyReadyPrio reports whether a prioritised waiting line can ride now.
func anyReadyPrio(s state.State) bool {
	prio := s.Prioritised()
	none := map[state.LineID]bool{}
	return slices.ContainsFunc(s.Waiting(), func(id state.LineID) bool { return prio[id] && s.CanRide(s.Lines[id], none) })
}
