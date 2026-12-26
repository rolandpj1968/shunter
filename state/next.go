package state

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

// Next applies one event. It returns the new state and the effects the runner
// must perform, or an error and the state unchanged. It is pure: the same
// state and event always give the same answer, and nothing happens outside.
func Next(s State, ev Event) (State, []Effect, error) {
	if s.Lines == nil {
		return s, nil, fmt.Errorf("%w: a state must come from New", ErrInput)
	}
	m := &machine{s: s.clone()}
	if err := m.apply(ev); err != nil {
		return s, nil, fmt.Errorf("%s: %w", ev.event(), err)
	}
	if err := m.settle(); err != nil {
		return s, nil, fmt.Errorf("%s: %w", ev.event(), err)
	}
	for _, e := range m.fx {
		if e.Kind != EffRecord {
			continue
		}
		subject, id := sLine, string(e.Line)
		if e.Line == "" {
			subject, id = sTrain, string(e.Train)
		}
		if !legal[key(subject, e.From, e.To, e.Cause)] {
			return s, nil, fmt.Errorf("%s: %w: %s %s %s to %s (%s)", ev.event(), ErrTable, subject, id, e.From, e.To, e.Cause)
		}
	}
	return m.s, m.fx, nil
}

type machine struct {
	s  State
	fx []Effect
}

func bad(err error, format string, a ...any) error {
	return fmt.Errorf("%w: %s", err, fmt.Sprintf(format, a...))
}

func (m *machine) emit(e Effect) { m.fx = append(m.fx, e) }

func (m *machine) line(id LineID) (*Line, error) {
	l, ok := m.s.Lines[id]
	if !ok || l.State == LineNone {
		return nil, bad(ErrUnknown, "line %q", id)
	}
	return l, nil
}

func (m *machine) train(id TrainID) (*Train, error) {
	t, ok := m.s.Trains[id]
	if !ok {
		return nil, bad(ErrUnknown, "train %q", id)
	}
	return t, nil
}

// setLine is the only place a line changes state. It records the transition,
// tells the owner where the protocol says the owner is told, and moves the
// lines stacked on this one when it is spent: a waiting line whose base is
// returned or dropped goes back too, uncharged (I3). One that rides goes
// back when its train ends (place), and one that is held or parked when it
// is released or restored.
func (m *machine) setLine(l *Line, to LineState, c Cause, reason string) {
	from := l.State
	if to == LineReturned && c == CauseCharged {
		// What failed, for a focused recheck of its fix (§5.4).
		l.Failing = m.failing(l, from, reason)
	}
	if to == LineRiding || to.Spent() {
		// A recheck is of a waiting line's heads: riding, it was checked.
		l.Recheck = nil
	}
	l.State, l.Cause, l.Reason = to, c, reason
	if to != LineRiding {
		l.Train = ""
	}
	if to != LineWaiting {
		l.Claim = nil
		// A freshen is of a waiting line: its answer comes late, and
		// changes nothing (freshened).
		l.Freshening = nil
	}
	if to != LineSuspect {
		l.Probe = ""
	}
	if to != LineParked && to != LineHeld {
		l.Park = ""
	}
	m.emit(Effect{Kind: EffRecord, Line: l.ID, From: from.String(), To: to.String(), Cause: c, Reason: reason})
	switch to {
	case LineHeld, LineParked, LineReturned, LineLanded, LineDropped, LineSuspect:
		m.emit(Effect{Kind: EffNotify, Line: l.ID, To: to.String(), Cause: c, Reason: to.String() + ": " + reason})
	}
	if !to.Spent() {
		return
	}
	l.Priority, l.Starving = nil, false
	l.Blocked, l.BlockedBy, l.BlockedWhy = "", "", ""
	l.LeftOuts = 0
	l.Files, l.FilesAt, l.FilesOver = nil, nil, 0 // read again at its next offer, if any
	if to == LineLanded {
		l.NoVerdicts, l.Group = 0, 0
	}
	if to == LineReturned && c == CauseCharged {
		// A failure of its own: the line needs its owner's fix, not
		// priority (docs/queue-as-bag.md §4).
		l.Count /= 2
		l.Returns++
		if from != LineWaiting {
			// A train's charge, from riding it or from its probe; a
			// waiting line is charged only by its line check (row L33).
			l.TrainReturns++
		}
		l.ChargedAt = l.ChargedAt[:0]
		for _, ch := range l.Changes {
			l.ChargedAt = append(l.ChargedAt, ch.Head)
		}
	}
	for _, id := range m.s.lineIDs() {
		d := m.s.Lines[id]
		if d.Base != l.ID {
			continue
		}
		switch {
		case d.State == LineWaitingBase && to == LineLanded:
			m.place(d, CauseBaseLanded) // a line queued before needs first
		case (d.State == LineWaiting || d.State == LineWaitingBase) && to != LineLanded:
			m.setLine(d, LineReturned, CauseBaseLost, baseLost(l))
		}
	}
}

// bump counts a cycle the line went round and did not cause
// (docs/queue-as-bag.md §4).
func bump(l *Line) { l.Count++ }

// bumpRiders counts a cycle for each line riding t but the one named.
func (m *machine) bumpRiders(t *Train, but LineID) {
	for _, id := range t.Lines {
		if l := m.s.Lines[id]; id != but && l.State == LineRiding && l.Train == t.ID {
			bump(l)
		}
	}
}

func baseLost(base *Line) string {
	return fmt.Sprintf("its base %s did not land (%s): rebase and offer it again", base.ID, base.State)
}

func (m *machine) setTrain(t *Train, to TrainState, c Cause, reason string) {
	from := t.State
	t.State, t.Reason = to, reason
	if to != TrainTesting {
		t.RunsOnRed = "" // its run is over, or another begins
	}
	if p := m.s.Probes[t.ID]; from == TrainProbing && p != nil && p.Done == "" && !p.Ended {
		p.Done = "the train ended before round 1 answered: " + reason
	}
	m.emit(Effect{Kind: EffRecord, Train: t.ID, From: from.String(), To: to.String(), Cause: c, Reason: reason})
	if !to.Live() {
		m.s.Aside = slices.DeleteFunc(m.s.Aside, func(id TrainID) bool { return id == t.ID })
	}
	if from.Live() && !to.Live() {
		// The chain changed: the wait of a line that waited for this train
		// to end is over, and is judged again here, once (row L41). No
		// line waits on a second train for the same conflict.
		for _, id := range m.s.lineIDs() {
			l := m.s.Lines[id]
			if l.BlockedBy != t.ID {
				continue
			}
			why := l.BlockedWhy
			l.Blocked, l.BlockedBy, l.BlockedWhy = "", "", ""
			if to != TrainLanded || l.State != LineWaiting {
				// The train took its head with it, and the lines the
				// conflict was with are back in the bag: the line is taken
				// again as any line. A held line is read again when it is
				// released, and the builder says then what it conflicts
				// with (rows L40, L46).
				continue
			}
			// The train landed: trunk is exactly the head the line did not
			// merge onto (I1, I5), so the conflict is with trunk, and no
			// test is needed to know it. It goes the way of a conflict
			// with trunk found at assembly (row L47, as L40): it joins no
			// train, the runner is asked to rebase it, and if it can't,
			// the line goes back to its owner, uncharged, once (L36). It
			// counted its cycle when it was left out.
			l.Checked, l.CheckedOn = nil, ""
			l.Conflict, l.ConflictOn, l.Stuck = why, t.Head, ""
			m.setLine(l, LineWaiting, CauseAheadLanded, fmt.Sprintf("train %s, which it waited on, landed: the conflict is with trunk: %s", t.ID, why))
			m.emit(Effect{Kind: EffRebase, Line: l.ID, Reason: why})
		}
	}
}

func (m *machine) allPark() *Park {
	for _, p := range m.s.Parks {
		if p.All {
			return p
		}
	}
	return nil
}

// place is the gate. Every path that puts a line back in the queue comes
// through here, so a gate condition holds at every transition, not only at
// the offer (§5.2). A line whose base is live waits in the queue; the
// joining rule takes it only behind its base (I3). A line whose base was
// returned or dropped passes into the queue and goes back at once.
func (m *machine) place(l *Line, c Cause) {
	if l.Base != "" {
		if b := m.s.Lines[l.Base]; b.State == LineReturned || b.State == LineDropped {
			if l.State != LineWaiting {
				m.setLine(l, LineWaiting, c, "")
			}
			m.setLine(l, LineReturned, CauseBaseLost, baseLost(b))
			return
		}
	}
	if l.Park != "" && m.s.Parks[l.Park] == nil {
		l.Park = ""
	}
	if p := m.allPark(); l.Park == "" && p != nil && l.Fix != p.ID {
		l.Park = p.ID
	}
	if l.Park != "" {
		p := m.s.Parks[l.Park]
		if l.State != LineParked {
			park := l.Park
			m.setLine(l, LineParked, c, p.Reason+"; restored when: "+p.Cond)
			l.Park = park
		}
		return
	}
	m.setLine(l, LineWaiting, c, "")
}

// end finishes a train that will not land. Each of its lines is disposed of
// by dispose, or passes the gate again. Every train behind it in the chain is
// void: the head it was built on will never exist (I5).
func (m *machine) end(t *Train, to TrainState, c Cause, reason string, dispose func(*Line) bool) {
	idx := -1
	for i, id := range m.s.Chain {
		if id == t.ID {
			idx = i
		}
	}
	var behind []TrainID
	if idx >= 0 {
		behind = append(behind, m.s.Chain[idx+1:]...)
		m.s.Chain = m.s.Chain[:idx]
	}
	behind = append(behind, m.atJ1On(t)...)
	m.finish(t, to, c, reason, dispose)
	for _, id := range behind {
		m.bumpRiders(m.s.Trains[id], "")
		m.finish(m.s.Trains[id], TrainVoid, CauseVoid, fmt.Sprintf("train %s ahead of it did not land", t.ID), nil)
	}
}

// atJ1On lists the trains set aside at J1 for their own pre-flight failure
// that were assembled on t's head: they were never built, and have no
// head of their own. They stand on t as the trains behind it in the chain
// do: when t will not land, neither will their lines' bases, nor the head
// their pre-flight ran on, and they are void with the trains behind it.
// When t lands they stand on trunk, and J1 judges them as it may.
func (m *machine) atJ1On(t *Train) []TrainID {
	var on []TrainID
	for _, id := range m.s.Aside {
		if a := m.s.Trains[id]; a != nil && a.ID != t.ID && t.Head != "" && a.Head == "" && a.BaseHead == t.Head && a.State == TrainJudging {
			on = append(on, id)
		}
	}
	return on
}

// voidBehind voids, uncharged, every train behind t in the chain, while t
// itself stays live: t is decided red, so the head they were built on will
// never land (rule 3 of Roland, 23 Dec).
func (m *machine) voidBehind(t *Train, why string) {
	var behind []TrainID
	if idx := slices.Index(m.s.Chain, t.ID); idx >= 0 {
		behind = slices.Clone(m.s.Chain[idx+1:])
		m.s.Chain = m.s.Chain[:idx+1]
	}
	behind = append(behind, m.atJ1On(t)...)
	for _, id := range behind {
		m.bumpRiders(m.s.Trains[id], "")
		m.finish(m.s.Trains[id], TrainVoid, CauseVoid, fmt.Sprintf("train %s ahead of it will not land as it is: %s", t.ID, why), nil)
	}
}

