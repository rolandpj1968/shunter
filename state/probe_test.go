package state

import (
	"fmt"
	"math/rand"
	"slices"
	"strings"
	"testing"
	"time"
)

// Probe before blame (docs/blame-probe.md). The fake world answers a probe
// run from a family of failing sets: a tree fails when it holds every line
// of one of them.

var probeT0 = time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)

var units = []string{"gotest surfaces/api ^(TestX)$"}

// unblamed is a failure blame names nobody for, with a unit to run again.
func unblamed(train string) CIFailed {
	return CIFailed{Train: TrainID(train), Evidence: "failed: gotest (4) TestX", Units: units}
}

func claimRun(train string, tree ...string) Event {
	return lazy(func(s State) Event {
		return ProbeClaimed{Train: TrainID(train), Tree: ids(tree...), Wide: s.Probes[TrainID(train)].Wide, By: "w1", Until: probeT0.Add(8 * time.Minute)}
	})
}

// answer answers the run of the tree that is in flight.
func answer(train, ans string, tree ...string) Event {
	return lazy(func(s State) Event {
		p := s.Probes[TrainID(train)]
		for _, r := range p.Runs {
			if r.Answer == "" && slices.Equal(r.Tree, ids(tree...)) {
				return ProbeRan{Train: p.Train, Run: r.ID, By: "w1", Answer: ans, Log: fmt.Sprintf("logs/%s-%d.log", train, r.ID), Seconds: 300}
			}
		}
		return ProbeRan{Train: p.Train, Run: 0, Answer: ans}
	})
}

func ran(train, ans string, tree ...string) []Event {
	return []Event{claimRun(train, tree...), answer(train, ans, tree...)}
}

// roundOne takes a train of a, b, c, d to the end of round 1 with the
// culprit in the second half: a and b wait again, c and d are suspect.
func roundOne() []Event {
	return cat(ready("a", "b", "c", "d"), testing_("t1", "a", "b", "c", "d"), unblamed("t1"),
		ran("t1", ProbePass), ran("t1", ProbePass, "a", "b"), ran("t1", ProbeFail, "c", "d"))
}

func stackOf(base, top string) []Event {
	return cat(ready(base), stacked(top, base), GateAccept{Line: LineID(top)})
}

