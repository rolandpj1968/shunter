package daemon

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/rolandpj1968/shunter/state"
)

// ProbeJob is a probe run as a checker is given it (docs/blame-probe.md
// §5): run Units on Trunk with Lines replayed onto it in order, each at its
// Heads. All says the tree is the whole train, which is built already at
// Head. Shunter reads no unit: the site's probe command does.
type ProbeJob struct {
	Train state.TrainID  `json:"train"`
	Run   int            `json:"run"`
	Trunk state.Head     `json:"trunk"`
	Head  state.Head     `json:"head,omitempty"`
	All   bool           `json:"all,omitempty"`
	Lines []ProbeJobLine `json:"lines"`
	Units []string       `json:"units"`
	Wide  bool           `json:"wide,omitempty"`
	Lease int            `json:"lease_seconds"`
	Until time.Time      `json:"until"`
}

// ProbeJobLine is one line of a probe run's tree.
type ProbeJobLine struct {
	ID    state.LineID `json:"id"`
	Heads []state.Head `json:"heads"`
}

// probes keeps the clocks of the probes in flight, from the state alone,
// so that a restart loses nothing but the runs then in flight: it sets a
// new probe's time-box, ends a run whose claim ran out as no verdict (its
// worker died, hung, or was lost with a restart), and gives a probe up at
// the bound of round 1 or at the end of its time-box. With the probe off it
// gives every live probe up at once: one in the log from before a restart,
// or one a report kept for a train behind started (Deferred keeps the units
// it was reported with).
func (d *Daemon) probes(now time.Time) {
	for _, id := range d.st.State().ProbesLive() {
		if !d.cfg.Probe {
			d.apply("timer", state.ProbeGiveUp{Train: id, Why: "the probe is off ([probe] mode = \"off\")", Off: true})
			continue
		}
		p := d.st.State().Probes[id]
		if p.Until.IsZero() {
			if d.apply("timer", state.ProbeStarted{Train: id, Until: now.Add(d.cfg.ProbeBox), RoundOne: now.Add(2 * d.cfg.ProbeRun)}) != nil {
				continue
			}
			p = d.st.State().Probes[id]
		}
		for _, r := range p.Runs {
			if r.Answer == "" && now.After(r.Until) {
				d.apply("timer", state.ProbeRan{Train: id, Run: r.ID, By: "timer", Answer: state.ProbeNone,
					Detail: "the claim of " + r.By + " ran past its lease: no verdict"})
			}
		}
		p = d.st.State().Probes[id]
		if p == nil || p.Done != "" {
			continue
		}
		t := d.st.State().Trains[id]
		switch {
		case t != nil && t.State == state.TrainProbing && now.After(p.RoundOne):
			d.apply("timer", state.ProbeGiveUp{Train: id, Why: "round 1 of the probe had no answer by its bound"})
		case now.After(p.Until):
			d.apply("timer", state.ProbeGiveUp{Train: id, Why: "the probe's time-box ended"})
		}
	}
}

// claimProbe gives a checker a probe run, if one is wanted and a probe slot
// is free: at most ProbeSlots are claimed at once, so that the rest of the
// checkers stay with line checks. Within the cap a probe run goes before a
// line check, since lines wait on it.
func (d *Daemon) claimProbe(actor string) (*ProbeJob, error) {
	if !d.cfg.Probe {
		return nil, nil
	}
	s := d.st.State()
	if s.ProbeFlight() >= d.cfg.ProbeSlots {
		return nil, nil
	}
	for _, id := range s.ProbesLive() {
		needs := s.ProbeNeeds(id)
		if len(needs) == 0 {
			continue
		}
		n, p := needs[0], s.Probes[id]
		lease := d.cfg.ProbeRun
		if n.Wide {
			lease = d.cfg.ProbeRunWide
		}
		until := d.now().Add(lease)
		if err := d.apply(actor, state.ProbeClaimed{Train: id, Tree: n.Tree, Wide: n.Wide, By: actor, Until: until}); err != nil {
			return nil, err
		}
		job := &ProbeJob{Train: id, Run: len(d.st.State().Probes[id].Runs), Trunk: p.Trunk, Units: p.Units, Wide: n.Wide,
			Lease: int(lease / time.Second), Until: until, Lines: []ProbeJobLine{}}
		for _, l := range p.Lines {
			if slices.Contains(n.Tree, l.ID) {
				job.Lines = append(job.Lines, ProbeJobLine{ID: l.ID, Heads: l.Heads})
			}
		}
		if len(n.Tree) == len(p.Lines) {
			job.All, job.Head = true, p.Head
		}
		return job, nil
	}
	return nil, nil
}

// probed records a probe run's answer:
//
//	probed <train> <run> [<seconds>] --action pass|fail|unbuildable|infra [--reason <what failed>] [--log <where the output is>]
//
// infra is no verdict: the run is asked again, once.
func (d *Daemon) probed(actor string, req Request) Response {
	answers := map[string]string{"pass": state.ProbePass, "fail": state.ProbeFail, "unbuildable": state.ProbeUnbuildable, "infra": state.ProbeNone}
	ans, ok := answers[req.Action]
	if len(req.Args) < 2 || len(req.Args) > 3 || !ok {
		return errResp(errors.New("usage: probed <train> <run> [<seconds>] --action pass|fail|unbuildable|infra [--reason <what failed>] [--log <where the output is>]"))
	}
	run, err := strconv.Atoi(req.Args[1])
	if err != nil {
		return errResp(fmt.Errorf("run %q: a number", req.Args[1]))
	}
	ev := state.ProbeRan{Train: state.TrainID(req.Args[0]), Run: run, By: actor, Answer: ans, Detail: req.Reason, Log: req.Log}
	if len(req.Args) == 3 {
		if ev.Seconds, err = strconv.Atoi(req.Args[2]); err != nil {
			return errResp(fmt.Errorf("seconds %q: a number", req.Args[2]))
		}
	}
	return d.act(actor, ev, fmt.Sprintf("probe of train %s: run %d recorded: %s", ev.Train, run, req.Action))
}

// probeCmd is the operator's: `probes [<train>]` prints the runs of a
// probe, or of every probe kept; `probe skip <train> --reason <why>` ends
// one as not settled.
func (d *Daemon) probeCmd(actor string, req Request) Response {
	s := d.st.State()
	if req.Cmd == "probe" {
		if len(req.Args) != 2 || req.Args[0] != "skip" || req.Reason == "" {
			return errResp(errors.New("usage: probe skip <train> --reason <why>"))
		}
		return d.act(actor, state.ProbeGiveUp{Train: state.TrainID(req.Args[1]), Why: "skipped by " + actor + ": " + req.Reason}, "probe of train "+req.Args[1]+" ended, not settled")
	}
	var ids []state.TrainID
	for id := range s.Probes {
		if len(req.Args) == 0 || string(id) == req.Args[0] {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return Response{Output: "no probe"}
	}
	slices.SortFunc(ids, func(a, b state.TrainID) int { return s.Probes[a].Seq - s.Probes[b].Seq })
	var out []string
	for _, id := range ids {
		out = append(out, s.Probes[id].Table())
	}
	return Response{Output: strings.Join(out, "\n")}
}