// settle ends every step (Roland, 25 Dec: a red train no longer idles the
// queue). A train of the chain decided red (Train.Red) is set aside: every
// train behind it is void, uncharged, since the head they were built on
// will not land as it is, and the train leaves the chain, so that the next
// train is built on trunk, or on the last train ahead that can still land,
// without its lines. A train set aside stays live where it stands, to run
// on red to its end, to be probed or to wait at J1, and it never lands.
// A train set aside whose failure was kept (it was not first) is judged
// once the train it was built on lands, so that it stands on trunk, and is
// void, uncharged, once that train ends any other way.
func (m *machine) settle() error {
	for again := true; again; {
		again = false
		for _, id := range m.s.Chain {
			if t := m.s.Trains[id]; t.Red() {
				m.setAside(t)
				again = true
				break
			}
		}
		for _, id := range slices.Clone(m.s.Aside) {
			t := m.s.Trains[id]
			switch {
			case t == nil || !t.State.Live() || t.Behind == nil:
			case t.BaseHead == m.s.Trunk || t.State == TrainAssembling:
				// Everything ahead of it landed: the failure was its own,
				// and is judged as if reported now (§5.3). A pre-flight
				// failure is judged at once (PreflightFailed); one kept
				// by a store written before that is judged here.
				d := *t.Behind
				t.Behind = nil
				var blamed []LineID
				for _, b := range d.Blamed {
					if t.has(b) {
						blamed = append(blamed, b)
					}
				}
				d.Blamed = blamed
				if err := m.fail(t, d); err != nil {
					return err
				}
				again = true
			case !m.headLive(t.BaseHead):
				m.bumpRiders(t, "")
				m.finish(t, TrainVoid, CauseVoid, "the train ahead of it, which it was built on, did not land", nil)
				again = true
			}
		}
	}
	return nil
}

// setAside takes the red train t out of the chain (settle).
func (m *machine) setAside(t *Train) {
	why := t.RunsOnRed
	switch {
	case t.Behind != nil:
		why = "its failure is kept until the train ahead lands: " + t.Behind.Evidence
	case t.State == TrainJudging:
		why = "it waits at J1: " + t.Reason
	case t.State == TrainProbing:
		why = "it is probed: " + t.Reason
	default:
		why = "it runs on red to the end: " + why
	}
	m.voidBehind(t, why)
	m.s.Chain = slices.DeleteFunc(m.s.Chain, func(id TrainID) bool { return id == t.ID })
	m.s.Aside = append(m.s.Aside, t.ID)
	for _, id := range m.s.lineIDs() {
		// A line that waited for the chain to change past t (row L41)
		// waits no longer: no train is built on t's head now, and the line
		// is taken again as any line, as when t ends without landing. A
		// waiting line records why; a held one is read again when it is
		// released, as in setTrain.
		l := m.s.Lines[id]
		if l.BlockedBy != t.ID {
			continue
		}
		why := l.BlockedWhy
		l.Blocked, l.BlockedBy, l.BlockedWhy = "", "", ""
		if l.State == LineWaiting {
			m.setLine(l, LineWaiting, CauseAheadAside, fmt.Sprintf("train %s, which it waited on, was set aside while red: no train is built on it now, and the line is taken again (its conflict was: %s)", t.ID, why))
		}
	}
}

// headLive reports whether h is the head of a train of the chain.
func (m *machine) headLive(h Head) bool {
	for _, id := range m.s.Chain {
		if t := m.s.Trains[id]; h != "" && t.Head == h {
			return true
		}
	}
	return false
}

// judgedHere reports whether a failure of t is judged as it is reported:
// t is first in the chain, or set aside with no failure kept, having been
// first when it was decided red. Any other train's failure is kept
// (Train.Behind).
func (m *machine) judgedHere(t *Train) bool {
	if len(m.s.Chain) > 0 && m.s.Chain[0] == t.ID {
		return true
	}
	return m.s.IsAside(t.ID) && t.Behind == nil
}

// rejoin puts a train set aside back into the chain, as its only train,
// when it is cleared (a rerun, a pass) and nothing was built while it
// stood aside: the chain is empty and trunk is where it was built. It
// reports whether it did. A train set aside that can't rejoin never lands:
// a train built meanwhile may land first, and the head it was built on is
// then not trunk.
func (m *machine) rejoin(t *Train) bool {
	if !m.s.IsAside(t.ID) {
		return true
	}
	if len(m.s.Chain) > 0 || t.BaseHead != m.s.Trunk {
		return false
	}
	m.s.Aside = slices.DeleteFunc(m.s.Aside, func(id TrainID) bool { return id == t.ID })
	m.s.Chain = []TrainID{t.ID}
	return true
}

// clearedAside ends a train set aside that a rerun or a pass cleared and
// that can't rejoin the chain: void, uncharged, its lines back through the
// gate to ride in the next train, which may land.
//
// The run spent is no verdict for its lines: it was red, then not, and it
// lands nothing. Each rider counts it as a no-verdict and as a cycle it did
// not cause, so that a line whose trains keep going red and clearing
// beside other trains reaches J3 (Config.NoVerdictBudget) and the starving
// rule, as a line whose trains keep giving no verdict does. Without the
// count a flaky test could send the same lines round for ever, every
// budget at nought, since each void train starts its rerun budget afresh.
func (m *machine) clearedAside(t *Train, what string) {
	why := fmt.Sprintf("%s, but it was set aside while red and trains were built without it: it cannot land, and its lines ride again, uncharged, in the next train; the run counts as no verdict for them", what)
	over := false
	for _, id := range t.Lines {
		if l := m.s.Lines[id]; l.State == LineRiding && l.Train == t.ID {
			l.NoVerdicts++
			bump(l)
			over = over || l.NoVerdicts >= m.s.Config.NoVerdictBudget
		}
	}
	m.end(t, TrainVoid, CauseVoid, why, nil)
	if over {
		m.pause("J3", "repeated trains with no verdict: trains set aside red were cleared and could not land: "+what, t.ID)
	}
}

func (m *machine) finish(t *Train, to TrainState, c Cause, reason string, dispose func(*Line) bool) {
	if t.State >= TrainBuilt {
		m.emit(Effect{Kind: EffCancelRun, Train: t.ID, Reason: reason})
		m.emit(Effect{Kind: EffClosePR, Train: t.ID, Reason: reason})
	} else if t.PR != "" {
		// A draft opened at assembly: no CI runs on it, and it is closed
		// with the reason, a failed pre-flight's evidence included.
		m.emit(Effect{Kind: EffClosePR, Train: t.ID, Reason: reason})
	}
	lines := t.Lines
	t.Behind = nil // judged now, or void with the train ahead: either way it is no longer waiting
	m.setTrain(t, to, c, reason)
	for _, id := range lines {
		l := m.s.Lines[id]
		if l.State != LineRiding || l.Train != t.ID {
			continue
		}
		if dispose != nil && dispose(l) {
			continue
		}
		m.place(l, CauseRequeue)
	}
}

func (m *machine) pause(point, reason string, t TrainID) {
	if !m.s.Paused {
		m.s.Paused, m.s.PauseWhy = true, reason
	}
	m.emit(Effect{Kind: EffAskJudge, Point: point, Train: t, Reason: reason})
}

// askVerify asks the lander to check the first train once it is green.
func (m *machine) askVerify() {
	if len(m.s.Chain) == 0 {
		return
	}
	t := m.s.Trains[m.s.Chain[0]]
	if t.State == TrainGreen && !t.Asked {
		t.Asked = true
		m.emit(Effect{Kind: EffVerify, Train: t.ID, Head: t.Head})
	}
}

func distinct(ids []LineID) bool {
	seen := map[LineID]bool{}
	for _, id := range ids {
		if seen[id] {
			return false
		}
		seen[id] = true
	}
	return true
}

