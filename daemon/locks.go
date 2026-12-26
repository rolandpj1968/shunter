package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/rolandpj1968/shunter/adapter"
	"github.com/rolandpj1968/shunter/state"
)

// The riding locks (PRODUCERS.md P7, PROTOCOL.md I4, Config.LockRiding).
//
// While a change rides, the forge refuses pushes to its branch. The locked
// set is never a list the runner adds to and takes from: it is DERIVED, each
// time, from the state, as the changes of every riding line, and written to
// the forge whole (adapter.Locker). So a line is locked in the step that
// takes it into a train, and unlocked in the step that ends its ride,
// whatever ended it (a landing, a void, a judgement, a leave-out, a
// withdrawal, a hold, an abort): there is no "unlock" to forget. A crash
// between a train's end and the write leaves a branch locked only until the
// next start, which writes the set again, as does every LockEvery after.
//
// It is housekeeping, outside the machine, as the prune of ended trains'
// branches is: no event waits for it, no train is held for it, and nothing
// lands or fails to land by it. A lock is an aid, not a gate: with the write
// failing, trains run as before it, and I4 still voids a train whose change
// moved. A failure is logged, tried again with the effects' growing wait,
// and raised to the judge once its tries pass Retries.

// locks is what the runner knows of the riding locks. It is memory only, and
// rebuilt by the first write after a start.
type locks struct {
	running bool   // a write is in flight
	flight  string // the changes it asks for
	// known says a write has succeeded since the start: asked is the
	// changes it asked for, at when, and held what the forge then held.
	known bool
	asked string
	at    time.Time
	held  adapter.Locks
	// fails counts the writes failed in a row, since failedAt; the next is
	// not before retryAt.
	fails    int
	err      string
	failedAt time.Time
	retryAt  time.Time
	// force asks for a write whatever was last written (a reconcile by hand).
	force bool
	// lifted are the locks lifted by hand (shunt unlock), each until its
	// time: the change is left out of the set until then.
	lifted map[state.ChangeID]lift
}

type lift struct {
	until   time.Time
	by, why string
}

// locked is a write's answer, back in the loop.
type locked struct {
	key  string
	held adapter.Locks
}

