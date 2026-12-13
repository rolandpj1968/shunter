package daemon_test

import (
	"strings"
	"testing"
	"time"

	"github.com/rolandpj1968/shunter/adapter/fake"
	"github.com/rolandpj1968/shunter/daemon"
	"github.com/rolandpj1968/shunter/state"
	"github.com/rolandpj1968/shunter/store"
)

// The hard stall (Roland, 10 Dec, coordinator #1132): while a returnee is
// back in the queue and waits for what the queue will do (here, its line
// check), no fresh train is assembled; the status says so. Back with its
// owner, it stalls nothing (Roland, 13 Dec: "especially don't stall on a
// WIP/out-of-q PR"). Past StallMax the returnee is released, the judge is
// told, and fresh trains assemble again; a restart keeps the release. The
// log holds the stall's start and end, with why.
func TestAReturneeStallsTheQueueUpToItsBound(t *testing.T) {
	r := newRigWith(t, 0, inertRules, func(r *rig) {
		r.config = func(c *daemon.Config) {
			c.PolicyName, c.ReturnsThreshold, c.StallMax = daemon.PolicyGenerational, 1, time.Hour
		}
	})
	r.open("a", "b", "c")
	r.together("a", "b")
	t1 := r.trainOf("a")
	r.w.Fail(t1, "TestB failed in b/b_test.go, a file b touches", "b")
	r.tick(time.Second)
	r.wantLine("b", state.LineReturned)
	r.wantLine("a", state.LineRiding) // b is with its owner: it stalls nothing
	if out := r.exec(daemon.Request{Cmd: "status"}); strings.Contains(out, "STALLED") {
		t.Fatalf("a returnee with its owner stalls:\n%s", out)
	}
	r.w.Pass(r.trainOf("a"))
	r.tick(time.Second)
	r.wantLine("a", state.LineLanded)

	// b, fixed, waits for its line check: it stalls the queue, and c,
	// checked and ready, waits.
	gate(r, "on", "the line checker is live")
	r.w.Change("b", func(c *fake.Change) { c.Head = "b-2" })
	r.queue("b")
	r.wantLine("b", state.LineWaiting)
	r.queue("c")
	r.exec(daemon.Request{Cmd: "checked", Args: []string{"c", string(r.state().Trunk), "c-1"}, Action: "pass"})
	r.wantLine("c", state.LineWaiting)
	if out := r.exec(daemon.Request{Cmd: "status"}); !strings.Contains(out, "STALLED by b (returned 1×, 0m of 60m)") {
		t.Fatalf("status:\n%s", out)
	}

	r.tick(30 * time.Minute)
	r.wantLine("c", state.LineWaiting)
	if out := r.exec(daemon.Request{Cmd: "status"}); !strings.Contains(out, "STALLED by b (returned 1×, 30m of 60m)") {
		t.Fatalf("status:\n%s", out)
	}

	r.tick(31 * time.Minute)
	r.wantLine("c", state.LineRiding)
	if !r.alerted("returnee b stalled the queue 60m, released: its fixer may be starved (add capacity or reprioritise)") {
		t.Fatal("the judge was not told")
	}
	if out := r.exec(daemon.Request{Cmd: "status"}); strings.Contains(out, "STALLED") {
		t.Fatalf("status:\n%s", out)
	}
	r.restart()
	r.tick(time.Second)

	recs, err := store.ReadLog(r.dir)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, rec := range recs {
		if rec.Kind == store.KindStallStart || rec.Kind == store.KindStallEnd {
			got = append(got, rec.Kind+" "+string(rec.Line)+" "+rec.Result)
		}
	}
	want := "stall-start b waiting, not ready; stall-end b released after 60m"
	if strings.Join(got, "; ") != want {
		t.Fatalf("stall records %q, want %q", got, want)
	}
}

