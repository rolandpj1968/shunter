package daemon_test

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/rolandpj1968/shunter/adapter"
	"github.com/rolandpj1968/shunter/daemon"
	"github.com/rolandpj1968/shunter/state"
	"github.com/rolandpj1968/shunter/tier"
)

const pwUnit = `{"file":"web/e2e/booking.spec.ts","job":"e2e (9)","kind":"playwright","project":"chromium","title":"books a room"}`

// recheckRig is a rig with the focused recheck on, under the line-check
// gate, its steps "build"; diffs are the net diff of each head.
func recheckRig(t *testing.T, diffs map[state.Head][]adapter.FileDelta) *rig {
	r := newRigWith(t, 0, tier.Rules{}, func(r *rig) {
		r.w.Diffs = diffs
		r.config = func(c *daemon.Config) {
			c.FocusedRecheck, c.FocusedNewFiles, c.FocusedMaxDelta = true, 3, 400
			c.FreshenSteps, c.Probe = []string{"build"}, true
		}
	})
	r.exec(daemon.Request{Cmd: "config", Args: []string{"require-check", "on"}, Reason: "line checks"})
	return r
}

// chargeOnce rides "a", green at a-1, in a train of one, whose CI fails
// with a unit and its failed jobs: a is charged, and offered again at a-2.
func chargeOnce(r *rig) {
	r.t.Helper()
	r.open("a")
	r.queue("a")
	r.exec(daemon.Request{Cmd: "checked", Args: []string{"a", "T0", "a-1"}, Action: "pass"})
	r.tick(time.Second)
	t1 := r.trainOf("a")
	r.w.Report(t1, adapter.Report{Outcome: adapter.Failed, Evidence: "e2e failed", Jobs: []string{"e2e (9)", "build (1)"}, Units: []string{pwUnit}})
	r.tick(time.Second)
	r.wantLine("a", state.LineReturned)
	r.push("a", "a-2")
	r.queue("a")
}

// PROTOCOL.md §5.4, "A focused recheck after a fix": a fix is checked on
// what failed: its steps freshened onto trunk in the runner's clone, then
// its units by a checker that runs probes; a pass is its green, and it
// boards.
func TestAFixGetsAFocusedRecheck(t *testing.T) {
	r := recheckRig(t, map[state.Head][]adapter.FileDelta{
		"a-1": {{Path: "web/src/booking.ts", Lines: 40}},
		"a-2": {{Path: "web/src/booking.ts", Lines: 52}, {Path: "web/src/gen/api.ts", Lines: 900}, {Path: "web/messages/fr.json", Lines: 3}},
	})
	chargeOnce(r)
	r.tick(time.Second)
	l := r.state().Lines["a"]
	if l.Recheck == nil || !l.Recheck.Focused || !strings.HasPrefix(l.Recheck.Why, "fix: ") {
		t.Fatalf("recheck %+v\n%s", l.Recheck, daemon.Status(r.state(), nil))
	}
	wantUnits := []string{pwUnit, `{"job":"build (1)","kind":"job","name":"build","shard":"1"}`}
	if !slices.Equal(l.Recheck.Units, wantUnits) || !slices.Equal(l.Recheck.Steps, []string{"build"}) {
		t.Fatalf("units %v, steps %v", l.Recheck.Units, l.Recheck.Steps)
	}
	if n := r.w.Count("freshen", true); n != 1 || !l.FreshCurrent() {
		t.Fatalf("%d freshens; fresh %v", n, l.Freshened)
	}
	if got := r.w.Freshened[0]; got.Line.ID != "a" || !slices.Equal(got.Steps, []string{"build"}) {
		t.Fatalf("freshened %+v", got)
	}
	st := daemon.Status(r.state(), nil)
	if !strings.Contains(st, "focused check: web/e2e/booking.spec.ts books a room [chromium]; job build (1); step build") {
		t.Fatalf("status does not show the focused check:\n%s", st)
	}
	// A checker that runs no probes is not given it: it is never given
	// the full check unasked.
	if out := r.exec(daemon.Request{Cmd: "claim"}); out != "" {
		t.Fatalf("a plain checker was given %q", out)
	}
	out := r.exec(daemon.Request{Cmd: "claim", Probe: true, Actor: "line-check-1"})
	js, ok := strings.CutPrefix(out, "focused ")
	if !ok {
		t.Fatalf("claim: %q", out)
	}
	var job daemon.FocusJob
	if err := json.Unmarshal([]byte(js), &job); err != nil {
		t.Fatal(err)
	}
	if job.Line != "a" || job.Trunk != "T0" || !slices.Equal(job.Heads, []state.Head{"a-2"}) || !slices.Equal(job.Units, wantUnits) ||
		len(job.Lines) != 1 || job.Lines[0].ID != "a" || job.Train != "focus-a" {
		t.Fatalf("job %+v", job)
	}
	r.exec(daemon.Request{Cmd: "checked", Args: []string{"a", "T0", "a-2"}, Action: "pass", Actor: "line-check-1"})
	r.tick(time.Second)
	r.wantLine("a", state.LineRiding)
}