func (m *machine) apply(ev Event) error {
	switch e := ev.(type) {
	case Offer:
		return m.offer(e)
	case GateAccept:
		l, err := m.line(e.Line)
		if err != nil {
			return err
		}
		if l.State != LineOffered {
			return bad(ErrState, "line %s is %s", l.ID, l.State)
		}
		l.Inert = e.Inert
		m.place(l, CauseGate)
	case FilesRead:
		l, err := m.line(e.Line)
		if err != nil {
			return err
		}
		if l.State.Spent() {
			return bad(ErrState, "line %s is %s", l.ID, l.State)
		}
		if !l.AtHeads(e.Heads) {
			return bad(ErrHead, "the files of line %s were read at other heads than it has", l.ID)
		}
		switch {
		case e.Over > 0 && (len(e.Files) > 0 || e.Over <= MaxFiles):
			return bad(ErrInput, "a read past the cap names how many paths, %d or more, and none of them", MaxFiles+1)
		case e.Over == 0 && len(e.Files) == 0:
			return bad(ErrInput, "a line touches at least one path")
		case len(e.Files) > MaxFiles:
			return bad(ErrInput, "line %s: %d paths, past the cap of %d: record how many, not which", l.ID, len(e.Files), MaxFiles)
		}
		files := slices.Clone(e.Files)
		slices.Sort(files)
		l.Files, l.FilesAt, l.FilesOver = slices.Compact(files), slices.Clone(e.Heads), e.Over
	case GateRefuse:
		l, err := m.line(e.Line)
		if err != nil {
			return err
		}
		if l.State != LineOffered {
			return bad(ErrState, "line %s is %s", l.ID, l.State)
		}
		if e.Reason == "" {
			return bad(ErrReason, "a refusal at the gate")
		}
		m.setLine(l, LineReturned, CauseRefused, e.Reason)
	case Hold:
		return m.hold(e)
	case Release:
		l, err := m.line(e.Line)
		if err != nil {
			return err
		}
		if l.State != LineHeld {
			return bad(ErrState, "line %s is %s", l.ID, l.State)
		}
		m.place(l, CauseRelease)
	case ParkLines:
		return m.park(e)
	case Restore:
		p, ok := m.s.Parks[e.Park]
		if !ok {
			return bad(ErrUnknown, "park %q", e.Park)
		}
		delete(m.s.Parks, p.ID)
		for _, id := range m.s.lineIDs() {
			if l := m.s.Lines[id]; l.Park == p.ID && l.State == LineParked {
				l.Park = ""
				m.place(l, CauseRestore)
			}
		}
	case Withdraw:
		return m.withdraw(e)
	case Closed:
		return m.closed(e)
	case LineChecked:
		return m.lineChecked(e)
	case CheckClaimed:
		return m.claim(e)
	case ClaimExpired:
		l, err := m.line(e.Line)
		if err != nil {
			return err
		}
		l.Claim = nil
	case ClaimReleased:
		return m.release(e)
	case Prioritise:
		l, err := m.line(e.Line)
		if err != nil {
			return err
		}
		if e.Reason == "" || e.Until.IsZero() {
			return bad(ErrReason, "a priority names its reason and its expiry")
		}
		if l.State.Spent() {
			return bad(ErrState, "line %s is %s", l.ID, l.State)
		}
		l.Priority = &Priority{By: e.By, Reason: e.Reason, Until: e.Until}
	case PriorityEnded:
		l, err := m.line(e.Line)
		if err != nil {
			return err
		}
		if l.Priority == nil {
			return bad(ErrState, "line %s has no priority", l.ID)
		}
		l.Priority = nil
	case HandOver:
		l, err := m.line(e.Line)
		if err != nil {
			return err
		}
		if e.To == "" || e.Why == "" {
			return bad(ErrReason, "a hand-over names the new owner and says why")
		}
		l.Owner = e.To
		m.emit(Effect{Kind: EffNotify, Line: l.ID, Reason: "handed over to " + e.To + ": " + e.Why})
	case Rebased:
		return m.rebased(e)
	case RebaseFailed:
		l, err := m.line(e.Line)
		if err != nil {
			return err
		}
		if l.Conflict == "" || l.State.Spent() {
			return bad(ErrState, "line %s is not in conflict", l.ID)
		}
		if e.Reason == "" {
			return bad(ErrReason, "a rebase that failed")
		}
		l.Stuck = e.Reason
		if l.State != LineWaiting {
			m.emit(Effect{Kind: EffNotify, Line: l.ID, Cause: CauseConflict, Reason: "conflicts with trunk (" + l.Conflict + ") and was not rebased by the runner: " + e.Reason})
			break
		}
		// Only a person can resolve it, and riding first can't make it
		// merge: it goes back to its owner, uncharged, and loses no
		// seniority (owner's ruling of 24 Nov, docs/queue-as-bag.md §4).
		starving := l.Starving
		m.setLine(l, LineReturned, CauseConflict, "conflicts with trunk ("+l.Conflict+") and was not rebased by the runner: "+e.Reason)
		l.Starving = starving
	case Assemble:
		return m.assemble(e)
	case LeaveOut:
		return m.leaveOut(e)
	case PreflightFailed:
		t, err := m.train(e.Train)
		if err != nil {
			return err
		}
		if t.State != TrainAssembling || t.Behind != nil {
			return bad(ErrState, "train %s is %s%s", t.ID, t.State, waits(t))
		}
		// A pre-flight failure is judged where it is reported, first in
		// the chain or not: the train ahead passed pre-flight to be built
		// on (row T2), so a failure of its head with this train's lines is
		// theirs. Kept (failed), it set the train aside still assembling,
		// where neither J1 nor blame could reach it, and its lines were
		// trapped until the train ahead ended (t55693, 26 Dec).
		return m.fail(t, Deferred{Blamed: e.Blamed, Evidence: e.Evidence})
	case CIFailed:
		t, err := m.train(e.Train)
		if err != nil {
			return err
		}
		if t.State != TrainTesting || t.Behind != nil {
			return bad(ErrState, "train %s is %s%s", t.ID, t.State, waits(t))
		}
		first := m.judgedHere(t)
		d := Deferred{Blamed: e.Blamed, Evidence: e.Evidence, Units: e.Units, Weak: e.Weak, SameTestBefore: e.SameTestBefore}
		if first && e.Early && !e.FailFast && t.RunsOnRed != "" {
			if err := m.checkBlame(t, e.Blamed, e.Evidence); err != nil {
				return err
			}
			return nil // decided already: a later reading of the same run
		}
		if first && e.Early && !e.FailFast {
			// Roland, 23 Dec: the first train fails fast only on a
			// FAST job. On SLOW jobs it is decided red and runs on, and
			// its complete report is judged when the run ends; the trains
			// behind it are voided now (docs/queue-as-bag.md §6). It runs
			// on set aside (settle), and holds a CI run the chain does not
			// count, so two rules bound it. A train of one line does not
			// run on: its charge is certain at its first decisive failure
			// (judgeFailure), and nothing more would be read. And no more
			// trains set aside run on than Config.Depth: past that the
			// failure is judged now, on its early report, as on a FAST
			// job, and its run is cancelled.
			if err := m.checkBlame(t, e.Blamed, e.Evidence); err != nil {
				return err
			}
			// The evidence stays CI's own: it is the train's reason, which
			// the store keeps as the failure J1's default and the
			// broken-trunk brake compare (the same test). Why it is judged
			// now is a note, for the line's notice and the judge.
			n := m.s.AsideRuns()
			switch {
			case len(t.Lines) == 1:
				d.Note = "judged at its first decisive failure: a train of one line does not run on red"
			case n >= m.s.Config.Depth:
				d.Note = fmt.Sprintf("judged on its early report: %d trains set aside run on red already, the most there may be (Config.Depth)", n)
			default:
				t.RunsOnRed = orNot(e.Evidence, "a slow job failed")
				m.voidBehind(t, "it runs on red to the end: "+t.RunsOnRed)
				return nil
			}
		}
		t.RunsOnRed = ""
		t.TreeWide = e.TreeWide
		// The failed jobs, for the owner's fixer of a train of one line,
		// which is charged by elimination and not probed (judgeFailure).
		t.Jobs = slices.Clone(e.Jobs)
		t.Units = slices.Clone(e.Units)
		if err := m.failed(t, d); err != nil {
			return err
		}
		if (t.State == TrainJudging || t.State == TrainProbing) && e.Early {
			// Rule 3 of Roland, 23 Dec: the first train's early decisive
			// failure voids the trains behind it at once, uncharged. Since
			// 25 Dec settle voids them too, for any train decided red, as
			// it sets the train aside; voiding them here names the early
			// failure as the reason.
			m.voidBehind(t, "it is decided red: "+e.Evidence)
		}
		if t.State == TrainJudging || t.State == TrainProbing || t.Behind != nil {
			// Decided red, and live: the rest of its run is cancelled to
			// free the slot (docs/queue-as-bag.md §6). An ended train's
			// run was cancelled as it ended.
			why := "decided red: " + e.Evidence
			if d.Note != "" {
				why += " (" + d.Note + ")"
			}
			m.emit(Effect{Kind: EffCancelRun, Train: t.ID, Reason: why})
		}
	case Built:
		t, err := m.train(e.Train)
		if err != nil {
			return err
		}
		if t.State != TrainAssembling || t.Behind != nil {
			return bad(ErrState, "train %s is %s%s", t.ID, t.State, waits(t))
		}
		if e.Head == "" || e.Head == t.BaseHead {
			return bad(ErrHead, "train %s built at %q on %q", t.ID, e.Head, t.BaseHead)
		}
		t.Head = e.Head
		for _, id := range t.Lines {
			// A train carries it past assembly: it is left out no longer.
			m.s.Lines[id].LeftOuts = 0
		}
		m.setTrain(t, TrainBuilt, CauseBuilt, "")
		m.emit(Effect{Kind: EffOpenPR, Train: t.ID, Head: t.Head, Expect: t.BaseHead})
	case Opened:
		t, err := m.train(e.Train)
		if err != nil {
			return err
		}
		if t.State != TrainBuilt {
			return bad(ErrState, "train %s is %s", t.ID, t.State)
		}
		if e.Head != t.Head {
			return bad(ErrHead, "train %s opened at %s, built at %s", t.ID, e.Head, t.Head)
		}
		t.PR, t.Draft = e.PR, false
		m.setTrain(t, TrainTesting, CauseOpened, "")
	case DraftOpened:
		t, err := m.train(e.Train)
		if err != nil {
			return err
		}
		switch {
		case e.PR == "":
			return bad(ErrInput, "a draft names its pull request")
		case !t.State.Live():
			// The draft was opened, and reported, after its train ended:
			// it was held, withdrawn or left out while the build ran. It
			// is recorded, and closed: no draft outlives its train.
			if t.PR == e.PR {
				return nil // recorded and closed already
			}
			if t.PR == "" {
				t.PR = e.PR
			}
			why := fmt.Sprintf("train %s ended (%s) before its draft was recorded", t.ID, t.State)
			if t.Reason != "" {
				why += ": " + t.Reason
			}
			m.emit(Effect{Kind: EffClosePR, Train: t.ID, Reason: why})
			return nil
		case t.State != TrainAssembling:
			return bad(ErrState, "train %s is %s, not assembling", t.ID, t.State)
		case t.PR != "" && t.PR != e.PR:
			return bad(ErrState, "train %s has the draft %s already", t.ID, t.PR)
		}
		t.PR, t.Draft = e.PR, true
		t.Named = append([]ChangeID(nil), e.Changes...)
		if e.Changes == nil {
			t.Named = nil
			for _, id := range t.Lines {
				if l := m.s.Lines[id]; l != nil {
					for _, c := range l.Changes {
						t.Named = append(t.Named, c.ID)
					}
				}
			}
		}
	case CIPassed:
		t, err := m.train(e.Train)
		if err != nil {
			return err
		}
		if t.State != TrainTesting || t.Behind != nil {
			return bad(ErrState, "train %s is %s%s", t.ID, t.State, waits(t))
		}
		if e.Head != t.Head {
			return bad(ErrHead, "train %s passed at %s, built at %s", t.ID, e.Head, t.Head)
		}
		if !m.rejoin(t) {
			m.clearedAside(t, "it passed")
			return nil
		}
		t.Verdict = e.Head
		if len(t.Lines) == 1 {
			// Its truly solo ride passed: the doubt of its company is over.
			m.s.Lines[t.Lines[0]].AloneNext = false
		}
		m.setTrain(t, TrainGreen, CausePassed, "")
		m.askVerify()
	case CIRerun:
		t, err := m.train(e.Train)
		if err != nil {
			return err
		}
		if t.State != TrainTesting || t.Behind != nil {
			return bad(ErrState, "train %s is %s%s", t.ID, t.State, waits(t))
		}
		if t.Reruns >= 1 {
			if e.Known {
				// A recorded flake failed again after its one rerun. It
				// charges nobody, whatever the train's size: the test is
				// known to fail on code where it should pass, so its failure
				// names no line. Nothing is judged; the lines go back, and
				// their no-verdict budget brings a test that keeps failing
				// to the judge (J3, J5).
				return m.noVerdict(CINoVerdict{Train: t.ID, Why: "a recorded flake failed again after its rerun, which charges nobody: " + e.Why})
			}
			return bad(ErrBudget, "train %s was rerun already", t.ID)
		}
		if !m.rejoin(t) {
			m.clearedAside(t, "its failure may clear on a rerun ("+e.Why+")")
			return nil
		}
		t.Reruns++
		t.RunsOnRed = ""
		m.emit(Effect{Kind: EffRerun, Train: t.ID, Reason: e.Why})
	case CINoVerdict:
		return m.noVerdict(e)
	case Judge:
		return m.judge(e)
	case JudgeTimeout:
		t, err := m.train(e.Train)
		if err != nil {
			return err
		}
		if t.State != TrainJudging {
			return bad(ErrState, "train %s is %s", t.ID, t.State)
		}
		switch {
		case e.SameTestBefore:
			// The same failure in the train before, with unrelated lines:
			// trunk or a shared fixture is suspect (J2). The queue parks.
			return m.judge(Judge{Train: t.ID, Action: JudgePark, Park: ParkID("j1-" + string(t.ID)), Cond: "deadline: the judge reviews", Why: "J1 default: park"})
		case len(t.Lines) < 2:
			// One line, judged at the head of the chain: its base is trunk
			// itself, which is tested (I1), and the failure was not seen in
			// the train before. The line is the only change there is, and
			// that is its evidence (I6). Parking the whole queue for it, as
			// 0.2 did, stopped every line for one line's failure, and when
			// the park's deadline restored it the line rode and failed again.
			return m.judge(Judge{Train: t.ID, Action: JudgeCharge, Lines: append([]LineID(nil), t.Lines...),
				Evidence: "by elimination: the only line of a train built on tested trunk; the failure was not seen in the train before: " + t.Reason,
				Why:      "J1 default: charge by elimination"})
		}
		return m.judge(Judge{Train: t.ID, Action: JudgeSplit, Why: "J1 default: split"})
	case HeadMoved:
		return m.headMoved(e)
	case Abort:
		return m.abort(e)
	case RequeueByHand:
		return m.requeueByHand(e)
	case LandingVerified:
		return m.verified(e)
	case PushOK:
		t, err := m.train(e.Train)
		if err != nil {
			return err
		}
		if t.State != TrainLanding {
			return bad(ErrState, "train %s is %s", t.ID, t.State)
		}
		m.s.Chain = m.s.Chain[1:]
		m.s.Trunk = t.Head
		m.s.Landings = append(m.s.Landings, Landing{Head: t.Head, Train: t.ID})
		m.setTrain(t, TrainLanded, CausePushed, "")
		m.emit(Effect{Kind: EffClosePR, Train: t.ID, Reason: "landed"})
		for _, id := range t.Lines {
			l := m.s.Lines[id]
			why := "at " + string(t.Head)
			if l.Late != "" {
				why += fmt.Sprintf("; the later push %s came after the landing check and is not on trunk", l.Late)
			}
			m.setLine(l, LineLanded, CauseLanded, why)
		}
		// A train set aside whose failure was kept, built on this one,
		// now stands on trunk and is judged (settle).
		m.askVerify()
	case PushRefused:
		t, err := m.train(e.Train)
		if err != nil {
			return err
		}
		if t.State != TrainLanding {
			return bad(ErrState, "train %s is %s", t.ID, t.State)
		}
		if e.Why == "" {
			return bad(ErrReason, "a refused push")
		}
		if e.Permanent {
			m.end(t, TrainVoid, CausePushNo, e.Why, nil)
			m.emit(Effect{Kind: EffAskJudge, Point: "J3", Train: t.ID, Reason: "the fast-forward was refused: " + e.Why})
			return nil
		}
		t.Pushes++
		if t.Pushes > m.s.Config.PushRetries {
			m.pause("J3", "the push keeps failing: "+e.Why, t.ID)
			return nil
		}
		m.emit(Effect{Kind: EffPush, Train: t.ID, Head: t.Head, Expect: t.BaseHead})
	case Pause:
		if e.Reason == "" {
			return bad(ErrReason, "a pause")
		}
		if m.s.Paused {
			return bad(ErrState, "already paused")
		}
		m.s.Paused, m.s.PauseWhy = true, e.Reason
	case RequireCheck:
		if e.Reason == "" {
			return bad(ErrReason, "a change of the line-check gate")
		}
		if e.On == m.s.Config.RequireCheck {
			return bad(ErrState, "the line-check gate is already %s", onOff(e.On))
		}
		m.s.Config.RequireCheck = e.On
	case Resume:
		if !m.s.Paused {
			return bad(ErrState, "not paused")
		}
		if e.Trunk != "" && e.Trunk != m.s.Trunk {
			// A train set aside counts: it stands on the old trunk, and a
			// kept failure is judged, and a probe run, against that base.
			if n := len(m.s.Live()); n > 0 {
				return bad(ErrChain, "trunk moved under %d live trains (%d of them set aside); abort them first", n, len(m.s.Aside))
			}
			m.s.Trunk = e.Trunk
			m.s.Landings = append(m.s.Landings, Landing{Head: e.Trunk, Foreign: true})
		}
		m.s.Paused, m.s.PauseWhy = false, ""
	case Stale:
		l, err := m.line(e.Line)
		if err != nil {
			return err
		}
		if e.Reason == "" {
			return bad(ErrReason, "a stale line")
		}
		switch l.State {
		case LineOffered, LineWaiting, LineWaitingBase, LineHeld, LineParked:
		default:
			return bad(ErrState, "line %s is %s", l.ID, l.State)
		}
		l.Stale = e.Reason
		m.emit(Effect{Kind: EffNotify, Line: l.ID, Reason: "stale, waits for a rebase: " + e.Reason})
	case Fresh:
		l, err := m.line(e.Line)
		if err != nil {
			return err
		}
		if l.Stale == "" || l.State.Spent() {
			return bad(ErrState, "line %s is not stale", l.ID)
		}
		l.Stale = ""
	case Retarget:
		return m.retarget(e)
	case ExpireBudget:
		l, err := m.line(e.Line)
		if err != nil {
			return err
		}
		if l.State.Spent() {
			return bad(ErrState, "line %s is %s", l.ID, l.State)
		}
		l.NoVerdicts = 0
	case ProbeStarted:
		return m.probeStarted(e)
	case ProbeClaimed:
		return m.probeClaimed(e)
	case ProbeRan:
		return m.probeRan(e)
	case ProbeGiveUp:
		return m.probeGiveUp(e)
	case CheckerChanged:
		return m.checkerChanged(e)
	case RecheckDecided:
		return m.recheckDecided(e)
	case FreshenStarted:
		return m.freshenStarted(e)
	case Freshened:
		return m.freshened(e)
	case Starving:
		l, err := m.line(e.Line)
		if err != nil {
			return err
		}
		switch {
		case e.Why == "":
			return bad(ErrReason, "a starving line")
		case l.State != LineWaiting:
			return bad(ErrState, "line %s is %s, not waiting", l.ID, l.State)
		case l.Starving:
			return bad(ErrState, "line %s is starving already", l.ID)
		}
		l.Starving = true
		m.emit(Effect{Kind: EffNotify, Line: l.ID, Reason: "starving: it rides first, at the head of the next train (" + e.Why + ")"})
	default:
		return bad(ErrInput, "unknown event %T", ev)
	}
	return nil
}

