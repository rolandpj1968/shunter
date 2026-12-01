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
