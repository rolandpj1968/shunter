package daemon

import (
	"context"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/rolandpj1968/shunter/adapter"
	"github.com/rolandpj1968/shunter/state"
)

// reofferEvery is how often the re-offerer looks at the lines sent back
// uncharged.
const reofferEvery = 5 * time.Minute

// uncharged reports whether a returned line went back for no fault of its
// own, and so is the runner's to offer again once it is clean: a conflict
// with trunk only a person could resolve (L36), or its base lost. A charged
// line comes back only by its owner's word (P3, I11), a refused one by a new
// offer, and one the judge returned by the judge's.
func uncharged(l *state.Line) bool {
	return l.State == state.LineReturned && (l.Cause == state.CauseConflict || l.Cause == state.CauseBaseLost)
}

// closable reports whether a line is one the runner drops when the forge
// reads a change of it closed (rows L43 to L45): one off the
// train path, waiting, parked or back with its owner. A held line waits for
// its release, and a riding one for its train to end.
func closable(l *state.Line) bool {
	switch l.State {
	case state.LineWaiting, state.LineParked, state.LineReturned:
		return true
	}
	return false
}

// reofferCheck is one line to look at, outside the loop.
type reofferCheck struct {
	line state.Line
	live map[state.ChangeID]state.LineID
	// tried is the key of the heads and trunk last found in conflict.
	tried string
	// closedOnly says the line is read only for a change closed on the forge:
	// it is not one the runner offers again.
	closedOnly bool
}

// reoffered is what a look found: the lines that merge now, as the forge
// describes them, the keys found in conflict, and the lines with a change
// closed, as the events that drop them.
type reoffered struct {
	clean  map[state.LineID][]adapter.ChangeInfo
	tried  map[state.LineID]string
	closed map[state.LineID]state.Closed
}

// reoffer offers again, at its first offer's age, each line sent back
// uncharged once its changes are open, its base is live or landed, and it
// merges onto trunk with no person (owner's ruling of 24 Nov,
// docs/queue-as-bag.md §4; docs/cutover-readiness.md B7). The gate then runs
// on it as on any offer.
//
// The same look drops each waiting, parked or returned line a change of
// which the forge reads closed (rows L43 to L45), unlanded or landed by
// another way: its owner closed it, or it is on trunk already, and the line
// is not the queue's to keep, nor to alert on for ever.
func (d *Daemon) reoffer(now time.Time, s state.State) {
	if d.ad.Forge == nil || d.reoffering || now.Sub(d.reofferedAt) < reofferEvery {
		return
	}
	m, _ := d.ad.Git.(adapter.Merger)
	var checks []reofferCheck
	for _, l := range s.Lines {
		switch {
		case uncharged(l) && m != nil:
			checks = append(checks, reofferCheck{line: copyLine(l), live: liveChanges(s, l.ID), tried: d.mergeTried[l.ID]})
		case closable(l):
			checks = append(checks, reofferCheck{line: copyLine(l), closedOnly: true})
		}
	}
	d.reofferedAt = now
	if len(checks) == 0 {
		return
	}
	d.reoffering = true
	forge, trunk := d.ad.Forge, s.Trunk
	d.wg.Add(1)
	go func() {
		defer d.wg.Done()
		ctx, cancel := context.WithTimeout(context.Background(), d.cfg.Call)
		defer cancel()
		found := lookAgain(ctx, forge, m, trunk, checks)
		select {
		case d.results <- result{reoffer: &found, actor: "re-offerer"}:
		case <-d.quit:
		}
	}()
}

// lookAgain reads each line from the forge and tests its merge. A reading
// that fails decides nothing: the line is looked at again next time.
func lookAgain(ctx context.Context, f adapter.Forge, m adapter.Merger, trunk state.Head, checks []reofferCheck) reoffered {
	out := reoffered{clean: map[state.LineID][]adapter.ChangeInfo{}, tried: map[state.LineID]string{}, closed: map[state.LineID]state.Closed{}}
	for _, c := range checks {
		ids := make([]state.ChangeID, len(c.line.Changes))
		for i, ch := range c.line.Changes {
			ids[i] = ch.ID
		}
		info, err := f.Describe(ctx, ids)
		if err != nil || len(info) != len(ids) {
			continue
		}
		if ev, ok := closedIn(c.line.ID, info); ok {
			out.closed[c.line.ID] = ev
			continue
		}
		if c.closedOnly || !allOpen(info) {
			continue
		}
		if b := info[0].Base; b != "" && c.live[b] == "" {
			base, err := f.Describe(ctx, []state.ChangeID{b})
			if err != nil || len(base) != 1 || !base[0].Landed {
				continue
			}
		}
		line := adapter.BuildLine{ID: c.line.ID, Bases: append([]state.Head(nil), c.line.Landed...)}
		key := []string{string(trunk)}
		for _, ch := range info {
			line.Changes = append(line.Changes, state.Change{ID: ch.ID, Head: ch.Head})
			key = append(key, string(ch.Head))
		}
		k := strings.Join(key, " ")
		if k == c.tried {
			continue
		}
		conflict, err := m.Merges(ctx, line, trunk)
		switch {
		case err != nil:
		case conflict != "":
			out.tried[c.line.ID] = k
		default:
			out.clean[c.line.ID] = info
		}
	}
	return out
}

// closedIn is the event that drops line l for the first of its changes the
// forge reads closed, unlanded first, or false when every change is open.
func closedIn(l state.LineID, info []adapter.ChangeInfo) (state.Closed, bool) {
	var landed *adapter.ChangeInfo
	for i, c := range info {
		switch {
		case c.Open:
		case !c.Landed:
			return state.Closed{Line: l, Change: c.ID}, true
		case landed == nil:
			landed = &info[i]
		}
	}
	if landed != nil {
		return state.Closed{Line: l, Change: landed.ID, Landed: true}, true
	}
	return state.Closed{}, false
}

func allOpen(info []adapter.ChangeInfo) bool {
	for _, c := range info {
		if !c.Open {
			return false
		}
	}
	return true
}

// reofferDone drops each line found with a change closed, if it is
// still where it may be dropped, and offers again each line found clean that
// is still sent back uncharged, as its owner, so that it stays with them.
func (d *Daemon) reofferDone(r result) {
	d.reoffering = false
	for id, k := range r.reoffer.tried {
		d.mergeTried[id] = k
	}
	for _, id := range slices.Sorted(maps.Keys(r.reoffer.closed)) {
		l := d.st.State().Lines[id]
		if l == nil || !closable(l) {
			continue
		}
		delete(d.mergeTried, id)
		if d.apply(r.actor, r.reoffer.closed[id]) != nil && d.fatal != nil {
			return
		}
	}
	for id, info := range r.reoffer.clean {
		s := d.st.State()
		l := s.Lines[id]
		if l == nil || !uncharged(l) {
			continue
		}
		delete(d.mergeTried, id)
		o := OfferFor(s, info, l.Alone)
		o.By = l.Owner
		if d.apply(r.actor, o) != nil && d.fatal != nil {
			return
		}
	}
}
