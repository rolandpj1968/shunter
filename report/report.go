// Package report reads a store's log, read-only, and measures each joining
// policy's window (docs/configurable-policy.md §5): landings per hour, time
// to land by generation, pass rate by train makeup, and CI runs per landed
// line. A train belongs to the window of its own policy, recorded on its
// Assemble, not of the time it ended.
package report

import (
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/rolandpj1968/shunter/state"
	"github.com/rolandpj1968/shunter/store"
)

// Before is the window of the trains assembled before policies were
// recorded.
const Before = "(before policies)"

// Returnee is the returns at which a line counts as a returnee in the
// makeup of a train and its generation at landing.
const Returnee = 2

// Window is what one policy's trains did.
type Window struct {
	Policy string
	// Hours is the time the queue ran under the policy and was not paused.
	Hours float64
	// LinesLanded and TrainsLanded are the landings of its trains.
	LinesLanded, TrainsLanded int
	// FirstToLand and LastToLand are each landed line's wait from its first
	// offer and from its last, by its generation at landing: "0", "1", "2+".
	FirstToLand, LastToLand map[string][]time.Duration
	// Spanning are landed lines first offered before the window began.
	Spanning int
	// Ended counts its trains by how they ended; Makeup counts landed and
	// failed trains by makeup, size and inert content.
	Ended  map[string]int
	Makeup map[string]*Pass
	// CIRuns is the CI runs its trains took: each opening and each rerun.
	CIRuns int
	// Stalled is the time a returnee stalled the queue (coordinator #1132),
	// paused or not; Stalls the stalls begun, Released those its bound ended.
	Stalled          time.Duration
	Stalls, Released int
	// LimitParks is the lines parked at their returns limit (coordinator
	// #1145).
	LimitParks int
}

// Pass is landed over landed and failed.
type Pass struct{ Landed, Failed int }

type line struct {
	first, last time.Time
	returns     int
	inert       bool
}

type train struct {
	policy string
	makeup string
	size   int
	inert  bool
	ended  bool
}

// Analyse measures the windows of the records, in the order the policies
// first appear.
func Analyse(recs []store.Record) []*Window {
	windows := map[string]*Window{}
	var order []string
	win := func(id string) *Window {
		if id == "" {
			id = Before
		}
		w := windows[id]
		if w == nil {
			w = &Window{Policy: id, FirstToLand: map[string][]time.Duration{}, LastToLand: map[string][]time.Duration{},
				Ended: map[string]int{}, Makeup: map[string]*Pass{}}
			windows[id] = w
			order = append(order, id)
		}
		return w
	}
	lines := map[state.LineID]*line{}
	trains := map[state.TrainID]*train{}
	rides := map[state.LineID]state.TrainID{} // the train each line last joined
	starts := map[string]time.Time{}          // a window's first start
	current, paused := Before, false
	var since time.Time // when the running, unpaused stretch began
	stretch := func(at time.Time) {
		if !paused && !since.IsZero() && at.After(since) {
			win(current).Hours += at.Sub(since).Hours()
		}
		since = at
	}
	open := map[state.LineID]bool{} // the stalls open
	var stalledSince time.Time
	stall := func(at time.Time) {
		if len(open) > 0 && at.After(stalledSince) {
			win(current).Stalled += at.Sub(stalledSince)
		}
		stalledSince = at
	}
	for _, r := range recs {
		switch r.Kind {
		case store.KindStallStart:
			stall(r.Time)
			open[r.Line] = true
			win(current).Stalls++
			continue
		case store.KindReturnsLimit:
			if r.Result == store.LimitParked {
				win(current).LimitParks++
			}
			continue
		case store.KindStallEnd:
			stall(r.Time)
			delete(open, r.Line)
			if strings.HasPrefix(r.Result, "released") {
				win(current).Released++
			}
			continue
		}
		if r.Kind == store.KindStart {
			stall(r.Time)
			stretch(r.Time)
			current = Before
			if r.Policy != nil {
				current = r.Policy.ID
			}
			win(current)
			if _, ok := starts[current]; !ok {
				starts[current] = r.Time
			}
			continue
		}
		if r.Kind != store.KindApplied || r.Event == nil {
			continue
		}
		ev, err := store.Decode(*r.Event)
		if err != nil {
			continue
		}
		switch e := ev.(type) {
		case state.Pause:
			stretch(r.Time)
			paused = true
		case state.Resume:
			stretch(r.Time)
			paused = false
		case state.GateAccept:
			if l := lines[e.Line]; l != nil {
				l.inert = e.Inert
			}
		case state.HeadMoved:
			if l := lines[e.Line]; l != nil {
				l.inert = false
			}
		case state.CIRerun:
			if t := trains[e.Train]; t != nil {
				win(t.policy).CIRuns++
			}
		case state.Assemble:
			t := &train{policy: e.Policy, size: len(e.Lines)}
			gens := map[bool]bool{}
			for _, id := range e.Lines {
				l := lines[id]
				if l == nil {
					continue
				}
				t.inert = t.inert || l.inert
				if !l.inert {
					gens[l.returns >= Returnee] = true
				}
			}
			switch {
			case len(gens) == 2:
				t.makeup = "mixed"
			case gens[true]:
				t.makeup = "returnees"
			default:
				t.makeup = "fresh"
			}
			trains[e.Train] = t
			for _, id := range e.Lines {
				rides[id] = e.Train
			}
			win(e.Policy)
		}
		for _, k := range r.Effects {
			if k.Kind != state.EffRecord {
				continue
			}
			if k.Line != "" {
				l := lines[k.Line]
				if l == nil {
					l = &line{first: r.Time, last: r.Time}
					lines[k.Line] = l
				}
				switch {
				case k.To == state.LineOffered.String():
					l.last = r.Time
				case k.To == state.LineReturned.String() && k.Cause == state.CauseCharged:
					l.returns++
				}
				continue
			}
			t := trains[k.Train]
			if t == nil {
				continue
			}
			w := win(t.policy)
			if k.To == state.TrainTesting.String() {
				w.CIRuns++
			}
			if t.ended {
				continue
			}
			switch k.To {
			case state.TrainLanded.String(), state.TrainFailed.String(), state.TrainVoid.String(), state.TrainAborted.String(), state.TrainEmpty.String():
				t.ended = true
				w.Ended[k.To]++
				if k.To == state.TrainLanded.String() || k.To == state.TrainFailed.String() {
					key := fmt.Sprintf("%s, %d lines, %s", t.makeup, t.size, map[bool]string{true: "with inert", false: "no inert"}[t.inert])
					p := w.Makeup[key]
					if p == nil {
						p = &Pass{}
						w.Makeup[key] = p
					}
					if k.To == state.TrainLanded.String() {
						p.Landed++
						w.TrainsLanded++
					} else {
						p.Failed++
					}
				}
			}
		}
		// Lines land in the record that lands their train.
		for _, k := range r.Effects {
			if k.Kind != state.EffRecord || k.Line == "" || k.To != state.LineLanded.String() {
				continue
			}
			l := lines[k.Line]
			id := ""
			if t := trains[rides[k.Line]]; t != nil {
				id = t.policy
			}
			w := win(id)
			w.LinesLanded++
			g := generation(l.returns)
			w.FirstToLand[g] = append(w.FirstToLand[g], r.Time.Sub(l.first))
			w.LastToLand[g] = append(w.LastToLand[g], r.Time.Sub(l.last))
			if s, ok := starts[w.Policy]; ok && l.first.Before(s) {
				w.Spanning++
			}
		}
	}
	if len(recs) > 0 {
		stretch(recs[len(recs)-1].Time)
		stall(recs[len(recs)-1].Time)
	}
	out := make([]*Window, len(order))
	for i, id := range order {
		out[i] = windows[id]
	}
	return out
}

