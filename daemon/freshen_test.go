package daemon_test

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/rolandpj1968/shunter/adapter"
	"github.com/rolandpj1968/shunter/daemon"
	"github.com/rolandpj1968/shunter/state"
	"github.com/rolandpj1968/shunter/tier"
)

// freshRig is a rig with freshening on: a green older than 4h, with trunk
// moved since (a line with no green at all counts as moved), is freshened
// by the "regenerate" and "build" steps, max at a time.
func freshRig(t *testing.T, max int) *rig {
	return newRigWith(t, 0, tier.Rules{}, func(r *rig) {
		r.config = func(c *daemon.Config) {
			c.FreshenAfter, c.FreshenMax, c.FreshenSteps = 4*time.Hour, max, []string{"regenerate", "build"}
			// The trains in the chain test for as long as the test needs.
			c.CI = 100 * time.Hour
		}
	})
}

// fullChain rides a and b in two trains, filling the chain (depth 2), and
// queues the rest, which wait for the next train.
func fullChain(r *rig, waiting ...string) (state.TrainID, state.TrainID) {
	r.t.Helper()
	r.open(append([]string{"a", "b"}, waiting...)...)
	r.queue("a")
	t1 := r.trainOf("a")
	r.queue("b")
	t2 := r.trainOf("b")
	if t1 == t2 {
		r.t.Fatal("a and b rode one train")
	}
	for _, id := range waiting {
		r.queue(id)
	}
	return t1, t2
}

func freshens(r *rig) int {
	return r.w.Count("freshen", true)
}

// PROTOCOL.md §5.4, "Freshening an aged line": while the chain is full, a
// line the next train would take, old against a trunk that has moved, is
// freshened once, onto trunk, by the configured steps only, and pushes
// nothing; its pass is kept and shown, and it boards as before.
func TestAnAgedLineIsFreshenedBeforeItBoards(t *testing.T) {
	r := freshRig(t, 1)
	t1, _ := fullChain(r, "c")
	r.tick(time.Hour)
	if n := freshens(r); n != 0 {
		t.Fatalf("%d freshens of a line an hour old", n)
	}
	r.tick(4 * time.Hour)
	if n := freshens(r); n != 1 {
		t.Fatalf("%d freshens, want 1\n%s", n, daemon.Status(r.state(), nil))
	}
	got := r.w.Freshened[0]
	if got.Line.ID != "c" || got.Trunk != r.state().Trunk || !slices.Equal(got.Steps, []string{"regenerate", "build"}) {
		t.Fatalf("freshened %+v", got)
	}
	c := r.state().Lines["c"]
	if !c.FreshCurrent() || c.FreshenedOn != r.state().Trunk || c.Changes[0].Head != "c-1" {
		t.Fatalf("c: fresh %v on %s, at %s", c.Freshened, c.FreshenedOn, c.Changes[0].Head)
	}
	if st := daemon.Status(r.state(), nil); !strings.Contains(st, "fresh at "+string(r.state().Trunk)) {
		t.Fatalf("status does not show the freshen:\n%s", st)
	}
	// Fresh against this trunk: not again, however old.
	r.tick(5 * time.Hour)
	if n := freshens(r); n != 1 {
		t.Fatalf("%d freshens of a line fresh on trunk", n)
	}
	r.w.Pass(t1)
	r.tick(time.Second)
	r.wantLine("c", state.LineRiding)
}

// A green on trunk as it is now is not freshened, however old: develop has
// not moved since the check.
func TestAGreenOnTheTrunkOfNowIsNotFreshened(t *testing.T) {
	r := freshRig(t, 1)
	fullChain(r, "c")
	r.exec(daemon.Request{Cmd: "checked", Args: []string{"c", "T0", "c-1"}, Action: "pass"})
	r.tick(10 * time.Hour)
	if n := freshens(r); n != 0 {
		t.Fatalf("%d freshens of a line green on trunk", n)
	}
}

// Off by default: nothing is freshened, however old.
func TestFreshenIsOffByDefault(t *testing.T) {
	r := newRig(t)
	fullChain(r, "c")
	r.tick(24 * time.Hour)
	if n := freshens(r); n != 0 {
		t.Fatalf("%d freshens with freshening off", n)
	}
}

