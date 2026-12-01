package store

import (
	"reflect"
	"testing"

	"github.com/rolandpj1968/shunter/state"
)

// A re-target onto trunk (row L42) is an event in the log: a replay with no
// snapshot gives the same line, stacked on nothing, with its age, its count
// and its line check.
func TestRetargetReplays(t *testing.T) {
	dir := t.TempDir()
	st := open(t, dir, 1000)
	stacked := offer("b")
	stacked.Base = "a"
	applyAll(t, st, []state.Event{
		offer("a"), state.GateAccept{Line: "a"},
		stacked, state.GateAccept{Line: "b"},
		state.LineChecked{Line: "b", Heads: []state.Head{"b1"}, Trunk: "t0", Pass: true},
		state.Assemble{Train: "t1", Lines: []state.LineID{"a"}},
		state.Built{Train: "t1", Head: "h1"},
		state.Opened{Train: "t1", PR: "1", Head: "h1"},
		state.CIPassed{Train: "t1", Head: "h1"},
		state.LandingVerified{Train: "t1", Verdict: "h1", Heads: map[state.ChangeID]state.Head{"a": "a1"}, Trunk: "t0"},
		state.PushOK{Train: "t1"},
		state.Retarget{Line: "b", Base: "a"},
	})
	want := st.State()
	if b := want.Lines["b"]; b.Base != "" || b.Cause != state.CauseRetarget || !b.CheckCurrent() {
		t.Fatalf("b on %q (%s), checked %v", b.Base, b.Cause, b.CheckCurrent())
	}
	st.Abandon() // a crash: no snapshot, the log alone

	st = open(t, dir, 1000)
	defer st.Close()
	if got := st.State(); !reflect.DeepEqual(got, want) {
		t.Fatalf("after replay b is %+v, want %+v", got.Lines["b"], want.Lines["b"])
	}
}
