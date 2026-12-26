package daemon

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/rolandpj1968/shunter/state"
	"github.com/rolandpj1968/shunter/store"
)

// stalls keeps the returnees' stall clocks and reports whether one stalls
// the queue now (Roland, 10 Dec, coordinator #1132). A line stalls while
// stallWhy says so, for at most StallMax each time it is returned: past
// that it is released, keeps its returns, and the judge is told. Each
// start and end is recorded, with why, so a restart keeps the clock and
// the report counts the stalled time.
func (d *Daemon) stalls(now time.Time) bool {
	acts, stalling := stallPlan(d.st.State(), d.st.Since().Stalls, d.policy, d.cfg.StallMax, now)
	for _, a := range acts {
		if !d.stall(a.line, a.returns, a.start, a.why) {
			return false
		}
		if a.alert != "" {
			d.alert(a.alert, a.msg)
		}
	}
	return stalling
}

// stallAct is a stall clock's start or end that stalls records, and the
// alert it raises with it, if any.
type stallAct struct {
	line       state.LineID
	returns    int
	start      bool
	why        string
	alert, msg string
}

// stallPlan is what stalls does on s at now, worked out and not done: the
// clocks it starts and ends, in order, and whether a returnee stalls the
// queue. It is pure, so that a preview (shunt preview) reads the stall as
// the runner would, and records nothing.
func stallPlan(s state.State, clocks map[state.LineID]store.Stall, p Policy, stallMax time.Duration, now time.Time) ([]stallAct, bool) {
	ids := map[state.LineID]bool{}
	for id := range s.Lines {
		ids[id] = true
	}
	for id := range clocks {
		ids[id] = true
	}
	var acts []stallAct
	stalling := false
	for _, id := range slices.Sorted(maps.Keys(ids)) {
		l := s.Lines[id]
		why, returns := "", 0
		if l != nil {
			returns = l.Returns
			if stallMax > 0 {
				why = stallWhy(s, p, l)
			}
		}
		x, seen := clocks[id]
		if seen && x.Open {
			switch {
			case why != "" && x.Returns == returns && now.Sub(x.Start) >= stallMax:
				msg := fmt.Sprintf("returnee %s stalled the queue %s, released: its fixer may be starved (add capacity or reprioritise)", id, minutes(stallMax))
				acts = append(acts, stallAct{line: id, returns: x.Returns, why: "released after " + minutes(stallMax),
					alert: fmt.Sprintf("stall:%s:%d", id, x.Returns), msg: msg})
				continue
			case why != "" && x.Returns == returns:
				stalling = true
				continue
			}
			acts = append(acts, stallAct{line: id, returns: x.Returns, why: stallEnd(l, stallMax <= 0 || p.Partition != PartitionReturns)})
			seen = false
		}
		if why == "" || (seen && x.Returns == returns) {
			continue
		}
		acts = append(acts, stallAct{line: id, returns: returns, start: true, why: why})
		stalling = true
	}
	return acts, stalling
}

// stall records a stall's start or end; false if the store failed.
func (d *Daemon) stall(id state.LineID, returns int, start bool, why string) bool {
	if err := d.st.Stall("runner", id, returns, start, why); err != nil {
		d.fatal = fmt.Errorf("daemon: the store failed; stopping: %w", err)
		return false
	}
	return true
}

// stallEnd is why a stall ended that was not released by its bound.
func stallEnd(l *state.Line, off bool) string {
	switch {
	case off:
		return "the stall is off"
	case l == nil:
		return "the line is gone"
	case l.State == state.LineWaiting:
		return "it can ride"
	}
	return "it is " + l.State.String()
}

// minutes writes d in whole minutes, "60m".
func minutes(d time.Duration) string { return fmt.Sprintf("%dm", int(d.Minutes())) }

