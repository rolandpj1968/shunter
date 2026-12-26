package daemon

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"time"

	"github.com/rolandpj1968/shunter/adapter"
	"github.com/rolandpj1968/shunter/state"
	"github.com/rolandpj1968/shunter/store"
	"github.com/rolandpj1968/shunter/tier"
)

// drive does what the runner does whenever anything happened: it starts
// every owed effect that is due, and then extends the chain.
func (d *Daemon) drive() {
	if !d.online || d.fatal != nil {
		return
	}
	now := d.now()
	for _, k := range d.st.Pending() {
		if _, busy := d.jobs[k.Key]; busy {
			continue
		}
		if r, ok := d.retry[k.Key]; ok && now.Before(r.at) {
			continue
		}
		d.start(k)
		if d.fatal != nil {
			return
		}
	}
	d.assemble()
	// The riding locks follow the state (locks.go): a line just taken is
	// locked, one whose ride just ended is not.
	d.locks()
}

// start performs one effect in its own goroutine, unless the machine has
// moved past it, in which case it is recorded as done and stale.
func (d *Daemon) start(k store.Keyed) {
	s := d.st.State()
	if stale(s, k) {
		d.done(k.Key, "stale: the machine has moved past it")
		return
	}
	call, timeout := d.call(s, k)
	if call == nil {
		d.done(k.Key, "nothing to do")
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	d.jobs[k.Key] = &job{k: k, cancel: cancel}
	d.wg.Add(1)
	go func() {
		defer d.wg.Done()
		defer cancel()
		r := call(ctx)
		r.key = k.Key
		select {
		case d.results <- r:
		case <-d.quit:
		}
	}()
}

func (d *Daemon) done(key, result string) {
	if err := d.st.Done("runner", result, key); err != nil {
		d.fatal = fmt.Errorf("daemon: the store failed; stopping: %w", err)
	}
	delete(d.retry, key)
}

// call builds the function that performs an effect. It reads what it needs
// from the state here, in the loop; the function touches only the adapters.
func (d *Daemon) call(s state.State, k store.Keyed) (func(context.Context) result, time.Duration) {
	a := d.ad
	switch k.Kind {
	case state.EffGate:
		tiers := d.cfg.Tiers
		l := copyLine(s.Lines[k.Line])
		live := liveChanges(s, l.ID)
		n := needsOf(s, &l)
		anc, _ := a.Git.(adapter.Ancestry)
		trunk, lg := s.Trunk, d.log
		share := d.policy.SoloShare.On
		return func(ctx context.Context) result {
			events, info, err := gateInfo(ctx, a.Forge, l, live)
			if err == nil && a.Admit != nil && accepted(events) {
				o := adapter.Offered{Line: l.ID, Alone: l.Alone, Trunk: trunk}
				for _, c := range info {
					o.Changes = append(o.Changes, adapter.OfferedChange{ID: c.ID, Head: c.Head, Base: c.Base})
				}
				switch why, aerr := a.Admit.Admit(ctx, o); {
				case aerr != nil:
					lg.Printf("gate hook: no answer for line %s, so it refuses nothing: %v", l.ID, aerr)
				case why != "":
					events[len(events)-1] = state.GateRefuse{Line: l.ID, Reason: why}
				}
			}
			if err == nil && anc != nil && accepted(events) {
				// The gate reads the need twice (§5.2): a line whose
				// declared base and ancestry disagree is taken, stale.
				moved := map[state.ChangeID]state.Head{}
				for _, ev := range events {
					if hm, ok := ev.(state.HeadMoved); ok {
						moved[hm.Change] = hm.Head
					}
				}
				if why, serr := staleness(ctx, anc, n, withHeads(l.Changes, moved), info[0].Base); serr == nil && why != "" {
					events = append(events, state.Stale{Line: l.ID, Reason: why})
				}
			}
			if err == nil && accepted(events) && inert(ctx, a.Forge, tiers, l) {
				for i, ev := range events {
					if ga, ok := ev.(state.GateAccept); ok {
						ga.Inert = true
						events[i] = ga
					}
				}
			}
			if _, ok := a.Forge.(adapter.Filer); ok && err == nil && share && l.Alone && accepted(events) {
				// The solo share reads its files now, so that it can pair
				// the line at its first train; a read that fails leaves
				// them to the runner's next read (readFiles).
				if fr, ferr := readLineFiles(ctx, a.Forge, l); ferr == nil {
					events = append(events, fr)
				}
			}
			return result{events: events, actor: "gate", err: err}
		}, d.cfg.Call
	case state.EffRebase:
		l := copyLine(s.Lines[k.Line])
		trunk := s.Trunk
		bl := adapter.BuildLine{ID: l.ID, Changes: append([]state.Change(nil), l.Changes...)}
		// A stacked line's own commits are those after its base's head, as
		// a build replays them: the hook must not carry the base along.
		bl.Upstream, bl.Bases = stackedOn(s, s.Lines[l.ID])
		rb, _ := a.Git.(adapter.Rebaser)
		return func(ctx context.Context) result {
			if rb == nil {
				return result{events: evs(state.RebaseFailed{Line: l.ID, Reason: "no rebase hook is configured: rebase it onto trunk" + replayHint(l, bl, trunk)}), actor: "runner"}
			}
			res, err := rb.Rebase(ctx, k.Key, bl, trunk)
			if err != nil {
				return result{err: err, actor: "runner"}
			}
			var out []state.Event
			if res.Conflict == "" {
				to := make([]state.Change, len(l.Changes))
				for i, c := range l.Changes {
					to[i] = c
					if h, ok := res.Heads[c.ID]; ok && h != "" && h != c.Head {
						out = append(out, state.HeadMoved{Line: l.ID, Change: c.ID, Head: h})
						to[i].Head = h
					}
				}
				if len(out) > 0 {
					// One record of the rebase, after its moves: the
					// owner is told the new heads are the runner's (P5).
					out = append(out, state.Rebased{Line: l.ID, From: l.Changes, To: to, Trunk: trunk, Why: rebaseWhy(l, bl)})
				}
			}
			if len(out) == 0 {
				why := res.Conflict
				if why == "" {
					why = "the rebase hook moved no head"
				}
				out = evs(state.RebaseFailed{Line: l.ID, Reason: "a conflict that needs a person: " + why + replayHint(l, bl, trunk)})
			}
			return result{events: out, actor: "runner"}
		}, d.cfg.Build
	case state.EffFreshen:
		return d.freshenCall(s, k)
	case state.EffBuild:
		t := s.Trains[k.Train]
		req := adapter.BuildRequest{Train: t.ID, Base: k.Expect, Trunk: s.Trunk}
		for _, id := range t.Lines {
			l := s.Lines[id]
			bl := adapter.BuildLine{ID: id, Changes: append([]state.Change(nil), l.Changes...)}
			bl.Upstream, bl.Bases = stackedOn(s, s.Lines[l.ID])
			req.Lines = append(req.Lines, bl)
		}
		dr, _ := a.Forge.(adapter.Drafter)
		drafted := t.PR != ""
		return func(ctx context.Context) result {
			if d.cfg.Drafts && dr != nil && !drafted {
				req.Merged = func(head state.Head) {
					if drafted {
						return
					}
					named := buildChanges(req)
					pr, err := dr.OpenDraft(ctx, k.Key+".draft", req.Train, named, head, req.Base)
					if err != nil {
						// The draft only shows the train; the build goes on.
						d.log.Printf("train %s: no draft opened: %v", req.Train, err)
						return
					}
					drafted = true
					select {
					case d.results <- result{side: true, events: evs(state.DraftOpened{Train: req.Train, PR: pr, Changes: named}), actor: "forge"}:
					case <-d.quit:
					}
				}
			}
			r, err := a.Git.Build(ctx, k.Key, req)
			if err != nil {
				return result{actor: "builder", err: err}
			}
			for _, l := range req.Lines {
				if how, ok := r.Placed[l.ID]; ok {
					d.log.Printf("train %s: stacked line %s placed as %s", req.Train, l.ID, how)
				}
			}
			return result{events: built(req, r), actor: "builder"}
		}, d.cfg.Build
	case state.EffOpenPR:
		t := s.Trains[k.Train]
		if dr, ok := a.Forge.(adapter.Drafter); ok && t.Draft && t.PR != "" {
			// Promotion: the draft shown since assembly is marked ready,
			// and its CI starts.
			pr := t.PR
			if changes := trainChanges(s, t); t.Named != nil && !slices.Equal(changes, t.Named) {
				// A line left out at the build: the draft names changes
				// the train no longer carries. It is retitled beside the
				// promotion, never holding it.
				d.retitle(dr, k.Train, pr, changes, k.Head, k.Expect)
			}
			return func(ctx context.Context) result {
				err := dr.Promote(ctx, k.Key, k.Train, pr, k.Head)
				return result{events: evs(state.Opened{Train: k.Train, PR: pr, Head: k.Head}), actor: "forge", err: err}
			}, d.cfg.Call
		}
		changes := trainChanges(s, t)
		return func(ctx context.Context) result {
			pr, err := a.Forge.OpenPR(ctx, k.Key, k.Train, changes, k.Head, k.Expect)
			return result{events: evs(state.Opened{Train: k.Train, PR: pr, Head: k.Head}), actor: "forge", err: err}
		}, d.cfg.Call
	case state.EffRerun:
		head := s.Trains[k.Train].Head
		return func(ctx context.Context) result {
			return result{actor: "ci", note: "rerun started", err: a.CI.Rerun(ctx, k.Key, k.Train, head)}
		}, d.cfg.Call
	case state.EffCancelRun:
		return func(ctx context.Context) result {
			return result{actor: "ci", note: "run cancelled", err: a.CI.Cancel(ctx, k.Key, k.Train)}
		}, d.cfg.Call
	case state.EffClosePR:
		return func(ctx context.Context) result {
			return result{actor: "forge", note: "pull request closed", err: a.Forge.ClosePR(ctx, k.Key, k.Train, k.Reason)}
		}, d.cfg.Call
	case state.EffVerify:
		ids := trainChanges(s, s.Trains[k.Train])
		return func(ctx context.Context) result {
			r, err := a.Forge.ReadLanding(ctx, k.Train, k.Head, ids)
			ev := state.LandingVerified{Train: k.Train, Verdict: r.Verdict, Heads: r.Heads, Trunk: r.Trunk}
			return result{events: evs(ev), actor: "lander", err: err}
		}, d.cfg.Call
	case state.EffPush:
		return func(ctx context.Context) result {
			err := a.Git.Push(ctx, k.Key, k.Head, k.Expect)
			return result{events: evs(state.PushOK{Train: k.Train}), actor: "lander", err: err}
		}, d.cfg.Push
	case state.EffNotify:
		l := s.Lines[k.Line]
		var ids []state.ChangeID
		for _, c := range l.Changes {
			ids = append(ids, c.ID)
		}
		return func(ctx context.Context) result {
			if t, ok := a.Notify.(adapter.Teller); ok {
				n := adapter.OwnerNotice{Line: k.Line, Changes: ids, State: k.To, Cause: k.Cause, Message: k.Reason}
				return result{actor: "notify", note: "owner told", err: t.Tell(ctx, k.Key, n)}
			}
			return result{actor: "notify", note: "owner told", err: a.Notify.Owner(ctx, k.Key, k.Line, ids, k.Reason)}
		}, d.cfg.Call
	case state.EffAskJudge:
		return func(ctx context.Context) result {
			return result{actor: "notify", note: "judge asked", err: a.Notify.Judge(ctx, k.Key, k.Point, k.Train, k.Reason)}
		}, d.cfg.Call
	}
	return nil, 0
}

func evs(e state.Event) []state.Event { return []state.Event{e} }

// retitle names on a train's draft the changes it carries now, once for
// each draft and list: a promotion tried again does not retitle again. It
// runs on its own, beside the promotion, and nothing waits for it: the
// names are cosmetic, and a failure is logged and the train goes on. A
// transient failure is tried again with a growing wait, up to the effect
// retries; a permanent one is not.
func (d *Daemon) retitle(dr adapter.Drafter, t state.TrainID, pr string, changes []state.ChangeID, head, base state.Head) {
	mark := fmt.Sprint(pr, changes)
	if d.retitled[t] == mark {
		return
	}
	s := d.st.State()
	for id := range d.retitled {
		if tr := s.Trains[id]; tr == nil || !tr.Draft && tr.State != state.TrainBuilt {
			delete(d.retitled, id)
		}
	}
	d.retitled[t] = mark
	d.wg.Add(1)
	go func() {
		defer d.wg.Done()
		for n := 1; ; n++ {
			ctx, cancel := context.WithTimeout(context.Background(), d.cfg.Call)
			err := dr.Retitle(ctx, t, pr, changes, head, base)
			cancel()
			if err == nil {
				return
			}
			if adapter.IsPermanent(err) || n > d.cfg.Retries {
				d.log.Printf("train %s: draft %s not retitled (try %d); it goes on: %v", t, pr, n, err)
				return
			}
			d.log.Printf("train %s: draft %s not retitled (try %d), tried again: %v", t, pr, n, err)
			select {
			case <-time.After(jitter(d.backoff(n))):
			case <-d.quit:
				return
			}
		}
	}()
}

// inert reports whether every change of the line is inert content only
// (§5.4), by the forge's whole file list of each. Anything short of that is
// not inert: no rules, a forge that cannot list files, a list that failed or
// is not whole, one file the rules do not call inert. The classifier can
// only err towards the full tier.
func inert(ctx context.Context, f adapter.Forge, rules tier.Rules, l state.Line) bool {
	fl, ok := f.(adapter.Filer)
	if !ok || !rules.Configured() || len(l.Changes) == 0 {
		return false
	}
	for _, c := range l.Changes {
		files, err := fl.Files(ctx, c.ID)
		if err != nil || rules.Classify(files) != tier.Light {
			return false
		}
	}
	return true
}

// liveChanges maps each change of a live line other than skip to its line.
// stackedOn gives the heads a line's own commits may follow (state
// BaseHeads), and the nearest of them as its Upstream. Both are empty for a
// line on trunk that was never stacked.
func stackedOn(s state.State, l *state.Line) (state.Head, []state.Head) {
	heads := s.BaseHeads(l)
	if len(heads) == 0 {
		return "", nil
	}
	return heads[0], heads
}

// rebaseWhy says why the runner rebased a line, for its owner (P5): trunk
// moved under it, or its base landed as new commits (row L42), and the
// conflict its check or its train found.
func rebaseWhy(l state.Line, bl adapter.BuildLine) string {
	why := "trunk moved and the line no longer merged onto it"
	if l.Base == "" && len(bl.Bases) > 0 {
		why = "its base landed as new commits and the line no longer merged onto trunk"
	}
	if l.Conflict != "" {
		why += " (" + l.Conflict + ")"
	}
	return why
}

// replayHint tells the owner of a line re-targeted onto trunk (row L42) how
// to drop its landed base's old commits, which its branch still carries:
// replay only its own. Empty for any other line.
func replayHint(l state.Line, bl adapter.BuildLine, trunk state.Head) string {
	if l.Base != "" || len(bl.Bases) == 0 {
		return ""
	}
	if len(bl.Bases) == 1 {
		return fmt.Sprintf("; its base landed as new commits: replay its own with git rebase --onto %s %s", trunk, bl.Bases[0])
	}
	return fmt.Sprintf("; its base landed as new commits: replay its own with git rebase --onto %s <H>, H the one of %s its first change sits on", trunk, strings.Join(heads(bl.Bases), " "))
}

func heads(hs []state.Head) []string {
	out := make([]string, len(hs))
	for i, h := range hs {
		out[i] = string(h)
	}
	return out
}

// trainChanges is the changes the train carries, in ride order: its lines
// in queue order, each line's changes in stack order.

func trainChanges(s state.State, t *state.Train) []state.ChangeID {
	var ids []state.ChangeID
	for _, id := range t.Lines {
		for _, c := range s.Lines[id].Changes {
			ids = append(ids, c.ID)
		}
	}
	return ids
}

// buildChanges is the changes a build request carries, in ride order.
func buildChanges(req adapter.BuildRequest) []state.ChangeID {
	var ids []state.ChangeID
	for _, l := range req.Lines {
		for _, c := range l.Changes {
			ids = append(ids, c.ID)
		}
	}
	return ids
}

func liveChanges(s state.State, skip state.LineID) map[state.ChangeID]state.LineID {
	out := map[state.ChangeID]state.LineID{}
	for id, l := range s.Lines {
		if id == skip || l.State.Spent() {
			continue
		}
		for _, c := range l.Changes {
			out[c.ID] = id
		}
	}
	return out
}

// Gate is the gate's reading of one line (§5.2), for shadow running: the
// events the runner would apply. live maps each change of a live line other
// than this one to its line.
func Gate(ctx context.Context, f adapter.Forge, l state.Line, live map[state.ChangeID]state.LineID) ([]state.Event, error) {
	return gate(ctx, f, l, live)
}

// LiveChanges maps each change of a live line other than skip to its line.
func LiveChanges(s state.State, skip state.LineID) map[state.ChangeID]state.LineID {
	return liveChanges(s, skip)
}

// gate is §5.2, read from the forge: every change open and from an approved
// producer, and stacked only on trunk, on the change before it in the line,
// or (the first change) on a change of the line's base.
//
// A change whose head moved since the offer is taken at its new head, as a
// head-moved event before the gate's answer.
func gate(ctx context.Context, f adapter.Forge, l state.Line, live map[state.ChangeID]state.LineID) ([]state.Event, error) {
	events, _, err := gateInfo(ctx, f, l, live)
	return events, err
}

// accepted reports whether the gate's events end in its yes.
func accepted(events []state.Event) bool {
	if len(events) == 0 {
		return false
	}
	_, ok := events[len(events)-1].(state.GateAccept)
	return ok
}

// gateInfo is gate, with the changes as the forge described them.
func gateInfo(ctx context.Context, f adapter.Forge, l state.Line, live map[state.ChangeID]state.LineID) ([]state.Event, []adapter.ChangeInfo, error) {
	ids := make([]state.ChangeID, len(l.Changes))
	for i, c := range l.Changes {
		ids[i] = c.ID
	}
	info, err := f.Describe(ctx, ids)
	if err != nil {
		if adapter.IsPermanent(err) {
			return evs(state.GateRefuse{Line: l.ID, Reason: err.Error()}), nil, nil
		}
		return nil, nil, err
	}
	refuse := func(format string, a ...any) ([]state.Event, []adapter.ChangeInfo, error) {
		return evs(state.GateRefuse{Line: l.ID, Reason: fmt.Sprintf(format, a...)}), nil, nil
	}
	if len(info) != len(l.Changes) {
		return nil, nil, fmt.Errorf("the forge described %d of %d changes", len(info), len(l.Changes))
	}
	var out []state.Event
	for i, c := range info {
		if c.Head != l.Changes[i].Head && c.Head != "" {
			out = append(out, state.HeadMoved{Line: l.ID, Change: c.ID, Head: c.Head})
		}
		switch {
		case !c.Open:
			return refuse("change %s is not open", c.ID)
		case !c.Approved:
			return refuse("change %s is not from an approved producer", c.ID)
		case c.Base == "":
		case i > 0 && c.Base == info[i-1].ID:
		case i == 0 && l.Base != "" && live[c.Base] == l.Base:
		case i == 0 && l.Base == "" && live[c.Base] == "":
			// Stacked on a change no live line holds: it must have landed.
			base, err := f.Describe(ctx, []state.ChangeID{c.Base})
			if err != nil {
				if adapter.IsPermanent(err) {
					return refuse("change %s is stacked on %s: %v", c.ID, c.Base, err)
				}
				return nil, nil, err
			}
			if !base[0].Landed {
				return refuse("change %s is stacked on %s, which has not landed and is in no live line", c.ID, c.Base)
			}
			// Its base has landed: move it onto trunk (open question 21).
			// Advice only: the change is taken whether or not it takes.
			if r, ok := f.(adapter.Retargeter); ok {
				r.Retarget(ctx, c.ID)
			}
		default:
			return refuse("change %s is stacked on %s, which is not its base in this line", c.ID, c.Base)
		}
	}
	return append(out, state.GateAccept{Line: l.ID}), info, nil
}

// built turns a builder's answer into events: each left-out line, then the
// pre-flight failure or the built head. A line left out for its own moved
// heads carries them, and is re-keyed at them (row L39). One left out for a
// conflict with the train's base says so, and on trunk goes to the rebase
// and back to its owner if that fails (row L40); behind a train, it does
// the same when the builder found it in conflict with trunk alone (row
// L46), and otherwise waits for the chain to change (row L41).
func built(req adapter.BuildRequest, r adapter.BuildResult) []state.Event {
	var out []state.Event
	kept := 0
	for _, l := range req.Lines {
		if why, ok := r.LeftOut[l.ID]; ok {
			if why == "" {
				why = "left out at assembly"
			}
			lo := state.LeaveOut{Train: req.Train, Line: l.ID, Reason: why, Base: r.Conflicted[l.ID], Trunk: r.Conflicted[l.ID] && r.ConflictedTrunk[l.ID]}
			for _, c := range l.Changes {
				if h, ok := r.Moved[c.ID]; ok && h != "" && h != c.Head {
					lo.Moved = append(lo.Moved, state.Change{ID: c.ID, Head: h})
				}
			}
			out = append(out, lo)
			continue
		}
		kept++
	}
	switch {
	case kept == 0:
	case r.NoVerdict != "":
		// The pre-flight could not judge (its own infrastructure failed):
		// no verdict, by infrastructure (§5.5 class 1), never a charge.
		out = append(out, state.CINoVerdict{Train: req.Train, Infra: true, Why: "pre-flight: " + r.NoVerdict})
	case r.PreflightFailed:
		out = append(out, state.PreflightFailed{Train: req.Train, Blamed: r.Blamed, Evidence: r.Evidence})
	default:
		out = append(out, state.Built{Train: req.Train, Head: r.Head})
	}
	return out
}

// complete takes a goroutine's result back into the loop.
func (d *Daemon) complete(r result) {
	if r.prune {
		d.pruneDone(r)
		return
	}
	if r.lock != nil {
		d.lockDone(r)
		return
	}
	if r.reoffer != nil {
		d.reofferDone(r)
		return
	}
	if r.restack {
		d.restackDone(r)
		return
	}
	if r.files {
		d.filesDone(r)
		return
	}
	if r.recheck {
		d.recheckDone(r)
		return
	}
	if r.side {
		for _, ev := range r.events {
			if d.apply(r.actor, ev) != nil && d.fatal != nil {
				return
			}
		}
		return
	}
	if r.key == "" {
		d.polled[r.poll] = d.now()
		delete(d.polls, r.poll)
		d.pollDone(r)
		return
	}
	j := d.jobs[r.key]
	delete(d.jobs, r.key)
	if j == nil || j.shutdown {
		return
	}
	if j.stale {
		d.done(r.key, "stale: cancelled when the machine moved past it")
		return
	}
	if r.err == nil {
		delete(d.retry, r.key)
		if len(r.events) == 0 {
			d.done(r.key, r.note)
			return
		}
		for i, ev := range r.events {
			var done []string
			if i == 0 {
				done = []string{r.key}
			}
			if d.apply(r.actor, ev, done...) != nil && d.fatal != nil {
				return
			}
		}
		return
	}
	d.failed(j.k, r)
}

// failed handles an effect whose call failed. A push's refusal is the
// machine's to count (§5.10); a build, a pull request or a rerun refused
// permanently is no verdict, and one failing transiently is retried until
// the train's deadline; anything else is retried, and escalated to J3 when
// its budget is spent.
func (d *Daemon) failed(k store.Keyed, r result) {
	perm := adapter.IsPermanent(r.err)
	why := r.err.Error()
	if errors.Is(r.err, context.DeadlineExceeded) {
		why = "no answer by the deadline: " + why
	}
	n := d.retry[k.Key].n + 1
	switch k.Kind {
	case state.EffPush:
		// A push that timed out may have taken: the next push under a new
		// key finds trunk at the head and succeeds. Waits between tries.
		if d.apply("lander", state.PushRefused{Train: k.Train, Permanent: perm, Why: why}, k.Key) != nil {
			return
		}
		if t := d.st.State().Trains[k.Train]; t != nil && t.State == state.TrainLanding {
			for _, p := range d.st.Pending() {
				if p.Kind == state.EffPush && p.Train == k.Train {
					d.retry[p.Key] = retry{n: t.Pushes, at: d.now().Add(d.backoff(t.Pushes))}
				}
			}
		}
		return
	case state.EffBuild, state.EffOpenPR, state.EffRerun:
		// A train's own effect. A permanent refusal ends it with no
		// verdict now. A transient one (a 5xx, a rate limit, a lost
		// connection, a try's deadline) is retried, with a growing wait,
		// for as long as the train's own deadline allows: GitHub-style
		// outages are seldom total, and the next try often takes. When the
		// deadline passes, the timer ends the train with no verdict, by
		// infrastructure (tick): never a failure, never a charge.
		if perm {
			d.apply(r.actor, state.CINoVerdict{Train: k.Train, Infra: true, Why: string(k.Kind) + ": " + why}, k.Key)
			return
		}
		d.log.Printf("train %s: %s failed (try %d), retried until the train's deadline: %s", k.Train, k.Kind, n, why)
		d.retry[k.Key] = retry{n: n, at: d.now().Add(jitter(d.backoff(n)))}
		return
	}
	if n > d.cfg.Retries || perm {
		d.alert("J3:"+k.Key, fmt.Sprintf("J3: %s %s%s keeps failing (%d tries): %s", k.Kind, k.Line, k.Train, n, why))
	}
	d.retry[k.Key] = retry{n: n, at: d.now().Add(d.backoff(n))}
}

// jitter spreads a wait over [w, 1.25w), so that effects failing together
// in an outage do not all try again at once. Never shorter than w.
func jitter(w time.Duration) time.Duration {
	if w <= 0 {
		return w
	}
	return w + time.Duration(rand.Int64N(int64(w)/4+1))
}

func (d *Daemon) backoff(n int) time.Duration {
	b := d.cfg.Backoff
	for i := 1; i < n && b < 5*time.Minute; i++ {
		b *= 2
	}
	if b > 5*time.Minute {
		b = 5 * time.Minute
	}
	return b
}

// sortedLines returns ids in the policy's order.
func sortedLines(s state.State, ids []state.LineID) []state.LineID {
	out := append([]state.LineID(nil), ids...)
	s.SortByPolicy(out)
	return out
}