var probeTransitions = []tcase{
	{name: "probe: an unblamed failure with a unit goes to probing", setup: cat(ready("a", "b"), testing_("t1", "a", "b")), ev: unblamed("t1"),
		trains: trainWant{"t1": TrainProbing}, lines: lineWant{"a": LineRiding, "b": LineRiding}, fx: []EffectKind{EffCancelRun}},
	{name: "probe: round 1 ends the train, frees the clean half and holds the other", setup: cat(ready("a", "b", "c", "d"), testing_("t1", "a", "b", "c", "d"), unblamed("t1"),
		ran("t1", ProbePass), ran("t1", ProbePass, "a", "b"), claimRun("t1", "c", "d")), ev: answer("t1", ProbeFail, "c", "d"),
		trains: trainWant{"t1": TrainFailed}, lines: lineWant{"a": LineWaiting, "b": LineWaiting, "c": LineSuspect, "d": LineSuspect}, fx: []EffectKind{EffClosePR, EffNotify},
		check: func(t *testing.T, s State) {
			if s.Lines["a"].Count != 1 || s.Lines["c"].Count != 0 || s.DecidedRed() != "" || len(s.Chain) != 0 {
				t.Errorf("counts %d %d, decided red %q, chain %v", s.Lines["a"].Count, s.Lines["c"].Count, s.DecidedRed(), s.Chain)
			}
		}},
	{name: "probe: a passing run frees a suspect, and the line alone on trunk is charged", setup: cat(roundOne(), ran("t1", ProbeFail, "c"), claimRun("t1", "d")), ev: answer("t1", ProbePass, "d"),
		lines: lineWant{"c": LineReturned, "d": LineWaiting}, check: func(t *testing.T, s State) {
			c := s.Lines["c"]
			if c.Cause != CauseCharged || c.ChargedBy.Checker != CheckerProbe || !strings.Contains(c.Reason, "fails on trunk trunk0 + c (run 4, log logs/t1-4.log); passes on trunk trunk0 (run 1") {
				t.Errorf("charge: %s by %v: %s", c.Cause, c.ChargedBy, c.Reason)
			}
			if s.Probes["t1"].Done != "settled" || s.Lines["d"].Count != 1 {
				t.Errorf("probe %q, d's count %d", s.Probes["t1"].Done, s.Lines["d"].Count)
			}
		}},
	{name: "probe: a freed suspect goes under the park that covers the queue", setup: cat(roundOne(), ran("t1", ProbeFail, "c"), claimRun("t1", "d"), allPark), ev: answer("t1", ProbePass, "d"),
		lines: lineWant{"c": LineReturned, "d": LineParked}},
	{name: "probe: a suspect stacked on the line charged goes back with it, uncharged", setup: cat(ready("a"), stackOf("b", "c"), testing_("t1", "a", "b", "c"), unblamed("t1"),
		ran("t1", ProbePass), ran("t1", ProbePass, "a"), ran("t1", ProbeFail, "b", "c"), claimRun("t1", "b")), ev: answer("t1", ProbeFail, "b"),
		lines: lineWant{"a": LineWaiting, "b": LineReturned, "c": LineReturned}, check: func(t *testing.T, s State) {
			if s.Lines["b"].Cause != CauseCharged || s.Lines["c"].Cause != CauseBaseLost || s.Lines["c"].Returns != 0 {
				t.Errorf("b %s, c %s with %d returns", s.Lines["b"].Cause, s.Lines["c"].Cause, s.Lines["c"].Returns)
			}
		}},
	{name: "probe: round 1 of a stack charges its base and returns its top", setup: cat(stackOf("b", "c"), testing_("t1", "b", "c"), unblamed("t1"),
		claimRun("t1"), ran("t1", ProbeFail, "b", "c"), ran("t1", ProbeFail, "b")), ev: answer("t1", ProbePass),
		trains: trainWant{"t1": TrainFailed}, lines: lineWant{"b": LineReturned, "c": LineReturned}, check: func(t *testing.T, s State) {
			if s.Lines["b"].Cause != CauseCharged || s.Lines["c"].Cause != CauseBaseLost {
				t.Errorf("b %s, c %s", s.Lines["b"].Cause, s.Lines["c"].Cause)
			}
		}},
	{name: "probe: the time-box sends the lines in doubt round in split groups", setup: roundOne(), ev: ProbeGiveUp{Train: "t1", Why: "the time-box ended"},
		lines: lineWant{"c": LineWaiting, "d": LineWaiting}, fx: []EffectKind{EffAskJudge}, check: func(t *testing.T, s State) {
			c, d := s.Lines["c"], s.Lines["d"]
			if c.Group == 0 || d.Group == 0 || c.Group == d.Group || c.Unclear != 1 || c.ChargedAt != nil || s.Probes["t1"].Done == "" {
				t.Errorf("groups %d %d, unclear %d, charged %v, probe %q", c.Group, d.Group, c.Unclear, c.ChargedAt, s.Probes["t1"].Done)
			}
		}},
	{name: "probe: the time-box under a park", setup: cat(roundOne(), allPark), ev: ProbeGiveUp{Train: "t1", Why: "the time-box ended"},
		lines: lineWant{"c": LineParked, "d": LineParked}},
	{name: "probe: a push takes a suspect out of the probe, uncharged", setup: roundOne(), ev: HeadMoved{Line: "c", Change: "c", Head: "c2"},
		lines: lineWant{"c": LineWaiting, "d": LineSuspect}, check: func(t *testing.T, s State) {
			if s.Lines["c"].Changes[0].Head != "c2" || s.Lines["c"].Probe != "" || s.Probes["t1"].Done != "" {
				t.Errorf("c at %s, probe %q, done %q", s.Lines["c"].Changes[0].Head, s.Lines["c"].Probe, s.Probes["t1"].Done)
			}
		}},
	{name: "probe: a push to a suspect under a park", setup: cat(roundOne(), allPark), ev: HeadMoved{Line: "c", Change: "c", Head: "c2"}, lines: lineWant{"c": LineParked}},
	{name: "probe: a suspect is withdrawn", setup: roundOne(), ev: Withdraw{Line: "c"}, lines: lineWant{"c": LineDropped, "d": LineSuspect}},
	{name: "probe: a suspect's change is closed", setup: roundOne(), ev: Closed{Line: "c", Change: "c"}, lines: lineWant{"c": LineDropped}},
	{name: "probe: a suspect is requeued by hand", setup: roundOne(), ev: RequeueByHand{Line: "c", Reason: "the judge read the log"}, lines: lineWant{"c": LineWaiting, "d": LineSuspect}},
	{name: "probe: a suspect requeued by hand under a park", setup: cat(roundOne(), allPark), ev: RequeueByHand{Line: "c", Reason: "r"}, lines: lineWant{"c": LineParked}},
	{name: "probe: a push to a rider voids the probing train", setup: cat(ready("a", "b"), testing_("t1", "a", "b"), unblamed("t1")), ev: HeadMoved{Line: "a", Change: "a", Head: "a2"},
		trains: trainWant{"t1": TrainVoid}, lines: lineWant{"a": LineWaiting, "b": LineWaiting}, check: func(t *testing.T, s State) {
			if s.Probes["t1"].Done == "" {
				t.Error("the probe of a void train is still in flight")
			}
		}},
	{name: "probe: a probing train is aborted", setup: cat(ready("a", "b"), testing_("t1", "a", "b"), unblamed("t1")), ev: Abort{Train: "t1", Reason: "r"},
		trains: trainWant{"t1": TrainAborted}, lines: lineWant{"a": LineWaiting}},
	{name: "probe: round 1 with no answer in time goes to J1", setup: cat(ready("a", "b"), testing_("t1", "a", "b"), unblamed("t1")), ev: ProbeGiveUp{Train: "t1", Why: "round 1 had no answer in time"},
		trains: trainWant{"t1": TrainJudging}, lines: lineWant{"a": LineRiding}, fx: []EffectKind{EffAskJudge}},
	{name: "probe: round 1 with no answer leaves a weak charge standing", setup: cat(ready("a", "b"), testing_("t1", "a", "b"),
		CIFailed{Train: "t1", Blamed: ids("a"), Evidence: "TestX; blame: line a: touches api's code, not its failing test's file", Units: units, Weak: true}),
		ev: ProbeGiveUp{Train: "t1", Why: "round 1 had no answer in time"}, trains: trainWant{"t1": TrainFailed}, lines: lineWant{"a": LineReturned, "b": LineWaiting},
		check: func(t *testing.T, s State) {
			if s.Lines["a"].ChargedBy.Checker != CheckerBlame {
				t.Errorf("charged by %v", s.Lines["a"].ChargedBy)
			}
		}},
}

