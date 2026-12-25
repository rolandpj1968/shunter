package state

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
)

// Solo lines that share a train (the joining policy's solo_share). The
// machine checks the train and judges its failure: never by elimination,
// never charged before the probe has run each line apart, and, where the
// probe can't part them, nobody charged and each to ride alone next.

// soloLine is a line "id" that must ride alone, through the gate.
func soloLine(id string) []Event {
	o := offer(id).(Offer)
	o.Alone = true
	return []Event{o, GateAccept{Line: LineID(id)}}
}

func shared(train string, lines ...string) Event {
	return Assemble{Train: TrainID(train), Lines: ids(lines...), Shared: "disjoint paths at depth 2"}
}

// sharedTesting takes a shared train to testing on head "h-<train>".
func sharedTesting(train string, lines ...string) []Event {
	return []Event{shared(train, lines...), Built{Train: TrainID(train), Head: Head("h-" + train)},
		Opened{Train: TrainID(train), PR: "pr-" + train, Head: Head("h-" + train)}}
}

var shareTransitions = []tcase{
	{name: "solo share: a shared train's failure with no unit charges nobody, and each rides alone next",
		setup:  cat(soloLine("a"), soloLine("b"), sharedTesting("t1", "a", "b")),
		ev:     CIFailed{Train: "t1", Blamed: ids("a"), Evidence: "failed: gotest TestX"},
		trains: trainWant{"t1": TrainFailed}, lines: lineWant{"a": LineWaiting, "b": LineWaiting}, fx: []EffectKind{EffAskJudge},
		check: func(t *testing.T, s State) {
			if c := s.Trains["t1"].Reason; !strings.Contains(c, "nobody is charged") {
				t.Errorf("reason %q", c)
			}
			for _, id := range ids("a", "b") {
				l := s.Lines[id]
				if !l.AloneNext || l.ChargedAt != nil || l.Returns != 0 || l.Unclear != 1 {
					t.Errorf("line %s: alone next %v, charged %v, returns %d, unclear %d", id, l.AloneNext, l.ChargedAt, l.Returns, l.Unclear)
				}
			}
		}},
	{name: "solo share: a shared train's pre-flight failure charges nobody, and each rides alone next",
		setup:  cat(soloLine("a"), soloLine("b"), []Event{shared("t1", "a", "b")}),
		ev:     PreflightFailed{Train: "t1", Blamed: ids("b"), Evidence: "step vet: y.go:3: unused"},
		trains: trainWant{"t1": TrainFailed}, lines: lineWant{"a": LineWaiting, "b": LineWaiting}, fx: []EffectKind{EffAskJudge},
		check: func(t *testing.T, s State) {
			if tr := s.Trains["t1"]; !strings.Contains(tr.Reason, "pre-flight") {
				t.Errorf("train: %s", tr.Reason)
			}
			for _, id := range ids("a", "b") {
				l := s.Lines[id]
				if !l.AloneNext || l.ChargedAt != nil || l.Returns != 0 || l.Cause == CauseCharged {
					t.Errorf("line %s: alone next %v, charged %v, returns %d, cause %s", id, l.AloneNext, l.ChargedAt, l.Returns, l.Cause)
				}
			}
		}},
}

var shareRefusals = []tcase{
	{name: "solo share: two solo lines without Shared", setup: cat(soloLine("a"), soloLine("b")), ev: assemble("t1", "a", "b"), err: ErrJoin},
	{name: "solo share: an ordinary line in a shared train", setup: cat(soloLine("a"), soloLine("b"), ready("c")), ev: shared("t1", "a", "b", "c"), err: ErrJoin},
	{name: "solo share: a shared train of one solo line", setup: cat(soloLine("a"), ready("c")), ev: shared("t1", "a", "c"), err: ErrJoin},
	{name: "solo share: a line marked to ride alone next", setup: cat(soloLine("a"), soloLine("b"), seed(func(s *State) { s.Lines["b"].AloneNext = true })),
		ev: shared("t1", "a", "b"), err: ErrJoin},
	{name: "solo share: an ordinary line beneath a solo line, stacked", setup: cat(ready("a"), stackedSolo("c", "a"), soloLine("b")),
		ev: shared("t1", "a", "c", "b"), err: ErrJoin},
	{name: "solo share: a read past the cap that names paths", setup: soloLine("a"),
		ev: FilesRead{Line: "a", Heads: []Head{"a1"}, Files: []string{"x/y.go"}, Over: MaxFiles + 1}, err: ErrInput},
	{name: "solo share: a read past the cap that is not past it", setup: soloLine("a"),
		ev: FilesRead{Line: "a", Heads: []Head{"a1"}, Over: MaxFiles}, err: ErrInput},
	{name: "solo share: a read of more paths than the cap", setup: soloLine("a"),
		ev: lazy(func(State) Event {
			files := make([]string, MaxFiles+1)
			for i := range files {
				files[i] = fmt.Sprintf("x/%d.go", i)
			}
			return FilesRead{Line: "a", Heads: []Head{"a1"}, Files: files}
		}), err: ErrInput},
}

