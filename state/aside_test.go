package state

import (
	"errors"
	"fmt"
	"math/rand"
	"slices"
	"strings"
	"testing"
)

// TestRandomRedTrains drives trains to failure, the probe, J1, reruns and
// landings at random, with stacked lines, so that trains are often built
// while a red train stands aside. Every step is checked by Check and
// CheckStep (no red train in the chain, nothing built on a train set
// aside, I3, I5, I8); a fair runner then settles the queue, and every
// line must be spent (L1).
//
// It counts what happened, not what was tried: a step counts only if it
// was taken and had the outcome named. Beside the train events it holds,
// releases and withdraws lines, gives no verdict, reruns known flakes,
// changes checkers, and resumes on a foreign trunk. And it bounds each
// line's cycles: a ride that ends with the line uncharged, by the
// machine's own rule, spends one of the line's counters (its cycles, its
// no-verdicts, its doubts), so that the starving rule or J3 ends a line
// that goes round; and its no-verdicts pause the queue (J3) before they
// pass the budget, once for each resume.
func TestRandomRedTrains(t *testing.T) {
	got := map[string]int{}
	for seed := int64(1); seed <= 300; seed++ {
		r := rand.New(rand.NewSource(seed))
		h := &harness{t: t, s: New("trunk0", Config{Depth: 1 + r.Intn(3), NoVerdictBudget: 3, PushRetries: 2}), seen: map[string]bool{}}
		names := []string{"a", "b", "c", "d", "e", "f"}
		for i, n := range names {
			if i > 0 && r.Intn(4) == 0 {
				h.must(stacked(n, names[r.Intn(i)]), GateAccept{Line: LineID(n)})
			} else {
				h.must(ready(n)...)
			}
		}
		trains := 0
		live := func() *Train {
			ids := h.s.Live()
			if len(ids) == 0 {
				return nil
			}
			return h.s.Trains[ids[r.Intn(len(ids))]]
		}
		nv, resumes := map[LineID]int{}, 0
		for i := 0; i < 200; i++ {
			var ev Event
			tr := live()
			anyLine := func() LineID { return LineID(names[r.Intn(len(names))]) }
			switch k := r.Intn(16); {
			case k == 12:
				l := anyLine()
				switch h.s.Lines[l].State {
				case LineHeld:
					ev = Release{Line: l}
				case LineWaiting, LineRiding:
					if r.Intn(4) == 0 {
						ev = Withdraw{Line: l}
					} else {
						ev = Hold{Line: l, Reason: "r"}
					}
				}
			case k == 13:
				cs := []string{CheckerPreflight, CheckerBlame, CheckerLineCheck}
				ev = version(cs[r.Intn(3)], fmt.Sprintf("v%d", i))
			case k == 14:
				switch {
				case !h.s.Paused && r.Intn(4) > 0:
					continue
				case !h.s.Paused:
					ev = Pause{Reason: "r"}
				case r.Intn(3) == 0:
					ev = Resume{Trunk: Head(fmt.Sprintf("foreign%d", i))}
				default:
					ev = Resume{}
				}
			case k == 15:
				if tr == nil {
					continue
				}
				if r.Intn(2) == 0 {
					ev = CINoVerdict{Train: tr.ID, Why: "w"}
				} else {
					ev = CIRerun{Train: tr.ID, Why: "a known flake", Known: true}
				}
			case k < 3:
				var w []LineID
				if ws := h.s.Waiting(); r.Intn(2) == 0 && len(ws) > 0 {
					w = ws[:1+r.Intn(len(ws))] // in the bag's order, which a stack keeps
				} else {
					for _, id := range ws {
						if r.Intn(2) == 0 {
							w = append(w, id)
						}
					}
				}
				if len(w) == 0 {
					continue
				}
				trains++
				ev = Assemble{Train: TrainID(fmt.Sprintf("t%d", trains)), Lines: w}
			case tr == nil:
				continue
			case k < 6:
				switch tr.State {
				case TrainAssembling:
					ev = Built{Train: tr.ID, Head: Head("h-" + string(tr.ID))}
				case TrainBuilt:
					ev = Opened{Train: tr.ID, PR: "n", Head: tr.Head}
				case TrainTesting:
					ev = CIPassed{Train: tr.ID, Head: tr.Head}
				case TrainGreen:
					ev = verify(h.s, string(tr.ID))
				case TrainLanding:
					ev = PushOK{Train: tr.ID}
				case TrainJudging:
					ev = JudgeTimeout{Train: tr.ID, SameTestBefore: r.Intn(4) == 0}
				}
			case k < 8:
				f := CIFailed{Train: tr.ID, Evidence: "e"}
				if tr.State == TrainAssembling {
					ev = PreflightFailed{Train: tr.ID, Evidence: "e"}
					break
				}
				if r.Intn(3) == 0 && len(tr.Lines) > 0 {
					f.Blamed = []LineID{tr.Lines[r.Intn(len(tr.Lines))]}
					f.Weak = r.Intn(2) == 0
				}
				if r.Intn(2) == 0 {
					f.Units = []string{"u"}
				}
				if k := r.Intn(3); k > 0 {
					f.Early, f.FailFast = true, k == 2
				}
				ev = f
			case k < 9:
				acts := []JudgeAction{JudgeRerun, JudgeSplit, JudgeCharge}
				j := Judge{Train: tr.ID, Action: acts[r.Intn(3)], Why: "w"}
				if j.Action == JudgeCharge {
					j.Lines, j.Evidence = tr.Lines[:min(1, len(tr.Lines))], "e"
				}
				ev = j
			case k < 10:
				if p := h.s.Probes[tr.ID]; p != nil && p.Done == "" {
					for _, n := range h.s.ProbeNeeds(tr.ID) {
						h.step(ProbeClaimed{Train: tr.ID, Tree: n.Tree, Wide: n.Wide, By: "w", Until: probeT0})
					}
					for _, run := range h.s.Probes[tr.ID].Runs {
						if run.Answer == "" {
							h.step(ProbeRan{Train: tr.ID, Run: run.ID, By: "w", Answer: []string{ProbePass, ProbeFail, ProbeNone}[r.Intn(3)]})
						}
					}
					continue
				}
				ev = CIRerun{Train: tr.ID, Why: "w"}
			case k < 11:
				if len(tr.Lines) == 0 {
					continue
				}
				l := h.s.Lines[tr.Lines[r.Intn(len(tr.Lines))]]
				ev = HeadMoved{Line: l.ID, Change: l.Changes[0].ID, Head: Head(fmt.Sprintf("m%d", i))}
			default:
				ev = Abort{Train: tr.ID, Reason: "r"}
			}
			if ev == nil {
				continue
			}
			before := h.s.clone()
			fx, err := h.step(ev)
			if err != nil {
				continue
			}
			countOutcome(got, before, h.s, ev, fx)
			if rs, ok := ev.(Resume); ok {
				resumes++
				if rs.Trunk != "" {
					got["resumed on a foreign trunk"]++
				}
			}
			if msg := cyclesSpent(before, h.s, ev, nv); msg != "" {
				t.Fatalf("seed %d, step %d (%s): %s", seed, i, Name(ev), msg)
			}
			for id, n := range nv {
				if n > h.s.Config.NoVerdictBudget+resumes {
					t.Fatalf("seed %d, step %d: line %s rode %d trains with no verdict, past the budget %d and %d resumes: J3 does not bound it", seed, i, id, n, h.s.Config.NoVerdictBudget, resumes)
				}
			}
		}
		settle(t, h, &trains)
		if t.Failed() {
			t.Fatalf("seed %d", seed)
		}
	}
	for _, k := range []string{"built beside a red train", "landed beside a red train", "cleared aside", "a known flake again", "no verdict", "held", "withdrawn", "checker changed", "resumed on a foreign trunk", "ran on red"} {
		if got[k] == 0 {
			t.Errorf("the walk never reached %q: %v", k, got)
		}
	}
	t.Logf("reached: %v", got)
}