func init() { transitions = append(transitions, probeTransitions...) }

// world is the truth the fake prober answers from.
type world struct {
	sets  [][]string // a tree fails when it holds every line of one set
	trunk bool       // trunk alone fails
	// wideOnly says the failure shows only with the units widened.
	wideOnly bool
	// flake says the failure never shows again.
	flake bool
	// silent trees give no verdict; unbuildable ones can't be built.
	silent, unbuildable func(tree []LineID) bool
}

func (w world) answer(tree []LineID, wide bool) string {
	switch {
	case w.silent != nil && w.silent(tree):
		return ProbeNone
	case w.unbuildable != nil && w.unbuildable(tree):
		return ProbeUnbuildable
	case w.trunk:
		return ProbeFail
	case w.flake || (w.wideOnly && !wide):
		return ProbePass
	}
	for _, set := range w.sets {
		all := true
		for _, id := range set {
			all = all && slices.Contains(tree, LineID(id))
		}
		if all {
			return ProbeFail
		}
	}
	return ProbePass
}

// probeAll runs the probe to its end in the world: each round claims every
// run the probe needs, then answers them. It returns the rounds and runs.
func (h *harness) probeAll(train string, w world) (rounds, runs int) {
	h.t.Helper()
	id := TrainID(train)
	for ; rounds < 100; rounds++ {
		needs := h.s.ProbeNeeds(id)
		if len(needs) == 0 {
			break
		}
		for _, n := range needs {
			h.must(ProbeClaimed{Train: id, Tree: n.Tree, Wide: n.Wide, By: "w1", Until: probeT0})
		}
		for _, r := range h.s.Probes[id].Runs {
			if r.Answer != "" || h.s.Probes[id].Done != "" {
				continue
			}
			runs++
			h.must(ProbeRan{Train: id, Run: r.ID, By: "w1", Answer: w.answer(r.Tree, r.Wide), Log: fmt.Sprintf("logs/%s-%d.log", train, r.ID)})
		}
	}
	h.checkCharges(train)
	return rounds, runs
}