func (m *machine) offer(e Offer) error {
	if e.Line == "" || len(e.Changes) == 0 {
		return bad(ErrInput, "a line needs a name and a change")
	}
	seen := map[ChangeID]bool{}
	for _, c := range e.Changes {
		if c.ID == "" || c.Head == "" || seen[c.ID] {
			return bad(ErrInput, "change %q at %q", c.ID, c.Head)
		}
		seen[c.ID] = true
	}
	old := m.s.Lines[e.Line]
	from := LineNone
	if old != nil {
		from = old.State
		if from == LineLanded {
			return bad(ErrState, "line %s has landed", e.Line)
		}
		if !from.Spent() {
			return bad(ErrDuplicate, "line %s is %s", e.Line, from)
		}
	}
	for _, o := range m.s.Lines {
		if o.State.Spent() || o.ID == e.Line {
			continue
		}
		for _, c := range o.Changes {
			if seen[c.ID] {
				return bad(ErrDuplicate, "change %s is in line %s, which is %s", c.ID, o.ID, o.State)
			}
		}
	}
	if e.Base != "" {
		if e.Base == e.Line {
			return bad(ErrInput, "a line cannot be its own base")
		}
		if _, err := m.line(e.Base); err != nil {
			return err
		}
		// Needs are acyclic: ancestry is. A base whose own bases lead back
		// to this line would leave both waiting for ever.
		for b, n := m.s.Lines[e.Base], 0; b != nil && b.Base != "" && n <= len(m.s.Lines); b, n = m.s.Lines[b.Base], n+1 {
			if b.Base == e.Line {
				return bad(ErrInput, "line %s would need itself, through line %s", e.Line, b.ID)
			}
		}
	}
	l := &Line{ID: e.Line, State: from, Seq: m.s.NextSeq, Changes: append([]Change(nil), e.Changes...), Base: e.Base, Alone: e.Alone, Fix: e.Fix, Owner: e.By}
	if old != nil {
		// A line's age is its first offer, for good (docs/queue-as-bag.md
		// §2): coming back costs nothing and gains nothing. Its count
		// stays too (§4), and so do its returns.
		l.Seq, l.Count, l.Returns, l.TrainReturns = old.Seq, old.Count, old.Returns, old.TrainReturns
		// A green once, and what failed at its charge, are of the line, not
		// of one offer: its focused recheck reads them (§5.4).
		l.Greened = old.Greened
		if old.State == LineReturned && old.Cause == CauseCharged && old.Failing != nil {
			f := *old.Failing
			l.Failing = &f
		}
		// The owner-state (§7): a returned line is with its owner until its
		// owner says it is done, by offering it again. A push is not that:
		// anyone's push, a rebase, a half-made fix all move the head.
		if old.Owner != "" {
			l.Owner = old.Owner
		}
		if old.State == LineReturned && old.Cause == CauseConflict {
			// Sent back for a person to resolve, not for a fault: it
			// loses no seniority.
			l.Starving = old.Starving
		}
		if old.State == LineReturned && old.Cause == CauseCharged {
			if old.Owner != "" && e.By != old.Owner {
				return bad(ErrOwner, "line %s was charged and is with %s, who alone offers it again (or hands it over)", e.Line, old.Owner)
			}
			l.ChargedAt = append([]Head(nil), old.ChargedAt...)
			l.ChargedBy = old.ChargedBy
			if l.AtChargedHeads() {
				return bad(ErrUnfixed, "line %s is at the heads it was charged on: a fix is a push", e.Line)
			}
		}
	}
	m.s.NextSeq++
	m.s.Lines[e.Line] = l
	m.setLine(l, LineOffered, CauseOffer, "")
	m.emit(Effect{Kind: EffGate, Line: l.ID})
	return nil
}

func (m *machine) hold(e Hold) error {
	l, err := m.line(e.Line)
	if err != nil {
		return err
	}
	if e.Reason == "" {
		return bad(ErrReason, "a hold")
	}
	switch l.State {
	case LineWaiting, LineWaitingBase:
		m.setLine(l, LineHeld, CauseHold, e.Reason)
	case LineParked:
		park := l.Park
		m.setLine(l, LineHeld, CauseHold, e.Reason)
		l.Park = park
	case LineRiding:
		t := m.s.Trains[l.Train]
		if t.State == TrainLanding {
			return bad(ErrLanding, "train %s", t.ID)
		}
		m.bumpRiders(t, l.ID)
		m.end(t, TrainVoid, CauseVoid, fmt.Sprintf("line %s was held: %s", l.ID, e.Reason), func(x *Line) bool {
			if x.ID != l.ID {
				return false
			}
			m.setLine(x, LineHeld, CauseHold, e.Reason)
			return true
		})
	case LineHeld:
		return bad(ErrHeld, "line %s is held already", l.ID)
	default:
		return bad(ErrState, "line %s is %s", l.ID, l.State)
	}
	return nil
}

func (m *machine) park(e ParkLines) error {
	if e.Park == "" || e.Cond == "" {
		return bad(ErrReason, "a park needs a name and a restore condition")
	}
	if m.s.Parks[e.Park] != nil {
		return bad(ErrDuplicate, "park %s", e.Park)
	}
	if !distinct(e.Lines) {
		return bad(ErrInput, "a line is named twice")
	}
	p := &Park{ID: e.Park, All: len(e.Lines) == 0, Cond: e.Cond, Reason: e.Reason}
	ids := e.Lines
	if p.All {
		if m.allPark() != nil {
			return bad(ErrDuplicate, "the queue is parked already")
		}
		for _, id := range m.s.Waiting() {
			if m.s.Lines[id].Fix != p.ID {
				ids = append(ids, id)
			}
		}
	}
	for _, id := range ids {
		l, err := m.line(id)
		if err != nil {
			return err
		}
		if l.State == LineHeld {
			return bad(ErrHeld, "line %s", id)
		}
		if l.State != LineWaiting {
			return bad(ErrState, "line %s is %s", id, l.State)
		}
	}
	m.s.Parks[p.ID] = p
	for _, id := range ids {
		l := m.s.Lines[id]
		m.setLine(l, LineParked, CausePark, p.Reason+"; restored when: "+p.Cond)
		l.Park = p.ID
	}
	return nil
}

func (m *machine) withdraw(e Withdraw) error {
	l, err := m.line(e.Line)
	if err != nil {
		return err
	}
	const why = "withdrawn by its owner"
	switch l.State {
	case LineOffered, LineWaiting, LineWaitingBase, LineParked, LineSuspect:
		if l.State == LineSuspect {
			m.probeOut(l, why)
		}
		m.setLine(l, LineDropped, CauseWithdraw, why)
	case LineRiding:
		t := m.s.Trains[l.Train]
		if t.State == TrainLanding {
			return bad(ErrLanding, "train %s", t.ID)
		}
		m.bumpRiders(t, l.ID)
		m.end(t, TrainVoid, CauseVoid, fmt.Sprintf("line %s was withdrawn", l.ID), func(x *Line) bool {
			if x.ID != l.ID {
				return false
			}
			m.setLine(x, LineDropped, CauseWithdraw, why)
			return true
		})
	case LineHeld:
		return bad(ErrHeld, "line %s: release it first", l.ID)
	default:
		return bad(ErrState, "line %s is %s", l.ID, l.State)
	}
	return nil
}

// closed drops a line whose change the forge reports closed, unlanded or
// landed by another way (rows L43 to L45). Closing a change is its owner's word that the line is
// done with (P3), given on the forge rather than to the runner: the line is
// dropped, as a withdrawal drops it, and a line stacked on it that waits goes
// back, uncharged (L24). A held line keeps its hold until its release, and a
// riding one rides until its train ends; either is read again once it waits.
func (m *machine) closed(e Closed) error {
	l, err := m.line(e.Line)
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(l.Changes, func(c Change) bool { return c.ID == e.Change }) {
		return bad(ErrInput, "change %s is not of line %s", e.Change, l.ID)
	}
	switch l.State {
	case LineWaiting, LineParked, LineReturned, LineSuspect:
		why := fmt.Sprintf("change %s was closed on the forge without landing", e.Change)
		if e.Landed {
			why = fmt.Sprintf("change %s was closed on the forge: it landed by another way (another line, or by hand)", e.Change)
		}
		if l.State == LineSuspect {
			m.probeOut(l, why)
		}
		m.setLine(l, LineDropped, CauseClosed, why)
	default:
		return bad(ErrState, "line %s is %s", l.ID, l.State)
	}
	return nil
}