// riding is the changes of every riding line, sorted: what P7 forbids a push
// to. A line rides from the step that takes it into a train (the train is
// then still assembling) to the step that ends its ride. A waiting line is
// never in it: the runner's own rebase of one (I13) is a push like any.
func riding(s state.State) []state.ChangeID {
	var out []state.ChangeID
	for _, l := range s.Lines {
		if l.State != state.LineRiding {
			continue
		}
		for _, c := range l.Changes {
			out = append(out, c.ID)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// lockWant is the set to write now: the riding changes, less those whose
// lock is lifted by hand and not yet expired. A lift of a change that no
// longer rides, or past its time, is forgotten.
func (d *Daemon) lockWant(now time.Time) []state.ChangeID {
	all := riding(d.st.State())
	for id, l := range d.lk.lifted {
		if !now.Before(l.until) || !slices.Contains(all, id) {
			delete(d.lk.lifted, id)
		}
	}
	return slices.DeleteFunc(all, func(id state.ChangeID) bool { _, ok := d.lk.lifted[id]; return ok })
}

func lockKey(ids []state.ChangeID) string {
	s := make([]string, len(ids))
	for i, id := range ids {
		s[i] = string(id)
	}
	return strings.Join(s, " ")
}

// locks writes the riding locks when the set to write is not the one last
// written, at the first look after a start, and every LockEvery (the
// reconcile: the forge's set is read and put right, whoever changed it). One
// write at a time; the next follows as soon as it returns, if the state has
// moved on meanwhile.
func (d *Daemon) locks() {
	if !d.cfg.LockRiding || !d.online || d.fatal != nil || d.lk.running {
		return
	}
	lk, ok := d.ad.Forge.(adapter.Locker)
	if !ok {
		d.alert("locks:none", "lock_riding is on, and the forge cannot lock a branch: nothing is locked; I4 still voids a train whose change moves")
		return
	}
	now := d.now()
	want := d.lockWant(now)
	key := lockKey(want)
	if d.lk.fails > 0 {
		if now.Before(d.lk.retryAt) {
			return
		}
	} else if d.lk.known && !d.lk.force && key == d.lk.asked && now.Sub(d.lk.at) < d.cfg.LockEvery {
		return
	}
	d.lk.running, d.lk.flight, d.lk.force = true, key, false
	d.wg.Add(1)
	go func() {
		defer d.wg.Done()
		ctx, cancel := context.WithTimeout(context.Background(), d.cfg.Call)
		defer cancel()
		held, err := lk.Lock(ctx, want)
		select {
		case d.results <- result{lock: &locked{key: key, held: held}, err: err}:
		case <-d.quit:
		}
	}()
}

// lockDone takes a write's answer. A failure changes nothing but the retry
// clock: what the runner believes locked stays as last written, and says so.
func (d *Daemon) lockDone(r result) {
	now := d.now()
	d.lk.running = false
	if r.err != nil {
		if d.lk.fails == 0 {
			d.lk.failedAt = now
		}
		d.lk.fails++
		d.lk.err = r.err.Error()
		wait := d.backoff(d.lk.fails)
		d.lk.retryAt = now.Add(wait)
		d.log.Printf("locks (P7): the riding locks could not be written (try %d), tried again in %s; trains run on, and I4 still voids a train whose change moves: %v", d.lk.fails, wait, r.err)
		if d.lk.fails > d.cfg.Retries || adapter.IsPermanent(r.err) {
			d.alert("locks:"+d.lk.failedAt.UTC().Format(time.RFC3339),
				fmt.Sprintf("the riding locks (P7) cannot be written to the forge (%d tries): %s. Trains run unlocked, or with a lock not lifted: I4 still voids a train whose change moves, and the write is tried again", d.lk.fails, d.lk.err))
		}
		return
	}
	got := r.lock.held
	was := d.lk.held.Refs
	if got.Changed {
		was = got.Was
	}
	var moved []string
	for _, ref := range got.Refs {
		if !slices.Contains(was, ref) {
			moved = append(moved, "+"+lockName(got, ref))
		}
	}
	for _, ref := range was {
		if !slices.Contains(got.Refs, ref) {
			moved = append(moved, "-"+ref)
		}
	}
	where := ""
	if got.Where != "" {
		where = " (ruleset " + got.Where + ")"
	}
	switch {
	case d.lk.fails > 0:
		d.log.Printf("locks (P7): written again after %d failed tries: %s; %d locked now%s", d.lk.fails, orWhy(strings.Join(moved, " "), "nothing to change"), len(got.Refs), where)
	case !d.lk.known:
		d.log.Printf("locks (P7): reconciled at start: the forge held %d, %s; %d locked now%s", len(was), orWhy(strings.Join(moved, " "), "in step"), len(got.Refs), where)
	case got.Changed && r.lock.key == d.lk.asked:
		// Nothing rode differently: the forge's set was changed by another hand.
		d.log.Printf("locks (P7): reconcile: the forge's set had drifted, put right: %s; %d locked now%s", strings.Join(moved, " "), len(got.Refs), where)
	case got.Changed:
		d.log.Printf("locks (P7): %s; %d locked now%s", strings.Join(moved, " "), len(got.Refs), where)
	case now.Sub(d.lk.at) >= d.cfg.LockEvery:
		d.log.Printf("locks (P7): reconcile: in step, %d locked%s", len(got.Refs), where)
	}
	for _, id := range slices.Sorted(maps.Keys(got.Skipped)) {
		if d.lk.held.Skipped[id] != got.Skipped[id] {
			d.log.Printf("locks (P7): change %s rides unlocked: %s", id, got.Skipped[id])
		}
	}
	d.lk.known, d.lk.asked, d.lk.at, d.lk.held = true, r.lock.key, now, got
	d.lk.fails, d.lk.err = 0, ""
}

// lockName is a locked ref with the change it is the branch of.
func lockName(l adapter.Locks, ref string) string {
	if id, ok := l.Changes[ref]; ok {
		return fmt.Sprintf("%s (%s)", ref, id)
	}
	return ref
}

// unlock lifts one riding change's lock by hand, as a recorded act with its
// reason (PRODUCERS.md P14): the change is left out of the set for one
// LockEvery, and then locked again if it still rides. It does not take the
// change out of its train: a push to it still voids the train (I4).
func (d *Daemon) unlock(actor string, req Request) Response {
	if len(req.Args) != 1 || req.Reason == "" {
		return errResp(errors.New("usage: unlock <change> --reason <why>"))
	}
	if !d.cfg.LockRiding {
		return errResp(errors.New("lock_riding is off: the runner locks no branch, and has none to unlock"))
	}
	id := state.ChangeID(strings.TrimPrefix(req.Args[0], "#"))
	s := d.st.State()
	var line *state.Line
	for _, l := range s.Lines {
		if l.State == state.LineRiding && slices.ContainsFunc(l.Changes, func(c state.Change) bool { return c.ID == id }) {
			line = l
		}
	}
	if line == nil {
		// Not riding: a lock on it is one the forge still holds from before
		// (a write that failed, another hand), and the reconcile's to lift.
		d.lk.force = true
		d.drive()
		return errResp(fmt.Errorf("change %s is not riding, so the runner holds no lock on it; the locks are written again now from the queue's state, which lifts any the forge still holds", id))
	}
	if err := d.st.Note(actor, fmt.Sprintf("unlock %s (line %s, train %s): %s", id, line.ID, line.Train, req.Reason)); err != nil {
		d.fatal = fmt.Errorf("daemon: the store failed; stopping: %w", err)
		return errResp(d.fatal)
	}
	until := d.now().Add(d.cfg.LockEvery)
	d.lk.lifted[id] = lift{until: until, by: actor, why: req.Reason}
	d.log.Printf("locks (P7): change %s unlocked by %s until %s: %s", id, actor, until.UTC().Format(time.RFC3339), req.Reason)
	d.drive()
	return Response{Output: fmt.Sprintf("change %s: its lock is lifted, and the lift recorded. The forge is asked now: shunt locked shows when its branch is out of the set.\n"+
		"It still rides train %s: a push to it voids that train (I4). The next reconcile, at %s, locks it again if it still rides: withdraw or cancel it to change it for good.",
		id, line.Train, until.UTC().Format("15:04:05Z"))}
}

// LockReport is what shunt locked --json answers: the riding locks as the
// runner last wrote them. It is a copy: for a producer about to push, the
// forge's ruleset is the state (PRODUCERS.md P7), and unknown is riding.
type LockReport struct {
	// Enabled is lock_riding. When it is false, nothing else is set.
	Enabled bool `json:"enabled"`
	// Ruleset is the forge's id of the ruleset that holds the set.
	Ruleset string `json:"ruleset,omitempty"`
	// Refs are the locked refs, and Changes the change each is the branch of.
	Refs    []string                  `json:"refs"`
	Changes map[string]state.ChangeID `json:"changes,omitempty"`
	// Skipped is each riding change that could not be locked, with why.
	Skipped map[state.ChangeID]string `json:"skipped,omitempty"`
	// Lifted is each lock lifted by hand, with the time it ends.
	Lifted map[state.ChangeID]time.Time `json:"lifted,omitempty"`
	// Reconciled is when the set was last written or found in step.
	Reconciled *time.Time `json:"reconciled,omitempty"`
	// InStep says the set written is the one the queue's state asks for now:
	// false while a write is owed or in flight, or failing.
	InStep bool `json:"in_step"`
	// Error is the last write's failure, while it fails.
	Error string `json:"error,omitempty"`
}

func (d *Daemon) lockReport() LockReport {
	if !d.cfg.LockRiding {
		return LockReport{Refs: []string{}}
	}
	now := d.now()
	rep := LockReport{Enabled: true, Ruleset: d.lk.held.Where, Refs: append([]string{}, d.lk.held.Refs...),
		Changes: d.lk.held.Changes, Skipped: d.lk.held.Skipped, Error: d.lk.err}
	rep.InStep = d.lk.known && d.lk.fails == 0 && !d.lk.running && lockKey(d.lockWant(now)) == d.lk.asked
	if d.lk.known {
		at := d.lk.at.UTC()
		rep.Reconciled = &at
	}
	for id, l := range d.lk.lifted {
		if rep.Lifted == nil {
			rep.Lifted = map[state.ChangeID]time.Time{}
		}
		rep.Lifted[id] = l.until.UTC()
	}
	return rep
}

// lockedCmd answers shunt locked: the report, as text or as JSON.
func (d *Daemon) lockedCmd(req Request) Response {
	if req.JSON {
		b, err := json.MarshalIndent(d.lockReport(), "", "  ")
		if err != nil {
			return errResp(err)
		}
		return Response{Output: string(b)}
	}
	if !d.cfg.LockRiding {
		return Response{Output: "lock_riding is off: the runner locks no branch"}
	}
	return Response{Output: d.lockStatus()}
}

// lockStatus is the riding locks for shunt status: the branches locked, when
// they were last reconciled, the lifts by hand, and a failing write. Empty
// when lock_riding is off.
func (d *Daemon) lockStatus() string {
	if !d.cfg.LockRiding {
		return ""
	}
	rep := d.lockReport()
	var b strings.Builder
	switch {
	case !d.lk.known && d.lk.fails == 0:
		b.WriteString("locks (P7): not yet reconciled with the forge\n")
	case !d.lk.known:
		b.WriteString("locks (P7): never written since the start\n")
	default:
		fmt.Fprintf(&b, "locks (P7): %d locked", len(rep.Refs))
		if rep.Ruleset != "" {
			fmt.Fprintf(&b, ", ruleset %s", rep.Ruleset)
		}
		fmt.Fprintf(&b, ", reconciled %s", rep.Reconciled.Format("15:04:05Z"))
		if !rep.InStep {
			b.WriteString(", a write owed")
		}
		b.WriteString("\n")
		for _, ref := range rep.Refs {
			fmt.Fprintf(&b, "  locked %s\n", lockName(d.lk.held, ref))
		}
	}
	for _, id := range slices.Sorted(maps.Keys(rep.Skipped)) {
		fmt.Fprintf(&b, "  not locked: change %s: %s\n", id, rep.Skipped[id])
	}
	for _, id := range slices.Sorted(maps.Keys(d.lk.lifted)) {
		l := d.lk.lifted[id]
		fmt.Fprintf(&b, "  lifted by hand: change %s, by %s until %s (%s)\n", id, l.by, l.until.UTC().Format("15:04:05Z"), l.why)
	}
	if d.lk.fails > 0 {
		fmt.Fprintf(&b, "  FAILING since %s (%d tries, the next at %s): %s; trains run on, and I4 still voids a train whose change moves\n",
			d.lk.failedAt.UTC().Format("15:04:05Z"), d.lk.fails, d.lk.retryAt.UTC().Format("15:04:05Z"), d.lk.err)
	}
	return b.String()
}
