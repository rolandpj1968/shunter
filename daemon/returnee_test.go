package daemon_test

import (
	"fmt"
	"testing"

	"github.com/rolandpj1968/shunter/daemon"
	"github.com/rolandpj1968/shunter/state"
)

// returneeRig is a queue of three fresh lines, a, b and c, at depth 2, with
// the means to charge a by its line check (row L33) or by a train of it
// alone (row L17), each time offered again.
type returneeRig struct {
	t *testing.T
	s state.State
	n int
}

func newReturneeRig(t *testing.T) *returneeRig {
	r := &returneeRig{t: t, s: state.New("T0", state.Config{Depth: 2})}
	for _, id := range []state.LineID{"a", "b", "c"} {
		r.offer(id)
	}
	return r
}

func (r *returneeRig) offer(id state.LineID) {
	r.t.Helper()
	r.n++
	h := state.Head(fmt.Sprintf("%s%d", id, r.n))
	r.s = apply(r.t, r.s, state.Offer{By: "ann", Line: id, Changes: []state.Change{{ID: state.ChangeID(id), Head: h}}}, state.GateAccept{Line: id})
}

// checkRed charges a by a red line check, and offers it again.
func (r *returneeRig) checkRed() {
	r.t.Helper()
	heads := []state.Head{r.s.Lines["a"].Changes[0].Head}
	r.s = apply(r.t, r.s, state.LineChecked{Line: "a", Heads: heads, Trunk: "T0", Evidence: "its test fails on trunk"})
	r.offer("a")
}

// trainRed charges a by a train of it alone that fails CI, and offers it
// again.
func (r *returneeRig) trainRed() {
	r.t.Helper()
	r.n++
	id := state.TrainID(fmt.Sprintf("t%d", r.n))
	r.s = apply(r.t, r.s, state.Assemble{Train: id, Lines: []state.LineID{"a"}}, state.Built{Train: id, Head: state.Head("h-" + id)},
		state.Opened{Train: id, PR: "pr-" + string(id), Head: state.Head("h-" + id)},
		state.CIFailed{Train: id, Blamed: []state.LineID{"a"}, Evidence: "a's test fails in CI"})
	r.offer("a")
}

func (r *returneeRig) wantCounts(returns, train int) {
	r.t.Helper()
	if l := r.s.Lines["a"]; l.Returns != returns || l.TrainReturns != train {
		r.t.Fatalf("a: %d returns, %d by a train; want %d and %d", l.Returns, l.TrainReturns, returns, train)
	}
}

// A red line check makes no returnee (Roland, 26 Dec: agreed, an obvious
// error).
// The partition keeps lines that have broken trains out of fresh trains; a
// line whose line check failed never risked one, since it can't ride until
// its line check passes again. Seen live (account 2's study tp-2): 141
// line-check charges to 51 train charges in 87 hours, and 112 of 215 trains
// of one line, lines that never failed a train riding alone. A line with
// three red line checks and no train's charge rides with the fresh lines.
func TestALineCheckRedDoesNotMakeAReturnee(t *testing.T) {
	r := newReturneeRig(t)
	for range 3 {
		r.checkRed()
	}
	r.wantCounts(3, 0)
	wantJoin(t, r.s, returnsPolicy(""), "a", "b", "c")
}

// Two charges by trains it rode make a returnee: it takes the next slot,
// alone of its generation, and the fresh lines ride after it. One train's
// charge among line checks' does not.
func TestATrainsChargesMakeAReturnee(t *testing.T) {
	r := newReturneeRig(t)
	r.checkRed()
	r.checkRed()
	r.trainRed()
	r.wantCounts(3, 1)
	wantJoin(t, r.s, returnsPolicy(""), "a", "b", "c")

	r.trainRed()
	r.wantCounts(4, 2)
	s := wantJoin(t, r.s, returnsPolicy(""), "a")
	wantJoin(t, s, returnsPolicy(""), "b", "c")
}

// A line whose only charges are its line check's stalls nothing: it is no
// returnee. Two trains' charges make it one, and it stalls while offered.
func TestALineCheckRedDoesNotStall(t *testing.T) {
	p := returnsPolicy("")
	offered := func(s state.State) *state.Line {
		l := *s.Lines["a"]
		l.State = state.LineOffered
		return &l
	}
	r := newReturneeRig(t)
	for range 3 {
		r.checkRed()
	}
	if got := daemon.StallWhy(r.s, p, offered(r.s)); got != "" {
		t.Fatalf("a with no train's charge stalls: %q", got)
	}
	r.trainRed()
	r.trainRed()
	if got := daemon.StallWhy(r.s, p, offered(r.s)); got != "offered, the gate has not answered" {
		t.Fatalf("a with two trains' charges stalls %q", got)
	}
}

// The returns limit counts every charge, a line check's among them: a line
// that keeps failing anything is the judge's (park_after_returns), whether
// or not it ever rode a train.
func TestALineCheckRedCountsTowardsTheReturnsLimit(t *testing.T) {
	p := returnsPolicy("")
	p.ParkAfterReturns = 3
	r := newReturneeRig(t)
	for range 3 {
		r.checkRed()
	}
	r.wantCounts(3, 0)
	acts, s := daemon.LimitPlan(r.s, nil, p)
	if len(acts) != 1 || acts[0].Line != "a" || acts[0].Returns != 3 || !acts[0].Reached || !acts[0].Parked {
		t.Fatalf("limit acts %+v", acts)
	}
	if l := s.Lines["a"]; l.State != state.LineParked || l.Park != "returns-limit-a-3" {
		t.Fatalf("a is %s in %q", l.State, l.Park)
	}
}

// The returnee counts only a train's charges (Roland, 26 Dec), a new rule:
// under the returns partition the id hashes what it counts, and so is new;
// with no partition, nothing more is hashed.
func TestTheReturnsPartitionHashesWhatItCounts(t *testing.T) {
	gen := daemon.Config{PolicyName: daemon.PolicyGenerational, Tiers: inertRules}.PolicyMark(2)
	if gen.Values["returnee_counts"] != "train" {
		t.Fatalf("generational: %v", gen.Values)
	}
	if off := (daemon.Config{}).PolicyMark(2); off.Values["returnee_counts"] != "" {
		t.Fatalf("no partition, what it counts is hashed: %v", off.Values)
	}
}
