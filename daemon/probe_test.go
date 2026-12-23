package daemon_test

import (
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/rolandpj1968/shunter/adapter"
	"github.com/rolandpj1968/shunter/daemon"
	"github.com/rolandpj1968/shunter/state"
	"github.com/rolandpj1968/shunter/tier"
)

// Probe before blame, end to end in the fake world (docs/blame-probe.md):
// the checkers claim probe runs as they claim line checks, and answer from
// the culprits the test names.

func probeRig(t *testing.T, opts ...func(*daemon.Config)) *rig {
	return newRigWith(t, 0, tier.Rules{}, func(r *rig) {
		r.config = func(c *daemon.Config) {
			c.Probe = true
			for _, o := range opts {
				o(c)
			}
		}
	})
}

// failUnblamed reports a failure of the train of line id that blame names
// nobody for, with a unit to run again.
func (r *rig) failUnblamed(id string) state.TrainID {
	r.t.Helper()
	t := r.trainOf(id)
	r.w.Report(t, adapter.Report{Outcome: adapter.Failed, Evidence: "failed: gotest (4) TestX", Jobs: []string{"gotest (4)"},
		Units: []string{"gotest ./surfaces/api ^(TestX)$"}})
	r.tick(time.Second)
	return t
}

// claimProbe is one checker asking for work that may be a probe run.
func (r *rig) claimProbe(actor string) *daemon.ProbeJob {
	r.t.Helper()
	out := r.exec(daemon.Request{Cmd: "claim", Probe: true, Actor: actor})
	if !strings.HasPrefix(out, "probe ") {
		return nil
	}
	var job daemon.ProbeJob
	if err := json.Unmarshal([]byte(strings.TrimPrefix(out, "probe ")), &job); err != nil {
		r.t.Fatalf("the probe job: %v: %s", err, out)
	}
	return &job
}

func (r *rig) answer(job *daemon.ProbeJob, actor string, culprits ...string) {
	r.t.Helper()
	action := "pass"
	for _, l := range job.Lines {
		if slices.Contains(culprits, string(l.ID)) {
			action = "fail"
		}
	}
	r.exec(daemon.Request{Cmd: "probed", Args: []string{string(job.Train), strconv.Itoa(job.Run), "300"}, Action: action,
		Reason: "TestX", Log: "logs/probe-" + string(job.Train) + "-" + strconv.Itoa(job.Run) + ".log", Actor: actor})
}

// probeRounds runs checkers until the probe wants nothing more.
func (r *rig) probeRounds(culprits ...string) (runs int) {
	r.t.Helper()
	for range 50 {
		var jobs []*daemon.ProbeJob
		for {
			job := r.claimProbe("checker-" + strconv.Itoa(len(jobs)+1))
			if job == nil {
				break
			}
			jobs = append(jobs, job)
		}
		if len(jobs) == 0 {
			return runs
		}
		for i, job := range jobs {
			r.answer(job, "checker-"+strconv.Itoa(i+1), culprits...)
			runs++
		}
	}
	r.t.Fatal("the probe did not end")
	return runs
}

func TestProbeEndToEnd(t *testing.T) {
	r := probeRig(t)
	r.open("a", "b", "c", "d")
	r.together("a", "b", "c", "d")
	t1 := r.failUnblamed("a")
	r.wantTrain(t1, state.TrainProbing)
	if r.w.Cancels(t1) == 0 || len(r.w.NoticesTo("judge", "J1")) != 0 {
		t.Fatal("the probing train's run was not cancelled, or J1 was opened")
	}
	// A checker that does not ask for probe runs is given none.
	if out := r.exec(daemon.Request{Cmd: "claim", Actor: "old-checker"}); strings.HasPrefix(out, "probe") {
		t.Fatalf("a checker that did not ask was given a probe run: %s", out)
	}
	// Three slots by default, round 1 in one wave: the fourth checker is
	// left to line checks.
	j1, j2, j3 := r.claimProbe("checker-1"), r.claimProbe("checker-2"), r.claimProbe("checker-3")
	if j1 == nil || j2 == nil || j3 == nil || r.claimProbe("checker-4") != nil {
		t.Fatalf("probe claims: %v %v %v, and a fourth beyond the slots", j1, j2, j3)
	}
	if len(j1.Lines) != 0 || j1.Trunk != "T0" || len(j1.Units) != 1 || !slices.Equal(lineIDs(j2), []string{"a", "b"}) {
		t.Fatalf("round 1 starts with trunk and the first half: %+v %+v", j1, j2)
	}
	r.answer(j1, "checker-1", "c")
	r.answer(j2, "checker-2", "c")
	r.wantTrain(t1, state.TrainProbing)
	if !slices.Equal(lineIDs(j3), []string{"c", "d"}) {
		t.Fatalf("the second half: %+v", j3)
	}
	r.answer(j3, "checker-3", "c")
	// Round 1 has answered: the train ends, the clean half is free and
	// the chain moves, while c and d are held.
	r.wantTrain(t1, state.TrainFailed)
	r.wantLine("c", state.LineSuspect)
	r.wantLine("d", state.LineSuspect)
	if t2 := r.trainOf("a"); t2 == t1 || r.trainOf("b") != t2 {
		t.Fatal("the freed lines did not ride the next train together")
	}
	if n := r.w.NoticesTo("owner", "the probe has not cleared it yet"); len(n) != 2 {
		t.Fatalf("%d suspect notices, want 2", len(n))
	}
	if runs := r.probeRounds("c"); runs != 2 {
		t.Fatalf("%d runs in round 2, want 2", runs)
	}
	r.wantLine("c", state.LineReturned)
	if n := r.w.NoticesTo("owner", "probe: fails on trunk T0 + c (run 4, log logs/probe-"+string(t1)+"-4.log); passes on trunk T0 (run 1, log"); len(n) != 1 {
		t.Fatalf("the charge's notice does not name the runs and their logs: %v", r.w.NoticesTo("owner", "probe"))
	}
	if n := r.w.NoticesTo("owner", "cleared it: passes on trunk T0 + d (run 5"); len(n) != 1 {
		t.Fatal("the freed line was not told which run cleared it")
	}
	if st := r.line("d"); st != state.LineWaiting && st != state.LineRiding {
		t.Fatalf("d is %s", st)
	}
	out := r.exec(daemon.Request{Cmd: "probes", Args: []string{string(t1)}})
	if !strings.Contains(out, "ended: settled") || !strings.Contains(out, "round 2 run 4: trunk T0 + c: fail") {
		t.Fatalf("probes prints:\n%s", out)
	}
	r.audit()
}