// claim records a checker's claim on a waiting line's check (§5.4). One
// claim stands at a time; its own checker may renew it on the same key.
// A stacked line is checked with its base beneath it, after its base.
func (m *machine) claim(e CheckClaimed) error {
	l, err := m.line(e.Line)
	if err != nil {
		return err
	}
	if e.By == "" || e.Until.IsZero() {
		return bad(ErrReason, "a claim names its checker and its time")
	}
	switch {
	case l.State != LineWaiting:
		return bad(ErrState, "line %s is %s, not waiting", l.ID, l.State)
	case l.Conflict != "":
		return bad(ErrState, "line %s is in conflict with trunk and waits for a rebase", l.ID)
	case l.Stale != "":
		return bad(ErrState, "line %s is stale and waits for a rebase", l.ID)
	case e.Key.Checker != m.s.Checkers[CheckerLineCheck]:
		return bad(ErrState, "the line check is at version %q, not %q", m.s.Checkers[CheckerLineCheck], e.Key.Checker)
	case !l.OnHeads(e.Key):
		return bad(ErrState, "line %s is not at the heads claimed", l.ID)
	}
	if b := m.s.Lines[l.Base]; b != nil && !b.CheckCurrent() && b.State != LineRiding && b.State != LineLanded {
		return bad(ErrState, "line %s is checked after its base %s", l.ID, b.ID)
	}
	if c := l.Claim; c != nil && (c.By != e.By || !c.Key.Equal(e.Key)) {
		return bad(ErrClaimed, "line %s is claimed by %s until %s", l.ID, c.By, c.Until.UTC().Format(time.RFC3339))
	}
	l.Claim = &Claim{Key: CheckKey{Heads: append([]Head(nil), e.Key.Heads...), Trunk: e.Key.Trunk, Checker: e.Key.Checker}, By: e.By, Until: e.Until}
	return nil
}

// release ends a claim its checker gives up with no verdict (§5.4). It is
// the model's ClaimExpired, a fault, taken before the lease's end.
func (m *machine) release(e ClaimReleased) error {
	l, err := m.line(e.Line)
	if err != nil {
		return err
	}
	if e.Reason == "" {
		return bad(ErrReason, "a release says why no verdict was given")
	}
	c := l.Claim
	if c == nil {
		return bad(ErrState, "line %s has no claim standing", l.ID)
	}
	if !c.Key.Equal(e.Key) {
		return bad(ErrClaimed, "line %s is claimed by %s on trunk %s at %v, not this release's key", l.ID, c.By, c.Key.Trunk, c.Key.Heads)
	}
	l.Claim = nil
	return nil
}

// lineChecked records a line check's verdict. Only a verdict on the heads the
// line has now counts. A failure charges a waiting line. A line that is held
// or parked only loses its green; one that rides keeps it (see below).
func (m *machine) lineChecked(e LineChecked) error {
	l, err := m.line(e.Line)
	if err != nil {
		return err
	}
	if l.State.Spent() {
		return bad(ErrState, "line %s is %s", l.ID, l.State)
	}
	if c := l.Claim; c != nil {
		// A claimed check answers on its own key or not at all.
		if !c.Key.Equal(CheckKey{Heads: e.Heads, Trunk: e.Trunk, Checker: e.Version}) {
			return bad(ErrClaimed, "line %s is claimed by %s on trunk %s at %v, not this verdict's key", l.ID, c.By, c.Key.Trunk, c.Key.Heads)
		}
		l.Claim = nil
	}
	if len(e.Heads) != len(l.Changes) || e.Version != m.s.Checkers[CheckerLineCheck] {
		// On other heads, or by a line check since replaced: no verdict.
		return nil
	}
	for i, c := range l.Changes {
		if e.Heads[i] != c.Head {
			return nil
		}
	}
	if e.Pass {
		l.Checked, l.CheckedOn, l.CheckedBy = append([]Head(nil), e.Heads...), e.Trunk, e.Version
		l.Conflict, l.ConflictOn, l.Stuck = "", "", ""
		l.Greened = true
		return nil
	}
	if e.Conflict != "" {
		// Not a failure: nobody is charged. The line joins no train, and
		// the runner is asked to rebase it. One that rides was assembled,
		// so it merged: its train judges it.
		//
		// The rebase is asked for once for these heads against this trunk:
		// a second verdict of the same conflict asks nothing, and one found
		// against a trunk that has moved asks again (what the hook could
		// not resolve then, it may now).
		if l.State != LineRiding && (l.Conflict == "" || l.ConflictOn != e.Trunk) {
			l.Checked, l.CheckedOn = nil, ""
			l.Conflict, l.ConflictOn, l.Stuck = e.Conflict, e.Trunk, ""
			// Trunk moved against it: a cycle it did not cause (§4).
			bump(l)
			m.emit(Effect{Kind: EffRebase, Line: l.ID, Reason: e.Conflict})
		} else if l.State != LineRiding {
			l.Conflict = e.Conflict
		}
		return nil
	}
	if e.Evidence == "" {
		return bad(ErrEvidence, "line %s", l.ID)
	}
	if l.State == LineRiding {
		// It was assembled on a green check of these heads (I10), and a
		// later verdict on another trunk does not undo that: its train's
		// own pre-flight and CI judge it now.
		return nil
	}
	l.Checked, l.CheckedOn = nil, ""
	if l.State == LineWaiting {
		m.setLine(l, LineReturned, CauseCharged, "line check: "+e.Evidence)
		l.ChargedBy = Verdict{Checker: CheckerLineCheck, Version: e.Version}
	}
	return nil
}

// freshenStarted starts the freshen of a waiting line (§5.4, "Freshening an
// aged line"): the runner rebases it onto trunk in its own clone and runs
// the cheap pre-flight steps on it. Which line, and when, is the runner's:
// the machine guards only what makes a freshen safe and bounded. The line
// waits, can ride but for this, is at the key's heads, and the key is on
// trunk now and by the pre-flight now; fewer than Max freshens run. While
// it runs the line joins no train (Line.Freshening, CanRide).
func (m *machine) freshenStarted(e FreshenStarted) error {
	l, err := m.line(e.Line)
	if err != nil {
		return err
	}
	switch {
	case e.Max < 1:
		return bad(ErrInput, "a freshen names the most that may run at once, at least 1")
	case l.State != LineWaiting:
		return bad(ErrState, "line %s is %s, not waiting", l.ID, l.State)
	case l.Freshening != nil:
		return bad(ErrDuplicate, "line %s is being freshened already", l.ID)
	case !l.OnHeads(e.Key):
		return bad(ErrState, "line %s is not at the heads to freshen", l.ID)
	case e.Key.Trunk != m.s.Trunk:
		return bad(ErrState, "a freshen is onto trunk %s, not %s", m.s.Trunk, e.Key.Trunk)
	case e.Key.Checker != m.s.Checkers[CheckerPreflight]:
		return bad(ErrState, "the pre-flight is at version %q, not %q", m.s.Checkers[CheckerPreflight], e.Key.Checker)
	case e.Focus && !m.s.Rechecking(l):
		return bad(ErrState, "line %s is not in a focused recheck at its heads", l.ID)
	case e.Focus && !m.s.CanRideUnchecked(l, nil):
		return bad(ErrJoin, "line %s can't ride now but for its check, so it is not rechecked", l.ID)
	case !e.Focus && !m.s.CanRide(l, nil):
		// Stale, in conflict, waiting for the chain, at its charged heads,
		// with no green where one is required, or stacked on a base that
		// has not landed: its base is freshened, or it waits as it is.
		return bad(ErrJoin, "line %s can't ride now, so it is not freshened", l.ID)
	case l.Base != "" && m.s.Lines[l.Base] != nil && m.s.Lines[l.Base].State != LineLanded:
		return bad(ErrJoin, "line %s is stacked on %s, which has not landed: its base is freshened", l.ID, l.Base)
	case len(m.s.Freshenings()) >= e.Max:
		return bad(ErrBudget, "%d freshens run already, the most at once", len(m.s.Freshenings()))
	}
	l.Freshening = &CheckKey{Heads: slices.Clone(e.Key.Heads), Trunk: e.Key.Trunk, Checker: e.Key.Checker}
	m.s.FreshenCap = e.Max
	m.emit(Effect{Kind: EffFreshen, Line: l.ID, Expect: e.Key.Trunk})
	return nil
}

// freshened takes a freshen's answer (row L33). Only an answer on the key of
// the freshen in flight counts, and only by the pre-flight now: any other
// is late, and changes nothing. A pass is kept on the line; a conflict is a
// line check's conflict, which asks the runner to rebase (§5.2) and then
// goes to the owner if it can't (L36); a failure charges the waiting line
// as a red line check does, not as a train's charge; no verdict charges
// nobody.
func (m *machine) freshened(e Freshened) error {
	l, err := m.line(e.Line)
	if err != nil {
		return err
	}
	f := l.Freshening
	if f == nil || !f.Equal(e.Key) {
		return nil
	}
	l.Freshening = nil
	if l.State != LineWaiting || !l.OnHeads(e.Key) || e.Key.Checker != m.s.Checkers[CheckerPreflight] {
		return nil
	}
	focus := m.s.Rechecking(l)
	switch {
	case e.NoVerdict != "" && focus:
		// The focused recheck could not judge its steps: the full line
		// check judges the line instead, as it would a rework. Never a
		// green on no verdict.
		l.Recheck.Focused = false
		l.Recheck.Why = "rework: its focused recheck's steps gave no verdict: " + firstLine(e.NoVerdict)
		return nil
	case e.NoVerdict != "":
		return nil
	case e.Pass:
		l.Freshened, l.FreshenedOn = slices.Clone(e.Key.Heads), e.Key.Trunk
		if focus && len(l.Recheck.Units) == 0 {
			// A focused recheck with no unit to run: its steps on trunk
			// were all there was to run again, and they pass. The line is
			// checked green on these heads, on this trunk, by the line
			// check of now (I10), as a checker's pass would make it.
			l.Checked, l.CheckedOn, l.CheckedBy = slices.Clone(e.Key.Heads), e.Key.Trunk, m.s.Checkers[CheckerLineCheck]
			l.Conflict, l.ConflictOn, l.Stuck = "", "", ""
		}
		return nil
	case e.Conflict != "":
		// As a line check's conflict (lineChecked): asked once for these
		// heads against this trunk.
		if l.Conflict == "" || l.ConflictOn != e.Key.Trunk {
			l.Checked, l.CheckedOn = nil, ""
			l.Conflict, l.ConflictOn, l.Stuck = "freshen: "+e.Conflict, e.Key.Trunk, ""
			bump(l)
			m.emit(Effect{Kind: EffRebase, Line: l.ID, Reason: e.Conflict})
		}
		return nil
	case e.Evidence == "":
		return bad(ErrEvidence, "line %s", l.ID)
	}
	l.Checked, l.CheckedOn = nil, ""
	m.setLine(l, LineReturned, CauseCharged, "freshen: "+e.Evidence)
	l.ChargedBy = Verdict{Checker: CheckerPreflight, Version: e.Key.Checker}
	return nil
}