// checkCharges is the probe's safety: every line charged by the probe has
// two answered runs that differ by that line alone, one failing with it and
// one passing without it; and no line stays suspect once the probe ends.
func (h *harness) checkCharges(train string) {
	h.t.Helper()
	p := h.s.Probes[TrainID(train)]
	for _, pl := range p.Lines {
		l := h.s.Lines[pl.ID]
		if p.Done != "" && l.State == LineSuspect {
			h.t.Errorf("line %s is suspect after the probe ended (%s)", pl.ID, p.Done)
		}
		if l.State != LineReturned || l.Cause != CauseCharged || l.ChargedBy.Checker != CheckerProbe {
			continue
		}
		ok := false
		for _, f := range p.Runs {
			i := slices.Index(f.Tree, pl.ID)
			if f.Answer != ProbeFail || i < 0 {
				continue
			}
			without := slices.Delete(slices.Clone(f.Tree), i, i+1)
			ok = ok || slices.ContainsFunc(p.Runs, func(g ProbeRun) bool {
				return g.Answer == ProbePass && g.Wide == f.Wide && slices.Equal(g.Tree, without)
			})
		}
		if !ok {
			h.t.Errorf("line %s is charged with no pair of runs that differ by it alone:\n%s", pl.ID, p.Table())
		}
	}
}

func probing(t *testing.T, lines ...string) *harness {
	h := newHarness(t)
	h.must(cat(ready(lines...), testing_("t1", lines...), unblamed("t1"))...)
	return h
}

func (h *harness) states(want map[string]LineState) {
	h.t.Helper()
	for id, st := range want {
		if got := h.s.Lines[LineID(id)].State; got != st {
			h.t.Errorf("line %s is %s, want %s\n%s", id, got, st, h.s.Probes["t1"].Table())
		}
	}
}

func eight() []string { return []string{"a", "b", "c", "d", "e", "f", "g", "h"} }

func TestProbeOneCulprit(t *testing.T) {
	h := probing(t, eight()...)
	rounds, runs := h.probeAll("t1", world{sets: [][]string{{"f"}}})
	want := map[string]LineState{"f": LineReturned}
	for _, id := range eight() {
		if id != "f" {
			want[id] = LineWaiting
		}
	}
	h.states(want)
	// docs/blame-probe.md §4.3: 8 lines are 3 rounds and 7 runs.
	if rounds != 3 || runs != 7 || h.s.Probes["t1"].Done != "settled" {
		t.Errorf("%d rounds, %d runs, %q; want 3, 7, settled", rounds, runs, h.s.Probes["t1"].Done)
	}
	if f := h.s.Lines["f"]; f.Returns != 1 || f.ChargedBy.Checker != CheckerProbe {
		t.Errorf("f: %d returns, by %v", f.Returns, f.ChargedBy)
	}
}

func TestProbeTwoCulprits(t *testing.T) {
	h := probing(t, eight()...)
	rounds, runs := h.probeAll("t1", world{sets: [][]string{{"b"}, {"g"}}})
	h.states(map[string]LineState{"a": LineWaiting, "b": LineReturned, "c": LineWaiting, "d": LineWaiting, "e": LineWaiting, "f": LineWaiting, "g": LineReturned, "h": LineWaiting})
	if rounds != 3 || runs != 11 {
		t.Errorf("%d rounds, %d runs; want 3 and 11", rounds, runs)
	}
}