// countOutcome counts what a step that was taken did.
func countOutcome(got map[string]int, before, after State, ev Event, fx []Effect) {
	aside := len(before.Aside) > 0
	switch e := ev.(type) {
	case Assemble:
		if aside {
			got["built beside a red train"]++
		}
	case PushOK:
		if aside {
			got["landed beside a red train"]++
		}
	case CIRerun:
		if t := after.Trains[e.Train]; e.Known && t.State == TrainVoid && before.Trains[e.Train].Reruns >= 1 {
			got["a known flake again"]++
		}
	case CINoVerdict:
		got["no verdict"]++
	case Hold:
		got["held"]++
	case Withdraw:
		got["withdrawn"]++
	case CheckerChanged:
		got["checker changed"]++
	case CIFailed:
		if t := after.Trains[e.Train]; t.RunsOnRed != "" && before.Trains[e.Train].RunsOnRed == "" {
			got["ran on red"]++
		}
	}
	for _, id := range before.Aside {
		if t := after.Trains[id]; t.State == TrainVoid && strings.Contains(t.Reason, "set aside while red") {
			got["cleared aside"]++
		}
	}
}

// cyclesSpent checks that each ride the machine ended by its own rule,
// leaving its line uncharged and unspent, spent one of the line's
// counters: its cycles (the starving rule), its no-verdicts (J3), its
// doubts (Unclear) or its group (a split). An act from outside the machine
// (an abort, a hold, a withdrawal, a push, a checker or the judge) needs
// none: it is bounded by whoever acts. It also tallies each line's
// no-verdicts in nv.
func cyclesSpent(before, after State, ev Event, nv map[LineID]int) string {
	for id, l := range after.Lines {
		b := before.Lines[id]
		if b == nil {
			continue
		}
		if l.NoVerdicts > b.NoVerdicts {
			nv[id] += l.NoVerdicts - b.NoVerdicts
		}
	}
	switch ev.(type) {
	case Abort, Hold, Withdraw, HeadMoved, CheckerChanged, Judge, Resume, Pause:
		return ""
	}
	for id, l := range after.Lines {
		b := before.Lines[id]
		if b == nil || b.State != LineRiding || l.State == LineRiding && l.Train == b.Train {
			continue
		}
		if l.State.Spent() || l.State == LineReturned || l.State == LineSuspect || l.State == LineHeld {
			continue
		}
		if l.Count > b.Count || l.NoVerdicts > b.NoVerdicts || l.Unclear > b.Unclear || l.Group != b.Group {
			continue
		}
		return fmt.Sprintf("line %s left train %s (%s: %q) uncharged, and spent nothing: cycles %d, no-verdicts %d", id, b.Train, after.Trains[b.Train].State, after.Trains[b.Train].Reason, l.Count, l.NoVerdicts)
	}
	return ""
}

