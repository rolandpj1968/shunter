package state

import "testing"

// Fail fast by job class (Roland, 23 Dec; docs/queue-as-bag.md §6). The
// first train fails fast only on a FAST job; on SLOW jobs it runs on to the
// end, decided red, and the trains behind it are voided at once. A train
// behind the first fails fast on any job, and its report is kept.

func slowEarly(train string, blamed []LineID, evidence string) CIFailed {
	return CIFailed{Train: TrainID(train), Blamed: blamed, Evidence: evidence, Early: true, Jobs: []string{"e2e"}}
}

func TestTrainOneFailsFastOnAFastJob(t *testing.T) {
	two := cat(ready("a", "b", "c"), testing_("t1", "a", "b"), testing_("t2", "c"))
	cases := []struct {
		name string
		ev   CIFailed
		want TrainState
	}{
		{"blamed", CIFailed{Train: "t1", Blamed: ids("a"), Evidence: "lint: a.go", Early: true, FailFast: true, Jobs: []string{"lint"}}, TrainFailed},
		{"unblamed, at J1", CIFailed{Train: "t1", Evidence: "lint", Early: true, FailFast: true, Jobs: []string{"lint"}}, TrainJudging},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h := newHarness(t)
			h.must(two...)
			fx, err := h.step(c.ev)
			if err != nil {
				t.Fatal(err)
			}
			if got := h.s.Trains["t1"].State; got != c.want || !cancels(fx, "t1") {
				t.Fatalf("train t1 is %s, cancelled %v; want %s, cancelled", got, cancels(fx, "t1"), c.want)
			}
			if t2 := h.s.Trains["t2"]; t2.State != TrainVoid || !cancels(fx, "t2") || h.s.Lines["c"].State != LineWaiting {
				t.Fatalf("the train behind is %s (cancelled %v), its line %s", t2.State, cancels(fx, "t2"), h.s.Lines["c"].State)
			}
			if h.s.Lines["c"].ChargedAt != nil {
				t.Fatal("a line of the voided train behind was charged")
			}
		})
	}
}

func TestTrainOneRunsOnOnASlowJob(t *testing.T) {
	h := newHarness(t)
	h.must(cat(ready("a", "b", "x", "c", "d"), testing_("t1", "a", "b", "x"), testing_("t2", "c"))...)
	fx, err := h.step(slowEarly("t1", ids("a"), "failed: e2e (a's spec)"))
	if err != nil {
		t.Fatal(err)
	}
	t1 := h.s.Trains["t1"]
	if t1.State != TrainTesting || t1.RunsOnRed == "" || cancels(fx, "t1") {
		t.Fatalf("train t1 is %s, runs on red %q, cancelled %v: want it running on", t1.State, t1.RunsOnRed, cancels(fx, "t1"))
	}
	for _, id := range []LineID{"a", "b", "x"} {
		if l := h.s.Lines[id]; l.State != LineRiding {
			t.Fatalf("line %s was judged on an early SLOW failure: %s", id, l.State)
		}
	}
	if t2 := h.s.Trains["t2"]; t2.State != TrainVoid || !cancels(fx, "t2") || h.s.Lines["c"].State != LineWaiting {
		t.Fatalf("the train behind is %s (cancelled %v), not voided at once", t2.State, cancels(fx, "t2"))
	}
	// Nothing is built behind it while it runs on: it is set aside
	// (Roland, 25 Dec), and the next train is built on trunk.
	if h.s.DecidedRed() != "" || !h.s.IsAside("t1") || len(h.s.Chain) != 0 {
		t.Fatalf("decided red in the chain: %q; aside %v; chain %v", h.s.DecidedRed(), h.s.Aside, h.s.Chain)
	}
	if _, err := h.step(assemble("t3", "d")); err != nil {
		t.Fatalf("a train built beside a train running on red: %v", err)
	}
	if t3 := h.s.Trains["t3"]; t3.BaseHead != h.s.Trunk {
		t.Fatalf("train t3 is built on %s, not trunk %s", t3.BaseHead, h.s.Trunk)
	}
	// A later reading of the same run changes nothing.
	if fx, err := h.step(slowEarly("t1", ids("a"), "failed: e2e (a's spec)")); err != nil || len(fx) != 0 {
		t.Fatalf("a second early reading: %v %v", err, fx)
	}
	// The run ends; blame reads both failed jobs and names both culprits.
	if _, err := h.step(CIFailed{Train: "t1", Blamed: ids("a", "b"), Evidence: "failed: e2e (a's spec); gotest (b's test)", Jobs: []string{"e2e", "gotest"}}); err != nil {
		t.Fatal(err)
	}
	if t1 := h.s.Trains["t1"]; t1.State != TrainFailed || t1.RunsOnRed != "" {
		t.Fatalf("train t1 at the end: %s, runs on red %q", t1.State, t1.RunsOnRed)
	}
	for id, want := range map[LineID]LineState{"a": LineReturned, "b": LineReturned, "x": LineWaiting} {
		if got := h.s.Lines[id].State; got != want {
			t.Fatalf("line %s is %s, want %s", id, got, want)
		}
	}
}

// A FAST job that fails while the first train runs on red cuts it short.
func TestTrainOneRunningOnRedFailsFastOnALaterFastJob(t *testing.T) {
	h := newHarness(t)
	h.must(cat(ready("a", "b"), testing_("t1", "a", "b"), slowEarly("t1", ids("a"), "failed: e2e"))...)
	fx, err := h.step(CIFailed{Train: "t1", Blamed: ids("a", "b"), Evidence: "failed: e2e; lint", Early: true, FailFast: true, Jobs: []string{"e2e", "lint"}})
	if err != nil {
		t.Fatal(err)
	}
	if t1 := h.s.Trains["t1"]; t1.State != TrainJudging || !cancels(fx, "t1") {
		t.Fatalf("train t1 is %s, cancelled %v", t1.State, cancels(fx, "t1"))
	}
}

func TestTrainTwoFailsFastOnAnyJobAndKeepsItsReport(t *testing.T) {
	for _, fast := range []bool{false, true} {
		h := newHarness(t)
		h.must(cat(ready("a", "c"), testing_("t1", "a"), testing_("t2", "c"))...)
		ev := slowEarly("t2", ids("c"), "failed: e2e (c's spec)")
		ev.FailFast = fast
		fx, err := h.step(ev)
		if err != nil {
			t.Fatal(err)
		}
		t2 := h.s.Trains["t2"]
		if t2.State != TrainTesting || t2.Behind == nil || t2.RunsOnRed != "" || !cancels(fx, "t2") {
			t.Fatalf("fast %v: train t2 is %s, kept %v, cancelled %v", fast, t2.State, t2.Behind, cancels(fx, "t2"))
		}
		if h.s.Trains["t1"].State != TrainTesting || cancels(fx, "t1") {
			t.Fatalf("fast %v: the train ahead was touched", fast)
		}
		// The train ahead lands: the kept report is judged.
		h.must(CIPassed{Train: "t1", Head: "h-t1"}, lazy(func(s State) Event { return verify(s, "t1") }), PushOK{Train: "t1"})
		if l := h.s.Lines["c"]; l.State != LineReturned {
			t.Fatalf("fast %v: line c is %s once its train is first", fast, l.State)
		}
	}
}