// An interaction across the halves: neither half fails, the whole tree
// fails again, and the prefix chop names the line that completes it.
func TestProbeAnInteractionFallsBackToThePrefixChop(t *testing.T) {
	h := probing(t, eight()...)
	h.probeAll("t1", world{sets: [][]string{{"b", "g"}}})
	want := map[string]LineState{"g": LineReturned}
	for _, id := range eight() {
		if id != "g" {
			want[id] = LineWaiting
		}
	}
	h.states(want)
	g := h.s.Lines["g"]
	if !strings.Contains(g.Reason, "it completes the failure with a b c d e f beneath it") {
		t.Errorf("the charge does not name the lines it needed: %s", g.Reason)
	}
	// The one confirm check of the rest without the culprit.
	if !slices.ContainsFunc(h.s.Probes["t1"].Runs, func(r ProbeRun) bool {
		return r.Answer == ProbePass && slices.Equal(r.Tree, ids("a", "b", "c", "d", "e", "f", "h"))
	}) {
		t.Errorf("no confirm run without the culprit:\n%s", h.s.Probes["t1"].Table())
	}
}

func TestProbeAFlakeChargesNobody(t *testing.T) {
	h := probing(t, "a", "b", "c")
	_, runs := h.probeAll("t1", world{flake: true})
	h.states(map[string]LineState{"a": LineWaiting, "b": LineWaiting, "c": LineWaiting})
	p := h.s.Probes["t1"]
	if p.Done != "not reproduced" || !p.Wide || runs != 5 {
		t.Errorf("probe %q, widened %v, %d runs; want not reproduced, widened once, 5 runs", p.Done, p.Wide, runs)
	}
	for _, id := range ids("a", "b", "c") {
		if l := h.s.Lines[id]; l.ChargedAt != nil || l.Count != 0 || l.NoVerdicts != 1 || l.Unclear != 0 {
			t.Errorf("line %s: charged %v, count %d, no-verdicts %d, unclear %d", id, l.ChargedAt, l.Count, l.NoVerdicts, l.Unclear)
		}
	}
}

// A failure that shows only inside its job: the widened unit fails on the
// whole tree, and the search goes on with it.
func TestProbeWidensOnceAndGoesOn(t *testing.T) {
	h := probing(t, "a", "b", "c")
	h.probeAll("t1", world{sets: [][]string{{"c"}}, wideOnly: true})
	h.states(map[string]LineState{"a": LineWaiting, "b": LineWaiting, "c": LineReturned})
}

func TestProbeATrunkFaultChargesNobody(t *testing.T) {
	h := probing(t, "a", "b", "c")
	h.must(claimRun("t1"))
	fx, err := h.step(answer("t1", ProbeFail))
	if err != nil {
		t.Fatal(err)
	}
	h.states(map[string]LineState{"a": LineWaiting, "b": LineWaiting, "c": LineWaiting})
	asked := slices.ContainsFunc(fx, func(e Effect) bool { return e.Kind == EffAskJudge && e.Point == "J2" })
	if h.s.Trains["t1"].State != TrainFailed || !asked || h.s.Probes["t1"].Done != "trunk fault" {
		t.Errorf("train %s, J2 asked %v, probe %q", h.s.Trains["t1"].State, asked, h.s.Probes["t1"].Done)
	}
	for _, id := range ids("a", "b", "c") {
		if l := h.s.Lines[id]; l.ChargedAt != nil || l.Count != 0 {
			t.Errorf("line %s: charged %v, count %d", id, l.ChargedAt, l.Count)
		}
	}
}