func lineIDs(j *daemon.ProbeJob) []string {
	var out []string
	if j == nil {
		return nil
	}
	for _, l := range j.Lines {
		out = append(out, string(l.ID))
	}
	return out
}

// A restart mid-probe (Roland installs with no quiet moment): the probe is
// in the store, the runs in flight are lost with their workers, their
// claims run out as no verdict, and the runs are asked again. Nothing is
// charged twice and nothing stays suspect.
func TestProbeSurvivesARestartInRoundOneAndAfter(t *testing.T) {
	r := probeRig(t)
	r.open("a", "b", "c", "d")
	r.together("a", "b", "c", "d")
	t1 := r.failUnblamed("a")
	j1, j2 := r.claimProbe("checker-1"), r.claimProbe("checker-2")
	r.answer(j1, "checker-1", "c")
	r.restart() // with the first half's run in flight, in round 1
	r.wantTrain(t1, state.TrainProbing)
	if r.claimProbe("checker-1") == nil {
		t.Fatal("after the restart the probe wants no run")
	}
	// The lost run's answer never comes; a late one from before the
	// restart is still that run's verdict.
	r.answer(j2, "checker-2", "c")
	r.tick(9 * time.Minute) // the other claim runs out: no verdict
	r.wantTrain(t1, state.TrainProbing)
	if j := r.claimProbe("checker-1"); !slices.Equal(lineIDs(j), []string{"c", "d"}) {
		t.Fatalf("the second half is not asked again: %+v", j)
	} else {
		r.answer(j, "checker-1", "c")
	}
	r.wantTrain(t1, state.TrainFailed)
	r.wantLine("c", state.LineSuspect)
	j4 := r.claimProbe("checker-1")
	r.restart() // with a run of round 2 in flight
	r.wantLine("c", state.LineSuspect)
	r.wantLine("d", state.LineSuspect)
	r.tick(9 * time.Minute)
	if runs := r.probeRounds("c"); runs != 2 {
		t.Fatalf("%d runs after the second restart, want 2", runs)
	}
	r.wantLine("c", state.LineReturned)
	s := r.state()
	if s.Lines["c"].Returns != 1 || len(r.w.NoticesTo("owner", "probe: fails on")) != 1 {
		t.Fatalf("c was charged %d times, told %d times", s.Lines["c"].Returns, len(r.w.NoticesTo("owner", "probe: fails on")))
	}
	for id, l := range s.Lines {
		if l.State == state.LineSuspect {
			t.Errorf("line %s is still suspect", id)
		}
	}
	if resp := r.d.Exec(r.ctx, daemon.Request{Cmd: "probed", Args: []string{string(j4.Train), strconv.Itoa(j4.Run)}, Action: "fail"}); resp.Error == "" {
		t.Error("the answer of a run given up, to a probe that has ended, was taken")
	}
	r.audit()
}

