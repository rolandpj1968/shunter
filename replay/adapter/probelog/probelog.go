// Package probelog replays a failed train of record through the probe
// (docs/blame-probe.md): the train as it was assembled, the failure as CI
// and blame reported it, and then every run the probe asks for, answered
// from what was later learned of the failure. It shows what the probe would
// have charged, and what it would have cost.
package probelog

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/rolandpj1968/shunter/state"
)

// Train is one failed train of record.
type Train struct {
	ID    state.TrainID
	Trunk state.Head
	Head  state.Head
	// Lines are its lines in ride order, each with its changes; a line with
	// several changes is a stack.
	Lines [][]state.ChangeID
	// Evidence, Blamed, Weak and Units are the failure as reported: what
	// blame named, whether only by an overlap rule, and the failing units.
	Evidence string
	Blamed   []state.LineID
	Weak     bool
	Units    []string
	// Culprits is what was learned afterwards: the sets of lines that
	// complete the failure. A tree fails when it holds every line of one.
	// Empty with Flake set: the failure never showed again.
	Culprits [][]state.LineID
	Flake    bool
}

// LineOf is the line of a train's i-th entry: named for its first change.
func LineOf(changes []state.ChangeID) state.LineID { return state.LineID(changes[0]) }

func (t Train) fails(tree []state.LineID) bool {
	if t.Flake {
		return false
	}
	return slices.ContainsFunc(t.Culprits, func(set []state.LineID) bool {
		for _, id := range set {
			if !slices.Contains(tree, id) {
				return false
			}
		}
		return true
	})
}

// Source replays trains in order, one segment a train. Rounds counts, for
// each train, the rounds of runs its probe took: every run the probe wants
// at once is claimed before any answers, as on free slots.
type Source struct {
	Trains []Train
	Rounds map[state.TrainID]int
	Runs   map[state.TrainID]int

	at     int
	queue  []state.Event
	opened bool
}

// Next implements replay.Source.
func (src *Source) Next(s state.State) (state.Event, string, bool) {
	for {
		if src.at >= len(src.Trains) {
			return nil, "", false
		}
		t := src.Trains[src.at]
		seg := string(t.ID)
		if len(src.queue) > 0 {
			ev := src.queue[0]
			src.queue = src.queue[1:]
			return ev, seg, true
		}
		if !src.opened {
			src.opened = true
			src.queue = t.history()
			return nil, seg, true
		}
		p := s.Probes[t.ID]
		needs := s.ProbeNeeds(t.ID)
		if p == nil || p.Done != "" || len(needs) == 0 {
			src.at, src.opened = src.at+1, false
			continue
		}
		if src.Rounds == nil {
			src.Rounds, src.Runs = map[state.TrainID]int{}, map[state.TrainID]int{}
		}
		src.Rounds[t.ID]++
		until := time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC)
		for _, n := range needs {
			src.queue = append(src.queue, state.ProbeClaimed{Train: t.ID, Tree: n.Tree, Wide: n.Wide, By: "replay", Until: until})
		}
		for i, n := range needs {
			ans := state.ProbePass
			if t.fails(n.Tree) {
				ans = state.ProbeFail
			}
			run := len(p.Runs) + i + 1
			src.Runs[t.ID]++
			src.queue = append(src.queue, state.ProbeRan{Train: t.ID, Run: run, By: "replay", Answer: ans, Log: fmt.Sprintf("replay/%s-%d.log", t.ID, run)})
		}
	}
}

// history is the train up to its failure report.
func (t Train) history() []state.Event {
	var evs []state.Event
	var ids []state.LineID
	for _, changes := range t.Lines {
		id := LineOf(changes)
		o := state.Offer{By: "replay", Line: id}
		for _, c := range changes {
			o.Changes = append(o.Changes, state.Change{ID: c, Head: state.Head(string(c) + "@" + string(t.ID))})
		}
		evs = append(evs, o, state.GateAccept{Line: id})
		ids = append(ids, id)
	}
	return append(evs,
		state.Assemble{Train: t.ID, Lines: ids},
		state.Built{Train: t.ID, Head: t.Head},
		state.Opened{Train: t.ID, PR: "pr-" + string(t.ID), Head: t.Head},
		state.CIFailed{Train: t.ID, Blamed: t.Blamed, Evidence: t.Evidence, Units: t.Units, Weak: t.Weak})
}

// Verdict says, in one line, what the probe made of a train: how it ended,
// the lines charged, and the lines that wait again.
func Verdict(s state.State, src *Source, t Train) string {
	p := s.Probes[t.ID]
	if p == nil {
		return fmt.Sprintf("%s: not probed (train %s)", t.ID, s.Trains[t.ID].State)
	}
	var charged, freed, other []string
	for _, changes := range t.Lines {
		l := s.Lines[LineOf(changes)]
		switch {
		case l.State == state.LineReturned && l.Cause == state.CauseCharged:
			charged = append(charged, string(l.ID))
		case l.State == state.LineWaiting:
			freed = append(freed, string(l.ID))
		default:
			other = append(other, string(l.ID)+" "+l.State.String())
		}
	}
	out := fmt.Sprintf("%s: %s in %d rounds, %d runs; charged: %s; waiting again, uncharged: %s", t.ID, p.Done, src.Rounds[t.ID], src.Runs[t.ID],
		orNone(charged), orNone(freed))
	if len(other) > 0 {
		out += "; " + strings.Join(other, ", ")
	}
	return out
}

func orNone(s []string) string {
	if len(s) == 0 {
		return "nobody"
	}
	return strings.Join(s, " ")
}