// A prober that cannot run the units on trunk (no database, a package the
// tree lacks) fails trunk alone at every probe. Each trunk fault spends a
// no-verdict of every line, and the budget pauses the queue at J3, so the
// same lines do not go round uncharged for ever.
func TestProbeATrunkThatAlwaysFailsPausesTheQueue(t *testing.T) {
	h := newHarness(t)
	h.must(ready("a", "b", "c")...)
	budget := h.s.Config.NoVerdictBudget
	for n := 1; ; n++ {
		train := fmt.Sprintf("t%d", n)
		if n > budget {
			t.Fatalf("%d trunk faults and the queue is not paused", n-1)
		}
		h.must(cat(testing_(train, "a", "b", "c"), unblamed(train))...)
		h.probeAll(train, world{trunk: true})
		if p := h.s.Probes[TrainID(train)]; p.Done != "trunk fault" {
			t.Fatalf("probe of %s: %q, want a trunk fault", train, p.Done)
		}
		h.states(map[string]LineState{"a": LineWaiting, "b": LineWaiting, "c": LineWaiting})
		if h.s.Paused {
			if n != budget || !strings.Contains(h.s.PauseWhy, "trunk alone keeps failing") {
				t.Errorf("paused after %d trunk faults (budget %d): %s", n, budget, h.s.PauseWhy)
			}
			break
		}
	}
	for _, id := range ids("a", "b", "c") {
		if l := h.s.Lines[id]; l.ChargedAt != nil || l.Count != 0 || l.NoVerdicts != budget {
			t.Errorf("line %s: charged %v, count %d, no-verdicts %d", id, l.ChargedAt, l.Count, l.NoVerdicts)
		}
	}
}

// The time-box: what is proved is charged, what passed is freed, and the
// rest goes round in split groups.
func TestProbeTimeBoxChargesTheProvedAndSplitsTheRest(t *testing.T) {
	h := probing(t, eight()...)
	// Round 1: both halves fail. Round 2 answers only the first half's
	// halves, and the time-box ends there.
	h.must(cat(ran("t1", ProbePass), ran("t1", ProbeFail, "a", "b", "c", "d"), ran("t1", ProbeFail, "e", "f", "g", "h"),
		ran("t1", ProbePass, "a", "b"), ran("t1", ProbeFail, "c", "d"), ran("t1", ProbeFail, "c"), ran("t1", ProbePass, "d"))...)
	h.states(map[string]LineState{"a": LineWaiting, "b": LineWaiting, "c": LineReturned, "d": LineWaiting, "e": LineSuspect, "h": LineSuspect})
	h.must(ProbeGiveUp{Train: "t1", Why: "the time-box of 45m ended"})
	h.states(map[string]LineState{"c": LineReturned, "e": LineWaiting, "f": LineWaiting, "g": LineWaiting, "h": LineWaiting})
	e, g := h.s.Lines["e"], h.s.Lines["g"]
	if e.Group == 0 || e.Group != h.s.Lines["f"].Group || g.Group != e.Group+1 || g.Group != h.s.Lines["h"].Group || e.ChargedAt != nil {
		t.Errorf("groups e %d f %d g %d h %d", e.Group, h.s.Lines["f"].Group, g.Group, h.s.Lines["h"].Group)
	}
	h.checkCharges("t1")
	if _, err := h.step(claimRun("t1", "e", "f")); err == nil {
		t.Error("a run was claimed of a probe that has ended")
	}
}

// A run that times out is no verdict: tried once more, never read as a
// pass or a failure. Twice in round 1 sends the train to J1.
func TestProbeNoVerdictIsNeverAPassOrAFailure(t *testing.T) {
	h := probing(t, "a", "b")
	h.must(cat(ran("t1", ProbePass), ran("t1", ProbePass, "a"), ran("t1", ProbeNone, "b"))...)
	if h.s.Trains["t1"].State != TrainProbing || !slices.ContainsFunc(h.s.ProbeNeeds("t1"), func(n ProbeNeed) bool { return slices.Equal(n.Tree, ids("b")) }) {
		t.Fatalf("after one run with no verdict: train %s, needs %v", h.s.Trains["t1"].State, h.s.ProbeNeeds("t1"))
	}
	h.must(ran("t1", ProbeNone, "b")...)
	if h.s.Trains["t1"].State != TrainJudging || h.s.Lines["b"].State != LineRiding || h.s.Lines["a"].ChargedAt != nil {
		t.Fatalf("after two: train %s, b %s", h.s.Trains["t1"].State, h.s.Lines["b"].State)
	}
}

func TestProbeAHalfThatCannotBeBuiltGoesToThePrefixChop(t *testing.T) {
	h := probing(t, "a", "b", "c", "d")
	h.probeAll("t1", world{sets: [][]string{{"d"}}, unbuildable: func(tree []LineID) bool { return slices.Equal(tree, ids("c", "d")) }})
	h.states(map[string]LineState{"a": LineWaiting, "b": LineWaiting, "c": LineWaiting, "d": LineReturned})
}