// A red train no longer idles the queue (Roland, 25 Dec). A train decided
// red is set aside, out of the chain: the next train is built at once on
// trunk, or on the last train ahead that can still land, without the red
// train's lines; the red train never lands, and holds no lane.

// pushOK is the forge's answer to a landing.
func pushOK(train string) Event { return PushOK{Train: TrainID(train)} }

func (h *harness) wantAside(train string) {
	h.t.Helper()
	if !h.s.IsAside(TrainID(train)) || h.s.DecidedRed() != "" {
		h.t.Fatalf("train %s: aside %v, chain %v, decided red in the chain %q", train, h.s.Aside, h.s.Chain, h.s.DecidedRed())
	}
}

// (a) Each way a first train is decided red sets it aside, and the next
// train is assembled on trunk at once, without its lines; a line stacked
// on one of them waits for the verdict.
func TestARedTrainIsSetAsideAndTheNextIsBuiltOnTrunk(t *testing.T) {
	for _, c := range []struct {
		name string
		red  Event
		want TrainState
	}{
		{"probed", unblamed("t1"), TrainProbing},
		{"at J1", CIFailed{Train: "t1", Evidence: "failed: gotest TestX"}, TrainJudging},
		{"running on red", slowEarly("t1", nil, "failed: e2e"), TrainTesting},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newHarness(t)
			h.must(cat(ready("a", "b", "c", "d"), stacked("e", "a"), GateAccept{Line: "e"}, testing_("t1", "a", "b"), testing_("t2", "c"))...)
			h.must(c.red)
			if st := h.s.Trains["t1"].State; st != c.want {
				t.Fatalf("train t1 is %s, want %s", st, c.want)
			}
			h.wantAside("t1")
			if t2 := h.s.Trains["t2"]; t2.State != TrainVoid || h.s.Lines["c"].State != LineWaiting {
				t.Fatalf("the train built on t1 is %s, its line %s", t2.State, h.s.Lines["c"].State)
			}
			for _, l := range []string{"a", "e"} {
				if _, err := h.step(assemble("t3", "d", l)); !errors.Is(err, ErrJoin) && !errors.Is(err, ErrState) {
					t.Fatalf("line %s of, or on, the red train joined a train: %v", l, err)
				}
			}
			h.must(assemble("t3", "c", "d"))
			if t3 := h.s.Trains["t3"]; t3.BaseHead != "trunk0" || !slices_eq(h.s.Chain, "t3") {
				t.Fatalf("train t3 is built on %s; chain %v", t3.BaseHead, h.s.Chain)
			}
		})
	}
}

func slices_eq(got []TrainID, want ...string) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if string(got[i]) != want[i] {
			return false
		}
	}
	return true
}

// (a) Lanes: a train set aside holds none. At depth 1 a probing train
// leaves its one lane to the next train; that train holds it.
func TestATrainSetAsideHoldsNoLane(t *testing.T) {
	h := &harness{t: t, s: New("trunk0", Config{Depth: 1}), seen: map[string]bool{}}
	h.must(cat(ready("a", "b", "c", "d"), testing_("t1", "a", "b"), unblamed("t1"))...)
	h.wantAside("t1")
	h.must(built("t2", "c")...)
	if _, err := h.step(assemble("t3", "d")); !errors.Is(err, ErrChain) {
		t.Fatalf("a second train at depth 1: %v", err)
	}
}

// (a) A train whose failure is kept, behind a train that can still land,
// is set aside; the next train is built on that train ahead.
func TestAKeptFailureIsSetAsideAndTheNextIsBuiltOnTheTrainAhead(t *testing.T) {
	h := &harness{t: t, s: New("trunk0", Config{Depth: 3}), seen: map[string]bool{}}
	h.must(cat(ready("a", "b", "c", "d"), testing_("t1", "a"), testing_("t2", "b"), testing_("t3", "c"))...)
	h.must(CIFailed{Train: "t2", Blamed: ids("b"), Evidence: "b's test fails"})
	h.wantAside("t2")
	if h.s.Trains["t3"].State != TrainVoid {
		t.Fatalf("the train built on the red train is %s", h.s.Trains["t3"].State)
	}
	h.must(assemble("t4", "c", "d"))
	if b := h.s.Trains["t4"].BaseHead; b != "h-t1" {
		t.Fatalf("train t4 is built on %s, want h-t1, the train ahead that can still land", b)
	}
}

