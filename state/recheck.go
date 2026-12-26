package state

import (
	"slices"
	"strings"
)

// A focused recheck after a fix (PROTOCOL.md §5.4; Roland, 26 Dec). A line
// charged and offered again by its owner, at new heads that only fix what
// it was charged for, is checked on what failed rather than by the full
// line check: the pre-flight steps named, on the line freshened onto
// trunk in the runner's clone, then the failing units, run by a checker on
// the line merged onto trunk, as a probe run is. Which it is, fix or
// rework, is the runner's reading of the two net diffs (RecheckDecided);
// the machine keeps what failed at the charge (Line.Failing) and guards
// what makes a focused recheck safe: a line once green, the gate on, and
// something to run.

// failing is what failed at the charge of l, from the state it was in
// (setLine): the train it rode or that probed it, with that train's
// failing units and jobs, and its probe's units; or, waiting, its line
// check or its freshen. The pre-flight step is read from the reason.
func (m *machine) failing(l *Line, from LineState, reason string) *Failing {
	f := &Failing{Step: failedStep(reason)}
	for _, c := range l.Changes {
		f.Heads = append(f.Heads, c.Head)
	}
	var tid TrainID
	switch {
	case from == LineRiding:
		tid = l.Train
	case from == LineSuspect:
		tid = l.Probe
	default:
		f.By = "line-check"
		if strings.HasPrefix(reason, "freshen: ") {
			f.By = "freshen"
		}
		if m.s.Rechecking(l) {
			// Its focused recheck failed: the fix did not fix it, and what
			// failed is still what it ran, whichever part failed.
			f.Units = slices.Clone(l.Recheck.Units)
			if f.Step == "" && l.Failing != nil {
				f.Step = l.Failing.Step
			}
		}
		return f
	}
	f.By, f.Train = "train", tid
	if t := m.s.Trains[tid]; t != nil {
		f.Units = slices.Clone(t.Units)
		f.Jobs = slices.Clone(t.Jobs)
	}
	if p := m.s.Probes[tid]; p != nil {
		for _, u := range p.Units {
			if !slices.Contains(f.Units, u) {
				f.Units = append(f.Units, u)
			}
		}
	}
	return f
}

// failedStep is the pre-flight step a failure's evidence names, as the
// pre-flight hook words it ("pre-flight step <name> failed"), or "".
func failedStep(evidence string) string {
	const at = "pre-flight step "
	i := strings.Index(evidence, at)
	if i < 0 {
		return ""
	}
	rest := evidence[i+len(at):]
	name, tail, ok := strings.Cut(rest, " ")
	if !ok || !strings.HasPrefix(tail, "failed") || name == "" {
		return ""
	}
	return name
}

// recheckDecided records how a line offered again after a charge is
// checked at its heads (RecheckDecided).
func (m *machine) recheckDecided(e RecheckDecided) error {
	l, err := m.line(e.Line)
	if err != nil {
		return err
	}
	switch {
	case e.Why == "":
		return bad(ErrReason, "a recheck says how it was decided")
	case l.State != LineWaiting:
		return bad(ErrState, "line %s is %s, not waiting", l.ID, l.State)
	case !l.AtHeads(e.Heads):
		return bad(ErrHead, "line %s is not at the heads the recheck was decided at", l.ID)
	case l.Failing == nil:
		return bad(ErrState, "line %s was not charged: it has nothing to recheck", l.ID)
	case l.CheckCurrent():
		return bad(ErrState, "line %s holds a current green already", l.ID)
	}
	if e.Focused {
		switch {
		case !m.s.Config.RequireCheck:
			return bad(ErrState, "the line-check gate is off: nothing waits on a recheck")
		case !l.Greened:
			return bad(ErrState, "line %s has never passed its line check: it gets the full one", l.ID)
		case len(e.Steps) == 0:
			return bad(ErrInput, "a focused recheck runs pre-flight steps on the line freshened onto trunk")
		case len(e.Units) == 0 && l.Failing.Step == "":
			return bad(ErrInput, "a focused recheck of line %s has nothing that failed to run again", l.ID)
		}
	}
	l.Recheck = &Recheck{Heads: slices.Clone(e.Heads), Focused: e.Focused, Units: slices.Clone(e.Units), Steps: slices.Clone(e.Steps), Why: e.Why}
	return nil
}

// firstLine is s up to its first newline, trimmed.
func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}