// One-line trains: trunk and the line, in one round.
func TestProbeOneLineTrains(t *testing.T) {
	cases := []struct {
		name string
		w    world
		want LineState
		done string
		runs int
	}{
		{"the line's own fault", world{sets: [][]string{{"a"}}}, LineReturned, "settled", 2},
		{"a trunk fault", world{trunk: true}, LineWaiting, "trunk fault", 1},
		{"a flake", world{flake: true}, LineWaiting, "not reproduced", 3},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h := probing(t, "a")
			rounds, runs := h.probeAll("t1", c.w)
			h.states(map[string]LineState{"a": c.want})
			if p := h.s.Probes["t1"]; p.Done != c.done || runs != c.runs || h.s.Trains["t1"].State != TrainFailed {
				t.Errorf("probe %q in %d rounds and %d runs, train %s; want %q, %d runs", p.Done, rounds, runs, h.s.Trains["t1"].State, c.done, c.runs)
			}
			if c.want == LineReturned && rounds != 1 {
				t.Errorf("a one-line train's own fault took %d rounds, want 1", rounds)
			}
		})
	}
}

// Blame by overlap alone is probed before anyone is charged, and the probe
// charges the line that fails alone, not the one blame named (t49248).
func TestProbeOverlapBlameIsProbedNotCharged(t *testing.T) {
	h := newHarness(t)
	h.must(cat(ready("a", "b", "c"), testing_("t1", "a", "b", "c"),
		CIFailed{Train: "t1", Blamed: ids("a"), Evidence: "TestX; blame: line a: touches surfaces/api's code, not its failing test's file", Units: units, Weak: true})...)
	if h.s.Trains["t1"].State != TrainProbing || h.s.Lines["a"].State != LineRiding {
		t.Fatalf("train %s, a %s", h.s.Trains["t1"].State, h.s.Lines["a"].State)
	}
	h.probeAll("t1", world{sets: [][]string{{"c"}}})
	h.states(map[string]LineState{"a": LineWaiting, "b": LineWaiting, "c": LineReturned})
}

// A charge by a rule that stands alone is not probed, and neither is a
// failure with no unit to run.
func TestProbeOnlyTheUncertain(t *testing.T) {
	h := newHarness(t)
	h.must(cat(ready("a", "b", "c", "d"), testing_("t1", "a", "b"), CIFailed{Train: "t1", Blamed: ids("a"), Evidence: "a.go:3", Units: units})...)
	if h.s.Trains["t1"].State != TrainFailed || h.s.Lines["a"].State != LineReturned || len(h.s.Probes) != 0 {
		t.Fatalf("a strong charge: train %s, a %s, %d probes", h.s.Trains["t1"].State, h.s.Lines["a"].State, len(h.s.Probes))
	}
	h.must(cat(testing_("t2", "c", "d"), CIFailed{Train: "t2", Evidence: "[build failed]"})...)
	if h.s.Trains["t2"].State != TrainJudging {
		t.Fatalf("no unit: train %s, want judging", h.s.Trains["t2"].State)
	}
}

// Nothing is assembled behind a probing train, and nothing rides on a
// suspect line; the chain is free once round 1 has ended the train.
func TestProbeTheChainIsFreeAfterRoundOne(t *testing.T) {
	h := newHarness(t)
	h.must(cat(ready("a", "b", "c", "d", "x"), stacked("y", "c"), GateAccept{Line: "y"}, testing_("t1", "a", "b", "c", "d"), unblamed("t1"))...)
	if h.s.DecidedRed() != "t1" {
		t.Fatalf("a probing train is not decided red")
	}
	h.must(cat(ran("t1", ProbePass), ran("t1", ProbePass, "a", "b"), ran("t1", ProbeFail, "c", "d"))...)
	if _, err := h.step(assemble("t2", "c")); err == nil {
		t.Fatal("a suspect line was assembled into a train")
	}
	if _, err := h.step(assemble("t2", "a", "y")); err == nil {
		t.Fatal("a line stacked on a suspect was assembled into a train")
	}
	if _, err := h.step(Hold{Line: "c", Reason: "r"}); err == nil {
		t.Fatal("a suspect line was held")
	}
	h.must(assemble("t2", "a", "b", "x"))
	h.must(cat(ran("t1", ProbeFail, "c"), ran("t1", ProbePass, "d"))...)
	h.states(map[string]LineState{"a": LineRiding, "c": LineReturned, "d": LineWaiting, "y": LineReturned})
}

