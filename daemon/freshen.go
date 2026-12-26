package daemon

import (
	"context"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/rolandpj1968/shunter/adapter"
	"github.com/rolandpj1968/shunter/state"
	"github.com/rolandpj1968/shunter/store"
)

// Freshening an aged line (PROTOCOL.md §5.4). A waiting line whose green
// is old, against a trunk that has moved since, is the commonest way a
// train of eight fails at pre-flight: a test trunk gained since demands
// what the line lacks, or its generated files no longer build on trunk.
// While the chain is full, so that no train can be assembled, the runner
// takes the lines the next train would take, by the joining rule, and
// freshens the due ones, at most FreshenMax at once: each is put on trunk
// alone in the runner's clone, as a build would put it (nothing is pushed),
// and only the pre-flight steps FreshenSteps run on it. A pass is recorded
// on the line, which boards as before; a failure charges it as a red line
// check does; a conflict with trunk goes to the rebase, then its owner.
//
// A freshen never holds a train back: when a train can be assembled, every
// freshen in flight ends, with no verdict, and its line boards as it is
// (yieldFreshens). Its train's own pre-flight judges it then, as before.

// freshenCall builds the function that performs a freshen effect.
func (d *Daemon) freshenCall(s state.State, k store.Keyed) (func(context.Context) result, time.Duration) {
	ln := s.Lines[k.Line]
	if ln == nil || ln.Freshening == nil {
		return nil, 0
	}
	l := copyLine(ln)
	key := state.CheckKey{Heads: slices.Clone(ln.Freshening.Heads), Trunk: ln.Freshening.Trunk, Checker: ln.Freshening.Checker}
	bl := adapter.BuildLine{ID: l.ID, Changes: append([]state.Change(nil), l.Changes...)}
	bl.Upstream, bl.Bases = stackedOn(s, ln)
	fr, _ := d.ad.Git.(adapter.Freshener)
	steps := slices.Clone(d.cfg.FreshenSteps)
	if s.Rechecking(ln) {
		// The first part of a focused recheck (recheck.go): its own steps,
		// the failed pre-flight step among them.
		steps = slices.Clone(ln.Recheck.Steps)
	}
	return func(ctx context.Context) result {
		ev := state.Freshened{Line: l.ID, Key: key}
		var moves []state.Event
		if fr == nil {
			ev.NoVerdict = "the builder can't freshen"
			return result{events: evs(ev), actor: "runner"}
		}
		res, err := fr.Freshen(ctx, k.Key, adapter.FreshenRequest{Line: bl, Trunk: key.Trunk, Steps: steps})
		switch {
		case err != nil:
			// A freshen that crashed, hung or could not fetch has found
			// nothing: no verdict, never a charge, and never retried as an
			// effect (the runner freshens again at a new trunk).
			ev.NoVerdict = "the freshen gave no answer: " + err.Error()
		case len(res.Moved) > 0:
			ev.NoVerdict = "a change of the line was pushed to"
			for _, c := range l.Changes {
				if h, ok := res.Moved[c.ID]; ok && h != "" && h != c.Head {
					moves = append(moves, state.HeadMoved{Line: l.ID, Change: c.ID, Head: h})
				}
			}
		case res.Conflict != "":
			ev.Conflict = res.Conflict
		case res.Failed:
			ev.Evidence = orWhy(res.Evidence, "a freshen step failed with the line on trunk, and passes on trunk alone")
		case res.Pass:
			ev.Pass = true
		default:
			ev.NoVerdict = orWhy(res.NoVerdict, "no verdict")
		}
		if ev.NoVerdict != "" {
			d.log.Printf("line %s: freshen onto %s: no verdict: %s", l.ID, short(key.Trunk), firstLine(ev.NoVerdict))
		}
		return result{events: append(evs(ev), moves...), actor: "runner"}
	}, d.cfg.Build
}