// (b) Landing order: nothing a train built beside the red train holds
// needs the red train's lines (I3), and the red train never lands, so the
// new train lands freely, before the red train is settled. A train set
// aside whose failure was kept is judged once the train ahead lands.
func TestATrainBuiltBesideARedTrainLandsFreely(t *testing.T) {
	h := newHarness(t)
	h.must(cat(ready("a", "b", "c"), testing_("t1", "a", "b"), unblamed("t1"))...)
	h.must(cat(landing("t2", "c"), pushOK("t2"))...)
	if h.s.Trunk != "h-t2" || h.s.Lines["c"].State != LineLanded || h.s.Trains["t1"].State != TrainProbing {
		t.Fatalf("trunk %s, c %s, t1 %s", h.s.Trunk, h.s.Lines["c"].State, h.s.Trains["t1"].State)
	}
	// The probe goes on, on the trunk the red train was built on.
	if p := h.s.Probes["t1"]; p.Trunk != "trunk0" {
		t.Fatalf("the probe stands on %s", p.Trunk)
	}
	h.probeAll("t1", world{sets: [][]string{{"b"}}})
	h.states(map[string]LineState{"a": LineWaiting, "b": LineReturned})

	// A kept failure, set aside on the train ahead: that train lands
	// first, and the kept failure is then judged.
	h = newHarness(t)
	h.must(cat(ready("a", "b", "c"), testing_("t1", "a"), testing_("t2", "b"), CIFailed{Train: "t2", Blamed: ids("b"), Evidence: "b.go:3"})...)
	h.must(green("t3", "c")...)
	if _, err := h.step(verifyOf("t3")); !errors.Is(err, ErrChain) {
		t.Fatalf("a train landed before the train it was built on: %v", err)
	}
	h.must(cat(green("t1", "a")[3:], verifyOf("t1"), pushOK("t1"))...)
	if h.s.Trains["t2"].State != TrainFailed || h.s.Lines["b"].State != LineReturned {
		t.Fatalf("the kept failure, judged on trunk: t2 %s, b %s", h.s.Trains["t2"].State, h.s.Lines["b"].State)
	}
	h.must(verifyOf("t3"), pushOK("t3"))

	// The train ahead fails instead: the kept failure is void, uncharged.
	h = newHarness(t)
	h.must(cat(ready("a", "b", "c"), testing_("t1", "a"), testing_("t2", "b"), CIFailed{Train: "t2", Blamed: ids("b"), Evidence: "b.go:3"}, assemble("t3", "c"))...)
	h.must(CIFailed{Train: "t1", Blamed: ids("a"), Evidence: "a.go:1"})
	if h.s.Trains["t2"].State != TrainVoid || h.s.Lines["b"].State != LineWaiting || h.s.Trains["t3"].State != TrainVoid || len(h.s.Aside) != 0 {
		t.Fatalf("t2 %s, b %s, t3 %s, aside %v", h.s.Trains["t2"].State, h.s.Lines["b"].State, h.s.Trains["t3"].State, h.s.Aside)
	}
}

// (f) The red train is cleared (a rerun at J1, a flake's rerun, a pass)
// while a train was built beside it: the red train is void, uncharged, its
// lines ride again in the next train, and the train built beside it is
// untouched. With nothing built beside it, it rejoins the chain and runs.
func TestARedTrainClearedWhileATrainWasBuiltBesideIt(t *testing.T) {
	h := newHarness(t)
	h.must(cat(ready("a", "b", "c"), testing_("t1", "a", "b"), CIFailed{Train: "t1", Evidence: "failed: gotest TestX"}, built("t2", "c"))...)
	h.must(Judge{Train: "t1", Action: JudgeRerun, Why: "maybe a flake"})
	if h.s.Trains["t1"].State != TrainVoid || h.s.Lines["a"].State != LineWaiting || h.s.Lines["a"].ChargedAt != nil || h.s.Trains["t2"].State != TrainBuilt {
		t.Fatalf("t1 %s, a %s, t2 %s", h.s.Trains["t1"].State, h.s.Lines["a"].State, h.s.Trains["t2"].State)
	}
	if !strings.Contains(h.s.Trains["t1"].Reason, "set aside") {
		t.Fatalf("reason %q", h.s.Trains["t1"].Reason)
	}

	// Running on red, then a pass on a rerun of its run's end: void too.
	h = newHarness(t)
	h.must(cat(ready("a", "b", "c"), testing_("t1", "a", "b"), slowEarly("t1", nil, "failed: e2e"), built("t2", "c"))...)
	h.must(CIRerun{Train: "t1", Why: "a timeout"})
	if h.s.Trains["t1"].State != TrainVoid || h.s.Lines["a"].State != LineWaiting {
		t.Fatalf("t1 %s, a %s", h.s.Trains["t1"].State, h.s.Lines["a"].State)
	}
	// The run spent counts as no verdict for its lines, and a cycle.
	if a := h.s.Lines["a"]; a.NoVerdicts != 1 || a.Count != 1 {
		t.Fatalf("line a: no-verdicts %d, cycles %d", a.NoVerdicts, a.Count)
	}

	// Nothing built beside it: the rerun runs, and it may land.
	h = newHarness(t)
	h.must(cat(ready("a", "b"), testing_("t1", "a", "b"), CIFailed{Train: "t1", Evidence: "failed: gotest TestX"})...)
	h.must(Judge{Train: "t1", Action: JudgeRerun, Why: "maybe a flake"})
	if h.s.Trains["t1"].State != TrainTesting || !slices_eq(h.s.Chain, "t1") || len(h.s.Aside) != 0 {
		t.Fatalf("t1 %s, chain %v, aside %v", h.s.Trains["t1"].State, h.s.Chain, h.s.Aside)
	}
	h.must(CIPassed{Train: "t1", Head: "h-t1"}, verifyOf("t1"), pushOK("t1"))
}

