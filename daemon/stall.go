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
	s := d.st.State()
	clocks := d.st.Since().Stalls
	ids := map[state.LineID]bool{}
	for id := range s.Lines {
		ids[id] = true
	}
	for id := range clocks {
		ids[id] = true
	}
	stalling := false
	for _, id := range slices.Sorted(maps.Keys(ids)) {
		l := s.Lines[id]
		why, returns := "", 0
		if l != nil {
			returns = l.Returns
			if d.cfg.StallMax > 0 {
				why = stallWhy(s, d.policy, l)
			}
		}
		x, seen := clocks[id]
		if seen && x.Open {
			switch {
			case why != "" && x.Returns == returns && now.Sub(x.Start) >= d.cfg.StallMax:
				msg := fmt.Sprintf("returnee %s stalled the queue %s, released: its fixer may be starved (add capacity or reprioritise)", id, minutes(d.cfg.StallMax))
				if !d.stall(id, x.Returns, false, "released after "+minutes(d.cfg.StallMax)) {
					return false
				}
				d.alert(fmt.Sprintf("stall:%s:%d", id, x.Returns), msg)
				continue
			case why != "" && x.Returns == returns:
				stalling = true
				continue
			}
			if !d.stall(id, x.Returns, false, stallEnd(l, d.cfg.StallMax <= 0 || d.policy.Partition != PartitionReturns)) {
				return false
			}
			seen = false
		}
		if why == "" || (seen && x.Returns == returns) {
			continue
		}
		if !d.stall(id, returns, true, why) {
			return false
		}
		stalling = true
	}
	return stalling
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
	n := d.policy.ParkAfterReturns
	if d.policy.Partition != PartitionReturns || n <= 0 {
		return
	}
	s := d.st.State()
	for _, id := range slices.Sorted(maps.Keys(s.Lines)) {
		l := s.Lines[id]
		if l.Returns < n || l.State == state.LineLanded || l.State == state.LineDropped {
			continue
		}
		x := d.st.Since().Limits[id]
		if x.Returns < l.Returns {
			if err := d.st.ReturnsLimit("runner", id, l.Returns, false); err != nil {
				d.fatal = fmt.Errorf("daemon: the store failed; stopping: %w", err)
				return
			}
			d.alert(fmt.Sprintf("limit:%s:%d", id, l.Returns), limitMsg(id, l.Returns))
			x = store.Limit{Returns: l.Returns}
		}
		if x.Parked || l.State != state.LineWaiting {
			continue
		}
		park := state.ParkID(fmt.Sprintf("%s-%s-%d", LimitCause, id, l.Returns))
		if s.Parks[park] == nil {
			if d.apply("runner", state.ParkLines{Park: park, Lines: []state.LineID{id}, Cond: LimitCond, Reason: LimitCause + ": " + limitMsg(id, l.Returns)}) != nil {
				return
			}
		}
		if err := d.st.ReturnsLimit("runner", id, l.Returns, true); err != nil {
			d.fatal = fmt.Errorf("daemon: the store failed; stopping: %w", err)
			return
		}
		s = d.st.State()
	}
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
