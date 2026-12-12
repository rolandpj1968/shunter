package daemon_test

import (
	"strings"
	"testing"
	"time"

	"github.com/rolandpj1968/shunter/adapter/fake"
	"github.com/rolandpj1968/shunter/daemon"
	"github.com/rolandpj1968/shunter/state"
)

// TestAChargedLineWhoseChangeClosedLeavesTheQueue: a charged line whose
// change its owner closed without landing is dropped (L45), with the change
// named, and the judge is no longer told that it waits on its owner. A
// charged line whose change is still open is still raised.
func TestAChargedLineWhoseChangeClosedLeavesTheQueue(t *testing.T) {
	r := newRig(t)
	r.open("a", "b", "c")
	r.together("a", "b", "c")
	r.w.Fail(r.trainOf("a"), "TestA failed in a/a_test.go and b/b_test.go", "a", "b")
	r.tick(time.Second)
	r.wantLine("a", state.LineReturned)
	r.wantLine("b", state.LineReturned)

	r.w.Change("a", func(c *fake.Change) { c.Open = false })
	r.tick(time.Hour)
	a := r.state().Lines["a"]
	if a.State != state.LineDropped || a.Cause != state.CauseClosed || !strings.Contains(a.Reason, "change a was closed on the forge without landing") {
		t.Fatalf("a is %s (%s: %q), not dropped for its closed change", a.State, a.Cause, a.Reason)
	}
	r.wantLine("b", state.LineReturned)

	r.tick(13 * time.Hour)
	r.tick(13 * time.Hour)
	if !r.alerted("line b was charged") {
		t.Fatal("the judge was not told of b, charged and still with its owner")
	}
	if n := r.w.NoticesTo("judge", "line a was charged"); len(n) > 0 {
		t.Fatalf("the judge was told of a after its change closed: %v", n)
	}
}

// TestAWaitingLineWhoseChangeClosedLeavesTheQueue: a waiting or parked line
// whose change is closed unlanded is dropped and rides no train (L43, L44);
// a line stacked on it goes back, uncharged (L24); one whose change merged
// by hand is dropped too, as landed by another way.
func TestAWaitingLineWhoseChangeClosedLeavesTheQueue(t *testing.T) {
	r := newRig(t)
	r.open("a", "c", "d")
	r.queue("c")
	r.exec(daemon.Request{Cmd: "cancel", Args: []string{"c"}, Action: "park", Reason: "wait for the fix", Until: "landed:fix"})
	r.wantLine("c", state.LineParked)
	r.exec(daemon.Request{Cmd: "pause", Reason: "look at the lines"})
	r.queue("a")
	r.stack("b", "a")
	r.queue("b")
	r.queue("d")
	r.wantLine("a", state.LineWaiting)
	r.wantLine("b", state.LineWaiting)
	r.wantLine("d", state.LineWaiting)

	r.w.Change("a", func(c *fake.Change) { c.Open = false })
	r.w.Change("c", func(c *fake.Change) { c.Open = false })
	r.w.Change("d", func(c *fake.Change) { c.Open, c.Landed = false, true })
	r.tick(time.Hour)
	for _, id := range []state.LineID{"a", "c"} {
		if l := r.state().Lines[id]; l.State != state.LineDropped || l.Cause != state.CauseClosed {
			t.Fatalf("%s is %s (%s), not dropped for its closed change", id, l.State, l.Cause)
		}
	}
	if b := r.state().Lines["b"]; b.State != state.LineReturned || b.Cause != state.CauseBaseLost {
		t.Fatalf("b, stacked on a, is %s (%s)", b.State, b.Cause)
	}
	if l := r.state().Lines["d"]; l.State != state.LineDropped || !strings.Contains(l.Reason, "landed by another way") {
		t.Fatalf("d, merged by hand, is %s (%q)", l.State, l.Reason)
	}
}

// TestAChargedLineWhoseChangeLandedInAnotherLineLeavesTheQueue: a charged
// line whose change was offered again in another line, which landed, is
// dropped once the forge reads its change closed and landed; it no longer
// waits on its owner.
func TestAChargedLineWhoseChangeLandedInAnotherLineLeavesTheQueue(t *testing.T) {
	r := newRig(t)
	r.open("a", "b")
	r.together("a", "b")
	r.w.Fail(r.trainOf("a"), "TestA failed in a/a_test.go", "a")
	r.tick(time.Second)
	r.wantLine("a", state.LineReturned)
	r.w.Change("a", func(c *fake.Change) { c.Open, c.Landed = false, true })
	r.tick(time.Hour)
	a := r.state().Lines["a"]
	if a.State != state.LineDropped || a.Cause != state.CauseClosed || !strings.Contains(a.Reason, "landed by another way") {
		t.Fatalf("a is %s (%s: %q)", a.State, a.Cause, a.Reason)
	}
}

// TestAHeldLineWhoseChangeClosedKeepsItsHold: nothing leaves held but its
// release; once released, the line is dropped at the next reading.
func TestAHeldLineWhoseChangeClosedKeepsItsHold(t *testing.T) {
	r := newRig(t)
	r.open("a")
	r.exec(daemon.Request{Cmd: "pause", Reason: "look at the lines"})
	r.queue("a")
	r.exec(daemon.Request{Cmd: "hold", Args: []string{"a"}, Reason: "look at it"})
	r.w.Change("a", func(c *fake.Change) { c.Open = false })
	r.tick(time.Hour)
	r.wantLine("a", state.LineHeld)
	r.exec(daemon.Request{Cmd: "release", Args: []string{"a"}})
	r.tick(time.Hour)
	r.wantLine("a", state.LineDropped)
}