// With no checker to run it, round 1 is bounded: the train goes to J1 as
// it did before the probe, and the chain is not held for ever.
func TestProbeRoundOneIsBounded(t *testing.T) {
	r := probeRig(t)
	r.open("a", "b")
	r.together("a", "b")
	t1 := r.failUnblamed("a")
	r.tick(time.Minute)
	r.wantTrain(t1, state.TrainProbing)
	r.tick(16 * time.Minute)
	r.wantTrain(t1, state.TrainJudging)
	if !r.alerted("J1") {
		t.Fatal("J1 was not opened")
	}
}

// The time-box: what was proved stands, and the lines still in doubt go
// round again in split groups, with the judge told.
func TestProbeTimeBox(t *testing.T) {
	r := probeRig(t)
	r.open("a", "b", "c", "d")
	r.together("a", "b", "c", "d")
	r.exec(daemon.Request{Cmd: "pause", Reason: "keep the freed lines waiting"})
	t1 := r.failUnblamed("a")
	for range 3 {
		for _, job := range []*daemon.ProbeJob{r.claimProbe("checker-1"), r.claimProbe("checker-2")} {
			if job != nil && r.train(t1).State == state.TrainProbing {
				r.answer(job, "checker-1", "c")
			}
		}
	}
	r.wantTrain(t1, state.TrainFailed)
	r.wantLine("c", state.LineSuspect)
	r.tick(46 * time.Minute)
	s := r.state()
	c, d := s.Lines["c"], s.Lines["d"]
	if c.State != state.LineWaiting || d.State != state.LineWaiting || c.Group == 0 || c.Group == d.Group || c.ChargedAt != nil {
		t.Fatalf("after the time-box: c %s group %d, d %s group %d", c.State, c.Group, d.State, d.Group)
	}
	if !r.alerted("is not settled") {
		t.Fatal("the judge was not told")
	}
}

// Probing off: an unblamed failure goes to J1, as before.
func TestProbeOff(t *testing.T) {
	r := probeRig(t, func(c *daemon.Config) { c.Probe = false })
	r.open("a", "b")
	r.together("a", "b")
	t1 := r.failUnblamed("a")
	r.wantTrain(t1, state.TrainJudging)
}

// [probe] mode = "off" is the rollback (coordinator #1981): a daemon
// restarted with the probe off on a log that holds a live probe gives it up
// at once. A probing train goes to J1, a suspect line waits again
// uncharged, no probe run is handed out, and line checks go on.
func TestProbeOffAfterARestartEndsTheLiveProbe(t *testing.T) {
	off := func(r *rig) {
		r.t.Helper()
		r.config = func(c *daemon.Config) { c.Probe = false }
		r.restart()
		r.tick(time.Second)
		s := r.state()
		if live := s.ProbesLive(); len(live) != 0 {
			t.Errorf("probes still live with the probe off: %v", live)
		}
		for id, tr := range s.Trains {
			if tr.State == state.TrainProbing {
				t.Errorf("train %s is still probing", id)
			}
		}
		for id, l := range s.Lines {
			if l.State == state.LineSuspect {
				t.Errorf("line %s is still suspect", id)
			}
		}
		r.open("e")
		r.exec(daemon.Request{Cmd: "pause", Reason: "hold e for its check"})
		r.queue("e")
		if got := r.exec(daemon.Request{Cmd: "claim", Probe: true, Actor: "checker-9"}); got != "e T0 e-1" {
			t.Errorf("a probe-capable checker's claim with the probe off: %q, want e's line check", got)
		}
	}
	t.Run("in round 1", func(t *testing.T) {
		r := probeRig(t)
		r.open("a", "b")
		r.together("a", "b")
		t1 := r.failUnblamed("a")
		if r.claimProbe("checker-1") == nil {
			t.Fatal("no probe run in round 1")
		}
		off(r)
		r.wantTrain(t1, state.TrainJudging)
		if !r.alerted("J1") {
			t.Error("J1 was not opened")
		}
	})
	t.Run("with lines suspect", func(t *testing.T) {
		r := probeRig(t)
		r.open("a", "b", "c", "d")
		r.together("a", "b", "c", "d")
		t1 := r.failUnblamed("a")
		j1, j2 := r.claimProbe("checker-1"), r.claimProbe("checker-2")
		r.answer(j1, "checker-1", "c")
		r.answer(j2, "checker-2", "c")
		r.answer(r.claimProbe("checker-1"), "checker-1", "c")
		r.wantTrain(t1, state.TrainFailed)
		r.wantLine("c", state.LineSuspect)
		if r.claimProbe("checker-1") == nil {
			t.Fatal("no run of round 2")
		}
		off(r)
		s := r.state()
		for _, id := range []state.LineID{"c", "d"} {
			if l := s.Lines[id]; l.ChargedAt != nil || l.Group != 0 {
				t.Errorf("line %s: %s, charged %v, group %d", id, l.State, l.ChargedAt, l.Group)
			}
		}
		if n := r.w.NoticesTo("owner", "the probe was turned off"); len(n) != 2 {
			t.Errorf("%d owners told the probe was turned off, want 2", len(n))
		}
	})
}