// stackedSolo is a line "id" on base that must ride alone, through the
// gate.
func stackedSolo(id, base string) []Event {
	o := stacked(id, base).(Offer)
	o.Alone = true
	return []Event{o, GateAccept{Line: LineID(id)}}
}

func init() {
	transitions = append(transitions, shareTransitions...)
	refusals = append(refusals, shareRefusals...)
}

// A shared train holds solo lines only: an ordinary line beneath a solo
// line, stacked, does not ride in one (review M2). A train of solo lines
// tells each line's owner whom it rides with and why.
func TestASharedTrainIsOfSoloLinesOnlyAndSaysWhoRidesTogether(t *testing.T) {
	h := newHarness(t)
	h.must(cat(ready("a"), stackedSolo("c", "a"), soloLine("b"), soloLine("d"))...)
	if _, err := h.step(shared("t1", "a", "c", "b")); !errors.Is(err, ErrJoin) {
		t.Fatalf("a shared train with an ordinary line beneath a solo line: %v", err)
	}
	fx, err := h.step(shared("t1", "d", "b"))
	if err != nil {
		t.Fatal(err)
	}
	if tr := h.s.Trains["t1"]; !tr.Shared || len(tr.Lines) != 2 {
		t.Fatalf("train %+v", tr)
	}
	var told []string
	for _, e := range fx {
		if e.Kind == EffNotify && e.Cause == CauseShared {
			told = append(told, string(e.Line)+": "+e.Reason)
		}
	}
	slices.Sort(told)
	if len(told) != 2 || !strings.Contains(told[0], "b: rides with d in train t1") || !strings.Contains(told[1], "d: rides with b in train t1") || !strings.Contains(told[0], "disjoint paths") {
		t.Fatalf("advice: %q", told)
	}
}

func sharedProbing(t *testing.T, ev CIFailed) *harness {
	h := newHarness(t)
	h.must(cat(soloLine("a"), soloLine("b"), sharedTesting("t1", "a", "b"), ev)...)
	return h
}

// The judge path of a shared train that fails (Roland, 25 Dec): each solo
// line is probed apart on trunk before anyone is charged. One guilty: it is
// charged by its own run alone, and the other goes back as it was. Both
// guilty: each is charged by its own run. Neither reproduces, or the
// failure needs both: nobody is charged, and each rides alone next.
func TestASharedTrainIsProbedApartBeforeAnyoneIsCharged(t *testing.T) {
	for _, tc := range []struct {
		name    string
		w       world
		want    map[string]LineState
		charged []LineID
		next    []LineID // ride alone next
	}{
		{"one guilty", world{sets: [][]string{{"a"}}}, map[string]LineState{"a": LineReturned, "b": LineWaiting}, ids("a"), nil},
		{"both fail", world{sets: [][]string{{"a"}, {"b"}}}, map[string]LineState{"a": LineReturned, "b": LineReturned}, ids("a", "b"), nil},
		{"neither reproduces", world{flake: true}, map[string]LineState{"a": LineWaiting, "b": LineWaiting}, nil, ids("a", "b")},
		{"only together", world{sets: [][]string{{"a", "b"}}}, map[string]LineState{"a": LineWaiting, "b": LineWaiting}, nil, ids("a", "b")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Blame names a, strongly: on a shared train it charges nobody
			// before the probe.
			h := sharedProbing(t, CIFailed{Train: "t1", Blamed: ids("a"), Evidence: "failed: gotest (4) TestX", Units: units})
			if st := h.s.Trains["t1"].State; st != TrainProbing {
				t.Fatalf("train is %s, want probing", st)
			}
			h.probeAll("t1", tc.w)
			h.states(tc.want)
			for _, id := range ids("a", "b") {
				l := h.s.Lines[id]
				charged := l.State == LineReturned && l.Cause == CauseCharged
				if charged != slices.Contains(tc.charged, id) {
					t.Errorf("line %s charged %v (%s: %s)", id, charged, l.Cause, l.Reason)
				}
				if charged && (l.ChargedBy.Checker != CheckerProbe || strings.Contains(l.Reason, "elimination")) {
					t.Errorf("line %s charged by %v: %s", id, l.ChargedBy, l.Reason)
				}
				if l.AloneNext != slices.Contains(tc.next, id) {
					t.Errorf("line %s alone next %v", id, l.AloneNext)
				}
			}
		})
	}
}