// A restart in the middle of a probe loses the runs in flight, not the
// probe: its state is the store's. The claims of the lost runs run out and
// are no verdict, the runs are asked again, and the probe ends as it would
// have: nothing is charged twice, and nothing stays suspect.
func TestProbeSurvivesARestartMidProbe(t *testing.T) {
	h := probing(t, "a", "b", "c", "d")
	h.must(cat(ran("t1", ProbePass), ran("t1", ProbePass, "a", "b"), ran("t1", ProbeFail, "c", "d"), claimRun("t1", "c"), claimRun("t1", "d"))...)
	// The restart: the state round-trips as the store keeps it (a clone),
	// and the workers' runs are lost.
	h.s = h.s.clone()
	if n := h.s.ProbeNeeds("t1"); len(n) != 0 || h.s.ProbeFlight() != 2 {
		t.Fatalf("with two runs claimed: needs %v, in flight %d", n, h.s.ProbeFlight())
	}
	h.must(answer("t1", ProbeNone, "c"), answer("t1", ProbeNone, "d"))
	h.states(map[string]LineState{"c": LineSuspect, "d": LineSuspect})
	h.probeAll("t1", world{sets: [][]string{{"c"}}})
	h.states(map[string]LineState{"c": LineReturned, "d": LineWaiting})
	if c := h.s.Lines["c"]; c.Returns != 1 {
		t.Errorf("c was charged %d times", c.Returns)
	}
	// A late answer of a run already given up is refused.
	if _, err := h.step(ProbeRan{Train: "t1", Run: 4, Answer: ProbeFail}); err == nil {
		t.Error("a late answer was taken")
	}
}

// Whatever the family of failing sets, the probe ends, charges only on a
// pair of runs that differ by the line alone, charges every lone culprit
// and no line that is in no failing set, and leaves nothing suspect.
func TestProbeRandomWorlds(t *testing.T) {
	rng := rand.New(rand.NewSource(100))
	for i := range 400 {
		n := 1 + rng.Intn(9)
		var lines []string
		for k := range n {
			lines = append(lines, string(rune('a'+k)))
		}
		var w world
		in := map[string]bool{}
		lone := map[string]bool{}
		for range 1 + rng.Intn(3) {
			size := 1 + rng.Intn(min(n, 3))
			set := map[string]bool{}
			for len(set) < size {
				set[lines[rng.Intn(n)]] = true
			}
			var s []string
			for id := range set {
				s = append(s, id)
				in[id] = true
			}
			if size == 1 {
				lone[s[0]] = true
			}
			w.sets = append(w.sets, s)
		}
		t.Run(fmt.Sprintf("%d-%v", i, w.sets), func(t *testing.T) {
			h := probing(t, lines...)
			rounds, _ := h.probeAll("t1", w)
			p := h.s.Probes["t1"]
			bound := n * (bitsOf(n) + 1)
			if p.Done == "" || rounds > bound+2 {
				t.Fatalf("the probe did not end within %d rounds (%d): %q\n%s", bound+2, rounds, p.Done, p.Table())
			}
			for _, id := range lines {
				l := h.s.Lines[LineID(id)]
				charged := l.State == LineReturned && l.Cause == CauseCharged
				if charged && !in[id] {
					t.Errorf("line %s is in no failing set and was charged\n%s", id, p.Table())
				}
				if lone[id] && !charged {
					t.Errorf("line %s fails alone and was not charged (%s)\n%s", id, l.State, p.Table())
				}
			}
		})
	}
}

func bitsOf(n int) int {
	b := 0
	for v := 1; v < n; v *= 2 {
		b++
	}
	return b
}
