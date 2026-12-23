package probelog_test

import (
	"strings"
	"testing"

	"github.com/rolandpj1968/shunter/replay"
	"github.com/rolandpj1968/shunter/replay/adapter/probelog"
	"github.com/rolandpj1968/shunter/state"
)

func lines(groups ...string) [][]state.ChangeID {
	var out [][]state.ChangeID
	for _, g := range groups {
		var cs []state.ChangeID
		for _, c := range strings.Fields(g) {
			cs = append(cs, state.ChangeID(c))
		}
		out = append(out, cs)
	}
	return out
}

// The three trains of 23 Dec that docs/blame-probe.md §1 starts from, as
// their notices and logs record them. The units are what the blame hook
// names from each train's failed log (hooks: TestBlameNamesTheUnitsOfTheTrainsOfRecord).
var recorded = []probelog.Train{
	{
		// Blame named #14211 by overlap; the culprit was #14322, in a
		// package the failing test reads. #14289 to #14291 are one stack.
		ID: "t49248", Trunk: "5fb323d049eb", Head: "1a14459f9990",
		Lines:    lines("14211", "14323", "14296", "14320", "14319", "14322", "14327", "14289 14290 14291", "14312", "14317"),
		Evidence: "failed: gotest (4) TestACompositesFromIsItsStoredPackagePrice; blame: line 14211: touches surfaces/api's code, not its failing test's file",
		Blamed:   []state.LineID{"14211"}, Weak: true,
		Units:    []string{`{"kind": "go", "package": "./surfaces/api", "tests": ["TestACompositesFromIsItsStoredPackagePrice"]}`},
		Culprits: [][]state.LineID{{"14322"}},
	},
	{
		// One browser spec that no line touched: J1, requeued by hand, a flake.
		ID: "t49318", Trunk: "trunk-t49318", Head: "488afde44b34",
		Lines:    lines("14323", "14296", "14319", "14334", "14338", "14367", "14340"),
		Evidence: "failed: e2e web-console-work-aboard.spec.ts:11",
		Units:    []string{`{"file": "e2e/web-console-work-aboard.spec.ts", "kind": "playwright", "project": "web-svelte", "title": "the guide marks guests at the vehicle from the task card, and a mark before the day is refused (Team App §15, #7239)"}`},
		Flake:    true,
	},
	{
		// One Go test, three lines: J1, split by the judge, who read
		// #14328 as the likely line. The replay takes that reading.
		ID: "t49390", Trunk: "trunk-t49390", Head: "b3cf283862c2",
		Lines:    lines("14211", "14299", "14328"),
		Evidence: "failed: gotest TestAGoodsSaleIsRetailRevenueAndABookingServiceRevenue",
		Units:    []string{`{"kind": "go", "package": "./internal/rm", "tests": ["TestAGoodsSaleIsRetailRevenueAndABookingServiceRevenue"]}`},
		Culprits: [][]state.LineID{{"14328"}},
	},
}

func TestReplayOfTheTrainsOfRecord(t *testing.T) {
	want := map[state.TrainID]string{
		"t49248": "t49248: settled in 4 rounds, 9 runs; charged: 14322; waiting again, uncharged: 14211 14323 14296 14320 14319 14327 14289 14312 14317",
		"t49318": "t49318: not reproduced in 3 rounds, 5 runs; charged: nobody; waiting again, uncharged: 14323 14296 14319 14334 14338 14367 14340",
		"t49390": "t49390: settled in 1 rounds, 3 runs; charged: 14328; waiting again, uncharged: 14211 14299",
	}
	for _, tr := range recorded {
		t.Run(string(tr.ID), func(t *testing.T) {
			src := &probelog.Source{Trains: []probelog.Train{tr}}
			s, rep := replay.Run(state.New(tr.Trunk, state.Config{NoVerdictBudget: 3}), src)
			if len(rep.Refused) != 0 || len(rep.Breaches) != 0 || len(rep.Unsettled) != 0 {
				t.Fatalf("the replay: refused %v, breaches %v, unsettled %v", rep.Refused, rep.Breaches, rep.Unsettled)
			}
			got := probelog.Verdict(s, src, tr)
			t.Log(got)
			if got != want[tr.ID] {
				t.Errorf("verdict:\n got %s\nwant %s", got, want[tr.ID])
			}
			t.Log(s.Probes[tr.ID].Table())
			for _, changes := range tr.Lines {
				if l := s.Lines[probelog.LineOf(changes)]; l.State == state.LineReturned {
					t.Log("notice to the owner of ", l.ID, ": ", l.Reason)
				}
			}
		})
	}
}

// What happened without the probe, for the same three reports: the weak
// charge of the innocent line, and J1 twice.
func TestTheTrainsOfRecordWithoutTheProbe(t *testing.T) {
	want := map[state.TrainID]string{"t49248": "failed, 14211 returned", "t49318": "judging", "t49390": "judging"}
	for _, tr := range recorded {
		bare := tr
		bare.Units = nil
		src := &probelog.Source{Trains: []probelog.Train{bare}}
		var got string
		replay.RunObserved(state.New(tr.Trunk, state.Config{}), src, func(_ string, ev state.Event, fx []state.Effect) {
			if _, ok := ev.(state.CIFailed); !ok {
				return
			}
			for _, e := range fx {
				if e.Kind == state.EffRecord && e.Train != "" {
					got = e.To
				}
				if e.Kind == state.EffRecord && e.Line != "" && e.To == "returned" {
					got += ", " + string(e.Line) + " returned"
				}
			}
		})
		if got != want[tr.ID] {
			t.Errorf("%s without the probe: %s, want %s", tr.ID, got, want[tr.ID])
		}
	}
}