func generation(returns int) string {
	switch {
	case returns >= Returnee:
		return "2+"
	case returns == 1:
		return "1"
	}
	return "0"
}

// centile is the p-th centile of ds, by the nearest rank.
func centile(ds []time.Duration, p int) time.Duration {
	s := slices.Clone(ds)
	slices.Sort(s)
	i := (p*len(s)+99)/100 - 1
	return s[max(i, 0)]
}

// Format prints one block a window. A window with fewer than minTrains
// ended trains prints a warning in place of its rates.
func Format(ws []*Window, minTrains int) string {
	var b strings.Builder
	for _, w := range ws {
		ended := 0
		for _, n := range w.Ended {
			ended += n
		}
		fmt.Fprintf(&b, "policy %s\n", w.Policy)
		fmt.Fprintf(&b, "  ran %.1f h unpaused; trains ended %d (%s)\n", w.Hours, ended, counts(w.Ended))
		if w.Stalls > 0 || w.Stalled > 0 {
			fmt.Fprintf(&b, "  stalled by returnees %.0f min (%d stalls, %d released by the bound)\n", w.Stalled.Minutes(), w.Stalls, w.Released)
		}
		if w.LimitParks > 0 {
			fmt.Fprintf(&b, "  parked at the returns limit: %d lines\n", w.LimitParks)
		}
		if ended < minTrains {
			fmt.Fprintf(&b, "  WARNING: fewer than %d ended trains: too few to compare; no rates\n\n", minTrains)
			continue
		}
		if w.Hours > 0 {
			fmt.Fprintf(&b, "  landings per hour: %.2f lines, %.2f trains\n", float64(w.LinesLanded)/w.Hours, float64(w.TrainsLanded)/w.Hours)
		}
		for _, g := range []string{"0", "1", "2+"} {
			f, l := w.FirstToLand[g], w.LastToLand[g]
			if len(f) == 0 {
				continue
			}
			fmt.Fprintf(&b, "  time to land, %s returns (%d lines): first offer median %s p90 %s; last offer median %s p90 %s\n",
				g, len(f), round(centile(f, 50)), round(centile(f, 90)), round(centile(l, 50)), round(centile(l, 90)))
		}
		if pass := w.Ended[state.TrainLanded.String()] + w.Ended[state.TrainFailed.String()]; pass > 0 {
			fmt.Fprintf(&b, "  pass rate: %d of %d (%.0f%%)\n", w.Ended[state.TrainLanded.String()], pass, 100*float64(w.Ended[state.TrainLanded.String()])/float64(pass))
		}
		keys := make([]string, 0, len(w.Makeup))
		for k := range w.Makeup {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			p := w.Makeup[k]
			fmt.Fprintf(&b, "    %s: %d of %d\n", k, p.Landed, p.Landed+p.Failed)
		}
		if w.LinesLanded > 0 {
			fmt.Fprintf(&b, "  CI runs per landed line: %.2f (%d runs)\n", float64(w.CIRuns)/float64(w.LinesLanded), w.CIRuns)
		}
		if w.Spanning > 0 {
			fmt.Fprintf(&b, "  %d landed lines were first offered before this window began\n", w.Spanning)
		}
		b.WriteString("\n")
	}
	return b.String()
}

func counts(m map[string]int) string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, len(keys))
	for i, k := range keys {
		parts[i] = fmt.Sprintf("%s %d", k, m[k])
	}
	return strings.Join(parts, ", ")
}

func round(d time.Duration) time.Duration { return d.Round(time.Minute) }
