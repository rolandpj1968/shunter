package daemon

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/rolandpj1968/shunter/state"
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
				msg := fmt.Sprintf("returnee %s stalled the queue %s, released", id, d.cfg.StallMax)
				if !d.stall(id, x.Returns, false, "released after "+d.cfg.StallMax.String()) {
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

// stallStatus is the status's word on the open stalls, or "".
func (d *Daemon) stallStatus(now time.Time) string {
	clocks := d.st.Since().Stalls
	var out []string
	for _, id := range slices.Sorted(maps.Keys(clocks)) {
		if x := clocks[id]; x.Open {
			out = append(out, fmt.Sprintf("STALLED by %s (returned %d×, %s of %s)", id, x.Returns,
				now.Sub(x.Start).Round(time.Minute), d.cfg.StallMax))
		}
	}
	return strings.Join(out, ", ")
}