// (c) Roland, 25 Dec: a train of one line is not probed, not even on
// trunk alone, and does not wait at J1: whatever blame names, the line is
// charged at once, by elimination, with the failed jobs and units in the
// evidence for the owner's fixer. The charge counts as any charge does.
func TestAOneLineTrainIsNotProbed(t *testing.T) {
	for _, c := range []struct {
		name string
		ev   CIFailed
	}{
		{"unblamed, with a unit", CIFailed{Train: "t1", Evidence: "failed: gotest (4) TestX", Units: units, Jobs: []string{"gotest (4)"}}},
		{"blamed by a weak rule", CIFailed{Train: "t1", Blamed: ids("a"), Evidence: "TestX; blame: overlap", Units: units, Weak: true, Jobs: []string{"gotest (4)"}}},
		{"no unit", CIFailed{Train: "t1", Evidence: "failed: build TestX", Jobs: []string{"build"}}},
		{"early, on a FAST job", CIFailed{Train: "t1", Evidence: "failed: lint TestX", Units: units, Jobs: []string{"lint"}, Early: true, FailFast: true}},
		// M1: it does not run on red: its charge is certain now.
		{"early, on a SLOW job", CIFailed{Train: "t1", Evidence: "failed: e2e TestX", Units: units, Jobs: []string{"e2e"}, Early: true}},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newHarness(t)
			h.must(cat(ready("a", "b"), testing_("t1", "a"), assemble("t2", "b"))...)
			fx, err := h.step(c.ev)
			if err != nil {
				t.Fatal(err)
			}
			if !effectOn(fx, EffCancelRun, "t1") {
				t.Fatalf("the run of a train charged is not cancelled: %v", fx)
			}
			// M2a: the train's reason is CI's evidence, as the store keeps
			// it for the brake; the line's notice says more.
			if r := h.s.Trains["t1"].Reason; r != c.ev.Evidence {
				t.Fatalf("the train's reason is %q, not CI's evidence %q", r, c.ev.Evidence)
			}
			a := h.s.Lines["a"]
			if st := h.s.Trains["t1"].State; st != TrainFailed || len(h.s.Probes) != 0 {
				t.Fatalf("train t1 is %s, %d probes", st, len(h.s.Probes))
			}
			if a.State != LineReturned || a.Cause != CauseCharged || a.Returns != 1 || !strings.Contains(a.Reason, "by elimination") ||
				!strings.Contains(a.Reason, "TestX") || !strings.Contains(a.Reason, c.ev.Jobs[0]) {
				t.Fatalf("line a is %s (%s), returns %d: %q", a.State, a.Cause, a.Returns, a.Reason)
			}
			if len(c.ev.Units) > 0 && !strings.Contains(a.Reason, units[0]) {
				t.Fatalf("the units are not in the evidence: %q", a.Reason)
			}
			if h.s.Lines["b"].State != LineWaiting || h.s.Trains["t2"].State != TrainVoid {
				t.Fatalf("the train behind: %s, b %s", h.s.Trains["t2"].State, h.s.Lines["b"].State)
			}
		})
	}
}

func effectOn(fx []Effect, k EffectKind, train TrainID) bool {
	for _, e := range fx {
		if e.Kind == k && e.Train == train {
			return true
		}
	}
	return false
}

