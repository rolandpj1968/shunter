package state

import (
	"errors"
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
}

var shareRefusals = []tcase{
	{name: "solo share: two solo lines without Shared", setup: cat(soloLine("a"), soloLine("b")), ev: assemble("t1", "a", "b"), err: ErrJoin},
	{name: "solo share: an ordinary line in a shared train", setup: cat(soloLine("a"), soloLine("b"), ready("c")), ev: shared("t1", "a", "b", "c"), err: ErrJoin},
	{name: "solo share: a shared train of one solo line", setup: cat(soloLine("a"), ready("c")), ev: shared("t1", "a", "c"), err: ErrJoin},
	{name: "solo share: a line marked to ride alone next", setup: cat(soloLine("a"), soloLine("b"), seed(func(s *State) { s.Lines["b"].AloneNext = true })),
		ev: shared("t1", "a", "b"), err: ErrJoin},
}

func init() {
	transitions = append(transitions, shareTransitions...)
	refusals = append(refusals, shareRefusals...)
}

// A shared train takes a line beneath a solo line, stacked, with it, and
// tells each solo line's owner whom it rides with and why.
func TestASharedTrainCarriesAStackAndSaysWhoRidesTogether(t *testing.T) {
	h := newHarness(t)
	o := stacked("c", "a").(Offer)
	o.Alone = true
	h.must(cat(ready("a"), o, GateAccept{Line: "c"}, soloLine("b"))...)
	fx, err := h.step(shared("t1", "a", "c", "b"))
	if err != nil {
		t.Fatal(err)
	}
	if tr := h.s.Trains["t1"]; !tr.Shared || len(tr.Lines) != 3 {
		t.Fatalf("train %+v", tr)
	}
	var told []string
	for _, e := range fx {
		if e.Kind == EffNotify && e.Cause == CauseShared {
			told = append(told, string(e.Line)+": "+e.Reason)
		}
	}
	slices.Sort(told)
	if len(told) != 2 || !strings.Contains(told[0], "b: rides with c in train t1") || !strings.Contains(told[1], "c: rides with b in train t1") || !strings.Contains(told[0], "disjoint paths") {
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
	h.must(JudgeTimeout{Train: "t1"})
	a, b := h.s.Lines["a"], h.s.Lines["b"]
	if a.State != LineWaiting || b.State != LineWaiting || a.ChargedAt != nil || b.ChargedAt != nil || a.Group == 0 || a.Group == b.Group {
		t.Fatalf("a %s group %d charged %v; b %s group %d charged %v", a.State, a.Group, a.ChargedAt, b.State, b.Group, b.ChargedAt)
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
}