func (m *machine) assemble(e Assemble) error {
	if e.Train == "" || len(e.Lines) == 0 || !distinct(e.Lines) {
		return bad(ErrInput, "a train needs a name and distinct lines")
	}
	if m.s.Trains[e.Train] != nil {
		return bad(ErrDuplicate, "train %s", e.Train)
	}
	if m.s.Paused {
		return bad(ErrPaused, "%s", m.s.PauseWhy)
	}
	if len(m.s.Chain) >= m.s.Config.Depth {
		return bad(ErrChain, "%d trains ride already", len(m.s.Chain))
	}
	if r := m.s.DecidedRed(); r != "" {
		return bad(ErrChain, "train %s is decided red: nothing is built behind it (docs/queue-as-bag.md §6)", r)
	}
	passed, err := m.forcedFirst(e.Lines)
	if err != nil {
		return err
	}
	if passed != "" {
		m.s.Lines[passed].GaveWay++
	}
	base := m.s.Trunk
	if n := len(m.s.Chain); n > 0 {
		a := m.s.Trains[m.s.Chain[n-1]]
		switch a.State {
		case TrainBuilt, TrainTesting, TrainGreen, TrainLanding:
			base = a.Head
		default:
			return bad(ErrChain, "train %s ahead is %s and has no head to build on", a.ID, a.State)
		}
	}
	group := -1
	taken := map[LineID]bool{}
	for _, id := range e.Lines {
		taken[id] = true
	}
	for _, id := range e.Lines {
		l, err := m.line(id)
		if err != nil {
			return err
		}
		switch {
		case l.State == LineHeld:
			return bad(ErrHeld, "line %s", id)
		case l.State != LineWaiting:
			return bad(ErrState, "line %s is %s", id, l.State)
		case l.Alone && len(e.Lines) > 1 && e.Shared == "":
			return bad(ErrJoin, "line %s rides alone", id)
		case l.AloneNext && e.Shared != "":
			return bad(ErrJoin, "line %s rides truly alone next: a shared train it rode failed and nobody was charged", id)
		case group >= 0 && l.Group != group:
			return bad(ErrJoin, "line %s is in another half of a split", id)
		case l.Stale != "":
			return bad(ErrJoin, "line %s is stale: %s", id, l.Stale)
		case l.Conflict != "":
			return bad(ErrJoin, "line %s conflicts with trunk: %s", id, l.Conflict)
		case l.BlockedBy != "":
			return bad(ErrJoin, "line %s waits for the chain: %s", id, l.Blocked)
		case l.Freshening != nil:
			return bad(ErrJoin, "line %s is being freshened (§5.4)", id)
		case l.AtChargedHeads():
			return bad(ErrUnfixed, "line %s is at the heads it was charged on", id)
		case m.s.Config.RequireCheck && !l.CheckCurrent():
			return bad(ErrJoin, "line %s has no current green line check (§5.4)", id)
		case l.Base != "" && !m.s.NeedMet(l, taken):
			return bad(ErrJoin, "line %s needs line %s, which has not landed, rides in no earlier train and is not earlier in this train (I3)", id, l.Base)
		}
		group = l.Group
	}
	solos, err := m.sharedSolos(e)
	if err != nil {
		return err
	}
	lines := append([]LineID(nil), e.Lines...)
	m.s.SortByPolicy(lines)
	t := &Train{ID: e.Train, Lines: lines, BaseHead: base, Light: true, Gated: m.s.Config.RequireCheck, Policy: e.Policy, Shared: e.Shared != ""}
	for _, id := range lines {
		// The train's tier is its heaviest line's: light only when every
		// line is inert.
		t.Light = t.Light && m.s.Lines[id].Inert
	}
	m.s.Trains[t.ID] = t
	m.s.Chain = append(m.s.Chain, t.ID)
	m.setTrain(t, TrainAssembling, CauseAssemble, "")
	for _, id := range lines {
		l := m.s.Lines[id]
		m.setLine(l, LineRiding, CauseJoin, "")
		l.GaveWay = 0
		l.Train = t.ID
	}
	for _, id := range solos {
		var others []LineID
		for _, o := range solos {
			if o != id {
				others = append(others, o)
			}
		}
		m.emit(Effect{Kind: EffNotify, Line: id, Cause: CauseShared, Reason: fmt.Sprintf("rides with %s in train %s, solo lines together: %s", joinLines(others), t.ID, e.Shared)})
	}
	m.emit(Effect{Kind: EffBuild, Train: t.ID, Expect: base})
	return nil
}

// sharedSolos checks a train of solo lines (Assemble.Shared) and gives its
// lines: two or more, every one of them a line that must ride alone. An
// ordinary line never rides in one, whatever the runner asks. Off (no
// Shared), it gives none.
func (m *machine) sharedSolos(e Assemble) ([]LineID, error) {
	if e.Shared == "" {
		return nil, nil
	}
	for _, id := range e.Lines {
		if !m.s.Lines[id].Alone {
			return nil, bad(ErrJoin, "line %s may not ride in a shared train: it need not ride alone", id)
		}
	}
	if len(e.Lines) < 2 {
		return nil, bad(ErrJoin, "a shared train is of two or more lines that must ride alone")
	}
	return slices.Clone(e.Lines), nil
}

// checkerChanged records a checker's present version (I14). Nothing is
// voided by hand: what the old version gave stops counting here, because it
// is read by its version.
func (m *machine) checkerChanged(e CheckerChanged) error {
	if !slices.Contains(Checkers, e.Checker) {
		return bad(ErrInput, "no checker %q", e.Checker)
	}
	if m.s.Checkers[e.Checker] == e.Version {
		return nil
	}
	if m.s.Checkers == nil {
		m.s.Checkers = map[string]string{}
	}
	m.s.Checkers[e.Checker] = e.Version
	for _, id := range m.s.lineIDs() {
		l := m.s.Lines[id]
		if e.Checker == CheckerLineCheck && l.State != LineRiding && !l.State.Spent() {
			// Not current: checked again before it can ride. One that
			// rides was assembled on its green, and its train judges it.
			if l.CheckedBy != e.Version {
				l.Checked, l.CheckedOn, l.CheckedBy = nil, "", ""
			}
			if c := l.Claim; c != nil && c.Key.Checker != e.Version {
				l.Claim = nil
			}
		}
		if f := l.Freshening; e.Checker == CheckerPreflight && f != nil && f.Checker != e.Version {
			// A freshen by the old pre-flight: its answer is no verdict.
			l.Freshening = nil
		}
		if l.State != LineReturned || l.Cause != CauseCharged || l.ChargedBy.Checker != e.Checker || l.ChargedBy.Version == e.Version {
			continue
		}
		// A void charge: back through the gate. A returned line is at the
		// heads it was charged on (a push to it is a new offer, §7), so it
		// is checked again as it stands.
		l.ChargedAt, l.ChargedBy = nil, Verdict{}
		m.emit(Effect{Kind: EffNotify, Line: l.ID, Cause: CauseChargeVoid, Reason: "the charge is void: the " + e.Checker + " that made it has changed; it is checked again as it stands"})
		m.place(l, CauseChargeVoid)
	}
	if e.Checker == CheckerPreflight {
		// Every live train still assembling runs pre-flight again: the one
		// at the end of the chain. (A pre-flight failure is judged as it is
		// reported, so no train set aside is still assembling.)
		for _, id := range m.s.Live() {
			if t := m.s.Trains[id]; t != nil && t.State == TrainAssembling {
				m.end(t, TrainVoid, CauseVoid, "the pre-flight changed: it runs again", nil)
			}
		}
	}
	return nil
}

// forcedFirst refuses a train that would pass the forced line
// (docs/queue-as-bag.md §4): while one is forced, every train assembled is
// one of prioritised lines, or holds the forced line and whatever beneath it
// still waits. Other lines may ride behind it in that train, as the joining
// rule fills it (owner's ruling of 26 Nov).
//
// At the head of an empty chain the forced line may give way instead to
// another starving line's train (shunter#104): a solo ride never goes ahead
// of a starving line. Which ride alone, and how often one gives way, is
// the joining policy's (solo_give_way). The line passed is returned, and
// the train counts on it (Line.GaveWay).
func (m *machine) forcedFirst(lines []LineID) (passed LineID, err error) {
	f := m.s.Forced()
	if f == "" {
		return "", nil
	}
	prio := m.s.Prioritised()
	all := true
	for _, id := range lines {
		all = all && prio[id]
	}
	if all {
		return "", nil
	}
	holds := func(ids []LineID) bool {
		return !slices.ContainsFunc(ids, func(id LineID) bool { return !slices.Contains(lines, id) })
	}
	want := m.s.ForcedTrain(f)
	if holds(want) {
		return "", nil
	}
	if len(m.s.Chain) == 0 {
		for _, g := range m.s.Starved() {
			if g != f && holds(m.s.ForcedTrain(g)) {
				return f, nil
			}
		}
	}
	return "", bad(ErrJoin, "line %s is starving: it rides first, and a train without %v would pass it", f, want)
}

func (t *Train) has(id LineID) bool {
	for _, x := range t.Lines {
		if x == id {
			return true
		}
	}
	return false
}

func (t *Train) drop(id LineID) {
	out := t.Lines[:0]
	for _, x := range t.Lines {
		if x != id {
			out = append(out, x)
		}
	}
	t.Lines = out
}

func (m *machine) leaveOut(e LeaveOut) error {
	t, err := m.train(e.Train)
	if err != nil {
		return err
	}
	if t.State != TrainAssembling {
		return bad(ErrState, "train %s is %s", t.ID, t.State)
	}
	if !t.has(e.Line) {
		return bad(ErrUnknown, "line %s is not in train %s", e.Line, t.ID)
	}
	if e.Reason == "" {
		return bad(ErrReason, "line %s left out of train %s", e.Line, t.ID)
	}
	l := m.s.Lines[e.Line]
	idx := make([]int, len(e.Moved))
	for k, c := range e.Moved {
		idx[k] = -1
		for i, lc := range l.Changes {
			if lc.ID == c.ID {
				idx[k] = i
			}
		}
		if idx[k] < 0 || c.Head == "" {
			return bad(ErrUnknown, "change %q of line %s at %q", c.ID, l.ID, c.Head)
		}
	}
	t.drop(e.Line)
	if len(e.Moved) > 0 {
		// Its own head moved (pushed to while it waited or was held): it is
		// re-keyed at the new heads, once, as a push read anywhere else
		// would re-key it (row L39). The cycle is its own: it counts none.
		for k, c := range e.Moved {
			m.rekey(l, idx[k], c.Head)
		}
		m.setLine(l, LineWaiting, CauseMoved, e.Reason)
	} else if e.Base && t.BaseHead == m.s.Trunk {
		// It does not merge onto trunk, and the conflict hook could not
		// resolve it: the conflict a line check would have found. It goes
		// the same way (§5.2): it joins no train, the runner is asked to
		// rebase it, and if it can't, it goes back to its owner, uncharged,
		// at its age (L36), once, not left out at every assembly (row
		// L40). Riding first can't make it merge: it counts no cycle.
		l.Checked, l.CheckedOn = nil, ""
		l.Conflict, l.ConflictOn, l.Stuck = e.Reason, t.BaseHead, ""
		m.setLine(l, LineWaiting, CauseConflict, e.Reason)
		m.emit(Effect{Kind: EffRebase, Line: l.ID, Reason: e.Reason})
	} else if e.Base && e.Trunk {
		// The train is built on the train ahead, and the builder tried the
		// line alone on trunk too: it does not merge there either. The
		// conflict is with trunk, whatever rides ahead, and waiting for a
		// train can't end it: it goes the way of row L40 at once (row
		// L46). Without this, a queue whose trains are always built on a
		// train ahead never reaches row L40: the line waits on one train
		// after another, and never goes back to its owner.
		l.Checked, l.CheckedOn = nil, ""
		l.Conflict, l.ConflictOn, l.Stuck = e.Reason, m.s.Trunk, ""
		m.setLine(l, LineWaiting, CauseTrunkBehind, e.Reason)
		m.emit(Effect{Kind: EffRebase, Line: l.ID, Reason: e.Reason})
	} else if ahead := m.ahead(t); e.Base && ahead != nil {
		// It does not merge onto the head of the train ahead, which holds
		// trunk and every line that rides ahead, and the builder did not
		// find it in conflict with trunk alone: it conflicts with one of
		// those lines. Every train assembled while that train is live is
		// built on it, and would leave the line out again, at every
		// assembly. It waits for the chain to change instead (row L41): it
		// joins no train until the train ahead ends, or its own heads
		// move. When that train lands, the conflict is with trunk (row
		// L47, in setTrain). The cycle is not its own: it counts one.
		bump(l)
		l.LeftOuts++
		l.BlockedBy, l.BlockedWhy = ahead.ID, e.Reason
		l.Blocked = fmt.Sprintf("conflicts with a line riding in train %s or ahead of it: %s; when train %s lands the conflict is with trunk, and goes to the rebase or back to its owner", ahead.ID, e.Reason, ahead.ID)
		m.setLine(l, LineWaiting, CauseBehind, e.Reason)
	} else {
		// It did not fit with the lines taken: a cycle it did not cause
		// (§4). It stays in the bag, and the starving rule bounds how
		// often (owner's ruling of 24 Nov).
		bump(l)
		l.LeftOuts++
		m.setLine(l, LineWaiting, CauseLeftOut, e.Reason)
	}
	// A line of the train that needs a line left out is left out too (I3):
	// the train would hold it without its base.
	for again := true; again; {
		again = false
		for _, id := range t.Lines {
			d := m.s.Lines[id]
			if b := m.s.Lines[d.Base]; d.Base != "" && b != nil && b.State != LineRiding && b.State != LineLanded {
				t.drop(id)
				bump(d)
				d.LeftOuts++
				m.setLine(d, LineWaiting, CauseLeftOut, fmt.Sprintf("its base %s was left out of train %s", b.ID, t.ID))
				again = true
				break
			}
		}
	}
	if len(t.Lines) == 0 {
		m.end(t, TrainEmpty, CauseEmpty, "every line was left out", nil)
	}
	return nil
}