// limits parks for the judge each line at its returns limit (Roland, 10 Dec,
// coordinator #1145), under PartitionReturns: the judge is told once, when
// its returns reach the limit, and it is parked once for those returns,
// when it next waits (a line with its owner can't be parked; its re-offer
// keeps the count). Its park's condition is the judge's: the runner never
// restores it, and a restored line is not parked again until it is
// returned once more.
func (d *Daemon) limits() {
	acts, _ := limitPlan(d.st.State(), d.st.Since().Limits, d.policy)
	for _, a := range acts {
		if a.reached {
			if err := d.st.ReturnsLimit("runner", a.line, a.returns, false); err != nil {
				d.fatal = fmt.Errorf("daemon: the store failed; stopping: %w", err)
				return
			}
			d.alert(fmt.Sprintf("limit:%s:%d", a.line, a.returns), limitMsg(a.line, a.returns))
		}
		if !a.parked {
			continue
		}
		if a.park != nil && d.apply("runner", *a.park) != nil {
			return
		}
		if err := d.st.ReturnsLimit("runner", a.line, a.returns, true); err != nil {
			d.fatal = fmt.Errorf("daemon: the store failed; stopping: %w", err)
			return
		}
	}
}

// limitAct is what limits does for one line at its returns limit: it
// records the limit reached (and tells the judge), and it parks the line,
// with the park to make when there is none yet.
type limitAct struct {
	line    state.LineID
	returns int
	reached bool
	parked  bool
	park    *state.ParkLines
}

// limitPlan is what limits does on s, worked out and not done: its acts in
// order, and s as it is after the parks they make (each applied through
// the machine, as the runner applies it). It is pure, so that a preview
// (shunt preview) sees the lines limits would park, and records nothing. A
// park the machine refuses ends the plan with it, as it ends limits.
func limitPlan(s state.State, limits map[state.LineID]store.Limit, p Policy) ([]limitAct, state.State) {
	n := p.ParkAfterReturns
	if p.Partition != PartitionReturns || n <= 0 {
		return nil, s
	}
	var acts []limitAct
	for _, id := range slices.Sorted(maps.Keys(s.Lines)) {
		l := s.Lines[id]
		if l.Returns < n || l.State == state.LineLanded || l.State == state.LineDropped {
			continue
		}
		a := limitAct{line: id, returns: l.Returns}
		x := limits[id]
		if x.Returns < l.Returns {
			a.reached = true
			x = store.Limit{Returns: l.Returns}
		}
		if x.Parked || l.State != state.LineWaiting {
			if a.reached {
				acts = append(acts, a)
			}
			continue
		}
		a.parked = true
		park := state.ParkID(fmt.Sprintf("%s-%s-%d", LimitCause, id, l.Returns))
		if s.Parks[park] == nil {
			a.park = &state.ParkLines{Park: park, Lines: []state.LineID{id}, Cond: LimitCond, Reason: LimitCause + ": " + limitMsg(id, l.Returns)}
		}
		acts = append(acts, a)
		if a.park != nil {
			next, _, err := state.Next(s, *a.park)
			if err != nil {
				return acts, s
			}
			s = next
		}
	}
	return acts, s
}

// The returns limit's park: its cause, named in its id and reason, and its
// condition, which only the judge's restore meets.
const (
	LimitCause = "returns-limit"
	LimitCond  = "returns-limit: the judge restores it, after rework, a split or a close"
)

func limitMsg(id state.LineID, returns int) string {
	return fmt.Sprintf("line %s returned %d×: its intent may be broken: rework, split or close?", id, returns)
}

// stallStatus is the status's word on the open stalls, or "".
func (d *Daemon) stallStatus(now time.Time) string {
	clocks := d.st.Since().Stalls
	var out []string
	for _, id := range slices.Sorted(maps.Keys(clocks)) {
		if x := clocks[id]; x.Open {
			out = append(out, fmt.Sprintf("STALLED by %s (returned %d×, %s of %s)", id, x.Returns,
				minutes(now.Sub(x.Start)), minutes(d.cfg.StallMax)))
		}
	}
	return strings.Join(out, ", ")
}
