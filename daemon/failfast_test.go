package daemon_test

import (
	"testing"
	"time"

	"github.com/rolandpj1968/shunter/adapter"
	"github.com/rolandpj1968/shunter/daemon"
	"github.com/rolandpj1968/shunter/state"
	"github.com/rolandpj1968/shunter/tier"
)

// Fail fast by job class (Roland, 23 Dec): [ci] fail_fast_jobs lists the
// FAST jobs, globs allowed, and a job not listed is SLOW.
func TestFailsFastByJobClass(t *testing.T) {
	fast := []string{"lint", "checks (*)", "build / *"}
	cases := []struct {
		jobs []string
		want bool
	}{
		{[]string{"lint"}, true},
		{[]string{"checks (go, 1)"}, true},
		{[]string{"checks ()"}, true},
		{[]string{"build / web"}, true},
		{[]string{"e2e", "lint"}, true},
		{[]string{"e2e"}, false},        // not listed: SLOW
		{[]string{"new-job"}, false},    // a new job is never cut short
		{[]string{"lint-extra"}, false}, // a name, not a prefix
		{[]string{"checks"}, false},
		{nil, false},
	}
	for _, c := range cases {
		if got := daemon.FailsFast(fast, c.jobs); got != c.want {
			t.Errorf("FailsFast(%q) = %v, want %v", c.jobs, got, c.want)
		}
	}
	if daemon.FailsFast(nil, []string{"lint"}) {
		t.Error("with no FAST jobs listed, a job failed fast")
	}
}

func TestGlob(t *testing.T) {
	cases := []struct {
		pattern, name string
		want          bool
	}{
		{"lint", "lint", true},
		{"lint", "lin", false},
		{"lint", "lints", false},
		{"*", "", true},
		{"*", "anything / at all", true},
		{"checks (*)", "checks (ubuntu, go 1.23)", true},
		{"checks (*)", "checks (a) extra", false},
		{"checks (*)", "checks", false},
		{"image*", "image-web", true},
		{"*-build", "web-build", true},
		{"a*b*c", "aXbYbZc", true},
		{"a*b*c", "aXbYcZ", false},
		{"pre-?light", "pre-flight", true},
		{"pre-?light", "pre-light", false},
		{"[x]", "[x]", true},
		{"[x]", "x", false},
	}
	for _, c := range cases {
		if got := daemon.Glob(c.pattern, c.name); got != c.want {
			t.Errorf("Glob(%q, %q) = %v, want %v", c.pattern, c.name, got, c.want)
		}
	}
}

// The first train with a SLOW job's early failure runs on: its run is not
// cancelled, the train behind it is voided at once, and when the run ends
// blame reads both failures and charges both culprits in one round.
func TestTrainOneRunsOnASlowFailureAndBlameSeesBoth(t *testing.T) {
	r := newRigWith(t, 0, tier.Rules{}, func(r *rig) {
		r.config = func(c *daemon.Config) { c.FailFast = []string{"lint", "checks (*)"} }
	})
	r.open("a", "b", "x", "c")
	r.together("a", "b", "x")
	r.queue("c")
	t1, t2 := r.trainOf("a"), r.trainOf("c")
	if t1 == t2 {
		t.Fatal("c rode train 1")
	}
	r.w.Report(t1, adapter.Report{Outcome: adapter.Failed, Early: true, Jobs: []string{"e2e"},
		Blamed: []state.LineID{"a"}, Evidence: "failed: e2e (a's spec)"})
	r.tick(time.Second)
	r.wantTrain(t1, state.TrainTesting)
	if r.w.Cancels(t1) != 0 {
		t.Fatal("train 1's run was cancelled on a SLOW failure")
	}
	r.wantTrain(t2, state.TrainVoid)
	if r.w.Cancels(t2) == 0 {
		t.Fatal("the voided train behind was not cancelled")
	}
	r.tick(time.Second) // another reading of the same run: nothing new
	r.wantTrain(t1, state.TrainTesting)
	if r.w.Cancels(t1) != 0 || len(r.w.NoticesTo("owner", "a's spec")) != 0 {
		t.Fatal("train 1 was cut short, or charged, before its run ended")
	}
	r.w.Report(t1, adapter.Report{Outcome: adapter.Failed, Jobs: []string{"e2e", "gotest"},
		Blamed: []state.LineID{"a", "b"}, Evidence: "failed: e2e (a's spec); gotest (b's test)"})
	r.tick(time.Second)
	r.wantTrain(t1, state.TrainFailed)
	r.wantLine("a", state.LineReturned)
	r.wantLine("b", state.LineReturned)
	if r.line("x") == state.LineReturned {
		t.Fatal("line x, named by neither failure, was returned")
	}
}

// The first train with a FAST job's early failure is cut short.
func TestTrainOneFailsFastOnAFastJobEndToEnd(t *testing.T) {
	r := newRigWith(t, 0, tier.Rules{}, func(r *rig) {
		r.config = func(c *daemon.Config) { c.FailFast = []string{"lint", "checks (*)"} }
	})
	r.open("a", "b")
	r.together("a", "b")
	t1 := r.trainOf("a")
	r.w.Report(t1, adapter.Report{Outcome: adapter.Failed, Early: true, Jobs: []string{"checks (go)"},
		Blamed: []state.LineID{"a"}, Evidence: "failed: checks (go)"})
	r.tick(time.Second)
	r.wantTrain(t1, state.TrainFailed)
	r.wantLine("a", state.LineReturned)
	if r.w.Cancels(t1) == 0 {
		t.Fatal("train 1's run was not cancelled on a FAST failure")
	}
}