// ahead is the live train whose head the train t is built on, or nil for a
// train built on trunk.
func (m *machine) ahead(t *Train) *Train {
	if t.BaseHead == m.s.Trunk {
		return nil
	}
	for _, id := range m.s.Chain {
		if a := m.s.Trains[id]; a.ID != t.ID && a.Head == t.BaseHead {
			return a
		}
	}
	return nil
}

// fail handles a deterministic failure (§5.6). Blame that names some lines
// and not all charges them. Blame that names none, or all of several, is not
// a decision blame can make: the train goes to J1.
// waits says, for an error, that a train's failure is recorded and unjudged.
func waits(t *Train) string {
	if t.Behind != nil {
		return ", and its failure waits for the train ahead"
	}
	return ""
}

// failed takes a CI failure report (a pre-flight failure is judged at once:
// PreflightFailed). Only the first train of the chain is
// judged: its base is trunk, so its failure is its own. A train behind it was
// built on a head that may never land, and its failure may be that head's:
// charging, splitting or parking on it would judge the wrong train. Its
// report is kept (Train.Behind), the train is set aside (settle), and the
// report is judged when every train ahead has landed. If a train ahead does
// not land, this one is void (settle), and the report is dropped with
// nobody charged. A line blamed then and no longer in the train is no
// longer named.
func (m *machine) failed(t *Train, d Deferred) error {
	if m.judgedHere(t) {
		return m.fail(t, d)
	}
	if err := m.checkBlame(t, d.Blamed, d.Evidence); err != nil {
		return err
	}
	d.Blamed, d.Units = slices.Clone(d.Blamed), slices.Clone(d.Units)
	t.Behind = &d
	return nil
}