// H1: a train set aside that a flake's rerun or a pass clears, beside a
// train built meanwhile, is void; its run counts as no verdict and as a
// cycle for its lines, so a line that goes round and round reaches J3.
func TestALineClearedAsideAgainAndAgainReachesJ3(t *testing.T) {
	h := newHarness(t) // NoVerdictBudget 2
	h.must(ready("a", "b")...)
	for i := 1; i <= 10; i++ {
		h.must(ready(fmt.Sprintf("x%d", i))...)
	}
	rounds := 0
	for i := 1; !h.s.Paused; i++ {
		if i > 10 {
			t.Fatalf("line a went round %d times with no-verdicts %d and cycles %d, and nothing stopped it", i-1, h.s.Lines["a"].NoVerdicts, h.s.Lines["a"].Count)
		}
		red, beside := fmt.Sprintf("r%d", i), fmt.Sprintf("s%d", i)
		h.must(testing_(red, "a", "b")...)
		h.must(slowEarly(red, nil, "failed: e2e"))
		h.must(built(beside, fmt.Sprintf("x%d", i))...)
		h.must(CIRerun{Train: TrainID(red), Why: "a timeout"})
		if h.s.Trains[TrainID(red)].State != TrainVoid {
			t.Fatalf("train %s is %s", red, h.s.Trains[TrainID(red)].State)
		}
		h.must(Abort{Train: TrainID(beside), Reason: "make room"})
		rounds++
	}
	a := h.s.Lines["a"]
	if rounds != h.s.Config.NoVerdictBudget || a.NoVerdicts != rounds || a.Count < rounds {
		t.Fatalf("paused after %d rounds: no-verdicts %d, cycles %d", rounds, a.NoVerdicts, a.Count)
	}
	if !strings.Contains(h.s.PauseWhy, "no verdict") {
		t.Fatalf("paused: %q", h.s.PauseWhy)
	}
}

// M1: at most Config.Depth trains set aside run on red, each holding a CI
// run the chain does not count. Past that, a train decided red on a SLOW
// job is judged on its early report, and its run is cancelled.
func TestTrainsRunningOnRedAsideAreCapped(t *testing.T) {
	h := &harness{t: t, s: New("trunk0", Config{Depth: 1}), seen: map[string]bool{}}
	h.must(ready("a", "b", "c", "d", "e", "f")...)
	h.must(testing_("t1", "a", "b")...)
	h.must(slowEarly("t1", nil, "failed: e2e"))
	if h.s.Trains["t1"].RunsOnRed == "" || h.s.AsideRuns() != 1 {
		t.Fatalf("the first runs on red: %q, %d", h.s.Trains["t1"].RunsOnRed, h.s.AsideRuns())
	}
	h.must(testing_("t2", "c", "d")...)
	fx, err := h.step(slowEarly("t2", nil, "failed: e2e"))
	if err != nil {
		t.Fatal(err)
	}
	t2 := h.s.Trains["t2"]
	if t2.RunsOnRed != "" || t2.State != TrainJudging || !effectOn(fx, EffCancelRun, "t2") || h.s.AsideRuns() != 1 {
		t.Fatalf("past the cap: t2 %s, runs on %q, effects %v, %d running aside", t2.State, t2.RunsOnRed, fx, h.s.AsideRuns())
	}
	// The train keeps CI's evidence as its reason (the brake and J1's
	// default compare it); the cancel and the judge are told why.
	if t2.Reason != "failed: e2e" {
		t.Fatalf("the train's reason is not CI's evidence: %q", t2.Reason)
	}
	for _, k := range []EffectKind{EffCancelRun, EffAskJudge} {
		i := slices.IndexFunc(fx, func(e Effect) bool { return e.Kind == k && e.Train == "t2" })
		if i < 0 || !strings.Contains(fx[i].Reason, "judged on its early report") || !strings.Contains(fx[i].Reason, "Config.Depth") {
			t.Fatalf("%s does not say why: %v", k, fx)
		}
	}
	// When the first ends, the next may run on again.
	h.must(CIFailed{Train: "t1", Blamed: ids("a"), Evidence: "a.go:1"})
	h.must(testing_("t3", "e", "f")...)
	h.must(slowEarly("t3", nil, "failed: e2e"))
	if h.s.Trains["t3"].RunsOnRed == "" {
		t.Fatal("the cap did not free")
	}
}

// A store written before the review (a one-line train running on red,
// set aside, at a clean stop) is accepted: the rules on runs held aside
// are rules of a step, and its run ends as any run does.
func TestAOneLineTrainRunningOnRedFromAnOldStoreIsAccepted(t *testing.T) {
	h := &harness{t: t, s: New("trunk0", Config{Depth: 2}), seen: map[string]bool{}}
	h.must(cat(ready("a", "b", "c", "d"), testing_("t1", "a"), testing_("t2", "b"))...)
	h.must(seed(func(s *State) {
		s.Config.Depth = 1 // and more runs held aside than Depth now allows
		for _, id := range []TrainID{"t1", "t2"} {
			s.Trains[id].RunsOnRed = "failed: e2e"
		}
		s.Aside, s.Chain = []TrainID{"t1", "t2"}, nil
		s.Trains["t2"].BaseHead = "trunk0"
	}))
	if errs := Check(h.s); len(errs) != 0 {
		t.Fatalf("an old store fails Check: %v", errs)
	}
	h.must(testing_("t3", "c")...)
	h.must(CIFailed{Train: "t1", Evidence: "failed: e2e"})
	if h.s.Lines["a"].State != LineReturned {
		t.Fatalf("its run's end: a is %s", h.s.Lines["a"].State)
	}
}

