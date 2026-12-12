package daemon

import (
	"context"
	"testing"

	"github.com/rolandpj1968/shunter/adapter/fake"
	"github.com/rolandpj1968/shunter/state"
)

// readNeeds on a line stacked on b, whose base the record has riding while
// the forge already has it landed and the line on trunk: the moment between
// the push and its record. The reading asks for the re-target (row L42),
// which the machine refuses until the landing is recorded, and never says
// stale. While the base has not landed on the forge either, a line the
// forge has on trunk is stale, as before.
func TestReadNeedsAcrossALanding(t *testing.T) {
	for _, landed := range []bool{true, false} {
		w := fake.New("T0")
		w.Open("a", "a-1", "")
		w.Open("b", "b-1", "a")
		w.Change("b", func(c *fake.Change) { c.Base = "" })
		w.Change("a", func(c *fake.Change) { c.Landed = landed })
		s := state.State{Lines: map[state.LineID]*state.Line{
			"a": {ID: "a", State: state.LineRiding, Changes: []state.Change{{ID: "a", Head: "a-1"}}},
			"b": {ID: "b", State: state.LineWaiting, Base: "a", Changes: []state.Change{{ID: "b", Head: "b-1"}}},
		}}
		l := s.Lines["b"]
		evs, err := readNeeds(context.Background(), w, w, []restackCheck{{line: copyLine(l), needs: needsOf(s, l)}})
		if err != nil {
			t.Fatal(err)
		}
		var retarget, stale bool
		for _, ev := range evs {
			switch ev.(type) {
			case state.Retarget:
				retarget = true
			case state.Stale:
				stale = true
			}
		}
		if landed && (!retarget || stale) {
			t.Fatalf("landed on the forge: events %v, want a re-target and nothing stale", evs)
		}
		if !landed && (retarget || !stale) {
			t.Fatalf("not landed on the forge: events %v, want stale and no re-target", evs)
		}
	}
}

// The heads of lines whose needs are not read (held, or waiting in conflict:
// #86) are read in one call to the forge. A call that fails is tried line by
// line, so that one change the forge can't describe hides no other push.
func TestReadHeadsIsOneCallAndToleratesOneBadLine(t *testing.T) {
	w := fake.New("T0")
	w.Open("a", "a-2", "")
	w.Open("b", "b-1", "")
	w.Open("c", "c-2", "")
	line := func(id string, head state.Head) state.Line {
		return state.Line{ID: state.LineID(id), State: state.LineWaiting, Changes: []state.Change{{ID: state.ChangeID(id), Head: head}}}
	}
	evs, err := readHeads(context.Background(), w, []state.Line{line("a", "a-1"), line("b", "b-1"), line("c", "c-1")}, map[state.ChangeID]state.Head{})
	if err != nil || w.Calls["describe"] != 1 {
		t.Fatalf("err %v, %d calls; want one call", err, w.Calls["describe"])
	}
	if len(evs) != 2 || evs[0] != (state.HeadMoved{Line: "a", Change: "a", Head: "a-2"}) || evs[1] != (state.HeadMoved{Line: "c", Change: "c", Head: "c-2"}) {
		t.Fatalf("events %v", evs)
	}
	evs, err = readHeads(context.Background(), w, []state.Line{line("a", "a-1"), line("gone", "g-1"), line("c", "c-1")}, map[state.ChangeID]state.Head{})
	if err == nil || len(evs) != 2 {
		t.Fatalf("with a line the forge can't describe: events %v, err %v; want both pushes and the error", evs, err)
	}
}
