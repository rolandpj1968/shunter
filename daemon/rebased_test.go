package daemon_test

import (
	"strings"
	"testing"
	"time"

	"github.com/rolandpj1968/shunter/adapter"
	"github.com/rolandpj1968/shunter/daemon"
	"github.com/rolandpj1968/shunter/state"
)

// PRODUCERS.md P5: when the runner rebases a line and pushes its new head,
// the line's owner is told so, once a push: by the runner, from which head,
// onto which trunk, and why. A second rebase is a second push and a second
// notice; time passing, and a rebase that fails, add none.
func TestTheOwnerIsToldOnceAPushThatTheRunnerRebasedItsLine(t *testing.T) {
	r := newRig(t)
	r.open("a")
	r.exec(daemon.Request{Cmd: "pause", Reason: "check before any train"})
	r.queue("a")
	r.w.Rebases["a"] = adapter.RebaseResult{Heads: map[state.ChangeID]state.Head{"a": "a-2"}}
	r.exec(daemon.Request{Cmd: "checked", Args: []string{"a", "T0", "a-1"}, Action: "conflict", Reason: "gen/api.go"})
	r.tick(time.Second)
	if h := r.state().Lines["a"].Changes[0].Head; h != "a-2" {
		t.Fatalf("line a was not rebased: at %s", h)
	}
	told := r.w.NoticesTo("owner", "the runner rebased")
	if len(told) != 1 {
		t.Fatalf("%d notices of the runner's rebase, want 1: %+v", len(told), r.w.Notices)
	}
	for _, want := range []string{"a from a-1 to a-2", "onto trunk T0", "trunk moved", "gen/api.go"} {
		if !strings.Contains(told[0].Msg, want) {
			t.Errorf("the notice does not say %q: %s", want, told[0].Msg)
		}
	}
	if told[0].Line != "a" {
		t.Fatalf("the notice is for line %s", told[0].Line)
	}
	r.tick(10 * time.Minute)
	if n := len(r.w.NoticesTo("owner", "the runner rebased")); n != 1 {
		t.Fatalf("%d notices after time passed, want still 1", n)
	}

	// Conflicted again at its new head: a second rebase, a second push.
	r.w.Rebases["a"] = adapter.RebaseResult{Heads: map[state.ChangeID]state.Head{"a": "a-3"}}
	r.exec(daemon.Request{Cmd: "checked", Args: []string{"a", "T0", "a-2"}, Action: "conflict", Reason: "gen/api.go"})
	r.tick(time.Second)
	if told := r.w.NoticesTo("owner", "the runner rebased"); len(told) != 2 || !strings.Contains(told[1].Msg, "a from a-2 to a-3") {
		t.Fatalf("after a second rebase: %+v", told)
	}

	// A rebase that needs a person pushes nothing, and says nothing of one.
	delete(r.w.Rebases, "a")
	r.exec(daemon.Request{Cmd: "checked", Args: []string{"a", "T0", "a-3"}, Action: "conflict", Reason: "x.go"})
	r.tick(time.Second)
	if n := len(r.w.NoticesTo("owner", "the runner rebased")); n != 2 {
		t.Fatalf("%d notices of a rebase after one that failed, want 2", n)
	}
}
