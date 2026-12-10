package daemon_test

import (
	"strings"
	"testing"
	"time"

	"github.com/rolandpj1968/shunter/daemon"
	"github.com/rolandpj1968/shunter/state"
	"github.com/rolandpj1968/shunter/store"
)

// The hard stall (Roland, 10 Dec, coordinator #1132): while a returnee is
// back with its owner, no fresh train is assembled; the status says so.
// Past StallMax the returnee is released, the judge is told, and fresh
// trains assemble again; a restart keeps the release. The log holds the
// stall's start and end, with why.
func TestAReturneeStallsTheQueueUpToItsBound(t *testing.T) {
	r := newRigWith(t, 0, inertRules, func(r *rig) {
		r.config = func(c *daemon.Config) {
			c.PolicyName, c.ReturnsThreshold, c.StallMax = daemon.PolicyGenerational, 1, time.Hour
		}
	})
	r.open("a", "b")
	r.together("a", "b")
	t1 := r.trainOf("a")
	r.w.Fail(t1, "TestB failed in b/b_test.go, a file b touches", "b")
	r.tick(time.Second)
	r.wantLine("b", state.LineReturned)
	r.wantLine("a", state.LineWaiting)
	if out := r.exec(daemon.Request{Cmd: "status"}); !strings.Contains(out, "STALLED by b (returned 1×, 0s of 1h0m0s)") {
		t.Fatalf("status:\n%s", out)
	}

	r.tick(30 * time.Minute)
	r.wantLine("a", state.LineWaiting)
	if out := r.exec(daemon.Request{Cmd: "status"}); !strings.Contains(out, "STALLED by b (returned 1×, 30m0s of 1h0m0s)") {
		t.Fatalf("status:\n%s", out)
	}

	r.tick(31 * time.Minute)
	r.wantLine("a", state.LineRiding)
	if !r.alerted("returnee b stalled the queue 1h0m0s, released") {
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
	want := "stall-start b returned to its owner; stall-end b released after 1h0m0s"
	if strings.Join(got, "; ") != want {
		t.Fatalf("stall records %q, want %q", got, want)
	}
}
