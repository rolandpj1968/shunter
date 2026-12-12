package daemon_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/rolandpj1968/shunter/adapter"
	"github.com/rolandpj1968/shunter/adapter/fake"
	"github.com/rolandpj1968/shunter/daemon"
	"github.com/rolandpj1968/shunter/state"
)

// inConflict leaves line id waiting in conflict with trunk: its check found
// the conflict, and the runner's rebase is held in flight, as a slow or
// failing hook holds it. It returns the release of the rebase.
func (r *rig) inConflict(id string) (release func()) {
	r.t.Helper()
	release = r.w.Block("rebase")
	r.exec(daemon.Request{Cmd: "checked", Args: []string{id, "T0", id + "-1"}, Action: "conflict", Reason: "x.go"})
	if l := r.state().Lines[state.LineID(id)]; l.State != state.LineWaiting || l.Conflict == "" {
		r.t.Fatalf("line %s is %s, conflict %q: want waiting in conflict", id, l.State, l.Conflict)
	}
	return release
}

// Issue 86: a waiting line in conflict with trunk joins no train, so the
// builder never reads its heads. The runner's periodic look reads them: the
// owner's fix re-keys the line (row L39), its conflict ends, and it rides at
// the new head, keeping its age, its count and its priority. The late answer
// of the rebase asked for at the old head sends nothing back.
func TestALineInConflictPickedUpAtItsFixedHead(t *testing.T) {
	r := newRig(t)
	r.open("a", "b")
	r.exec(daemon.Request{Cmd: "pause", Reason: "check before any train"})
	r.queue("a")
	r.queue("b")
	release := r.inConflict("a")
	r.exec(daemon.Request{Cmd: "priority", Args: []string{"a"}, Reason: "keep its place", Until: "4h"})
	before := *r.state().Lines["a"]

	r.push("a", "a-2")
	r.tick(2 * time.Minute)
	a := r.state().Lines["a"]
	switch {
	case a.State != state.LineWaiting || a.Changes[0].Head != "a-2":
		t.Fatalf("line a is %s at %s, want waiting at a-2\n%s", a.State, a.Changes[0].Head, r.exec(daemon.Request{Cmd: "status"}))
	case a.Conflict != "":
		t.Fatalf("the conflict at the old head outlived the push: %q", a.Conflict)
	case a.Seq != before.Seq || a.Count != before.Count || a.Priority == nil:
		t.Fatalf("line a lost its age: seq %d (was %d), count %d (was %d), priority %v", a.Seq, before.Seq, a.Count, before.Count, a.Priority)
	}
	release()
	r.tick(time.Second)
	if l := r.state().Lines["a"]; l.State != state.LineWaiting || l.Changes[0].Head != "a-2" {
		t.Fatalf("the rebase of the old head moved line a: %s at %s", l.State, l.Changes[0].Head)
	}
	r.exec(daemon.Request{Cmd: "resume"})
	for i := 0; i < 5; i++ {
		for _, id := range []string{"a", "b"} {
			if l := r.state().Lines[state.LineID(id)]; l.State == state.LineRiding {
				r.w.Pass(l.Train)
			}
		}
		r.tick(time.Second)
	}
	r.wantLine("a", state.LineLanded)
	r.wantLine("b", state.LineLanded)
	if h := r.state().Lines["a"].Changes[0].Head; h != "a-2" {
		t.Fatalf("line a landed at %s, want a-2", h)
	}
}

