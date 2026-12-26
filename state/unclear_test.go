package state

import "testing"

// unclear wants each line's Line.Unclear.
func unclear(want map[string]int) func(*testing.T, State) {
	return func(t *testing.T, s State) {
		t.Helper()
		for id, n := range want {
			if got := s.Lines[LineID(id)].Unclear; got != n {
				t.Errorf("line %s: unclear %d, want %d", id, got, n)
			}
		}
	}
}

// failsAtJ1 takes a train of a and b to J1: CI failed, blame named nobody,
// and there is no unit for the probe.
func failsAtJ1() []Event {
	return cat(ready("a", "b"), testing_("t1", "a", "b"), CIFailed{Train: "t1", Evidence: "failed: checks (gen)"})
}

// probeRootPasses is a probe of a, b, c and d in which nothing failed: trunk
// passes, each half passes, and so does the whole train's tree.
func probeRootPasses() []Event {
	return cat(ready("a", "b", "c", "d"), testing_("t1", "a", "b", "c", "d"), unblamed("t1"),
		ran("t1", ProbePass), ran("t1", ProbePass, "a", "b"), ran("t1", ProbePass, "c", "d"))
}

// Line.Unclear counts a failure only once it is settled as unattributed
// and reproduced (Roland, 26 Dec): a rerun, a charge that names lines, a
// park, and a probe that never reproduced the failure count nothing; a
// split, by J1 or by its default, and a probe that reproduced it with the
// line aboard and could not settle it do.
var unclearCases = []tcase{
	// (a) J1 reruns: no line's fault.
	{name: "unclear: a failure at J1 counts nothing until J1 rules", setup: cat(ready("a", "b"), testing_("t1", "a", "b")), ev: CIFailed{Train: "t1", Evidence: "failed: checks (gen)"},
		trains: trainWant{"t1": TrainJudging}, check: unclear(map[string]int{"a": 0, "b": 0})},
	{name: "unclear: J1's rerun counts nothing", setup: failsAtJ1(), ev: Judge{Train: "t1", Action: JudgeRerun, Why: "actions/checkout timed out: infrastructure"},
		trains: trainWant{"t1": TrainTesting}, check: unclear(map[string]int{"a": 0, "b": 0})},
	{name: "unclear: a rerun that passes counts nothing", setup: cat(failsAtJ1(), Judge{Train: "t1", Action: JudgeRerun, Why: "infrastructure"}), ev: CIPassed{Train: "t1", Head: "h-t1"},
		trains: trainWant{"t1": TrainGreen}, check: unclear(map[string]int{"a": 0, "b": 0})},
	{name: "unclear: a deferred failure behind a train counts nothing at J1", setup: cat(ready("a", "b", "c"), green("t1", "a"), testing_("t2", "b", "c"),
		CIFailed{Train: "t2", Evidence: "failed: checks (gen)"}, verifyOf("t1")), ev: PushOK{Train: "t1"},
		trains: trainWant{"t2": TrainJudging}, check: unclear(map[string]int{"b": 0, "c": 0})},
	// (b) J1 charges named lines: nobody else is in doubt.
	{name: "unclear: J1's charge counts nothing for the lines it does not name", setup: failsAtJ1(), ev: Judge{Train: "t1", Action: JudgeCharge, Lines: ids("a"), Evidence: "a's oasdiff-ignore misses it"},
		lines: lineWant{"a": LineReturned, "b": LineWaiting}, check: unclear(map[string]int{"a": 0, "b": 0})},
	{name: "unclear: J1's park counts nothing", setup: failsAtJ1(), ev: Judge{Train: "t1", Action: JudgePark, Park: "p", Cond: "fix landed", Why: "trunk is red"},
		check: unclear(map[string]int{"a": 0, "b": 0})},
	// (c) A probe that never reproduced the failure.
	{name: "unclear: a probe whose runs all passed, given up, counts nothing", setup: cat(probeRootPasses(), ran("t1", ProbePass, "a", "b", "c", "d"), claimRun("t1", "a", "b", "c", "d")),
		ev: ProbeGiveUp{Train: "t1", Why: "the probe's time-box ended"}, lines: lineWant{"a": LineWaiting, "d": LineWaiting},
		check: unclear(map[string]int{"a": 0, "b": 0, "c": 0, "d": 0})},
	{name: "unclear: a probe given up before the whole tree answered, every run passing, counts nothing", setup: cat(probeRootPasses(), claimRun("t1", "a", "b", "c", "d")),
		ev: ProbeGiveUp{Train: "t1", Why: "the probe's time-box ended"}, lines: lineWant{"a": LineWaiting, "d": LineWaiting},
		check: unclear(map[string]int{"a": 0, "b": 0, "c": 0, "d": 0})},
	{name: "unclear: round 1 with no answer counts nothing until J1 rules", setup: cat(ready("a", "b"), testing_("t1", "a", "b"), unblamed("t1")),
		ev: ProbeGiveUp{Train: "t1", Why: "round 1 had no answer in time"}, trains: trainWant{"t1": TrainJudging}, check: unclear(map[string]int{"a": 0, "b": 0})},
	// (d) A doubt settled as unattributed still counts.
	{name: "unclear: J1's split counts for every line", setup: failsAtJ1(), ev: Judge{Train: "t1", Action: JudgeSplit, Why: "no idea"},
		check: unclear(map[string]int{"a": 1, "b": 1})},
	{name: "unclear: J1's default split counts for every line", setup: failsAtJ1(), ev: JudgeTimeout{Train: "t1"},
		check: unclear(map[string]int{"a": 1, "b": 1})},
	{name: "unclear: a split after a rerun that failed again counts once", setup: cat(failsAtJ1(), Judge{Train: "t1", Action: JudgeRerun, Why: "maybe a flake"},
		CIFailed{Train: "t1", Evidence: "failed: checks (gen)"}), ev: Judge{Train: "t1", Action: JudgeSplit, Why: "it failed twice"},
		check: unclear(map[string]int{"a": 1, "b": 1})},
	{name: "unclear: blame naming every line, then J1's split, counts for every line", setup: cat(ready("a", "b"), testing_("t1", "a", "b"), CIFailed{Train: "t1", Blamed: ids("a", "b"), Evidence: "both"}),
		ev: Judge{Train: "t1", Action: JudgeSplit, Why: "both touch it"}, check: unclear(map[string]int{"a": 1, "b": 1})},
	{name: "unclear: a probe given up after reproducing the failure counts for the lines it ran with", setup: roundOne(), ev: ProbeGiveUp{Train: "t1", Why: "the time-box ended"},
		lines: lineWant{"a": LineWaiting, "c": LineWaiting, "d": LineWaiting}, check: unclear(map[string]int{"a": 0, "b": 0, "c": 1, "d": 1})},
	// A requeue by hand is a fresh start: it clears the doubts with the count.
	{name: "unclear: a requeue by hand clears it", setup: cat(failsAtJ1(), Judge{Train: "t1", Action: JudgeSplit, Why: "no idea"}), ev: RequeueByHand{Line: "a", Reason: "the judge read the log"},
		lines: lineWant{"a": LineWaiting}, check: unclear(map[string]int{"a": 0, "b": 1})},
}

func TestUnclearCountsOnlyASettledDoubt(t *testing.T) {
	for _, c := range unclearCases {
		t.Run(c.name, func(t *testing.T) { runCase(t, c, map[string]bool{}) })
	}
}