// M2: the broken-trunk brake. Trains of one line failing on the same test
// as the train before, with unrelated lines, are not charged one by one:
// the first is, and each after it goes to J1, whose default parks.
func TestOneLineTrainsFailingTheSameTestPark(t *testing.T) {
	h := &harness{t: t, s: New("trunk0", Config{Depth: 1}), seen: map[string]bool{}}
	h.must(ready("a", "b", "c", "d", "e")...)
	for i, l := range []string{"a", "b", "c", "d"} {
		tr := fmt.Sprintf("t%d", i+1)
		h.must(testing_(tr, l)...)
		h.must(CIFailed{Train: TrainID(tr), Evidence: "TestFixture failed", SameTestBefore: i > 0})
	}
	if a := h.s.Lines["a"]; a.State != LineReturned || a.Cause != CauseCharged {
		t.Fatalf("the first: %s (%s)", a.State, a.Cause)
	}
	for _, l := range []string{"b", "c", "d"} {
		if st := h.s.Lines[LineID(l)].State; st != LineRiding {
			t.Fatalf("line %s is %s: charged on a test that failed before with unrelated lines", l, st)
		}
	}
	h.must(JudgeTimeout{Train: "t2", SameTestBefore: true})
	if len(h.s.Parks) == 0 || h.s.Lines["b"].State != LineParked {
		t.Fatalf("parks %v, b %s", h.s.Parks, h.s.Lines["b"].State)
	}
	if _, err := h.step(assemble("t5", "e")); err == nil && h.s.Lines["e"].State == LineRiding {
		t.Fatal("a line rode while the queue was parked")
	}
}

// M3: a pre-flight failure behind a train is judged at once, by the
// pre-flight that ran: when the pre-flight changes, its charge is void,
// and the train still assembling runs it again.
func TestAPreflightChargeBehindATrainIsVoidWhenThePreflightChanges(t *testing.T) {
	h := &harness{t: t, s: New("trunk0", Config{Depth: 3}), seen: map[string]bool{}}
	h.must(ready("a", "b", "c")...)
	h.must(version(CheckerPreflight, "p1"))
	h.must(testing_("t1", "a")...)
	h.must(assemble("t2", "b"), PreflightFailed{Train: "t2", Blamed: ids("b"), Evidence: "b's lint"})
	if st := h.s.Trains["t2"].State; st != TrainFailed || h.s.Lines["b"].State != LineReturned || len(h.s.Aside) != 0 {
		t.Fatalf("the pre-flight failure: t2 %s, b %s, aside %v", st, h.s.Lines["b"].State, h.s.Aside)
	}
	h.must(assemble("t3", "c"))
	h.must(version(CheckerPreflight, "p2"))
	if l := h.s.Lines["b"]; l.State != LineWaiting || l.Cause != CauseChargeVoid {
		t.Fatalf("b's charge by the old pre-flight: %s (%s)", l.State, l.Cause)
	}
	if st := h.s.Trains["t3"].State; st != TrainVoid {
		t.Fatalf("the train at the end of the chain: %s", st)
	}
}