// A failed freshen sends the line back to its owner as a red line check
// does: charged by the pre-flight, not by a train, and it does not board
// until it is pushed and offered again.
func TestAFailedFreshenReturnsTheLineToItsOwner(t *testing.T) {
	r := freshRig(t, 1)
	t1, _ := fullChain(r, "c")
	r.w.Freshens["c"] = adapter.FreshenResult{Failed: true, Evidence: "pre-flight step build failed: TestEveryTimeColumnIsClassified: settlement_shares.asked_at\nit passes on trunk alone"}
	r.tick(5 * time.Hour)
	r.wantLine("c", state.LineReturned)
	c := r.state().Lines["c"]
	if c.Cause != state.CauseCharged || c.Returns != 1 || c.TrainReturns != 0 || c.ChargedBy.Checker != state.CheckerPreflight {
		t.Fatalf("c: cause %s, returns %d, train returns %d, by %v", c.Cause, c.Returns, c.TrainReturns, c.ChargedBy)
	}
	if told := r.w.NoticesTo("owner", "freshen: "); len(told) != 1 || !strings.Contains(told[0].Msg, "asked_at") {
		t.Fatalf("owner notices %+v", r.w.Notices)
	}
	r.w.Pass(t1)
	r.tick(time.Second)
	r.wantLine("c", state.LineReturned)
}

// A conflict with trunk goes the way of a line check's: the runner's
// rebase, and back to the owner, uncharged, when it needs a person.
func TestAFreshenConflictGoesToTheRebaseThenTheOwner(t *testing.T) {
	r := freshRig(t, 1)
	fullChain(r, "c")
	r.w.Freshens["c"] = adapter.FreshenResult{Conflict: "conflict in internal/x.go, not resolved"}
	r.tick(5 * time.Hour)
	r.wantLine("c", state.LineReturned)
	if c := r.state().Lines["c"]; c.Cause != state.CauseConflict || c.Returns != 0 {
		t.Fatalf("c: cause %s, returns %d", c.Cause, c.Returns)
	}
	if len(r.w.Rebased) != 1 || r.w.Rebased[0].ID != "c" {
		t.Fatalf("rebases asked: %+v", r.w.Rebased)
	}
}

// At most freshen_max_running at once, and only lines the next train would
// take: a line being freshened shows it, and rides in no train.
func TestFreshensAreRateLimitedToTheNextTrain(t *testing.T) {
	r := freshRig(t, 1)
	t1, _ := fullChain(r, "c", "d")
	release := r.w.Block("freshen")
	r.tick(5 * time.Hour)
	s := r.state()
	if got := s.Freshenings(); len(got) != 1 || got[0] != "c" {
		t.Fatalf("freshening %v, want [c], the oldest", got)
	}
	if st := daemon.Status(s, nil); !strings.Contains(st, "freshening onto") {
		t.Fatalf("status does not show the freshen in flight:\n%s", st)
	}
	release()
	r.tick(time.Second)
	if n := freshens(r); n != 2 {
		t.Fatalf("%d freshens, want 2: c, then d", n)
	}
	// A train that can be assembled ends a freshen in flight: its line
	// boards as it is, and nothing waits for the freshen.
	r.open("e")
	r.queue("e")
	release = r.w.Block("freshen")
	defer release()
	r.tick(5 * time.Hour)
	if got := r.state().Freshenings(); len(got) != 1 {
		t.Fatalf("freshening %v", got)
	}
	r.w.Pass(t1)
	r.tick(time.Second)
	s = r.state()
	if len(s.Freshenings()) != 0 {
		t.Fatalf("a freshen outlived the assembly: %v", s.Freshenings())
	}
	for _, id := range []string{"c", "d", "e"} {
		if l := s.Lines[state.LineID(id)]; l.State != state.LineRiding {
			t.Fatalf("line %s is %s: the train did not take it\n%s", id, l.State, daemon.Status(s, nil))
		}
	}
}

// A line stacked on a base that has not landed is not freshened.
func TestAStackedLineIsNotFreshenedBeforeItsBase(t *testing.T) {
	r := freshRig(t, 2)
	r.open("a", "b")
	r.w.Open("s", "s-1", "a")
	r.queue("a")
	r.queue("b")
	r.queue("s")
	r.tick(5 * time.Hour)
	for _, f := range r.w.Freshened {
		if f.Line.ID == "s" {
			t.Fatal("a line was freshened before its base landed")
		}
	}
}