// freshen starts the freshens that are due (the package comment above):
// with freshening on, the builder able to, the queue not paused, the chain
// full and no train assembling, the lines of the next boarding window
// whose green is older than FreshenAfter and whose trunk has moved, up to
// FreshenMax at once. stalled is whether a returnee stalls the queue, as
// the joining rule reads it.
func (d *Daemon) freshen(now time.Time, stalled bool) {
	if d.cfg.FreshenAfter <= 0 || d.fatal != nil {
		return
	}
	if _, ok := d.ad.Git.(adapter.Freshener); !ok {
		return
	}
	s := d.st.State()
	owed := map[state.LineID]bool{}
	for _, k := range d.st.Pending() {
		if k.Kind == state.EffFreshen {
			owed[k.Line] = true
		}
	}
	// A freshen whose effect is no longer owed can bring no answer: end it,
	// so that its line is not kept from riding.
	for _, id := range s.Freshenings() {
		if !owed[id] {
			if d.apply("runner", state.Freshened{Line: id, Key: *s.Lines[id].Freshening, NoVerdict: "its freshen is no longer owed"}) != nil && d.fatal != nil {
				return
			}
		}
	}
	s = d.st.State()
	if !chainFull(s) {
		return
	}
	for _, id := range s.Live() {
		if s.Trains[id].State == state.TrainAssembling {
			return
		}
	}
	running := len(s.Freshenings())
	if running >= d.cfg.FreshenMax {
		return
	}
	since := d.st.Since()
	for _, id := range d.window(s, stalled) {
		if running >= d.cfg.FreshenMax {
			return
		}
		l := s.Lines[id]
		if owed[id] || !d.freshenDue(s, since, l, now) {
			continue
		}
		key := state.CheckKey{Heads: lineHeads(l), Trunk: s.Trunk, Checker: s.Checkers[state.CheckerPreflight]}
		if d.freshTried[id] == triedKey(key) {
			// Freshened at these heads onto this trunk already, with no
			// verdict: again only once one moves.
			continue
		}
		if err := d.apply("runner", state.FreshenStarted{Line: id, Key: key, Max: d.cfg.FreshenMax}); err != nil {
			if d.fatal != nil {
				return
			}
			continue
		}
		d.freshTried[id] = triedKey(key)
		running++
		s = d.st.State()
	}
}

// chainFull reports whether no train can be assembled now for the chain's
// sake: it is as deep as the queue allows, or a train in it is decided red.
// Only then does a freshen start: a line that could board now boards, and
// its train's pre-flight judges it.
func chainFull(s state.State) bool {
	return !s.Paused && (len(s.Chain) >= s.Config.Depth || s.DecidedRed() != "")
}

// window is the lines the next train would take, by the joining rule, as
// if no line were being freshened: a line being freshened is in the window
// it would be in.
func (d *Daemon) window(s state.State, stalled bool) []state.LineID {
	s = unfreshened(s)
	p := d.policy
	p.Stalled = stalled
	return decide(s, p).Lines
}

// unfreshened is s with no freshen in flight, for the joining rule's eyes
// only: the lines are copied where they change.
func unfreshened(s state.State) state.State {
	ids := s.Freshenings()
	if len(ids) == 0 {
		return s
	}
	s.Lines = maps.Clone(s.Lines)
	for _, id := range ids {
		c := *s.Lines[id]
		c.Freshening = nil
		s.Lines[id] = &c
	}
	return s
}

// freshenDue reports whether a line of the window is due a freshen: it
// waits, can ride, is on trunk (its base, if any, has landed: a line on an
// unlanded base is not freshened, its base is), no line check is claimed
// for it, its green (or, with none at its heads, its time in its state)
// is older than FreshenAfter, and trunk has moved since that green.
func (d *Daemon) freshenDue(s state.State, since store.Since, l *state.Line, now time.Time) bool {
	if l == nil || l.State != state.LineWaiting || l.Freshening != nil || l.Claim != nil || !s.CanRide(l, nil) {
		return false
	}
	if b := s.Lines[l.Base]; l.Base != "" && (b == nil || b.State != state.LineLanded) {
		return false
	}
	var on state.Head
	switch {
	case l.FreshCurrent():
		on = l.FreshenedOn
	case l.CheckCurrent():
		on = l.CheckedOn
	}
	if on == s.Trunk {
		return false
	}
	at, ok := since.Fresh[l.ID]
	if !ok {
		at, ok = since.Lines[l.ID]
	}
	return !ok || now.Sub(at) >= d.cfg.FreshenAfter
}

// yieldFreshens ends every freshen in flight, with no verdict, because a
// train is about to be assembled: a freshen never holds a train back, nor
// the work tree a build needs. Its line boards as it is.
func (d *Daemon) yieldFreshens() {
	for _, ev := range freshensEnded(d.st.State()) {
		if d.apply("runner", ev) != nil && d.fatal != nil {
			return
		}
	}
}

// freshensEnded is the events that end every freshen in s, as a train is
// assembled (yieldFreshens).
func freshensEnded(s state.State) []state.Event {
	var out []state.Event
	for _, id := range s.Freshenings() {
		if s.Rechecking(s.Lines[id]) {
			// A focused recheck: its line can't board until it passes, so
			// it holds no train back, and goes on (recheck.go).
			continue
		}
		out = append(out, state.Freshened{Line: id, Key: *s.Lines[id].Freshening, NoVerdict: "a train is assembled: the line boards as it is"})
	}
	return out
}

func lineHeads(l *state.Line) []state.Head {
	out := make([]state.Head, len(l.Changes))
	for i, c := range l.Changes {
		out[i] = c.Head
	}
	return out
}

func triedKey(k state.CheckKey) string {
	hs := make([]string, len(k.Heads))
	for i, h := range k.Heads {
		hs[i] = string(h)
	}
	return strings.Join(hs, ",") + "@" + string(k.Trunk) + "@" + k.Checker
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}
