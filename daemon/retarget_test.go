package daemon_test

import (
	"context"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/rolandpj1968/shunter/adapter"
	"github.com/rolandpj1968/shunter/daemon"
	"github.com/rolandpj1968/shunter/state"
)

// A line stacked on a line that lands is re-targeted onto trunk in place
// (row L42) once the forge has its pull request on trunk, whichever comes
// first, the landing's record or the forge's move. It keeps its age, its
// count and its green line check, is never made stale for it, and rides with
// no new check. Seen live: the line went stale ("it targets trunk on the
// forge, not a change of line a"), and was withdrawn and offered again as a
// new line, which lost its check and waited half an hour for another.
func TestALineWhoseBaseLandsIsRetargetedAndKeepsItsCheck(t *testing.T) {
	r := newRig(t)
	gate(r, "on", "line checks")
	r.open("a")
	r.stack("b", "a")
	r.queue("a")
	r.exec(daemon.Request{Cmd: "checked", Args: []string{"a", "T0", "a-1"}, Action: "pass"})
	ta := r.trainOf("a")
	// b waits behind a, checked with a beneath it; the pause keeps it from
	// riding behind a, so that it is still waiting when a lands.
	r.exec(daemon.Request{Cmd: "pause", Reason: "hold the stack back"})
	r.queue("b")
	r.exec(daemon.Request{Cmd: "checked", Args: []string{"b", "T0", "b-1"}, Action: "pass"})
	before := *r.state().Lines["b"]
	if before.Base != "a" || !before.CheckCurrent() {
		t.Fatalf("b on %q, checked %v", before.Base, before.CheckCurrent())
	}
	r.w.Pass(ta)
	r.tick(time.Second)
	r.wantLine("a", state.LineLanded)

	// The forge still has b on a's branch: b stays stacked on the landed
	// a, and is not stale.
	r.tick(time.Minute)
	if b := r.state().Lines["b"]; b.Base != "a" || b.Stale != "" {
		t.Fatalf("b on %q, stale %q, before the forge moved it", b.Base, b.Stale)
	}
	// The forge moves b onto trunk, as it does when a's branch goes: the
	// next reading re-targets it, and does not make it stale.
	if err := r.w.Retarget(r.ctx, "b"); err != nil {
		t.Fatal(err)
	}
	r.tick(time.Minute)
	b := r.state().Lines["b"]
	switch {
	case b.State != state.LineWaiting || b.Base != "" || b.Cause != state.CauseRetarget:
		t.Fatalf("b is %s on %q (%s), want waiting on trunk, re-targeted\n%s", b.State, b.Base, b.Cause, daemon.Status(r.state(), nil))
	case b.Stale != "":
		t.Fatalf("b is stale: %q", b.Stale)
	case b.Seq != before.Seq || b.Count != before.Count:
		t.Fatalf("b is age %d count %d, was %d %d", b.Seq, b.Count, before.Seq, before.Count)
	case !b.CheckCurrent() || !slices.Equal(b.Checked, before.Checked) || b.CheckedOn != before.CheckedOn:
		t.Fatalf("b's check is %v on %s, was %v on %s", b.Checked, b.CheckedOn, before.Checked, before.CheckedOn)
	}
	if n := r.w.NoticesTo("owner", "stale"); len(n) != 0 {
		t.Fatalf("b's owner was told it is stale: %v", n)
	}
	if st := r.exec(daemon.Request{Cmd: "status"}); strings.Contains(st, "STALE") {
		t.Fatalf("status shows a stale line:\n%s", st)
	}

	// The re-target is in the log: a replay gives the same line.
	want := r.state().Lines["b"]
	r.restart()
	if got := r.state().Lines["b"]; !reflect.DeepEqual(got, want) {
		t.Fatalf("after replay b is\n%+v\nwant\n%+v", got, want)
	}

	// shunter#77: it keeps a's head as offered, and its build is given it,
	// so that only b's own commits are replayed if a landed as new ones.
	if got := r.state().Lines["b"].Landed; !slices.Equal(got, []state.Head{"a-1"}) {
		t.Fatalf("b kept its landed base's heads %v, want [a-1]", got)
	}
	var given []adapter.BuildLine
	r.w.BuildHook = func(_ context.Context, req adapter.BuildRequest) (adapter.BuildResult, error) {
		given = append(given, req.Lines...)
		return adapter.BuildResult{}, nil
	}

	// It rides on its green check: no new check is asked for.
	r.exec(daemon.Request{Cmd: "resume"})
	tb := r.trainOf("b")
	if len(given) != 1 || given[0].Upstream != "a-1" || !slices.Equal(given[0].Bases, []state.Head{"a-1"}) {
		t.Fatalf("b's build was given %+v, want it after a's head a-1", given)
	}
	if base := r.train(tb).BaseHead; base != r.state().Trunk {
		t.Fatalf("b rides %s on %s, not on trunk %s", tb, base, r.state().Trunk)
	}
	r.w.Pass(tb)
	r.tick(time.Second)
	r.wantLine("b", state.LineLanded)
}

// The forge moves the line onto trunk as its base lands, before the runner
// may have recorded the landing: the line is never made stale on the way.
func TestALineMovedOnTheForgeAsItsBaseLandsIsNotMadeStale(t *testing.T) {
	r := newRig(t)
	r.open("a")
	r.stack("b", "a")
	r.queue("a")
	ta := r.trainOf("a")
	r.exec(daemon.Request{Cmd: "pause", Reason: "hold the stack back"})
	r.queue("b")
	// The forge moves b onto trunk the moment a lands, as it does when a's
	// branch goes, perhaps before the runner has recorded the landing.
	r.w.AfterPush = func(ctx context.Context) error { return r.w.Retarget(ctx, "b") }
	r.w.Pass(ta)
	r.tick(time.Second)
	r.wantLine("a", state.LineLanded)
	r.tick(time.Minute)
	if b := r.state().Lines["b"]; b.Base != "" || b.Stale != "" {
		t.Fatalf("b on %q, stale %q", b.Base, b.Stale)
	}
	if n := r.w.NoticesTo("owner", "stale"); len(n) != 0 {
		t.Fatalf("b's owner was told it is stale: %v", n)
	}
}

// A line whose base fails is not re-targeted: it goes back with its base,
// uncharged, as before (L24), even with the forge's pull request on trunk.
func TestALineWhoseBaseFailsIsNotRetargeted(t *testing.T) {
	r := newRig(t)
	r.open("a")
	r.stack("b", "a")
	r.queue("a")
	ta := r.trainOf("a")
	r.exec(daemon.Request{Cmd: "pause", Reason: "hold the stack back"})
	r.queue("b")
	if err := r.w.Retarget(r.ctx, "b"); err != nil {
		t.Fatal(err)
	}
	r.w.Fail(ta, "TestA failed in a/a_test.go", "a")
	r.tick(time.Second)
	r.tick(time.Minute)
	b := r.state().Lines["b"]
	if b.State != state.LineReturned || b.Cause != state.CauseBaseLost || b.Base != "a" {
		t.Fatalf("b is %s (%s) on %q, want returned uncharged on a", b.State, b.Cause, b.Base)
	}
}
