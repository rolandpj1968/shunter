package daemon_test

import (
	"math/rand"
	"slices"
	"testing"
	"time"

	"github.com/rolandpj1968/shunter/daemon"
	"github.com/rolandpj1968/shunter/state"
)

// starve marks the lines ids of s starving.
func starve(t *testing.T, s state.State, ids ...state.LineID) state.State {
	t.Helper()
	for _, id := range ids {
		s = apply(t, s, state.Starving{Line: id, Why: "3 cycles"})
	}
	return s
}

// The reserve (owner's ruling of 12 Dec): with the cap reached by
// starving lines alone, the oldest lines that are not starving still take
// the kept seats, and the starving lines take the rest, oldest first.
// Off, the starving lines fill the train, as before.
func TestTheReserveSeatsLinesThatAreNotStarving(t *testing.T) {
	// l1..l4 are the oldest and not starving; l5..l12 starve.
	s := starve(t, waiting(t, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1),
		"l5", "l6", "l7", "l8", "l9", "l10", "l11", "l12")
	off := daemon.Join(s, daemon.Caps{Lines: 8})
	if want := []state.LineID{"l5", "l6", "l7", "l8", "l9", "l10", "l11", "l12"}; !slices.Equal(off, want) {
		t.Fatalf("off: %v, want %v", off, want)
	}
	// The forced line (l5) leads; l6..l8 fill the starving share of 4,
	// and l1..l4 the kept 4.
	on := daemon.Join(s, daemon.Caps{Lines: 8, Unstarved: 4})
	if want := []state.LineID{"l5", "l6", "l7", "l8", "l1", "l2", "l3", "l4"}; !slices.Equal(on, want) {
		t.Fatalf("on: %v, want %v", on, want)
	}
	// An odd cap: 2 kept of 5.
	if got, want := daemon.Join(s, daemon.Caps{Lines: 5, Unstarved: 2}), []state.LineID{"l5", "l6", "l7", "l1", "l2"}; !slices.Equal(got, want) {
		t.Fatalf("5 seats: %v, want %v", got, want)
	}
	// More kept than the cap allows: one seat is always the starving
	// lines'.
	if got, want := daemon.Join(s, daemon.Caps{Lines: 3, Unstarved: 9}), []state.LineID{"l5", "l1", "l2"}; !slices.Equal(got, want) {
		t.Fatalf("over-kept: %v, want %v", got, want)
	}
	// No lines cap: nothing to keep.
	if got := daemon.Join(s, daemon.Caps{Unstarved: 4}); len(got) != 12 {
		t.Fatalf("no cap: %v", got)
	}
}

// Seats are kept only while a line that is not starving can take them:
// with none waiting, or none that can ride, the starving lines fill the
// train; with fewer than the kept seats, they take the rest.
func TestTheReserveStrandsNoSeat(t *testing.T) {
	caps := daemon.Caps{Lines: 8, Unstarved: 4}
	all := []state.LineID{"l1", "l2", "l3", "l4", "l5", "l6", "l7", "l8", "l9", "l10"}
	s := starve(t, waiting(t, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1), all...)
	if got, want := daemon.Join(s, caps), all[:8]; !slices.Equal(got, want) {
		t.Fatalf("all starving: %v, want %v", got, want)
	}
	// l11 and l12 wait, not starving; l12 is stale, so only l11 can ride.
	s = apply(t, waiting(t, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1),
		state.Stale{Line: "l12", Reason: "its base moved"})
	s = starve(t, s, all...)
	if got, want := daemon.Join(s, caps), []state.LineID{"l1", "l2", "l3", "l4", "l5", "l6", "l7", "l11"}; !slices.Equal(got, want) {
		t.Fatalf("one other ready: %v, want %v", got, want)
	}
	// Fewer starving than their share: the others fill the train.
	s = starve(t, waiting(t, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1), "l9", "l10")
	if got, want := daemon.Join(s, caps), []state.LineID{"l9", "l10", "l1", "l2", "l3", "l4", "l5", "l6"}; !slices.Equal(got, want) {
		t.Fatalf("two starving: %v, want %v", got, want)
	}
}

