package state

import (
	"errors"
	"fmt"
	"math/rand"
	"strings"
	"testing"
)

// TestRandomRedTrains drives trains to failure, the probe, J1, reruns and
// landings at random, with stacked lines, so that trains are often built
// while a red train stands aside. Every step is checked by Check and
// CheckStep (no red train in the chain, nothing built on a train set
// aside, I3, I5, I8); a fair runner then settles the queue, and every
// line must be spent (L1).
func TestRandomRedTrains(t *testing.T) {
	beside, landedBeside, cleared := 0, 0, 0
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
		for i := 0; i < 120; i++ {
			var ev Event
			tr := live()
			switch k := r.Intn(12); {
			case k < 3:
				var w []LineID
				for _, id := range h.s.Waiting() {
					if r.Intn(2) == 0 {
						w = append(w, id)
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
				ev = Judge{Train: tr.ID, Action: acts[r.Intn(3)], Lines: tr.Lines[:min(1, len(tr.Lines))], Evidence: "e", Why: "w"}
				if tr.State == TrainJudging && acts[0] == ev.(Judge).Action && len(h.s.Chain) > 0 {
					cleared++
				}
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
			aside := len(h.s.Aside) > 0
			if _, err := h.step(ev); err == nil && aside {
				switch ev.(type) {
				case Assemble:
					beside++
				case PushOK:
					landedBeside++
				}
			}
		}
		settle(t, h, &trains)
		if t.Failed() {
			t.Fatalf("seed %d", seed)
		}
	}
	if beside == 0 || landedBeside == 0 || cleared == 0 {
		t.Errorf("the walk built %d trains and landed %d while a red train stood aside, and cleared %d beside a train: each must be reached", beside, landedBeside, cleared)
	}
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
	h.must(cat(ready("a", "c"), testing_("t1", "a"), slowEarly("t1", nil, "failed: e2e"), built("t2", "c"))...)
	h.must(CIRerun{Train: "t1", Why: "a timeout"})
	if h.s.Trains["t1"].State != TrainVoid || h.s.Lines["a"].State != LineWaiting {
		t.Fatalf("t1 %s, a %s", h.s.Trains["t1"].State, h.s.Lines["a"].State)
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
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newHarness(t)
			h.must(cat(ready("a", "b"), testing_("t1", "a"), assemble("t2", "b"))...)
			h.must(c.ev)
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