// The same interaction in an ordinary train charges the line that completes
// it: only a shared train, whose lines were put together on a guess, parts
// them uncharged instead.
func TestAnInteractionInAnOrdinaryTrainIsStillCharged(t *testing.T) {
	h := probing(t, "a", "b")
	h.probeAll("t1", world{sets: [][]string{{"a", "b"}}})
	h.states(map[string]LineState{"a": LineWaiting, "b": LineReturned})
	if h.s.Lines["a"].AloneNext || h.s.Lines["b"].AloneNext {
		t.Fatal("an ordinary train marked a line to ride alone next")
	}
}

// A shared train is never charged by elimination: at J1 its default is a
// split, whose halves ride apart, as for any train of two or more lines.
func TestASharedTrainAtJ1IsSplitNotChargedByElimination(t *testing.T) {
	h := sharedProbing(t, CIFailed{Train: "t1", Evidence: "failed: gotest (4) TestX", Units: units})
	h.must(ProbeGiveUp{Train: "t1", Why: "round 1 had no answer in time"})
	if st := h.s.Trains["t1"].State; st != TrainJudging {
		t.Fatalf("train is %s, want judging", st)
	}
	for _, id := range ids("a", "b") {
		if !h.s.Lines[id].AloneNext {
			t.Errorf("line %s does not ride alone next, at J1 (review M3)", id)
		}
	}
	h.must(JudgeTimeout{Train: "t1"})
	a, b := h.s.Lines["a"], h.s.Lines["b"]
	if a.State != LineWaiting || b.State != LineWaiting || a.ChargedAt != nil || b.ChargedAt != nil || a.Group == 0 || a.Group == b.Group {
		t.Fatalf("a %s group %d charged %v; b %s group %d charged %v", a.State, a.Group, a.ChargedAt, b.State, b.Group, b.ChargedAt)
	}
	if !a.AloneNext || !b.AloneNext {
		t.Fatalf("after the split: a alone next %v, b %v", a.AloneNext, b.AloneNext)
	}
}