// A prioritised line still rides first, as before; the forced line still
// leads with its stack, whole and past the caps, and its stack counts
// against the starving lines' share, so that the kept seats stay kept.
func TestTheReserveLeavesPriorityAndTheForcedLine(t *testing.T) {
	caps := daemon.Caps{Lines: 4, Unstarved: 2}
	s := starve(t, waiting(t, 1, 1, 1, 1, 1, 1, 1), "l4", "l5", "l6", "l7")
	s = apply(t, s, state.Prioritise{Line: "l3", By: "judge", Reason: "fixes trunk", Until: time.Now().Add(time.Hour)})
	for _, c := range []daemon.Caps{caps, {Lines: 4}} {
		if got, want := daemon.Join(s, c), []state.LineID{"l3"}; !slices.Equal(got, want) {
			t.Fatalf("priority, %+v: %v, want %v", c, got, want)
		}
	}
	// l1 and l2 are the oldest; s3 is stacked on s2 on s1, and starves,
	// and so does x, offered last.
	s = waiting(t, 1, 1)
	for _, o := range []state.Offer{
		{Line: "s1", Changes: []state.Change{{ID: "cs1", Head: "h"}}},
		{Line: "s2", Base: "s1", Changes: []state.Change{{ID: "cs2", Head: "h"}}},
		{Line: "s3", Base: "s2", Changes: []state.Change{{ID: "cs3", Head: "h"}}},
		{Line: "x", Changes: []state.Change{{ID: "cx", Head: "h"}}},
	} {
		s = apply(t, s, o, state.GateAccept{Line: o.Line})
	}
	s = starve(t, s, "s3", "x")
	if f := s.Forced(); f != "s3" {
		t.Fatalf("forced %q, want s3", f)
	}
	if got, want := daemon.Join(s, daemon.Caps{Lines: 4}), []state.LineID{"s1", "s2", "s3", "x"}; !slices.Equal(got, want) {
		t.Fatalf("off: %v, want %v", got, want)
	}
	if got, want := daemon.Join(s, caps), []state.LineID{"s1", "s2", "s3", "l1"}; !slices.Equal(got, want) {
		t.Fatalf("on: %v, want %v", got, want)
	}
	// A stack past the whole cap still rides whole, and alone of starving
	// lines; nothing else fits.
	if got, want := daemon.Join(s, daemon.Caps{Lines: 2, Unstarved: 1}), []state.LineID{"s1", "s2", "s3"}; !slices.Equal(got, want) {
		t.Fatalf("past the cap: %v, want %v", got, want)
	}
}

// The line checker starts its checks in the order a train offers its
// seats: the starving lines' share, then the kept seats' lines, then the
// rest of each.
func TestTheLineCheckerReadsTheSeatOrder(t *testing.T) {
	s := starve(t, waiting(t, 1, 1, 1, 1, 1, 1), "l4", "l5", "l6")
	got := daemon.SeatOrder(s, daemon.Caps{Lines: 4, Unstarved: 2}, s.Waiting())
	if want := []state.LineID{"l4", "l5", "l1", "l2", "l6", "l3"}; !slices.Equal(got, want) {
		t.Fatalf("%v, want %v", got, want)
	}
	if got, want := daemon.SeatOrder(s, daemon.Caps{Lines: 4}, s.Waiting()), s.Waiting(); !slices.Equal(got, want) {
		t.Fatalf("off: %v, want %v", got, want)
	}
}

// The reserve never breaks a train: for random bags and caps, every line
// it takes could ride behind those before it; it counts no more lines
// against the cap than the rule without it could; it seats no fewer lines
// that are not starving; and when it leaves seats free (no changes cap) it
// takes the same lines as the rule without it.
func TestTheReserveKeepsTheJoiningRule(t *testing.T) {
	r := rand.New(rand.NewSource(20261212))
	counted := func(s state.State, ids []state.LineID) int {
		n := 0
		for i, id := range ids {
			if i == 0 || !s.Lines[id].Inert {
				n++
			}
		}
		return n
	}
	// fed counts the lines of ids in no starving line's train.
	fed := func(s state.State, ids []state.LineID) int {
		hungry := map[state.LineID]bool{}
		for _, f := range s.Starved() {
			for _, id := range s.ForcedTrain(f) {
				hungry[id] = true
			}
		}
		n := 0
		for _, id := range ids {
			if !hungry[id] {
				n++
			}
		}
		return n
	}
	for i := range 20000 {
		s := randomBag(r)
		c := randomCaps(r)
		c.Unstarved = r.Intn(6)
		off := c
		off.Unstarved = 0
		before := daemon.Join(s, off)
		got := daemon.Join(s, c)
		if c.Lines > 0 && counted(s, got) > max(c.Lines, counted(s, before)) {
			t.Fatalf("bag %d, caps %+v: %v over the cap (before %v)", i, c, got, before)
		}
		taken := map[state.LineID]bool{}
		for _, id := range got {
			if !s.CanRide(s.Lines[id], taken) {
				t.Fatalf("bag %d, caps %+v: %s can't ride in %v", i, c, id, got)
			}
			taken[id] = true
		}
		if fed(s, got) < fed(s, before) {
			t.Fatalf("bag %d, caps %+v: %v seats fewer lines not starving than %v", i, c, got, before)
		}
		if c.Changes == 0 && c.Lines > 0 && counted(s, got) < c.Lines {
			a, b := slices.Clone(got), slices.Clone(before)
			slices.Sort(a)
			slices.Sort(b)
			if !slices.Equal(a, b) {
				t.Fatalf("bag %d, caps %+v: seats free, took %v, without the reserve %v", i, c, got, before)
			}
		}
	}
}