// orNot is s, or def when s is empty.
func orNot(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

func (m *machine) checkBlame(t *Train, blamed []LineID, evidence string) error {
	if !distinct(blamed) {
		return bad(ErrInput, "a line is blamed twice")
	}
	for _, id := range blamed {
		if !t.has(id) {
			return bad(ErrUnknown, "line %s is not in train %s", id, t.ID)
		}
	}
	if len(blamed) > 0 && evidence == "" {
		return bad(ErrEvidence, "train %s", t.ID)
	}
	return nil
}

func (m *machine) fail(t *Train, d Deferred) error {
	if err := m.checkBlame(t, d.Blamed, d.Evidence); err != nil {
		return err
	}
	return m.judgeFailure(t, d)
}

// judgeFailure charges what blame names by a rule that stands alone, and
// sends an uncertain failure to the probe when there is a unit to run
// (docs/blame-probe.md §2): blame names nobody, or every line of several,
// or names its lines only by overlap. With no unit, an unattributed failure
// goes to J1 and a weak charge stands, as before the probe.
//
// A shared train of solo lines (Train.Shared) with more than one line
// that fails, in CI or in pre-flight, is never charged as it stands,
// whatever blame names: the policy put the lines together on a guess, that
// their paths are apart, and a failure says the guess may be wrong. In CI,
// with a unit, the probe runs each line apart on trunk before anyone is
// charged, and blame's names are not kept as a weak charge. Otherwise
// nobody is charged: its lines go back uncharged, and each rides truly
// alone next (Line.AloneNext), where its own failure is its own.
func (m *machine) judgeFailure(t *Train, d Deferred) error {
	blamed, evidence, units, weak := d.Blamed, d.Evidence, d.Units, d.Weak
	if t.Shared && len(t.Lines) > 1 {
		if t.State == TrainTesting && len(units) > 0 && t.Head != "" {
			m.startProbe(t, nil, evidence, units)
			return nil
		}
		m.apart(t, evidence)
		return nil
	}
	if len(t.Lines) == 1 && t.State == TrainTesting && d.SameTestBefore {
		// The broken-trunk brake (J2): the same test failed in the train
		// before, with unrelated lines. Trunk, a shared fixture or CI is
		// suspect, not this line: it is not charged, and goes to J1, whose
		// default parks the queue (T10), as before 25 Dec.
		m.setTrain(t, TrainJudging, CauseUnblamed, evidence)
		m.emit(Effect{Kind: EffAskJudge, Point: "J1", Train: t.ID, Reason: noted("the same test failed in the train before, with unrelated lines: trunk may be broken", d.Note)})
		return nil
	}
	if len(t.Lines) == 1 && t.State == TrainTesting {
		// Roland, 25 Dec: a train of one line is not probed, and does
		// not wait at J1. Its line alone is what CI ran, on tested trunk
		// (I1): the line is charged at once, by elimination, and whether
		// the failure is a flake or trunk's is its owner's fixer's to
		// find. The evidence names the failed jobs and units for it. A
		// charge like any other, it counts towards solo_after_returns
		// and park_after_returns. The one exception is the brake above.
		// The train keeps the failure's own evidence, which J1's default
		// compares with the train before (the same test, unrelated lines);
		// the line's notice says more.
		why := "by elimination, the only line of a train built on tested trunk (not probed): " + evidence
		if len(t.Jobs) > 0 {
			why += "; failed jobs: " + strings.Join(t.Jobs, ", ")
		}
		if len(units) > 0 {
			why += "; failing units: " + strings.Join(units, ", ")
		}
		why = noted(why, d.Note)
		by := Verdict{Checker: CheckerBlame, Version: m.s.Checkers[CheckerBlame]}
		m.end(t, TrainFailed, CauseCharged, evidence, func(l *Line) bool {
			m.setLine(l, LineReturned, CauseCharged, why)
			l.ChargedBy = by
			return true
		})
		return nil
	}
	unblamed := len(blamed) == 0 || (len(blamed) == len(t.Lines) && len(t.Lines) > 1)
	if len(units) > 0 && t.State == TrainTesting && t.Head != "" && (unblamed || weak) {
		if unblamed {
			blamed = nil
		}
		m.startProbe(t, blamed, evidence, units)
		return nil
	}
	if unblamed {
		// No doubt is counted yet (Line.Unclear): J1 may find it the
		// infrastructure's (a rerun) or a line's (a charge).
		m.setTrain(t, TrainJudging, CauseUnblamed, evidence)
		m.emit(Effect{Kind: EffAskJudge, Point: "J1", Train: t.ID, Reason: noted("a failure blame cannot attribute", d.Note)})
		return nil
	}
	m.chargeWhy(t, CauseCharged, blamed, evidence, noted(evidence, d.Note))
	return nil
}

// noted is s with a Deferred's note, if any, in brackets.
func noted(s, note string) string {
	if note == "" {
		return s
	}
	return s + " (" + note + ")"
}

// apart ends a shared train of solo lines whose failure no probe can part
// (judgeFailure): a pre-flight failure, or a CI failure with no unit.
// Nobody is charged, and each solo line rides truly alone next. Blame could
// not clear any of them (Line.Unclear).
func (m *machine) apart(t *Train, evidence string) {
	what := "its failure has no unit to run each apart"
	if t.State == TrainAssembling {
		what = "its pre-flight failed, which runs no line apart"
	}
	why := "solo lines shared the train, and " + what + ": nobody is charged, and each rides alone next: " + evidence
	m.end(t, TrainFailed, CauseApart, why, func(l *Line) bool {
		l.Unclear++
		if l.Alone {
			l.AloneNext = true
		}
		return false
	})
	m.emit(Effect{Kind: EffAskJudge, Point: "alert", Train: t.ID, Reason: "train " + string(t.ID) + " of solo lines " + joinLines(t.Lines) + " failed: " + why})
}

func (m *machine) charge(t *Train, c Cause, blamed []LineID, evidence string) {
	m.chargeWhy(t, c, blamed, evidence, evidence)
}

// chargeWhy is charge with the charged lines' reason apart from the
// train's: the train keeps the failure's evidence as CI gave it.
func (m *machine) chargeWhy(t *Train, c Cause, blamed []LineID, evidence, lineWhy string) {
	named := map[LineID]bool{}
	for _, id := range blamed {
		named[id] = true
	}
	// A charge by a rule names its checker, which a change voids; one by
	// the judge at J1 is a recorded judgement (docs/queue-as-bag.md §5).
	var by Verdict
	switch {
	case c != CauseCharged:
	case t.State == TrainAssembling:
		by = Verdict{Checker: CheckerPreflight, Version: m.s.Checkers[CheckerPreflight]}
	default:
		by = Verdict{Checker: CheckerBlame, Version: m.s.Checkers[CheckerBlame]}
	}
	m.end(t, TrainFailed, c, evidence, func(l *Line) bool {
		if !named[l.ID] {
			bump(l) // another line's failure ended its train (§4)
			return false
		}
		m.setLine(l, LineReturned, CauseCharged, lineWhy)
		l.ChargedBy = by
		return true
	})
}

func (m *machine) noVerdict(e CINoVerdict) error {
	t, err := m.train(e.Train)
	if err != nil {
		return err
	}
	switch t.State {
	case TrainAssembling, TrainBuilt, TrainTesting:
	default:
		return bad(ErrState, "train %s is %s", t.ID, t.State)
	}
	if t.Behind != nil {
		return bad(ErrState, "train %s is %s%s", t.ID, t.State, waits(t))
	}
	if e.Why == "" {
		return bad(ErrReason, "a train with no verdict")
	}
	over := false
	for _, id := range t.Lines {
		l := m.s.Lines[id]
		l.NoVerdicts++
		over = over || l.NoVerdicts >= m.s.Config.NoVerdictBudget
	}
	m.end(t, TrainVoid, CauseVoid, "no verdict: "+e.Why, nil)
	if over {
		m.pause("J3", "repeated trains with no verdict: "+e.Why, t.ID)
	}
	return nil
}

func (m *machine) judge(e Judge) error {
	t, err := m.train(e.Train)
	if err != nil {
		return err
	}
	if t.State != TrainJudging {
		return bad(ErrState, "train %s is %s", t.ID, t.State)
	}
	switch e.Action {
	case JudgeCharge:
		if len(e.Lines) == 0 || !distinct(e.Lines) {
			return bad(ErrInput, "a charge names lines")
		}
		for _, id := range e.Lines {
			if !t.has(id) {
				return bad(ErrUnknown, "line %s is not in train %s", id, t.ID)
			}
		}
		if e.Evidence == "" {
			return bad(ErrEvidence, "train %s", t.ID)
		}
		m.charge(t, CauseJudged, e.Lines, e.Evidence)
	case JudgeSplit:
		if len(t.Lines) < 2 {
			return bad(ErrState, "train %s has one line: it cannot be split, and it is not charged without evidence", t.ID)
		}
		half := (len(t.Lines) + 1) / 2
		for i, id := range t.Lines {
			g := m.s.NextGroup
			if i >= half {
				g++
			}
			m.s.Lines[id].Group = g
			// The failure is settled as nobody's in particular: a doubt
			// about each line's company (Line.Unclear). Only a split
			// settles it so; a rerun, a charge and a park do not.
			m.s.Lines[id].Unclear++
		}
		m.s.NextGroup += 2
		m.bumpRiders(t, "")
		m.end(t, TrainFailed, CauseJudged, "split: "+e.Why, nil)
	case JudgePark:
		// The failure is not the train's: trunk or a shared fixture is
		// broken. The whole queue parks (§6.4), and the train's lines with it.
		if m.allPark() == nil {
			if err := m.park(ParkLines{Park: e.Park, Cond: e.Cond, Reason: "parked at J1: " + e.Why}); err != nil {
				return err
			}
		}
		m.bumpRiders(t, "")
		m.end(t, TrainFailed, CauseJudged, "park: "+e.Why, nil)
	case JudgeRerun:
		if t.Head == "" || t.Judged >= 1 {
			return bad(ErrBudget, "train %s cannot be rerun (%s); if the failure was not the train's, requeue it by hand (shunt requeue)", t.ID, cannotRerun(t))
		}
		if !m.rejoin(t) {
			m.clearedAside(t, "J1 ordered a rerun ("+e.Why+")")
			return nil
		}
		t.Judged++
		m.setTrain(t, TrainTesting, CauseRerun, e.Why)
		m.emit(Effect{Kind: EffRerun, Train: t.ID, Reason: e.Why})
	default:
		return bad(ErrInput, "J1 has no action %q", e.Action)
	}
	return nil
}

// cannotRerun says why a train at J1 has no rerun left.
func cannotRerun(t *Train) string {
	if t.Head == "" {
		return "it failed before it was built: it has no head to rerun"
	}
	return "its one rerun at J1 is spent"
}

func (m *machine) headMoved(e HeadMoved) error {
	l, err := m.line(e.Line)
	if err != nil {
		return err
	}
	if l.State.Spent() {
		return bad(ErrState, "line %s is %s", l.ID, l.State)
	}
	i := -1
	for k, c := range l.Changes {
		if c.ID == e.Change {
			i = k
		}
	}
	if i < 0 || e.Head == "" {
		return bad(ErrUnknown, "change %q of line %s", e.Change, l.ID)
	}
	if l.State == LineRiding {
		t := m.s.Trains[l.Train]
		if t.State == TrainLanding {
			l.Late = e.Head
			return nil
		}
		m.rekey(l, i, e.Head)
		m.bumpRiders(t, l.ID)
		m.end(t, TrainVoid, CauseVoid, fmt.Sprintf("change %s moved while it rode (I4)", e.Change), nil)
		return nil
	}
	m.rekey(l, i, e.Head)
	if l.State == LineSuspect {
		// Out of the probe, uncharged: the probe's trees hold the old
		// head, and the new one is checked as any waiting line's.
		m.probeOut(l, fmt.Sprintf("change %s was pushed to", e.Change))
		m.place(l, CauseMoved)
	}
	return nil
}

// rebased tells a line's owner that the runner's rebase pushed its new
// heads (PRODUCERS.md P5): one notice a rebase, naming the runner, each
// head it replaced, the trunk and why. It is told only if the line holds
// the heads the rebase pushed, as its head-moved events left it; a line
// spent or moved since has nothing to tell.
func (m *machine) rebased(e Rebased) error {
	l, err := m.line(e.Line)
	if err != nil {
		return err
	}
	if len(e.To) == 0 || len(e.To) != len(e.From) || e.Trunk == "" {
		return bad(ErrReason, "a rebase names each head it replaced, the new one and the trunk")
	}
	if l.State.Spent() {
		return nil
	}
	var moved []string
	for i, c := range e.To {
		k := slices.IndexFunc(l.Changes, func(x Change) bool { return x.ID == c.ID })
		if k < 0 || l.Changes[k].Head != c.Head {
			return nil
		}
		if e.From[i].Head != c.Head {
			moved = append(moved, fmt.Sprintf("%s from %s to %s", c.ID, e.From[i].Head, c.Head))
		}
	}
	if len(moved) == 0 {
		return nil
	}
	why := ""
	if e.Why != "" {
		why = ", because " + e.Why
	}
	m.emit(Effect{Kind: EffNotify, Line: l.ID, Cause: CauseRebased, Reason: fmt.Sprintf(
		"the runner rebased the line onto trunk %s and pushed it: %s%s. The new head is the runner's: fetch it and build on it, and never push over it",
		e.Trunk, strings.Join(moved, "; "), why)})
	return nil
}

// rekey takes change i of the line at a new head. Its check ends (I10),
// with its claim, its conflict and its no-verdict strikes. A push may bring
// anything: the line is full until the gate has read its files again. Its
// state, its age and its hold are its own and stay.
func (m *machine) rekey(l *Line, i int, h Head) {
	l.Changes[i].Head, l.NoVerdicts, l.Stuck = h, 0, ""
	l.Blocked, l.BlockedBy, l.BlockedWhy = "", "", ""
	l.LeftOuts = 0
	l.Checked, l.CheckedOn, l.Conflict, l.ConflictOn, l.Inert, l.Claim = nil, "", "", "", false, nil
	l.Freshened, l.FreshenedOn, l.Freshening = nil, "", nil
}

func (m *machine) abort(e Abort) error {
	t, err := m.train(e.Train)
	if err != nil {
		return err
	}
	if t.State == TrainAborted {
		return nil // aborting twice is the same as once
	}
	if t.State == TrainLanding {
		return bad(ErrLanding, "train %s", t.ID)
	}
	if !t.State.Live() {
		return bad(ErrState, "train %s is %s", t.ID, t.State)
	}
	if e.Reason == "" {
		return bad(ErrReason, "an abort")
	}
	for id, d := range e.Lines {
		if !t.has(id) {
			return bad(ErrUnknown, "line %s is not in train %s", id, t.ID)
		}
		if d.Kind == ParkIt {
			if d.Park == "" {
				return bad(ErrReason, "a park needs a name")
			}
			if p := m.s.Parks[d.Park]; p == nil && d.Cond == "" {
				return bad(ErrReason, "a park needs a restore condition")
			}
		}
	}
	m.end(t, TrainAborted, CauseAbort, e.Reason, func(l *Line) bool {
		d := e.Lines[l.ID]
		switch d.Kind {
		case Return:
			m.setLine(l, LineReturned, CauseAbort, e.Reason)
			return true
		case ParkIt:
			p := m.s.Parks[d.Park]
			if p == nil {
				p = &Park{ID: d.Park, Cond: d.Cond, Reason: e.Reason}
				m.s.Parks[p.ID] = p
			}
			m.setLine(l, LineParked, CauseAbort, p.Reason+"; restored when: "+p.Cond)
			l.Park = p.ID
			return true
		}
		m.place(l, CauseAbort) // requeue: through the gate, as the abort's act
		return true
	})
	return nil
}

// requeueByHand is the operator's override (§5.9, RequeueByHand). It is
// for what the rules cannot see: a failure that was the infrastructure's,
// judged or charged as if it were a line's.
func (m *machine) requeueByHand(e RequeueByHand) error {
	if e.Reason == "" {
		return bad(ErrReason, "a requeue")
	}
	if (e.Train == "") == (e.Line == "") {
		return bad(ErrInput, "a requeue names a train or a line")
	}
	var lines []LineID
	var t *Train
	if e.Train != "" {
		var err error
		if t, err = m.train(e.Train); err != nil {
			return err
		}
		lines = append(lines, t.Lines...)
	} else {
		l, err := m.line(e.Line)
		if err != nil {
			return err
		}
		if l.State == LineLanded || l.State == LineDropped {
			return bad(ErrState, "line %s is %s", l.ID, l.State)
		}
		if l.State == LineRiding {
			t = m.s.Trains[l.Train]
		}
		lines = []LineID{l.ID}
	}
	reason := "requeued by hand: " + e.Reason
	if t != nil && t.State.Live() {
		// Abort is §5.9's: no charge, no budget, and refused while the
		// train lands. Its lines go back through the gate in train order.
		if err := m.abort(Abort{Train: t.ID, Reason: reason}); err != nil {
			return err
		}
	}
	for _, id := range lines {
		l := m.s.Lines[id]
		if l.State == LineLanded || l.State == LineDropped {
			continue
		}
		l.NoVerdicts, l.Count, l.Group, l.Unclear = 0, 0, 0, 0
		l.ChargedAt, l.ChargedBy = nil, Verdict{}
		if l.State == LineSuspect {
			m.probeOut(l, reason)
			m.place(l, CauseByHand)
		} else if l.State == LineReturned {
			m.place(l, CauseByHand)
			// The owner was told of the return; it is told of the
			// requeue in the same act, so that whatever a notify hook
			// did on the return (a mark on the change) it can undo
			// before the line rides. A line placed into a park was
			// told by setLine, with the same cause.
			if l.State == LineWaiting {
				m.emit(Effect{Kind: EffNotify, Line: l.ID, To: l.State.String(), Cause: CauseByHand, Reason: l.State.String() + ": " + reason})
			}
		}
	}
	return nil
}

// verified is I9: the lander's own reading decides, not the builder's report.
func (m *machine) verified(e LandingVerified) error {
	t, err := m.train(e.Train)
	if err != nil {
		return err
	}
	if t.State != TrainGreen {
		return bad(ErrState, "train %s is %s", t.ID, t.State)
	}
	if len(m.s.Chain) == 0 || m.s.Chain[0] != t.ID {
		return bad(ErrChain, "train %s is not first; trains land in chain order", t.ID)
	}
	if e.Trunk != m.s.Trunk {
		m.end(t, TrainVoid, CauseVoid, fmt.Sprintf("trunk is at %s, not %s: another writer (I7)", e.Trunk, m.s.Trunk), nil)
		m.pause("J3", "trunk was moved by another writer", t.ID)
		return nil
	}
	if e.Verdict != t.Head {
		m.end(t, TrainVoid, CauseVoid, fmt.Sprintf("no verdict: the forge shows a pass on %q, not on %s", e.Verdict, t.Head), nil)
		return nil
	}
	for _, id := range t.Lines {
		l := m.s.Lines[id]
		for i, c := range l.Changes {
			if got, ok := e.Heads[c.ID]; !ok || got != c.Head {
				if ok {
					l.Changes[i].Head, l.NoVerdicts = got, 0
				}
				m.end(t, TrainVoid, CauseVoid, fmt.Sprintf("change %s moved while it rode (I4)", c.ID), nil)
				return nil
			}
		}
	}
	t.Verified = true
	m.setTrain(t, TrainLanding, CauseVerified, "")
	m.emit(Effect{Kind: EffPush, Train: t.ID, Head: t.Head, Expect: t.BaseHead})
	return nil
}

func onOff(on bool) string {
	if on {
		return "on"
	}
	return "off"
}

// retarget moves a waiting line whose base has landed onto trunk, in place
// (row L42). Only its need changes: its age, its count, its line check and
// its claim stay, since its base's landing is trunk moving, which ends no
// green verdict (§5.4). It is not stale for its old need. A base that has
// not landed re-targets nothing: a returned or dropped one returns the line
// (L24), and a held, parked or riding one is still its need (I3).
func (m *machine) retarget(e Retarget) error {
	l, err := m.line(e.Line)
	if err != nil {
		return err
	}
	switch {
	case l.State != LineWaiting:
		return bad(ErrState, "line %s is %s, not waiting", l.ID, l.State)
	case e.Base == "" || l.Base != e.Base:
		return bad(ErrState, "line %s is not stacked on line %q", l.ID, e.Base)
	}
	b := m.s.Lines[l.Base]
	if b == nil || b.State != LineLanded {
		st := LineNone
		if b != nil {
			st = b.State
		}
		return bad(ErrState, "line %s's base %s is %s, not landed", l.ID, e.Base, st)
	}
	l.Landed = m.s.BaseHeads(l)
	l.Base, l.Stale = "", ""
	m.setLine(l, LineWaiting, CauseRetarget, fmt.Sprintf("its base %s landed: re-targeted onto trunk", b.ID))
	return nil
}