// A unit that fails again sends the line back, as a red line check does,
// and what failed stays what it ran.
func TestAFocusedRecheckThatFailsChargesTheLine(t *testing.T) {
	r := recheckRig(t, map[state.Head][]adapter.FileDelta{
		"a-1": {{Path: "web/src/booking.ts", Lines: 40}},
		"a-2": {{Path: "web/src/booking.ts", Lines: 44}},
	})
	chargeOnce(r)
	r.tick(time.Second)
	r.exec(daemon.Request{Cmd: "claim", Probe: true, Actor: "line-check-1"})
	r.exec(daemon.Request{Cmd: "checked", Args: []string{"a", "T0", "a-2"}, Action: "fail", Reason: "focused recheck: fails: web/e2e/booking.spec.ts", Actor: "line-check-1"})
	l := r.state().Lines["a"]
	if l.State != state.LineReturned || l.Cause != state.CauseCharged || l.Failing == nil || l.Failing.By != "line-check" || len(l.Failing.Units) != 2 {
		t.Fatalf("a %s (%s), failing %+v", l.State, l.Cause, l.Failing)
	}
}

// A rework, and every line a rule keeps from a focused recheck, gets the
// full line check, as before.
func TestAReworkGetsTheFullCheck(t *testing.T) {
	r := recheckRig(t, map[state.Head][]adapter.FileDelta{
		"a-1": {{Path: "web/src/booking.ts", Lines: 40}},
		"a-2": {{Path: "a.go", Lines: 1}, {Path: "b.go", Lines: 1}, {Path: "c.go", Lines: 1}, {Path: "d.go", Lines: 1}},
	})
	chargeOnce(r)
	r.tick(time.Second)
	l := r.state().Lines["a"]
	if l.Recheck == nil || l.Recheck.Focused || !strings.Contains(l.Recheck.Why, "4 files outside") {
		t.Fatalf("recheck %+v", l.Recheck)
	}
	if n := r.w.Count("freshen", true); n != 0 {
		t.Fatalf("%d freshens of a rework", n)
	}
	if st := daemon.Status(r.state(), nil); !strings.Contains(st, "full check (rework: 4 files outside") {
		t.Fatalf("status:\n%s", st)
	}
	if out := r.exec(daemon.Request{Cmd: "claim", Probe: true}); out != "a T0 a-2" {
		t.Fatalf("claim: %q, want the full check", out)
	}
}

// A net diff the clone can't read is a rework; so is a line never once
// green, which never reads one.
func TestRecheckReworkRules(t *testing.T) {
	r := recheckRig(t, map[state.Head][]adapter.FileDelta{"a-2": {{Path: "x.go", Lines: 1}}})
	chargeOnce(r)
	r.tick(time.Second)
	if l := r.state().Lines["a"]; l.Recheck == nil || l.Recheck.Focused || !strings.Contains(l.Recheck.Why, "could not be read") {
		t.Fatalf("recheck %+v", l.Recheck)
	}
}

// Off by default: a line offered again after a charge is checked in full,
// and nothing is decided.
func TestFocusedRecheckIsOffByDefault(t *testing.T) {
	r := newRig(t)
	r.exec(daemon.Request{Cmd: "config", Args: []string{"require-check", "on"}, Reason: "line checks"})
	chargeOnce(r)
	r.tick(time.Second)
	if l := r.state().Lines["a"]; l.Recheck != nil {
		t.Fatalf("recheck %+v with the focused recheck off", l.Recheck)
	}
}