// A pre-flight failure is judged where it is reported, behind a train as
// on trunk: the train ahead passed pre-flight to be built on, so the
// failure is the train's own. Seen live 26 Dec: train t55693, built on
// t55628 while it tested, failed pre-flight with blame naming 14696 of its
// five lines; its failure was kept, it was set aside still assembling, and
// nothing could act on it (J1 refused "train t55693 is assembling"): its
// lines were trapped until requeued by hand.
func TestAPreflightFailureBehindATrainIsJudgedAtOnce(t *testing.T) {
	t.Run("blame names one line of several: charged, the rest wait", func(t *testing.T) {
		h := newHarness(t)
		h.must(ready("a", "b", "c", "d")...)
		h.must(testing_("t1", "a")...)
		h.must(assemble("t2", "b", "c", "d"), PreflightFailed{Train: "t2", Blamed: ids("c"), Evidence: "TestEveryTimeColumnIsClassified fails"})
		if tr := h.s.Trains["t2"]; tr.State != TrainFailed || tr.Behind != nil || len(h.s.Aside) != 0 {
			t.Fatalf("t2 is %s, kept %v, aside %v", tr.State, tr.Behind != nil, h.s.Aside)
		}
		h.states(map[string]LineState{"a": LineRiding, "b": LineWaiting, "c": LineReturned, "d": LineWaiting})
		if l := h.s.Lines["c"]; l.Cause != CauseCharged || l.ChargedBy.Checker != CheckerPreflight {
			t.Fatalf("c: cause %s, charged by %+v", l.Cause, l.ChargedBy)
		}
		// The queue goes on: the next train is built on t1 at once.
		h.must(assemble("t3", "b", "d"))
	})
	t.Run("blame names none: J1, which may charge", func(t *testing.T) {
		h := newHarness(t)
		h.must(ready("a", "b", "c")...)
		h.must(testing_("t1", "a")...)
		h.must(assemble("t2", "b", "c"), PreflightFailed{Train: "t2", Evidence: "a test fails"})
		if st := h.s.Trains["t2"].State; st != TrainJudging {
			t.Fatalf("t2 is %s", st)
		}
		h.wantAside("t2")
		h.must(Judge{Train: "t2", Action: JudgeCharge, Lines: ids("c"), Evidence: "the judge read the log"})
		h.states(map[string]LineState{"a": LineRiding, "b": LineWaiting, "c": LineReturned})
	})
	t.Run("at J1, the train ahead lands: J1 still judges it", func(t *testing.T) {
		h := newHarness(t)
		h.must(ready("a", "b", "c")...)
		h.must(testing_("t1", "a")...)
		h.must(assemble("t2", "b", "c"), PreflightFailed{Train: "t2", Evidence: "a test fails"})
		h.must(CIPassed{Train: "t1", Head: "h-t1"}, verifyOf("t1"), pushOK("t1"))
		if st := h.s.Trains["t2"].State; st != TrainJudging {
			t.Fatalf("t2 is %s", st)
		}
		h.must(Judge{Train: "t2", Action: JudgeSplit, Why: "w"})
		h.states(map[string]LineState{"a": LineLanded, "b": LineWaiting, "c": LineWaiting})
	})
	t.Run("at J1, the train ahead does not land: void, uncharged, with a stacked line", func(t *testing.T) {
		h := newHarness(t)
		h.must(ready("a", "c")...)
		h.must(stacked("b", "a"), GateAccept{Line: "b"})
		h.must(testing_("t1", "a")...)
		h.must(assemble("t2", "b", "c"), PreflightFailed{Train: "t2", Evidence: "a test fails"})
		h.wantAside("t2")
		h.must(CIFailed{Train: "t1", Blamed: ids("a"), Evidence: "a's test fails"})
		if st := h.s.Trains["t2"].State; st != TrainVoid {
			t.Fatalf("t2 is %s", st)
		}
		h.states(map[string]LineState{"a": LineReturned, "b": LineReturned, "c": LineWaiting})
		if h.s.Lines["b"].Cause != CauseBaseLost || h.s.Lines["c"].Cause == CauseCharged {
			t.Fatalf("b: %s, c: %s", h.s.Lines["b"].Cause, h.s.Lines["c"].Cause)
		}
	})
}

// A store written before the fix may hold a train set aside still
// assembling, its pre-flight failure kept: the next step judges it.
func TestAKeptPreflightFailureInAnOldStoreIsJudgedAtTheNextStep(t *testing.T) {
	h := newHarness(t)
	h.must(ready("a", "b", "c", "x")...)
	h.must(testing_("t1", "a")...)
	h.must(assemble("t2", "b", "c"))
	h.must(seed(func(s *State) {
		s.Trains["t2"].Behind = &Deferred{Blamed: ids("c"), Evidence: "c's lint"}
		s.Chain = slices.DeleteFunc(s.Chain, func(id TrainID) bool { return id == "t2" })
		s.Aside = append(s.Aside, "t2")
	}))
	h.must(Hold{Line: "x", Reason: "any step"})
	if st := h.s.Trains["t2"].State; st != TrainFailed || len(h.s.Aside) != 0 {
		t.Fatalf("t2 is %s, aside %v", st, h.s.Aside)
	}
	h.states(map[string]LineState{"b": LineWaiting, "c": LineReturned})
}

// L1: trunk moved by hand is refused under a train set aside too.
func TestAForeignTrunkIsRefusedUnderATrainSetAside(t *testing.T) {
	h := newHarness(t)
	h.must(cat(ready("a", "b"), testing_("t1", "a", "b"), CIFailed{Train: "t1", Evidence: "failed: TestX"}, Pause{Reason: "r"})...)
	h.wantAside("t1")
	if _, err := h.step(Resume{Trunk: "elsewhere"}); !errors.Is(err, ErrChain) || !strings.Contains(err.Error(), "set aside") {
		t.Fatalf("resume on a foreign trunk: %v", err)
	}
}

// (d) A train of several lines is still probed, and does not block the
// next train. (e) So is a shared train of solo lines.
func TestASeveralLineOrSharedTrainIsStillProbedAside(t *testing.T) {
	for _, c := range []struct {
		name  string
		setup []Event
	}{
		{"several lines", cat(ready("a", "b", "c"), testing_("t1", "a", "b"))},
		{"shared solo lines", cat(soloLine("a"), soloLine("b"), ready("c"), sharedTesting("t1", "a", "b"))},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newHarness(t)
			h.must(c.setup...)
			h.must(unblamed("t1"))
			if h.s.Trains["t1"].State != TrainProbing {
				t.Fatalf("train t1 is %s", h.s.Trains["t1"].State)
			}
			h.wantAside("t1")
			h.must(assemble("t2", "c"))
			h.probeAll("t1", world{sets: [][]string{{"a"}}})
			h.states(map[string]LineState{"a": LineReturned, "b": LineWaiting, "c": LineRiding})
		})
	}
}
