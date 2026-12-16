package daemon_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/rolandpj1968/shunter/adapter"
	"github.com/rolandpj1968/shunter/daemon"
	"github.com/rolandpj1968/shunter/state"
	"github.com/rolandpj1968/shunter/tier"
)

// A line left out of a train built on the train ahead, which the builder
// found in conflict with trunk alone, does not wait for that train (row
// L46): it goes to the rebase and, that failing, back to its owner, once,
// while the train ahead still rides. Seen live: with a train always ahead,
// two lines in conflict with trunk were left out behind one train after
// another for three hours, with no rebase asked and no return to their
// owners, until the chain happened to be empty.
func TestATrunkConflictFoundBehindATrainGoesBackAtOnce(t *testing.T) {
	r := newRig(t)
	n := 0
	var sawTrunk bool
	r.w.BuildHook = func(ctx context.Context, req adapter.BuildRequest) (adapter.BuildResult, error) {
		res := adapter.BuildResult{LeftOut: map[state.LineID]string{}, Conflicted: map[state.LineID]bool{}, ConflictedTrunk: map[state.LineID]bool{}}
		for _, l := range req.Lines {
			if l.ID == "b" {
				res.LeftOut[l.ID] = "conflict in x.go, not resolved (with the train's base); alone it does not merge onto trunk either"
				res.Conflicted[l.ID], res.ConflictedTrunk[l.ID] = true, true
				sawTrunk = req.Trunk != "" && req.Trunk != req.Base
				n++
			}
		}
		return res, nil
	}
	r.open("a", "b")
	r.queue("a")
	r.tick(time.Second)
	r.wantLine("a", state.LineRiding)
	r.queue("b")
	for i := 0; i < 6; i++ {
		r.tick(time.Second)
	}
	r.wantLine("a", state.LineRiding)
	b := r.state().Lines["b"]
	if !sawTrunk {
		t.Fatal("the build behind the train ahead was not given trunk to try the line on")
	}
	if n != 1 {
		t.Fatalf("line b was left out %d times, want once", n)
	}
	if b.BlockedBy != "" {
		t.Fatalf("line b waits on train %q for a conflict that is with trunk", b.BlockedBy)
	}
	if b.State != state.LineReturned || b.Cause != state.CauseConflict || len(b.ChargedAt) != 0 || b.Count != 0 {
		t.Fatalf("line b is %s (%s), charged at %v, count %d; want returned (%s), uncharged, no cycle counted", b.State, b.Cause, b.ChargedAt, b.Count, state.CauseConflict)
	}
}

// The watch on stuck lines (L3): a starving line that trains keep leaving
// out rides first and lands by no train, and no row ends that. The judge is
// told once it has been left out of as many trains running as make a line
// starve, and again at each one after. Nothing is done to the line.
func TestAStarvingLineStillLeftOutIsRaised(t *testing.T) {
	r := newRigWith(t, 0, tier.Rules{}, func(r *rig) {
		r.config = func(c *daemon.Config) { c.StarveCycles = 3 }
	})
	// Line b fits no train that holds line a: beside it, or behind it.
	r.w.BuildHook = func(ctx context.Context, req adapter.BuildRequest) (adapter.BuildResult, error) {
		res := adapter.BuildResult{LeftOut: map[state.LineID]string{}, Conflicted: map[state.LineID]bool{}}
		for i, l := range req.Lines {
			switch {
			case l.ID != "b":
			case i > 0:
				res.LeftOut[l.ID] = "conflict in x.go, not resolved (with a line before it in the train)"
			case strings.Contains(string(req.Base), "a@"):
				res.LeftOut[l.ID] = "conflict in x.go, not resolved (with the train's base); alone it merges onto trunk"
				res.Conflicted[l.ID] = true
			}
		}
		return res, nil
	}
	r.open("a", "b")
	r.queue("a")
	r.tick(time.Second)
	r.wantLine("a", state.LineRiding)
	r.queue("b")
	r.tick(time.Second)
	if b := r.state().Lines["b"]; b.LeftOuts != 1 || b.BlockedBy == "" {
		t.Fatalf("line b: left out %d times running, waits on %q; want once, on the train of line a", b.LeftOuts, b.BlockedBy)
	}
	if len(r.w.NoticesTo("judge", "line b is starving and stuck")) != 0 {
		t.Fatal("the judge was told of a line left out once")
	}
	// The train ahead ends without landing: lines a and b ride again, b
	// behind a, and is left out of that train, and of the next behind it.
	r.exec(daemon.Request{Cmd: "cancel", Args: []string{string(r.trainOf("a"))}, Action: "requeue", Reason: "again"})
	for i := 0; i < 4; i++ {
		r.tick(time.Second)
	}
	b := r.state().Lines["b"]
	if b.State != state.LineWaiting || b.LeftOuts != 3 {
		t.Fatalf("line b is %s, left out %d times running; want waiting, three", b.State, b.LeftOuts)
	}
	if !r.alerted("line b is starving and stuck: 3 trains running have left it out") {
		t.Fatal("the judge was not told of a starving line that is still left out")
	}
	r.wantLine("a", state.LineRiding)
}

// The attention the protocol assumes of an owner (P4) can't be forced, so
// its absence is shown: a line that went back uncharged for a conflict with
// trunk and has stayed with its owner is told to the judge, as a charged
// line is, each owner period that passes. Nothing is done to the line.
func TestALineBackForAConflictLongWithItsOwnerIsRaised(t *testing.T) {
	r := newRig(t)
	r.open("a")
	r.exec(daemon.Request{Cmd: "pause", Reason: "check before any train"})
	r.exec(daemon.Request{Cmd: "queue", Args: []string{"a"}, Actor: "alice"})
	r.conflictBack("a")
	r.tick(13 * time.Hour)
	if !r.alerted("line a went back for a conflict with trunk") {
		t.Fatal("the judge was not told of a line long with its owner for a conflict")
	}
	got := r.w.NoticesTo("judge", "line a went back for a conflict with trunk")
	if len(got) == 0 || !strings.Contains(got[0].Msg, "still with its owner (alice), not offered again") {
		t.Fatalf("the alert does not name the owner: %v", got)
	}
	r.wantLine("a", state.LineReturned)
}