// The returns limit (Roland, 10 Dec, coordinator #1145): a line returned
// ParkAfterReturns times no longer stalls the queue, the judge is told,
// and once it is offered again it is parked, not waiting. No deadline
// restores it; the judge's restore does, and it then rides, not parked
// again for the same returns.
func TestALineAtItsReturnsLimitIsParkedForTheJudge(t *testing.T) {
	r := newRigWith(t, 0, inertRules, func(r *rig) {
		r.config = func(c *daemon.Config) {
			c.PolicyName, c.ReturnsThreshold, c.StallMax, c.ParkAfterReturns = daemon.PolicyGenerational, 1, time.Hour, 2
			c.Park = time.Minute
		}
	})
	r.open("a", "b")
	r.together("a", "b")
	r.w.Fail(r.trainOf("a"), "TestB failed in b/b_test.go, a file b touches", "b")
	r.tick(time.Second)
	r.wantLine("b", state.LineReturned)
	r.wantLine("a", state.LineRiding) // b is with its owner: it stalls nothing
	r.w.Pass(r.trainOf("a"))
	r.tick(time.Second)
	r.wantLine("a", state.LineLanded)

	r.w.Change("b", func(c *fake.Change) { c.Head = "b-2" })
	r.queue("b")
	r.wantLine("b", state.LineRiding)
	r.w.Fail(r.trainOf("b"), "TestB failed again", "b")
	r.tick(time.Second)
	r.wantLine("b", state.LineReturned)
	if !r.alerted("line b returned 2×: its intent may be broken: rework, split or close?") {
		t.Fatal("the judge was not told of the limit")
	}

	r.w.Change("b", func(c *fake.Change) { c.Head = "b-3" })
	r.queue("b")
	r.wantLine("b", state.LineParked)
	if l := r.state().Lines["b"]; l.Park != "returns-limit-b-2" || l.Returns != 2 {
		t.Fatalf("b parked in %q with %d returns", l.Park, l.Returns)
	}
	if out := r.exec(daemon.Request{Cmd: "status"}); strings.Contains(out, "STALLED") {
		t.Fatalf("status:\n%s", out)
	}
	r.tick(time.Hour)
	r.wantLine("b", state.LineParked)

	r.exec(daemon.Request{Cmd: "restore", Args: []string{"returns-limit-b-2"}, Reason: "reworked"})
	r.tick(time.Second)
	if st := r.line("b"); st != state.LineRiding && st != state.LineWaiting {
		t.Fatalf("restored b is %s", st)
	}
	r.restart()
	r.tick(time.Second)
	if r.line("b") == state.LineParked {
		t.Fatal("b was parked again for the same returns")
	}
}

// The property of the limit (coordinator #1145): after every tick of a run
// that charges one line again and again, a line at the limit is never
// waiting and never stalls the queue: it is with its owner or parked.
func TestNoLineAtItsReturnsLimitWaitsOrStalls(t *testing.T) {
	const limit = 3
	r := newRigWith(t, 0, inertRules, func(r *rig) {
		r.config = func(c *daemon.Config) {
			c.PolicyName, c.ReturnsThreshold, c.StallMax, c.ParkAfterReturns = daemon.PolicyGenerational, 1, time.Hour, limit
		}
	})
	r.open("a")
	check := func() {
		t.Helper()
		l := r.state().Lines["a"]
		if l == nil || l.Returns < limit {
			return
		}
		if l.State == state.LineWaiting || l.State == state.LineRiding {
			t.Fatalf("a with %d returns is %s", l.Returns, l.State)
		}
		if out := r.exec(daemon.Request{Cmd: "status"}); strings.Contains(out, "STALLED") {
			t.Fatalf("a at its limit stalls:\n%s", out)
		}
	}
	for i := 1; i <= limit+1; i++ {
		if i > 1 {
			r.w.Change("a", func(c *fake.Change) { c.Head = state.Head("a-" + strings.Repeat("x", i)) })
		}
		r.queue("a")
		check()
		if r.line("a") != state.LineRiding {
			break
		}
		r.w.Fail(r.trainOf("a"), "TestA failed", "a")
		r.tick(time.Second)
		check()
	}
	if l := r.state().Lines["a"]; l.State != state.LineParked || l.Returns != limit {
		t.Fatalf("a is %s with %d returns, want parked at %d", l.State, l.Returns, limit)
	}
}