// Every way a shared train goes back with nobody charged marks its solo
// lines to ride alone next (review M3): trunk alone failing frees them,
// and so does each line the probe cannot part from another.
func TestEveryUnchargedReturnOfASharedTrainRidesAloneNext(t *testing.T) {
	alone := func(t *testing.T, h *harness, want map[string]bool) {
		t.Helper()
		for id, next := range want {
			l := h.s.Lines[LineID(id)]
			if l.State != LineWaiting && next {
				t.Errorf("line %s is %s, want waiting", id, l.State)
			}
			if l.AloneNext != next || l.ChargedAt != nil {
				t.Errorf("line %s: alone next %v, want %v; charged %v (%s: %s)", id, l.AloneNext, next, l.ChargedAt, l.Cause, l.Reason)
			}
		}
	}
	t.Run("trunk alone fails", func(t *testing.T) {
		h := sharedProbing(t, CIFailed{Train: "t1", Evidence: "failed: gotest (4) TestX", Units: units})
		h.probeAll("t1", world{trunk: true})
		alone(t, h, map[string]bool{"a": true, "b": true})
	})
	t.Run("deferred behind a train that lands", func(t *testing.T) {
		h := newHarness(t)
		h.must(cat(ready("x"), testing_("t1", "x"), soloLine("a"), soloLine("b"), sharedTesting("t2", "a", "b"),
			[]Event{CIFailed{Train: "t2", Blamed: ids("a"), Evidence: "failed: gotest (4) TestX", Units: units}})...)
		if h.s.Trains["t2"].Behind == nil {
			t.Fatal("the shared train's failure was judged behind train 1")
		}
		h.must(CIPassed{Train: "t1", Head: "h-t1"})
		h.must(verifyOf("t1"), PushOK{Train: "t1"})
		if st := h.s.Trains["t2"].State; st != TrainProbing {
			t.Fatalf("train 2 is %s, want probing: its deferred failure is a shared train's", st)
		}
		h.probeAll("t2", world{sets: [][]string{{"a", "b"}}})
		alone(t, h, map[string]bool{"a": true, "b": true})
	})
	t.Run("deferred, with no unit", func(t *testing.T) {
		h := newHarness(t)
		h.must(cat(ready("x"), testing_("t1", "x"), soloLine("a"), soloLine("b"), sharedTesting("t2", "a", "b"),
			[]Event{CIFailed{Train: "t2", Blamed: ids("a"), Evidence: "failed: TestX"}, CIPassed{Train: "t1", Head: "h-t1"}, verifyOf("t1"), PushOK{Train: "t1"}})...)
		if tr := h.s.Trains["t2"]; tr.State != TrainFailed || !strings.Contains(tr.Reason, "nobody is charged") {
			t.Fatalf("train 2 is %s (%s)", tr.State, tr.Reason)
		}
		alone(t, h, map[string]bool{"a": true, "b": true})
	})
	for _, tc := range []struct {
		name string
		w    world
		want map[string]bool
	}{
		// The search never runs a with c alone ([a b] passes, then [a] does):
		// b is not parted from them, so it rides alone next too.
		{"three lines, two only together", world{sets: [][]string{{"a", "c"}}}, map[string]bool{"a": true, "b": true, "c": true}},
		{"three lines, a and b only together", world{sets: [][]string{{"a", "b"}}}, map[string]bool{"a": true, "b": true, "c": false}},
		{"three lines, none reproduces", world{flake: true}, map[string]bool{"a": true, "b": true, "c": true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			h.must(cat(soloLine("a"), soloLine("b"), soloLine("c"), sharedTesting("t1", "a", "b", "c"),
				[]Event{CIFailed{Train: "t1", Blamed: ids("c"), Evidence: "failed: gotest (4) TestX", Units: units}})...)
			h.probeAll("t1", tc.w)
			alone(t, h, tc.want)
			if l := h.s.Lines["b"]; l.State != LineWaiting {
				t.Errorf("line b is %s", l.State)
			}
		})
	}
}

// A line that rides alone next is cleared by a pass of a train of it alone.
func TestAPassAloneEndsAloneNext(t *testing.T) {
	h := newHarness(t)
	h.must(cat(soloLine("a"), soloLine("b"), sharedTesting("t1", "a", "b"), CIFailed{Train: "t1", Evidence: "failed: TestX"})...)
	if !h.s.Lines["a"].AloneNext {
		t.Fatal("a does not ride alone next")
	}
	h.must(green("t2", "a")...)
	if h.s.Lines["a"].AloneNext {
		t.Fatal("a still rides alone next after its pass alone")
	}
	if !h.s.Lines["b"].AloneNext {
		t.Fatal("b's mark went with a's pass")
	}
}

// A line's files count at the heads they were read at: a read at other
// heads is refused, and a push makes them unknown.
func TestFilesAreReadAtTheLinesHeads(t *testing.T) {
	h := newHarness(t)
	h.must(soloLine("a")...)
	if _, err := h.step(FilesRead{Line: "a", Heads: []Head{"a0"}, Files: []string{"x/y.go"}}); !errors.Is(err, ErrHead) {
		t.Fatalf("a read at other heads: %v", err)
	}
	if _, err := h.step(FilesRead{Line: "a", Heads: []Head{"a1"}}); !errors.Is(err, ErrInput) {
		t.Fatalf("a read of no files: %v", err)
	}
	h.must(FilesRead{Line: "a", Heads: []Head{"a1"}, Files: []string{"x/z.go", "x/y.go", "x/z.go"}})
	if l := h.s.Lines["a"]; !l.FilesKnown() || !slices.Equal(l.Files, []string{"x/y.go", "x/z.go"}) {
		t.Fatalf("files %v at %v", l.Files, l.FilesAt)
	}
	h.must(HeadMoved{Line: "a", Change: "a", Head: "a2"})
	if h.s.Lines["a"].FilesKnown() {
		t.Fatal("files still known after a push")
	}
	// Past the cap, the read keeps how many and none of them (review L3).
	h.must(FilesRead{Line: "a", Heads: []Head{"a2"}, Over: MaxFiles + 5})
	if l := h.s.Lines["a"]; l.FilesKnown() || !l.FilesReadNow() || l.FilesOver != MaxFiles+5 || len(l.Files) != 0 {
		t.Fatalf("a read past the cap: files %d, over %d, read now %v", len(l.Files), l.FilesOver, l.FilesReadNow())
	}
}