// A line that waits for the chain to change (row L41) joins no train either:
// a push to it is read while the train ahead still rides, and ends the wait.
func TestALineWaitingForTheChainPickedUpAtItsFixedHead(t *testing.T) {
	r := newRig(t)
	n := 0
	// b at its first head conflicts with a: with any base that holds a.
	r.w.BuildHook = func(ctx context.Context, req adapter.BuildRequest) (adapter.BuildResult, error) {
		res := adapter.BuildResult{LeftOut: map[state.LineID]string{}, Conflicted: map[state.LineID]bool{}}
		for _, l := range req.Lines {
			if l.ID == "b" && l.Changes[0].Head == "b-1" && strings.Contains(string(req.Base), "a@") {
				res.LeftOut[l.ID] = "conflict in x.go, not resolved (with the train's base)"
				res.Conflicted[l.ID] = true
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
	r.tick(time.Second)
	before := *r.state().Lines["b"]
	if before.BlockedBy == "" || n != 1 {
		t.Fatalf("set-up: line b waits on %q after %d leave-outs", before.BlockedBy, n)
	}
	r.push("b", "b-2")
	r.tick(2 * time.Minute)
	b := r.state().Lines["b"]
	if b.Changes[0].Head != "b-2" || b.BlockedBy != "" || b.Seq != before.Seq || b.Count != before.Count {
		t.Fatalf("line b: at %s, waits on %q, seq %d (was %d), count %d (was %d)", b.Changes[0].Head, b.BlockedBy, b.Seq, before.Seq, b.Count, before.Count)
	}
	if b.State != state.LineRiding {
		t.Fatalf("line b is %s, want riding behind line a at its fixed head", b.State)
	}
	if n != 1 {
		t.Fatalf("line b was left out %d times, want once", n)
	}
}

// Issue 86, the offer: a producer offers a line again after a push. A line
// in the queue at other heads is re-keyed at the new ones, not refused as
// already present, keeping its age; the gate reads it at the new heads
// first, and a refusal there leaves it as it was. An offer at its recorded
// heads is refused as before.
func TestAnOfferAtANewHeadReKeysAWaitingLine(t *testing.T) {
	r := newRig(t)
	r.open("a", "b")
	r.exec(daemon.Request{Cmd: "pause", Reason: "check before any train"})
	r.queue("a")
	r.queue("b")
	release := r.inConflict("a")
	defer release()
	before := *r.state().Lines["a"]

	if err := r.execErr(daemon.Request{Cmd: "queue", Args: []string{"a"}}); !strings.Contains(err, "already present") {
		t.Fatalf("an offer at the recorded head: %q, want already present", err)
	}
	r.push("a", "a-2")
	out := r.exec(daemon.Request{Cmd: "queue", Args: []string{"a"}})
	if !strings.Contains(out, "re-keyed") {
		t.Fatalf("an offer at a new head answered %q", out)
	}
	a := r.state().Lines["a"]
	switch {
	case a.State != state.LineWaiting || a.Changes[0].Head != "a-2" || a.Conflict != "":
		t.Fatalf("line a is %s at %s, conflict %q; want waiting at a-2, no conflict", a.State, a.Changes[0].Head, a.Conflict)
	case a.Seq != before.Seq || a.Count != before.Count || a.Owner != before.Owner:
		t.Fatalf("line a: seq %d (was %d), count %d (was %d), owner %q (was %q)", a.Seq, before.Seq, a.Count, before.Count, a.Owner, before.Owner)
	}
	if err := r.execErr(daemon.Request{Cmd: "queue", Args: []string{"a"}}); !strings.Contains(err, "already present") {
		t.Fatalf("a second offer at the same head: %q, want already present", err)
	}

	// The gate still runs on the new head: a change it refuses is not
	// taken, and the line stays at the heads it has.
	r.w.Change("a", func(c *fake.Change) { c.Head, c.Approved = "a-3", false })
	if err := r.execErr(daemon.Request{Cmd: "queue", Args: []string{"a"}}); !strings.Contains(err, "refused at the gate") {
		t.Fatalf("an offer the gate refuses: %q", err)
	}
	if a := r.state().Lines["a"]; a.State != state.LineWaiting || a.Changes[0].Head != "a-2" {
		t.Fatalf("a refused offer moved line a: %s at %s", a.State, a.Changes[0].Head)
	}

	// An offer of other changes under the line's name is no re-key.
	r.open("c")
	if err := r.execErr(daemon.Request{Cmd: "queue", Args: []string{"b", "c"}}); !strings.Contains(err, "already present") {
		t.Fatalf("an offer with another change: %q, want already present", err)
	}
}
